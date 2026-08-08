package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

/* ================= 命令执行 与 展示附件 ================= */

// attachmentFile 展示类工具的附件信息(挂到 tool_result 事件,前端渲染附件卡片)
type attachmentFile struct {
	Path  string `json:"path"`            // 文件绝对路径
	Name  string `json:"name"`            // 文件名
	Size  int64  `json:"size"`            // 字节数
	Group string `json:"group,omitempty"` // 分组名(可选)
	Intro string `json:"intro,omitempty"` // 介绍(可选)
}

// parseShowFilesResult 解析 show_files 工具的返回 JSON 为附件列表
func parseShowFilesResult(result, ws string) ([]StreamAttachment, error) {
	var files []attachmentFile
	if err := json.Unmarshal([]byte(result), &files); err != nil {
		return nil, err
	}
	out := make([]StreamAttachment, 0, len(files))
	for _, f := range files {
		out = append(out, StreamAttachment{
			Path:  f.Path,
			Name:  f.Name,
			Size:  f.Size,
			Group: f.Group,
			Intro: f.Intro,
		})
	}
	return out, nil
}

const (
	defaultCommandTimeout = 1200 * time.Millisecond // 默认 1.2s:模型不传 timeout 时快速失败
	minCommandTimeout     = 200 * time.Millisecond
	maxCommandTimeout     = 30 * time.Minute
	commandOutputLimit    = 8000
)

// newShellCommand 构造执行命令的子进程(Windows 用 cmd /c 执行临时批处理,
// 其余平台用 sh -c),工作目录为 ws。返回 cmd 与清理函数(删除临时脚本,
// 必须在进程退出后调用,避免 Windows 下 cmd 尚未读完脚本就删的竞态)。
func newShellCommand(command, ws string) (*exec.Cmd, func(), error) {
	cleanup := func() {}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// 直接经 cmd /c 传递含引号命令时,Go 的 \" 转义与 cmd 的引号规则冲突,
		// 会把 python -c "..." 这类命令拆坏,故写入临时 .cmd 批处理再执行。
		// 注意不能带 UTF-8 BOM:中文系统 cmd 按 GBK 读取批处理,BOM 会被解码成
		// "锘緻" 前缀,把 @echo off 破坏成非法命令。
		// 方案:无 BOM 的 UTF-8 文件。前两行(@echo off / chcp 65001)是 ASCII,
		// 初始代码页下正常执行;chcp 65001 切到 UTF-8 后,后续命令行(可含中文)
		// 按 UTF-8 解析,子进程输出也走 UTF-8。
		// 临时批处理写到系统 %TEMP%(随机名,0600):避免落入工作区被 git 收录,
		// 也避免脚本内容(含命令)残留在对话历史快照里。
		tmp, err := os.CreateTemp("", "nyaachat-cmd-*.cmd")
		if err != nil {
			return nil, cleanup, err
		}
		script := tmp.Name()
		cleanup = func() { os.Remove(script) }
		if _, err := tmp.Write([]byte("@echo off\r\nchcp 65001 >nul\r\n" + command + "\r\n")); err != nil {
			tmp.Close()
			cleanup()
			return nil, func() {}, err
		}
		if err := tmp.Close(); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		cmd = exec.Command("cmd", "/c", script)
		// 隐藏命令行窗口:应用是 GUI 程序,不让 cmd 派生新控制台窗口闪现
		// (HideWindow + CREATE_NO_WINDOW 双保险,覆盖从终端启动 wails dev 的场景)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x08000000, // CREATE_NO_WINDOW:子进程不创建控制台窗口
		}
		// python 在管道模式下默认按 locale 编码(GBK)输出,强制 UTF-8
		cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1")
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Dir = ws
	return cmd, cleanup, nil
}

// killProcessTree 强制终止 pid 的整棵进程树:
// Windows 用 taskkill /T /F(递归杀全部子进程并隐藏窗口);其余平台 pkill 杀子进程
// 后对主进程发 SIGKILL,避免孤儿进程残留。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if runtime.GOOS == "windows" {
		tk := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		_ = tk.Run()
		return
	}
	_ = exec.Command("pkill", "-TERM", "-P", strconv.Itoa(pid)).Run()
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// decodeOutput 归一化子进程输出编码:已是合法 UTF-8 直接返回;
// 否则(中文 Windows 子进程仍按 GBK 输出)尝试 GBK→UTF-8 转码,避免乱码。
func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if dec, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(dec)
	}
	return string(b)
}

// runCommand 在对话工作区目录下执行命令(Windows 用 cmd /c,其余用 sh -c)。
// 返回内容只包含执行输出(隐藏命令行本身);支持可选 timeout(秒),
// 超时后获取进程句柄强制杀死整个进程树,避免子进程残留。
// background=true 时后台启动:立即返回任务 id,进程与 agent 循环并行运行,
// 后续用 read_background / kill_background / wait_background 管理(见 background.go);
// 后台任务不受 timeout 限制(长驻进程不会被超时误杀)。
// 执行期间调用方(agent 循环)同步阻塞等待结果。
func runCommand(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Command    string  `json:"command"`
		Timeout    float64 `json:"timeout"`    // 可选:超时秒数
		Background bool    `json:"background"` // 可选:true = 后台启动
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	command := strings.TrimSpace(p.Command)
	if command == "" {
		return "", fmt.Errorf("command 不能为空")
	}

	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法执行命令")
	}

	// 后台模式:启动后立即返回,进程与 agent 循环并行运行
	if p.Background {
		return startBackgroundTask(ctx, command)
	}

	timeout := defaultCommandTimeout
	if p.Timeout > 0 {
		timeout = time.Duration(p.Timeout * float64(time.Second))
		if timeout < minCommandTimeout {
			timeout = minCommandTimeout
		}
		if timeout > maxCommandTimeout {
			timeout = maxCommandTimeout
		}
	}

	cmd, cleanup, err := newShellCommand(command, ws)
	if err != nil {
		return "", err
	}
	defer cleanup()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	if err := cmd.Start(); err != nil {
		return "", err
	}
	// 超时/取消时强制杀死整个进程树,释放管道让 Wait 返回
	done := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			if cmd.Process != nil {
				killProcessTree(cmd.Process.Pid)
			}
		case <-done:
		}
	}()

	waitErr := cmd.Wait()
	close(done)

	out := strings.TrimSpace(decodeOutput(buf.Bytes()))
	if len(out) > commandOutputLimit {
		// 在 rune 边界截断,避免切断多字节 UTF-8 字符
		runes := []rune(out)
		if len(runes) > commandOutputLimit {
			out = string(runes[:commandOutputLimit]) + "\n…(输出过长,已截断)"
		}
	}
	if out == "" {
		out = "(无输出)"
	}

	if waitErr != nil {
		switch {
		case runCtx.Err() == context.DeadlineExceeded:
			return "", fmt.Errorf("命令执行超时(%.1fs),已强制终止进程树\n%s", timeout.Seconds(), out)
		case runCtx.Err() == context.Canceled:
			return "", fmt.Errorf("命令执行已取消\n%s", out)
		default:
			// 命令非零退出:附带输出
			return "", fmt.Errorf("命令执行失败(%v)\n%s", waitErr, out)
		}
	}
	// 只返回执行输出,不包含命令行本身
	return out, nil
}
