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
 * hideWindow 给**控制台**子进程设置 CREATE_NO_WINDOW(0x08000000)+ HideWindow(SW_HIDE),
 * 让启动器脚本(如 code.cmd / cursor.cmd)在后台静默运行,只为把 IDE 拉起来。
 *
 * ⚠️ 千万不要用它包 GUI 程序(explorer.exe / Code.exe / idea64.exe ...):
 * SW_HIDE 是给「直接子进程」的启动显示状态,explorer 会继承它,
 * 于是窗口启动了却不可见(这正是「打开工作区点了没反应」的根因)。
 *
 * 注意:.cmd/.bat 经 cmd.exe 中转时,cmd.exe 自己才是直接子进程,
 * 最终拉起的 GUI 程序是孙进程、不受影响,所以中转场景仍然可以安全使用。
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