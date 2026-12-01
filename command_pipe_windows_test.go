//go:build windows

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

/* ================= 管道占用场景回归测试 =================
 *
 * 现象:「run_command 明明设了 timeout=60,却跑了半小时还在执行」。
 * 根因:命令里拉起的程序继承了 cmd.exe 的 stdout 管道并长期持有,
 * cmd.exe 又早早退出,于是 os/exec 的 Wait 永远等不到 EOF;而旧实现超时后
 * 按 pid 调 taskkill /T 时父进程已经不在了,链断掉杀不到孙进程 → 无限阻塞。
 */

// 超时后台进程仍占着 stdout 管道时,run_command 必须按时返回而不是卡死。
// 复现:pwsh 起一个 cmd,cmd 用 start /b 拉起 ping 后立即退出 → 孙进程继续
// 继承并占用 shell 的 stdout 管道。
func TestRunCommandTimeoutWhenOrphanHoldsPipe(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	// 残留进程的 cwd 挪到 %TEMP%,避免占着测试临时目录导致清理失败。
	// 命令写成 PowerShell 单引号字符串、内层不带任何双引号:单引号里的 & 是字面量,
	// PowerShell 把它整体作为一个参数交给 cmd /c(只加一对引号),cmd 剥掉这对外层
	// 引号后正确地执行「cd + start」两段。旧写法内层用了单引号,而 cmd 不认单引号,
	// 那段每次都必然报错,只是碰巧 start 还能跑起来。
	command := `cmd /c 'cd /d %TEMP% & start /b ping -n 5 127.0.0.1'`
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 3})

	start := time.Now()
	result, err := runCommand(ctx, args)
	elapsed := time.Since(start)
	// cmd.exe 已退出、孙进程仍占着管道:必须在 WaitDelay 宽限内返回,不能无限等 EOF
	if err != nil {
		t.Fatalf("期望命令能正常返回,实际 err=%v", err)
	}
	if !strings.Contains(result, "管道") {
		t.Fatalf("期望提示管道被占用,实际 %q", result)
	}
	// 修复前这里会一直挂到测试超时
	if elapsed > 20*time.Second {
		t.Fatalf("迟迟不返回,耗时 %v", elapsed)
	}
}

// 孙进程脱离父子链后(父 cmd.exe 已退出)仍必须能被杀掉:
// 以管道读到 EOF 作为判据 —— 只有持有者全部退出,读端才会结束。
func TestProcessTreeKillsDetachedGrandchild(t *testing.T) {
	ws := t.TempDir()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer pr.Close()

	// cmd.exe 立即退出,孙进程 ping 长跑并继承写端(自己建管道,拿到确定的所有权)。
	// 命令行由 SysProcAttr.CmdLine 直接给出,不经过 os/exec 的参数转义:
	// os/exec 按 CRT 规则把内嵌双引号写成 `\"`,而 cmd.exe 不认这种转义(它按顺序数引号),
	// 于是 & 跑到引号外、start 的目标解析成 `\`,shell32 就在这个 cmd.exe 进程里弹出
	// 标题为 `\\` 的「Windows 找不到 '\\' 文件」对话框 —— 本仓 go test ./... 的固定噪音源。
	// 详见 proc_windows.go 里 cmdScriptCommand 上方的说明。
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `cmd /c start /b cmd /c "cd /d %TEMP% & ping -n 300 127.0.0.1"`,
	}
	cmd.Dir = ws
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	tree := newProcessTree(cmd)
	defer tree.Close()
	_ = pw.Close() // 父进程只留读端,写端交给子进程树
	go func() { _ = cmd.Wait() }()

	// 主进程退出后管道应仍被孙进程占着(没有 EOF)
	time.Sleep(3 * time.Second)
	eof := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, pr)
		close(eof)
	}()
	select {
	case <-eof:
		t.Skip("孙进程未持有管道(环境差异),本轮无法验证")
	case <-time.After(500 * time.Millisecond):
	}

	tree.Kill()
	select {
	case <-eof:
	case <-time.After(10 * time.Second):
		t.Fatalf("超时后管道仍未关闭:孙进程未被 Job Object 杀掉")
	}
}

// edgeProbeMarker 探针用的 profile 目录名,同时作为清理时的匹配关键字。
const edgeProbeMarker = "felix_residue_probe"

// writeEdgeProbe 在工作区里写一个探针脚本:node 拉起 headless Edge 后自己正常退出,
// 模拟「验证脚本跑完留下浏览器」。返回 profile 目录,收尾交给 cleanupEdgeProbe。
func writeEdgeProbe(t *testing.T, ws string) string {
	t.Helper()
	profile := filepath.Join(os.TempDir(), edgeProbeMarker)
	logical := strings.ReplaceAll(filepath.ToSlash(profile), `'`, `\'`)
	probe := `import { spawn } from 'node:child_process';
const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
spawn(edge, ['--headless=new', '--disable-gpu', '--no-first-run', '--user-data-dir=' + '` + logical + `', 'about:blank'], { stdio: 'ignore' });
setTimeout(() => process.exit(0), 4000);
`
	if err := os.WriteFile(filepath.Join(ws, "probe.mjs"), []byte(probe), 0o644); err != nil {
		t.Fatalf("写探针脚本: %v", err)
	}
	return profile
}

// cleanupEdgeProbe 清掉探针留下的 Edge(按唯一 profile 目录匹配,不碰用户自己的浏览器)。
func cleanupEdgeProbe(profile string) {
	_ = exec.Command("powershell", "-NoProfile", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object { $_.CommandLine -like '*`+edgeProbeMarker+`*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`).Run()
	_ = os.RemoveAll(profile)
}

// 命令正常结束后仍在运行的子进程必须出现在结果里。
// 依据:残留的 headless 浏览器会一直吃 CPU/内存,而模型原本完全看不见它们,
// 于是每轮验证再开一个新的(2026-11-29 一晚上累积 9 个 swiftshader Edge 把整机拖死)。
//
// 注意不能用 ping 之类控制台程序做探针——pwsh 一退出它创建的控制台就关了,
// 控制台里的子进程会被系统一起终止(残留恰恰只发生在 GUI 程序上)。
func TestRunCommandReportsResidueProcesses(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	profile := writeEdgeProbe(t, ws)
	defer cleanupEdgeProbe(profile)

	args, _ := json.Marshal(map[string]any{"command": "node probe.mjs", "timeout": 20})
	result, err := runCommand(ctx, args)
	if err != nil {
		t.Fatalf("期望命令正常结束,实际 err=%v", err)
	}
	if !strings.Contains(result, "仍有") || !strings.Contains(strings.ToLower(result), "msedge.exe") {
		t.Fatalf("期望结果里列出仍在运行的子进程,实际 %q", result)
	}
}

// 后台任务同样要把残留清单写进任务输出(面板与 background(action=read) 才看得见)。
func TestBackgroundTaskReportsResidueProcesses(t *testing.T) {
	ws := t.TempDir()
	app := &App{}
	ctx := bgCtx(ws, "conv-residue", app)
	profile := writeEdgeProbe(t, ws)
	defer cleanupEdgeProbe(profile)

	started, err := bgCall(t, shellToolName(), ctx, map[string]any{"command": "node probe.mjs", "background": true})
	if err != nil {
		t.Fatalf("后台启动失败: %v", err)
	}
	id := extractBgID(t, started)
	waitBgExited(t, app, id, 30*time.Second)

	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := bgReadCall(t, ctx, map[string]any{"task_id": id})
		if err != nil {
			t.Fatalf("读取任务输出失败: %v", err)
		}
		if strings.Contains(strings.ToLower(out), "msedge.exe") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("任务输出里应列出残留进程,实际 %q", out)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
