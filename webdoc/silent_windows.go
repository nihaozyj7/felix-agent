//go:build windows

package webdoc

import "os/exec"

/* 本文件 = 「静默执行」辅助(Windows)。
 *
 * 历史坑:启动清扫(webdoc/sweep_windows.go)直接 exec.Command 起 powershell 与
 * taskkill,两者都是控制台程序,于是每次启动 felix 都会闪一下黑窗。这里统一包一层
 * 加 CREATE_NO_WINDOW,保证子进程无窗口。
 */

// runHidden 执行命令并返回 stdout(CREATE_NO_WINDOW,不闪黑窗)。
func runHidden(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	hideConsole(cmd)
	return cmd.Output()
}

// runHiddenOK 执行命令,只关心是否成功(CREATE_NO_WINDOW,不闪黑窗)。
func runHiddenOK(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	hideConsole(cmd)
	return cmd.Run()
}
