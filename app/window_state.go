//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

/* ================= 窗口状态持久化(Win32,支持多显示器) =================
 * 应用关闭时记录窗口位置/尺寸/最大化状态,下次启动恢复。
 * 恢复前检查目标矩形是否仍在任一显示器工作区内:
 *   - 可见(交集 >= 50%)→ 按原位置恢复;
 *   - 不可见(分辨率变化/显示器拔掉/窗口被拖出屏幕)→ 忽略旧位置,
 *     居中到主显示器,保留尺寸(不超过工作区)。
 */

const (
	swShowMaximized        = 3
	monitorinfoPrimary     = 1   // MONITORINFOF_PRIMARY
	windowPlacementOldSize = 44  // 不含 rcDevice 的旧版 WINDOWPLACEMENT
	minRestoreWidth        = 920 // 与 main.go 的 MinWidth 一致
	minRestoreHeight       = 640 // 与 main.go 的 MinHeight 一致
)

const windowStateFile = "window.json"

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW         = user32.NewProc("FindWindowW")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procGetWindowPlacement  = user32.NewProc("GetWindowPlacement")
	procMoveWindow          = user32.NewProc("MoveWindow")
	procShowWindow          = user32.NewProc("ShowWindow")
	procEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
)

type rect struct {
	Left, Top, Right, Bottom int32
}

func (r rect) width() int32  { return r.Right - r.Left }
func (r rect) height() int32 { return r.Bottom - r.Top }

type point struct {
	X, Y int32
}

// windowPlacement:WINDOWPLACEMENT(含 rcDevice,Windows 10 1809+ 要求完整大小,否则 API 失败)
type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    point
	PtMaxPosition    point
	RcNormalPosition rect
	RcDevice         rect
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

// WindowState 持久化到 <config>/window.json 的窗口状态
type WindowState struct {
	X         int32 `json:"x"`
	Y         int32 `json:"y"`
	Width     int32 `json:"width"`
	Height    int32 `json:"height"`
	Maximised bool  `json:"maximised"`
}

// findMainWindow 通过 Wails 窗口类名 + 标题定位主窗口句柄;
// 找不到时回退为仅按标题查找(类名 nil)。
func findMainWindow() uintptr {
	title, _ := windows.UTF16PtrFromString("Felix")
	if title == nil {
		return 0
	}
	cls, _ := windows.UTF16PtrFromString("wailsWindow")
	if cls != nil {
		hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)))
		if hwnd != 0 {
			return hwnd
		}
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
	return hwnd
}

func getWindowRect(hwnd uintptr) (rect, bool) {
	var rc rect
	ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	return rc, ret != 0
}

func getWindowPlacement(hwnd uintptr) (windowPlacement, bool) {
	var wp windowPlacement
	wp.Length = uint32(unsafe.Sizeof(wp)) // 60:含 rcDevice
	ret, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	if ret == 0 {
		// 老系统(< Win10 1809)不认识 rcDevice:按旧大小 44 重试
		wp.Length = windowPlacementOldSize
		ret, _, _ = procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	}
	return wp, ret != 0
}

// saveWindowState 记录当前窗口位置/尺寸/最大化状态到配置文件
func saveWindowState() {
	hwnd := findMainWindow()
	if hwnd == 0 {
		return
	}
	state := WindowState{}
	if wp, ok := getWindowPlacement(hwnd); ok {
		// 优先用"还原矩形"(最大化/最小化/正常态下都可靠),最大化另行标记
		state.X = wp.RcNormalPosition.Left
		state.Y = wp.RcNormalPosition.Top
		state.Width = wp.RcNormalPosition.width()
		state.Height = wp.RcNormalPosition.height()
		state.Maximised = wp.ShowCmd == swShowMaximized
	} else if rc, ok := getWindowRect(hwnd); ok {
		state.X = rc.Left
		state.Y = rc.Top
		state.Width = rc.width()
		state.Height = rc.height()
	}

	if state.Width <= 0 || state.Height <= 0 {
		return
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return
	}
	if dir, err := settingsDir(); err == nil {
		_ = os.WriteFile(filepath.Join(dir, windowStateFile), data, 0o644)
	}
}

func loadWindowState() (WindowState, bool) {
	var state WindowState
	dir, err := settingsDir()
	if err != nil {
		return state, false
	}
	data, err := os.ReadFile(filepath.Join(dir, windowStateFile))
	if err != nil {
		return state, false
	}
	if json.Unmarshal(data, &state) != nil {
		return state, false
	}
	// 基本合法性校验
	if state.Width < 200 || state.Height < 150 || state.Width > 20000 || state.Height > 20000 {
		return state, false
	}
	return state, true
}

/* ---------- 显示器枚举 ---------- */

// monitorCollector:EnumDisplayMonitors 回调收集各显示器工作区。
// 仅 restoreWindowState 在启动时单次调用,EnumDisplayMonitors 串行执行回调,故无并发问题。
var monitorCollectorState struct {
	works      []rect
	primary    rect
	hasPrimary bool
}

func monitorEnumProc(hMonitor, hdc uintptr, lprcMonitor uintptr, lParam uintptr) uintptr {
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	ret, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi)))
	if ret == 0 {
		return 1 // 继续枚举
	}
	monitorCollectorState.works = append(monitorCollectorState.works, mi.RcWork)
	if mi.DwFlags&monitorinfoPrimary != 0 && !monitorCollectorState.hasPrimary {
		monitorCollectorState.primary = mi.RcWork
		monitorCollectorState.hasPrimary = true
	}
	return 1 // 继续枚举
}

func enumMonitorWorkAreas() bool {
	monitorCollectorState.works = monitorCollectorState.works[:0]
	monitorCollectorState.hasPrimary = false
	ret, _, _ := procEnumDisplayMonitors.Call(
		0, 0,
		syscall.NewCallback(monitorEnumProc),
		0,
	)
	return ret != 0
}

// visibleRatio 窗口矩形与所有显示器工作区的最大交集占比
func visibleRatio(r rect, works []rect) float64 {
	rw := r.width()
	rh := r.height()
	if rw <= 0 || rh <= 0 {
		return 0
	}
	best := int64(0)
	for _, a := range works {
		iw := minInt32(r.Right, a.Right) - maxInt32(r.Left, a.Left)
		ih := minInt32(r.Bottom, a.Bottom) - maxInt32(r.Top, a.Top)
		if iw > 0 && ih > 0 {
			inter := int64(iw) * int64(ih)
			if inter > best {
				best = inter
			}
		}
	}
	return float64(best) / float64(int64(rw)*int64(rh))
}

func minInt32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// restoreWindowState 启动时恢复窗口位置/尺寸/最大化状态;
// 位置若落在显示器外部则回退到主屏居中,避免窗口无法点击。
func restoreWindowState() {
	state, ok := loadWindowState()
	if !ok {
		return
	}
	hwnd := findMainWindow()
	if hwnd == 0 {
		return
	}

	colOK := enumMonitorWorkAreas()
	if !colOK {
		return // 枚举显示器失败:不干预,交给系统默认放置
	}
	saved := rect{state.X, state.Y, state.X + state.Width, state.Y + state.Height}

	w := state.Width
	h := state.Height
	// 与应用最小窗口尺寸对齐,防止恢复得比可操作尺寸还小
	if w < minRestoreWidth {
		w = minRestoreWidth
	}
	if h < minRestoreHeight {
		h = minRestoreHeight
	}

	var x, y int32
	if visibleRatio(saved, monitorCollectorState.works) >= 0.5 {
		// 位置仍在某显示器可见范围内(至少一半可见):原样恢复
		x, y = state.X, state.Y
	} else if monitorCollectorState.hasPrimary {
		// 位置在显示器外部(被拖出屏幕/分辨率变化/显示器移除):
		// 保留尺寸,居中到主显示器工作区
		work := monitorCollectorState.primary
		if w > work.width() {
			w = work.width()
		}
		if h > work.height() {
			h = work.height()
		}
		x = work.Left + (work.width()-w)/2
		y = work.Top + (work.height()-h)/2
	} else {
		return // 无任何显示器信息:交给系统默认放置
	}

	procMoveWindow.Call(hwnd, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
	if state.Maximised {
		procShowWindow.Call(hwnd, swShowMaximized)
	}
}
