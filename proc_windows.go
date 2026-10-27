//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

/* ================= 子进程静默启动(Windows) =================
 *
 * Bee 是 GUI 程序(没有控制台)。从它启动 cmd.exe 这类控制台程序时,
 * 系统会新建一个黑色控制台窗口,一闪而过或常驻,很不美观。
 *
 * hideWindow 给子进程设置 CREATE_NO_WINDOW(0x08000000),
 * 让启动器脚本(如 code.cmd / cursor.cmd)在后台静默运行,
 * 只为把 IDE 拉起来,不需要任何终端交互。
 */

// createNoWindow 对应 win32 CREATE_NO_WINDOW 标志
const createNoWindow = 0x08000000

// hideWindow 让子进程不弹出控制台窗口(对其他平台见 proc_other.go)
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}