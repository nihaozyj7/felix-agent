//go:build !windows

package main

/* 非 Windows 平台(仅编译用):窗口状态持久化不实现 */

func saveWindowState()    {}
func restoreWindowState() {}
