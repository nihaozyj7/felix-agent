//go:build !windows

package main

// 非 Windows 没有「按程序放行入站」这一套:放行视为无需处理。
var (
	firewallEnsure  = func() error { return nil }
	firewallAllowed = func() bool { return true }
)
