//go:build windows

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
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
