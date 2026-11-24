//go:build windows

package main

/* ================= desktop 工具的 Windows 实现 =================
 *
 * 全部走 golang.org/x/sys/windows 的 LazyProc + unsafe,不引入 cgo,
 * 也不新增第三方依赖(robotgo 之类需要 cgo,会把 Felix 的纯 Go 构建拖成
 * 「先装 MinGW 才能编译」)。
 *
 * 几个必须踩对的点:
 *   - DPI:进程不声明 Per-Monitor-V2 时,GetWindowRect / GetCursorPos /
 *     SetCursorPos 在高 DPI 屏上不在同一坐标系,点击会整体偏移。desktopInitDPI
 *     在每次动作前幂等设置(与 Wails 自己设的不冲突,失败即视为已设置)。
 *   - 输入:用 SendInput 而非 mouse_event/keybd_event(后者是废弃 API,
 *     且在 UAC/UIPI 与多屏混合 DPI 下行为不一致)。
 *   - 窗口截图:优先 PrintWindow(PW_RENDERFULLCONTENT),被遮挡/最小化的窗口
 *     也能拍到;打印出来是纯黑时回退到「按窗口矩形从屏幕 BitBlt」。
 *   - 键盘:VkKeyScanW 决定字符落在哪个虚拟键上(跟随当前键盘布局),
 *     输入文本用 KEYEVENTF_UNICODE 逐字符注入,绕过布局与输入法。
 */

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

/* ---------------- Win32 声明 ---------------- */

var (
	desktopModUser32   = windows.NewLazySystemDLL("user32.dll")
	desktopModGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	desktopModKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procEnumWindows              = desktopModUser32.NewProc("EnumWindows")
	procGetWindowTextW           = desktopModUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = desktopModUser32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = desktopModUser32.NewProc("GetClassNameW")
	procIsWindowVisible          = desktopModUser32.NewProc("IsWindowVisible")
	procIsWindow                 = desktopModUser32.NewProc("IsWindow")
	procIsIconic                 = desktopModUser32.NewProc("IsIconic")
	procGetWindowThreadProcessID = desktopModUser32.NewProc("GetWindowThreadProcessId")
	procGetClientRect            = desktopModUser32.NewProc("GetClientRect")
	procClientToScreen           = desktopModUser32.NewProc("ClientToScreen")
	procGetForegroundWindow      = desktopModUser32.NewProc("GetForegroundWindow")
	procGetDC                    = desktopModUser32.NewProc("GetDC")
	procReleaseDC                = desktopModUser32.NewProc("ReleaseDC")
	procPrintWindow              = desktopModUser32.NewProc("PrintWindow")
	procPostMessageW             = desktopModUser32.NewProc("PostMessageW")
	procSetForegroundWindow      = desktopModUser32.NewProc("SetForegroundWindow")
	procBringWindowToTop         = desktopModUser32.NewProc("BringWindowToTop")
	procSetCursorPos             = desktopModUser32.NewProc("SetCursorPos")
	procSendInput                = desktopModUser32.NewProc("SendInput")
	procVkKeyScanW               = desktopModUser32.NewProc("VkKeyScanW")
	procMapVirtualKeyW           = desktopModUser32.NewProc("MapVirtualKeyW")
	procGetSystemMetrics         = desktopModUser32.NewProc("GetSystemMetrics")
	procAttachThreadInput        = desktopModUser32.NewProc("AttachThreadInput")
	procSwitchToThisWindow       = desktopModUser32.NewProc("SwitchToThisWindow")
	procSetFocus                 = desktopModUser32.NewProc("SetFocus")
	procWindowFromPoint          = desktopModUser32.NewProc("WindowFromPoint")
	procGetAncestor              = desktopModUser32.NewProc("GetAncestor")
	procDpiCtx                   = desktopModUser32.NewProc("SetProcessDpiAwarenessContext")

	procCreateCompatibleDC = desktopModGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = desktopModGdi32.NewProc("DeleteDC")
	procCreateDIBSection   = desktopModGdi32.NewProc("CreateDIBSection")
	procSelectObject       = desktopModGdi32.NewProc("SelectObject")
	procBitBlt             = desktopModGdi32.NewProc("BitBlt")
	procDeleteObject       = desktopModGdi32.NewProc("DeleteObject")

	procQueryFullProcessImageNameW = desktopModKernel32.NewProc("QueryFullProcessImageNameW")
	procGetCurrentThreadID         = desktopModKernel32.NewProc("GetCurrentThreadId")
)

// Win32 常量(只列用到的)。
const (
	desktopSWRestore = 9

	desktopWMClose      = 0x0010
	desktopPWFullRender = 2

	desktopSrcCopy = 0x00CC0020

	desktopInputMouse    = 0
	desktopInputKeyboard = 1

	desktopMouseLeftDown   = 0x0002
	desktopMouseLeftUp     = 0x0004
	desktopMouseRightDown  = 0x0008
	desktopMouseRightUp    = 0x0010
	desktopMouseMiddleDown = 0x0020
	desktopMouseMiddleUp   = 0x0040
	desktopMouseWheel      = 0x0800
	desktopMouseHWheel     = 0x01000

	desktopKeyUp      = 0x0002
	desktopKeyUnicode = 0x0004
)

// desktopMouseInput 对应 MOUSEINPUT(amd64 布局:32 字节)
type desktopMouseInput struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	Extra     uintptr
}

// desktopKeyInput 对应 KEYBDINPUT(amd64 布局:24 字节)
type desktopKeyInput struct {
	VK    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
}

// desktopInputEvent 对应 INPUT:type + 32 字节联合体(am64 上共 40 字节)。
// 只支持 64 位:32 位下联合体只有 24 字节,Sizeof 断言会拦住。
type desktopInputEvent struct {
	Type uint32
	_    uint32
	Data [4]uintptr
}

// desktopBitmapInfoHeader 对应 BITMAPINFOHEADER
type desktopBitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// desktopUnsupported64 只在 64 位进程里工作(结构体布局按 amd64 写死)。
func desktopUnsupported64() error {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return fmt.Errorf("desktop 工具目前只支持 64 位 Windows 进程")
	}
	return nil
}

/* ---------------- DPI ---------------- */

var desktopDpiOnce sync.Once

// desktopInitDPI 把本进程切成 Per-Monitor-V2 DPI 感知(幂等)。
//
// 不切的话:高 DPI 屏(125%/150%)上 GetWindowRect 返回的是"逻辑像素",
// 而 SetCursorPos/SendInput 用的是"物理像素",点击就会整体偏到右下方;
// 截图 BitBlt 也会按虚拟化坐标抓错区域。Wails 自己可能已设过,设不上就不管。
func desktopInitDPI() {
	desktopDpiOnce.Do(func() {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
		procDpiCtx.Call(^uintptr(3))
	})
}

/* ---------------- 窗口枚举与查询 ---------------- */

// desktopScreenRect 主屏矩形(物理像素)。
func desktopScreenRect() desktopRect {
	w, _, _ := procGetSystemMetrics.Call(0) // SM_CXSCREEN
	h, _, _ := procGetSystemMetrics.Call(1) // SM_CYSCREEN
	return desktopRect{X: 0, Y: 0, W: int(int32(w)), H: int(int32(h))}
}

// desktopListWindows 枚举全部顶层窗口(不过滤;过滤在 desktop.go 里做)。
func desktopListWindows() ([]desktopWindow, error) {
	if err := desktopUnsupported64(); err != nil {
		return nil, err
	}
	var out []desktopWindow
	cb := windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		out = append(out, desktopWindowFromHwnd(uint64(hwnd)))
		return 1 // 继续枚举
	})
	if r, _, _ := procEnumWindows.Call(cb, 0); r == 0 && len(out) == 0 {
		return nil, fmt.Errorf("枚举窗口失败(EnumWindows 无返回)")
	}
	return out, nil
}

// desktopWindowFromHwnd 取单个窗口的快照(不做存在性校验,调用方负责)。
func desktopWindowFromHwnd(hwnd uint64) desktopWindow {
	h := uintptr(hwnd)
	w := desktopWindow{
		Hwnd:    hwnd,
		Title:   desktopWindowText(h),
		Class:   desktopWindowClass(h),
		Rect:    desktopWindowRect(h),
		Client:  desktopClientRect(h),
		Visible: desktopIsVisible(h),
	}
	pid := desktopWindowPID(h)
	w.PID = pid
	w.Proc = desktopProcessName(pid)
	w.Minimized = desktopIsMinimized(h)
	w.Self = pid == os.Getpid()
	fg, _, _ := procGetForegroundWindow.Call()
	w.Foreground = uint64(fg) == hwnd
	return w
}

// desktopWindowByHwnd 查指定窗口;窗口已销毁时返回 false。
func desktopWindowByHwnd(hwnd uint64) (desktopWindow, bool) {
	if hwnd == 0 || !desktopIsWindow(uintptr(hwnd)) {
		return desktopWindow{}, false
	}
	return desktopWindowFromHwnd(hwnd), true
}

// desktopFindWindow 按 hwnd / 标题子串 / pid 找第一个匹配窗口。
//
// 匹配顺序:hwnd 优先;其余条件为「且」关系(pid 与标题都给时都要满足)。
// 标题为空且 pid 为 0 时视为找任意窗口(launch 后等首屏就用 pid)。
func desktopFindWindow(hwnd uint64, title string, pid int) (desktopWindow, bool) {
	if hwnd != 0 {
		return desktopWindowByHwnd(hwnd)
	}
	title = strings.ToLower(strings.TrimSpace(title))
	if title == "" && pid == 0 {
		return desktopWindow{}, false
	}
	list, err := desktopListWindows()
	if err != nil {
		return desktopWindow{}, false
	}
	for _, w := range list {
		if !w.Visible || strings.TrimSpace(w.Title) == "" {
			continue
		}
		if pid != 0 && w.PID != pid {
			continue
		}
		if title != "" && !strings.Contains(strings.ToLower(w.Title), title) {
			continue
		}
		return w, true
	}
	return desktopWindow{}, false
}

// desktopProcessName 取进程可执行文件名(带缓存:每个窗口都 OpenProcess 太慢)。
var desktopProcNames sync.Map // map[int]string

func desktopProcessName(pid int) string {
	if pid <= 0 {
		return ""
	}
	if v, ok := desktopProcNames.Load(pid); ok {
		return v.(string)
	}
	name := ""
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err == nil {
		defer windows.CloseHandle(h)
		buf := make([]uint16, windows.MAX_PATH)
		size := uint32(len(buf))
		if r, _, _ := procQueryFullProcessImageNameW.Call(uintptr(h), 0,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			name = filepath.Base(syscall.UTF16ToString(buf[:size]))
		}
	}
	desktopProcNames.Store(pid, name)
	return name
}

func desktopWindowText(h uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(h)
	if int32(n) <= 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	if r, _, _ := procGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

func desktopWindowClass(h uintptr) string {
	buf := make([]uint16, 256)
	if r, _, _ := procGetClassNameW.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func desktopWindowRect(h uintptr) desktopRect {
	var r desktopRectNative
	if ok, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return desktopRect{}
	}
	return desktopRect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

// desktopClientRect 客户区矩形,坐标已换算成屏幕坐标(鼠标坐标的参照系)。
func desktopClientRect(h uintptr) desktopRect {
	var r desktopRectNative
	if ok, _, _ := procGetClientRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return desktopRect{}
	}
	pt := desktopPointNative{X: 0, Y: 0}
	procClientToScreen.Call(h, uintptr(unsafe.Pointer(&pt)))
	return desktopRect{
		X: int(pt.X),
		Y: int(pt.Y),
		W: int(r.Right - r.Left),
		H: int(r.Bottom - r.Top),
	}
}

type desktopRectNative struct{ Left, Top, Right, Bottom int32 }
type desktopPointNative struct{ X, Y int32 }

func desktopIsVisible(h uintptr) bool {
	r, _, _ := procIsWindowVisible.Call(h)
	return r != 0
}

func desktopIsWindow(h uintptr) bool {
	r, _, _ := procIsWindow.Call(h)
	return r != 0
}

func desktopIsMinimized(h uintptr) bool {
	r, _, _ := procIsIconic.Call(h)
	return r != 0
}

func desktopWindowPID(h uintptr) int {
	var pid uint32
	procGetWindowThreadProcessID.Call(h, uintptr(unsafe.Pointer(&pid)))
	return int(pid)
}

/* ---------------- 坐标换算 ---------------- */

// desktopClientToScreen 客户区坐标 → 屏幕坐标(物理像素)。
//
// 只接受客户区内坐标:超出范围的点击会落到别的窗口上,是「点错地方」的
// 主要来源,所以直接拒绝并回报客户区尺寸,让调用方重新算。
func desktopClientToScreen(hwnd uint64, x, y int) (int32, int32, error) {
	h := uintptr(hwnd)
	if !desktopIsWindow(h) {
		return 0, 0, fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	client := desktopClientRect(h)
	if x < 0 || y < 0 || (client.W > 0 && x >= client.W) || (client.H > 0 && y >= client.H) {
		return 0, 0, fmt.Errorf("坐标 (%d,%d) 超出窗口客户区 0×0~%d×%d;"+
			"click/drag 用的是客户区相对坐标(左上角为 0,0),不是屏幕坐标",
			x, y, client.W, client.H)
	}
	pt := desktopPointNative{X: int32(x), Y: int32(y)}
	if r, _, _ := procClientToScreen.Call(h, uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0, fmt.Errorf("客户区坐标换算失败(窗口 0x%08X 可能已销毁)", hwnd)
	}
	return pt.X, pt.Y, nil
}

/* ---------------- 鼠标 ---------------- */

// desktopClick 在屏幕坐标处按下并释放指定键;double 时连按两次。
func desktopClick(sx, sy int, button string, double bool) error {
	if err := desktopUnsupported64(); err != nil {
		return err
	}
	if r, _, _ := procSetCursorPos.Call(uintptr(sx), uintptr(sy)); r == 0 {
		return fmt.Errorf("移动鼠标到 (%d,%d) 失败", sx, sy)
	}
	time.Sleep(20 * time.Millisecond)

	var down, up uint32
	switch button {
	case "right":
		down, up = desktopMouseRightDown, desktopMouseRightUp
	case "middle":
		down, up = desktopMouseMiddleDown, desktopMouseMiddleUp
	default:
		down, up = desktopMouseLeftDown, desktopMouseLeftUp
	}
	times := 1
	if double {
		times = 2
	}
	for i := 0; i < times; i++ {
		if err := desktopSendMouseInput(down, 0); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
		if err := desktopSendMouseInput(up, 0); err != nil {
			return err
		}
		if i+1 < times {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return nil
}

// desktopDrag 从屏幕坐标按下左键拖到终点再松开。
func desktopDrag(fromX, fromY, toX, toY int) error {
	if err := desktopUnsupported64(); err != nil {
		return err
	}
	if r, _, _ := procSetCursorPos.Call(uintptr(fromX), uintptr(fromY)); r == 0 {
		return fmt.Errorf("移动鼠标到 (%d,%d) 失败", fromX, fromY)
	}
	time.Sleep(30 * time.Millisecond)
	if err := desktopSendMouseInput(desktopMouseLeftDown, 0); err != nil {
		return err
	}
	// 分步移动:一步跳到终点很多控件识别不成拖动
	const steps = 12
	for i := 1; i <= steps; i++ {
		x := fromX + (toX-fromX)*i/steps
		y := fromY + (toY-fromY)*i/steps
		procSetCursorPos.Call(uintptr(x), uintptr(y))
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	return desktopSendMouseInput(desktopMouseLeftUp, 0)
}

// desktopScroll 在指定屏幕坐标处滚轮滚动。
//
// 滚轮事件作用于「光标下的窗口」,所以必须先 SetCursorPos 把光标移过去;
// amount 的符号按约定:垂直正=向下、水平正=向右(WHEEL delta 向下为负)。
// 分格发送而不是一次发大步长:很多控件的平滑滚动会把大 delta 直接吞掉。
func desktopScroll(sx, sy, amount int, horizontal bool) error {
	if err := desktopUnsupported64(); err != nil {
		return err
	}
	if amount == 0 {
		amount = 3
	}
	if r, _, _ := procSetCursorPos.Call(uintptr(sx), uintptr(sy)); r == 0 {
		return fmt.Errorf("移动鼠标到 (%d,%d) 失败", sx, sy)
	}
	time.Sleep(30 * time.Millisecond)
	flag := uint32(desktopMouseWheel)
	if horizontal {
		flag = desktopMouseHWheel
	}
	dir := 1
	if amount < 0 {
		dir = -1
		amount = -amount
	}
	for i := 0; i < amount; i++ {
		if err := desktopSendMouseInput(flag, uint32(int32(-120*dir))); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
	}
	return nil
}

// desktopSendMouseInput 发一次鼠标键事件(位置由 SetCursorPos 决定)。
func desktopSendMouseInput(flags uint32, data uint32) error {
	var in desktopInputEvent
	in.Type = desktopInputMouse
	mi := (*desktopMouseInput)(unsafe.Pointer(&in.Data[0]))
	mi.Flags = flags
	mi.MouseData = data
	return desktopSend(&in)
}

// desktopSend 调用 SendInput 发送一个事件。
func desktopSend(in *desktopInputEvent) error {
	r, _, err := procSendInput.Call(1, uintptr(unsafe.Pointer(in)), unsafe.Sizeof(*in))
	if r == 0 {
		return fmt.Errorf("SendInput 失败(%v);若目标程序以管理员权限运行,需要以管理员身份启动 Felix", err)
	}
	return nil
}

/* ---------------- 键盘 ---------------- */

// desktopTypeText 逐字符注入文本(KEYEVENTF_UNICODE,不受输入法与键盘布局影响)。
func desktopTypeText(s string) error {
	if err := desktopUnsupported64(); err != nil {
		return err
	}
	for _, r := range s {
		if r == '\n' {
			if err := desktopVKStroke(0x0D); err != nil {
				return err
			}
			continue
		}
		if r == '\t' {
			if err := desktopVKStroke(0x09); err != nil {
				return err
			}
			continue
		}
		// UTF-16 代理对要分成两次 unicode 事件发送
		for _, u := range utf16Units(r) {
			if err := desktopUnicodeStroke(u); err != nil {
				return err
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil
}

// utf16Units rune → UTF-16 码元序列(增补平面字符是 2 个)。
func utf16Units(r rune) []uint16 {
	if r < 0x10000 {
		return []uint16{uint16(r)}
	}
	r -= 0x10000
	return []uint16{uint16(0xD800 + (r >> 10)), uint16(0xDC00 + (r & 0x3FF))}
}

// desktopUnicodeStroke 发送一个 Unicode 字符(按下+释放)。
func desktopUnicodeStroke(u uint16) error {
	for _, flags := range []uint32{desktopKeyUnicode, desktopKeyUnicode | desktopKeyUp} {
		var in desktopInputEvent
		in.Type = desktopInputKeyboard
		ki := (*desktopKeyInput)(unsafe.Pointer(&in.Data[0]))
		ki.Scan = u
		ki.Flags = flags
		if err := desktopSend(&in); err != nil {
			return err
		}
	}
	return nil
}

// desktopSendKeys 按解析结果依次发送按键(修饰键按下 → 键 → 修饰键反向释放)。
func desktopSendKeys(strokes []desktopKeyStroke) error {
	if err := desktopUnsupported64(); err != nil {
		return err
	}
	for _, st := range strokes {
		for _, mod := range st.Mods {
			if err := desktopVKEvent(mod, false); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
		// 单个字符:优先按 VkKeyScanW 走虚拟键(把 shift 状态一并算进去);
		// VkKeyScanW 解不出来(该布局没有这个字符)时退回 Unicode 注入。
		if st.VK == 0 && st.Char != 0 {
			if vk, shift, ok := desktopVkFromChar(st.Char); ok {
				if shift {
					if err := desktopVKEvent(desktopVKShift, false); err != nil {
						return err
					}
				}
				if err := desktopVKStroke(vk); err != nil {
					return err
				}
				if shift {
					if err := desktopVKEvent(desktopVKShift, true); err != nil {
						return err
					}
				}
			} else {
				for _, u := range utf16Units(st.Char) {
					if err := desktopUnicodeStroke(u); err != nil {
						return err
					}
				}
			}
		} else if err := desktopVKStroke(st.VK); err != nil {
			return err
		}
		for i := len(st.Mods) - 1; i >= 0; i-- {
			if err := desktopVKEvent(st.Mods[i], true); err != nil {
				return err
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(15 * time.Millisecond)
	}
	return nil
}

// desktopVkStroke 按虚拟键码按下并释放。
func desktopVKStroke(vk uint16) error {
	if err := desktopVKEvent(vk, false); err != nil {
		return err
	}
	time.Sleep(20 * time.Millisecond)
	return desktopVKEvent(vk, true)
}

// desktopVKEvent 发送一次虚拟键按下/释放。
func desktopVKEvent(vk uint16, up bool) error {
	var in desktopInputEvent
	in.Type = desktopInputKeyboard
	ki := (*desktopKeyInput)(unsafe.Pointer(&in.Data[0]))
	ki.VK = vk
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0) // MAPVK_VK_TO_VSC
	ki.Scan = uint16(scan)
	if up {
		ki.Flags = desktopKeyUp
	}
	return desktopSend(&in)
}

// desktopVkFromChar 用当前键盘布局把字符映射成虚拟键,并给出是否需要 Shift。
func desktopVkFromChar(r rune) (vk uint16, shift bool, ok bool) {
	if r > 0xFFFF {
		return 0, false, false
	}
	res, _, _ := procVkKeyScanW.Call(uintptr(uint16(r)))
	v := uint16(res & 0xFFFF)
	if v == 0xFFFF { // VkKeyScanW 失败
		return 0, false, false
	}
	state := byte((res >> 8) & 0xFF)
	return v & 0xFF, state&1 != 0, true
}

/* ---------------- 窗口操作 ---------------- */

// desktopFocus 把窗口置前并激活(最小化的先还原)。
//
// 为什么这么啰嗦:Win32 的前台锁(foreground lock)不允许后台进程随随便便
// SetForegroundWindow —— 直接调几乎总是失败,而失败后 SendInput 的按键会
// 落到**原来那个前台窗口**上(实测:以为在操作记事本,字符/快捷键其实发给了
// 另一个程序的窗口)。所以这里按「代价从低到高」逐级尝试,并且**最终要校验
// 真的成了前台**才算成功:
//  1. SwitchToThisWindow(等价于任务栏点一下,通常不受前台锁限制);
//  2. 先发一次 Alt 键(键盘输入会解除前台锁)再 SetForegroundWindow;
//  3. AttachThreadInput 把自己的输入队列挂到前台线程上,SetFocus + BringWindowToTop。
func desktopFocus(hwnd uint64) error {
	h := uintptr(hwnd)
	if !desktopIsWindow(h) {
		return fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	if desktopIsMinimized(h) {
		procShowWindow.Call(h, desktopSWRestore)
		time.Sleep(80 * time.Millisecond)
	}
	if desktopIsForeground(h) {
		return nil
	}

	procSwitchToThisWindow.Call(h, 1)
	if desktopWaitForeground(h) {
		return nil
	}

	// 发一次 Alt 按下/抬起:系统会认为「用户在用键盘」,前台锁随之解除
	_ = desktopVKEvent(desktopVKAlt, false)
	_ = desktopVKEvent(desktopVKAlt, true)
	if r, _, _ := procSetForegroundWindow.Call(h); r != 0 && desktopWaitForeground(h) {
		return nil
	}

	fg, _, _ := procGetForegroundWindow.Call()
	fgThread, _, _ := procGetWindowThreadProcessID.Call(fg, 0)
	myThread, _, _ := procGetCurrentThreadID.Call()
	if fgThread != 0 && fgThread != myThread {
		procAttachThreadInput.Call(fgThread, myThread, 1)
		procSetForegroundWindow.Call(h)
		procSetFocus.Call(h)
		procBringWindowToTop.Call(h)
		procAttachThreadInput.Call(fgThread, myThread, 0)
	}
	if desktopWaitForeground(h) {
		return nil
	}
	cur, _, _ := procGetForegroundWindow.Call()
	return fmt.Errorf("无法把窗口 0x%08X 置前(当前前台是 0x%08X):系统前台锁拒绝了切换。"+
		"请先用 focus 把目标窗口置前,或请用户手动点一下该窗口再重试", hwnd, cur)
}

// desktopIsForeground 目标窗口是否已是前台窗口。
func desktopIsForeground(h uintptr) bool {
	fg, _, _ := procGetForegroundWindow.Call()
	return fg == h
}

// desktopWaitForeground 短暂轮询等待前台切换完成(切换是异步的)。
func desktopWaitForeground(h uintptr) bool {
	for i := 0; i < 12; i++ {
		if desktopIsForeground(h) {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

// desktopForegroundWindow 当前前台窗口(给动作结果做旁证用)。
func desktopForegroundWindow() (desktopWindow, bool) {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 {
		return desktopWindow{}, false
	}
	return desktopWindowFromHwnd(uint64(fg)), true
}

// desktopTopWindowAt 屏幕坐标处最上层的顶层窗口(用于判断目标是否被遮挡)。
func desktopTopWindowAt(x, y int32) uint64 {
	pt := uintptr(uint32(x)) | uintptr(uint32(y))<<32
	h, _, _ := procWindowFromPoint.Call(pt)
	if h == 0 {
		return 0
	}
	root, _, _ := procGetAncestor.Call(h, 2) // GA_ROOT
	if root == 0 {
		return uint64(h)
	}
	return uint64(root)
}

// desktopRequestClose 发 WM_CLOSE 让程序自己走正常关闭流程(能弹保存提示)。
func desktopRequestClose(hwnd uint64) error {
	if !desktopIsWindow(uintptr(hwnd)) {
		return fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	if r, _, _ := procPostMessageW.Call(uintptr(hwnd), desktopWMClose, 0, 0); r == 0 {
		return fmt.Errorf("向窗口 0x%08X 发送关闭请求失败", hwnd)
	}
	return nil
}

// desktopPostDestroy 取不到 pid 时的兜底:再试一次 WM_CLOSE(跨进程无法 DestroyWindow)。
func desktopPostDestroy(hwnd uint64) error {
	if err := desktopRequestClose(hwnd); err != nil {
		return err
	}
	return fmt.Errorf("窗口 0x%08X 仍在,且取不到所属进程 pid,无法强杀;"+
		"请先用 action=windows 查它的 pid 再 close{pid, force:true}", hwnd)
}

// desktopKillTree 强制终止进程树(复用 proc_windows.go 的 taskkill /T /F)。
func desktopKillTree(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("pid 无效: %d", pid)
	}
	if pid == os.Getpid() {
		return fmt.Errorf("拒绝终止 Felix 自己(pid %d)", pid)
	}
	killProcessTree(pid)
	desktopProcNames.Delete(pid)
	return nil
}

/* ---------------- 启动程序 ---------------- */

// desktopLaunch 启动可执行文件,返回 pid 与实际文件名。
//
// 只接受真实存在的可执行文件,不经 shell 解释(不跑 cmd /c),
// 避免这个工具被当成任意命令执行的旁路;要跑命令请用 命令工具。
func desktopLaunch(path string, args []string, workdir string) (int, string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, "", fmt.Errorf("path 不能为空")
	}
	abs, err := desktopResolveExe(path)
	if err != nil {
		return 0, "", err
	}
	cmd := exec.Command(abs, args...)
	cmd.Dir = resolveDesktopWorkdir(workdir, abs)
	// 不设 HideWindow:SW_HIDE 会被目标 GUI 程序继承,导致「起来了但看不见」
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return 0, "", fmt.Errorf("启动 %s 失败: %w", abs, err)
	}
	pid := cmd.Process.Pid
	// 立刻回收子进程句柄,否则 Felix 退出前会有僵尸句柄
	go func() { _ = cmd.Wait() }()
	return pid, filepath.Base(abs), nil
}

// desktopResolveExe 把参数解析成真实的可执行文件路径。
//
// 失败了先按给定路径找;只给了程序名(没有目录分隔符)时,再去 PATH 与常见安装
// 目录里找一层——desktop launch 的失败里最常见的就是「只给名字不给路径」
// (如 "notepad.exe"、"chrome.exe"),模型并不知道它装在哪。
// 给了路径却不存在时不猜:直接报错,免得把「指错地方」误判成「没装」。
func desktopResolveExe(path string) (string, error) {
	if abs, err := filepath.Abs(path); err == nil {
		if st, serr := os.Stat(abs); serr == nil {
			if st.IsDir() {
				return "", fmt.Errorf("%s 是目录,不是可执行文件", abs)
			}
			return abs, nil
		}
	}
	if strings.ContainsAny(path, `\/`) {
		return "", fmt.Errorf("找不到可执行文件 %s(路径不存在)", path)
	}
	name := filepath.Base(path)
	var cands []string
	if p, err := exec.LookPath(name); err == nil {
		cands = append(cands, p)
	}
	roots := []string{os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)"), os.Getenv("APPDATA")}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		roots = append(roots, filepath.Join(local, "Programs"))
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		if matches, _ := filepath.Glob(filepath.Join(root, "*", name)); len(matches) > 0 {
			cands = append(cands, matches...)
		}
	}
	if len(cands) == 0 {
		return "", fmt.Errorf("找不到可执行文件 %q:它不在 PATH 与常见安装目录(Program Files / LocalAppData\\Programs / AppData)里。先用 desktop windows 看它是否已开着,或用 ls 确认真实路径后再传绝对路径", name)
	}
	return cands[0], nil
}

// resolveDesktopWorkdir 工作目录:未指定时用可执行文件所在目录。
func resolveDesktopWorkdir(workdir, exe string) string {
	if s := strings.TrimSpace(workdir); s != "" {
		if abs, err := filepath.Abs(s); err == nil {
			return abs
		}
		return s
	}
	return filepath.Dir(exe)
}

/* ---------------- 截图 ---------------- */

// desktopCaptureScreen 抓整个主屏。
func desktopCaptureScreen() (*image.RGBA, error) {
	if err := desktopUnsupported64(); err != nil {
		return nil, err
	}
	r := desktopScreenRect()
	if r.W <= 0 || r.H <= 0 {
		return nil, fmt.Errorf("取屏幕尺寸失败")
	}
	return desktopCaptureRegion(r)
}

// desktopCaptureWindow 抓指定窗口:PrintWindow 优先,纯黑时回退屏幕区域 BitBlt。
func desktopCaptureWindow(hwnd uint64) (*image.RGBA, error) {
	if err := desktopUnsupported64(); err != nil {
		return nil, err
	}
	w, ok := desktopWindowByHwnd(hwnd)
	if !ok {
		return nil, fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	if w.Rect.W <= 0 || w.Rect.H <= 0 {
		return nil, fmt.Errorf("窗口 0x%08X 尺寸为 0(可能已最小化,先 focus 还原)", hwnd)
	}
	img, err := desktopPrintWindow(hwnd, w.Rect)
	if err == nil && !desktopImageBlank(img) {
		return img, nil
	}
	// PrintWindow 对部分程序(硬件加速渲染、某些浏览器内核)给不出内容,
	// 退回按窗口矩形从屏幕抓:这时窗口必须没被完全遮挡。
	return desktopCaptureRegion(w.Rect)
}

// desktopCaptureRegion 抓屏幕上的一块矩形。
func desktopCaptureRegion(r desktopRect) (*image.RGBA, error) {
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, fmt.Errorf("取屏幕 DC 失败")
	}
	defer procReleaseDC.Call(0, hdcScreen)
	return desktopCaptureWith(hdcScreen, r, func(hdcMem uintptr) bool {
		ok, _, _ := procBitBlt.Call(hdcMem, 0, 0, uintptr(r.W), uintptr(r.H),
			hdcScreen, uintptr(r.X), uintptr(r.Y), desktopSrcCopy)
		return ok != 0
	})
}

// desktopPrintWindow 用 PrintWindow 让窗口自己渲染一份位图(被遮挡也能拍)。
func desktopPrintWindow(hwnd uint64, r desktopRect) (*image.RGBA, error) {
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, fmt.Errorf("取屏幕 DC 失败")
	}
	defer procReleaseDC.Call(0, hdcScreen)
	return desktopCaptureWith(hdcScreen, r, func(hdcMem uintptr) bool {
		ok, _, _ := procPrintWindow.Call(uintptr(hwnd), hdcMem, desktopPWFullRender)
		return ok != 0
	})
}

// desktopCaptureWith 建一块 32 位 DIB,交给 draw 画内容,再拷成 image.RGBA。
func desktopCaptureWith(hdcScreen uintptr, r desktopRect, draw func(hdcMem uintptr) bool) (*image.RGBA, error) {
	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return nil, fmt.Errorf("创建内存 DC 失败")
	}
	defer procDeleteDC.Call(hdcMem)

	bi := desktopBitmapInfoHeader{
		Width:       int32(r.W),
		Height:      -int32(r.H), // 负高度 = top-down,省一次上下翻转
		Planes:      1,
		BitCount:    32,
		Compression: 0, // BI_RGB
	}
	bi.Size = uint32(unsafe.Sizeof(bi))
	var bits unsafe.Pointer
	hbm, _, _ := procCreateDIBSection.Call(hdcMem, uintptr(unsafe.Pointer(&bi)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		return nil, fmt.Errorf("创建位图失败")
	}
	defer procDeleteObject.Call(hbm)

	old, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, old)

	if !draw(hdcMem) {
		return nil, fmt.Errorf("抓取画面失败")
	}

	img := image.NewRGBA(image.Rect(0, 0, r.W, r.H))
	stride := r.W * 4
	src := unsafe.Slice((*byte)(bits), stride*r.H)
	for y := 0; y < r.H; y++ {
		s := src[y*stride : (y+1)*stride]
		d := img.Pix[y*img.Stride : y*img.Stride+r.W*4]
		for x := 0; x < r.W; x++ {
			// DIB 是 BGRA,image.RGBA 是 RGBA;alpha 统一补满(屏幕抓图没有透明度)
			d[x*4+0] = s[x*4+2]
			d[x*4+1] = s[x*4+1]
			d[x*4+2] = s[x*4+0]
			d[x*4+3] = 0xFF
		}
	}
	return img, nil
}

// desktopImageBlank 判断抓到的图是不是纯黑(PrintWindow 失败的典型结果)。
func desktopImageBlank(img *image.RGBA) bool {
	if img == nil || len(img.Pix) == 0 {
		return true
	}
	sampled := 0
	lit := 0
	step := img.Stride * 8
	if step <= 0 {
		step = 4
	}
	for i := 0; i+3 < len(img.Pix); i += step {
		sampled++
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			lit++
		}
	}
	if sampled == 0 {
		return true
	}
	return lit*200 < sampled // 非黑像素不足 0.5% 视为全黑
}
