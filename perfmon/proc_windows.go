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
		// 累计 CPU 时间(内核 + 用户),换算成毫秒。
		// 注意:GetProcessTimes 给的 kernel/user 是「时长」(自进程启动起的 100ns 计数),
		// 不是 FILETIME 时间戳;用 Filetime.Nanoseconds()(按 1601 纪元换算)会把
		// 100ns 计数当成纪元纳秒,折成 float64 后溢出成 -4.8e12 这样的负巨值。
		out["cpuMs"] = round1(ftDurationMs(kernel) + ftDurationMs(user))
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

// ftDurationMs 把 GetProcessTimes 返回的「时长」Filetime(100 纳秒计数)换算成毫秒。
// 不经过 Filetime.Nanoseconds():那个函数把值当 FILETIME 时间戳(1601 纪元)处理。
func ftDurationMs(ft windows.Filetime) float64 {
	return float64(uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime)) / 10000
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
