//go:build !windows

package video

import "os/exec"

// hideConsole 非 Windows 平台无需隐藏窗口。
func hideConsole(cmd *exec.Cmd) {}
