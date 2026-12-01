//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
)

/* ================= 子进程静默启动(非 Windows) =================
 *
 * 类 Unix 平台启动子进程不会新建控制台窗口,这里保持默认行为即可;
 * 保留同名函数以便 openers.go 无条件调用(与 proc_windows.go 配对)。
 */

// hideWindow 非 Windows 平台无需处理(空实现)
func hideWindow(cmd *exec.Cmd) {}

// configureShellCommand 非 Windows 平台无需额外进程属性(空实现)
func configureShellCommand(cmd *exec.Cmd) {}

// cmdScriptCommand 非 Windows 平台不会走到(cmd 兜底只存在于 Windows),
// 保留同名实现让 command.go 无条件编译。
func cmdScriptCommand(script string) *exec.Cmd {
	return exec.Command("sh", script)
}

// cmdLauncherCommand 非 Windows 平台没有 .cmd 启动器,调用方不会走到这里。
func cmdLauncherCommand(exe, target string) *exec.Cmd {
	return exec.Command(exe, target)
}

// killProcessTree 终止 pid 及其子进程:先 pkill -TERM 杀直接子进程,
// 再对主进程发 SIGKILL,避免孤儿进程残留。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("pkill", "-TERM", "-P", strconv.Itoa(pid)).Run()
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// processTree 进程树句柄(类 Unix 平台没有 Job Object,
// 用 killpg/pkill 逐层杀,语义与 Windows 版对齐即可)。
type processTree struct {
	pid int
}

// newProcessTree 记录子进程 pid(类 Unix 无额外资源需要持有)。
func newProcessTree(cmd *exec.Cmd) *processTree {
	if cmd == nil || cmd.Process == nil {
		return &processTree{}
	}
	return &processTree{pid: cmd.Process.Pid}
}

// Kill 终止整棵进程树。
func (t *processTree) Kill() {
	if t == nil {
		return
	}
	killProcessTree(t.pid)
}

// Close 类 Unix 无句柄需要释放。
func (t *processTree) Close() {}

// Residue 类 Unix 没有 Job Object 可查询,不做残留提示(空实现)。
func (t *processTree) Residue(limit int) string { return "" }
