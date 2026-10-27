//go:build !windows

package webdoc

import "os/exec"

// runHidden 非 Windows 平台无需隐藏窗口,直接执行并返回 stdout。
func runHidden(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).Output()
}

// runHiddenOK 非 Windows 平台无需隐藏窗口,直接执行。
func runHiddenOK(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}
