//go:build windows

package main

/* desktop OCR 用到的进程启动细节(Windows 专属):SnapCpp 是控制台程序,
 * 从 GUI 进程(Felix)拉起时不加 CREATE_NO_WINDOW 会闪一个黑框。 */

import (
	"context"
	"os/exec"
	"syscall"
)

// desktopHiddenCmd 建一个不弹控制台窗口的命令。
func desktopHiddenCmd(ctx context.Context, exe string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd
}
