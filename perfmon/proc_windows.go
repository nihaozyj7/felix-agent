//go:build windows

package perfmon

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

/* ================= 本进程资源采样(Windows) =================
 *
 * 卡顿到底是「前端渲染卡」还是「后端在烧 CPU」,光看任务管理器分不出来:
 * WebView2 的渲染进程与 Felix 主进程是两个进程。这里让主进程自己记录
 * CPU 时间/工作集/句柄数,事后和前端上报的帧率事件对齐即可判断。
 */

var (
	modpsapi                  = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo  = modpsapi.NewProc("GetProcessMemoryInfo")
	modkernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessHandleCount = modkernel32.NewProc("GetProcessHandleCount")
)

// processMemoryCounters 对应 Win32 PROCESS_MEMORY_COUNTERS(cb 必须先填结构体大小)
type processMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// Sample 返回当前进程的资源快照。取不到的字段直接省略(不影响其它字段)。
// 键名与前端上报的事件统一用「数值 + 单位后缀」,便于直接阅读。
func Sample() map[string]any {
	out := map[string]any{
		"goroutines": runtime.NumGoroutine(),
	}
	h := windows.CurrentProcess()

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err == nil {
		// 累计 CPU 时间(内核 + 用户),换算成毫秒
		out["cpuMs"] = float64(kernel.Nanoseconds()+user.Nanoseconds()) / 1e6
	}

	var mem processMemoryCounters
	mem.Cb = uint32(unsafe.Sizeof(mem))
	if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.Cb)); r != 0 {
		out["wsMB"] = round1(float64(mem.WorkingSetSize) / (1 << 20))
		out["privateMB"] = round1(float64(mem.PagefileUsage) / (1 << 20))
	}

	var handles uint32
	if r, _, _ := procGetProcessHandleCount.Call(uintptr(h), uintptr(unsafe.Pointer(&handles))); r != 0 {
		out["handles"] = handles
	}
	return out
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
