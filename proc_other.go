//go:build !windows

package main

import "os/exec"

/* ================= 子进程静默启动(非 Windows) =================
 *
 * 类 Unix 平台启动子进程不会新建控制台窗口,这里保持默认行为即可;
 * 保留同名函数以便 openers.go 无条件调用(与 proc_windows.go 配对)。
 */

// hideWindow 非 Windows 平台无需处理(空实现)
func hideWindow(cmd *exec.Cmd) {}