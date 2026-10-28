//go:build !windows

package webdoc

import (
	"os"
	"os/exec"
	"syscall"
)

// hideConsole 非 Windows 平台无需特殊设置。
func hideConsole(cmd *exec.Cmd) {}

// configureBrowserCmd 非 Windows 平台无需特殊设置。
func configureBrowserCmd(cmd *exec.Cmd) {}

// startBrowserCmd 非 Windows 平台直接启动(孤儿清理靠启动时清扫)。
func startBrowserCmd(cmd *exec.Cmd) error { return cmd.Start() }

// killBrowserCmd 结束浏览器进程。
func killBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

// processAlive 报告 pid 对应的进程是否仍存活(供残留清扫判断 profile 目录属主)。
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}
