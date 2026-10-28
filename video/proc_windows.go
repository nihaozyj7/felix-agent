//go:build windows

package video

import (
	"os/exec"
	"syscall"
)

/* 本文件 = 「静默执行」辅助(Windows)。
 *
 * ffmpeg/ffprobe 是控制台程序,直接 exec.Command 每次调用都会闪一下黑窗。
 * 只加 CREATE_NO_WINDOW,不设 HideWindow(与 webdoc/proc_windows.go 同做法)。
 */

// createNoWindow Win32 CREATE_NO_WINDOW 标志。
const createNoWindow = 0x08000000

// hideConsole 给子进程加 CREATE_NO_WINDOW,避免闪出控制台窗口。
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}
