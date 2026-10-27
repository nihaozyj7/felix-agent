//go:build !windows

package webdoc

import "os/exec"

// configureBrowserCmd 非 Windows 平台无需特殊设置。
func configureBrowserCmd(cmd *exec.Cmd) {}

// killBrowserCmd 结束浏览器进程。
func killBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
