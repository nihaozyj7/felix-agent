//go:build !windows

package perfmon

import "runtime"

// Sample 非 Windows 平台只记录 goroutine 数(进程资源读不到,不影响其它埋点)。
func Sample() map[string]any {
	return map[string]any{"goroutines": runtime.NumGoroutine()}
}
