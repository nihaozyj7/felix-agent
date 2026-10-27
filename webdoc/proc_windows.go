//go:build windows

package webdoc

import (
	"os/exec"
	"strconv"
	"syscall"
)

// createNoWindow Windows 的 CREATE_NO_WINDOW 标志。
// 注意:不要用 HideWindow(SW_HIDE),该隐藏状态会被 GUI 子进程继承导致窗口不可见。
const createNoWindow = 0x08000000

// configureBrowserCmd 给浏览器进程设置无控制台窗口。
func configureBrowserCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// killBrowserCmd 结束浏览器及其整棵进程树(渲染进程是子进程)。
func killBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	if err := exec.Command("taskkill", "/T", "/F", "/PID", pid).Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}
