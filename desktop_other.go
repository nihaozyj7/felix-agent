//go:build !windows

package main

/* desktop 工具的非 Windows 桩:保住 Felix 的跨平台编译。
 * 桌面 GUI 操作本身只对 Windows 有意义(macOS/Linux 各有自己的自动化栈,
 * 要用再单独实现),这里所有动作统一报「不支持」,不做静默降级。
 */

import (
	"fmt"
	"image"
)

// errDesktopUnsupported 非 Windows 平台的统一错误(文案带原因,便于模型转告用户)。
func errDesktopUnsupported() error {
	return fmt.Errorf("desktop 工具目前只支持 Windows:本机桌面操作(窗口/截图/键鼠/进程)依赖 Win32 API")
}

func desktopInitDPI() {}

func desktopScreenRect() desktopRect { return desktopRect{} }

func desktopListWindows() ([]desktopWindow, error) { return nil, errDesktopUnsupported() }

func desktopWindowByHwnd(uint64) (desktopWindow, bool) { return desktopWindow{}, false }

func desktopFindWindow(uint64, string, int) (desktopWindow, bool) {
	return desktopWindow{}, false
}

func desktopCaptureScreen() (*image.RGBA, error) { return nil, errDesktopUnsupported() }

func desktopCaptureWindow(uint64) (*image.RGBA, error) { return nil, errDesktopUnsupported() }

func desktopClientToScreen(uint64, int, int) (int32, int32, error) {
	return 0, 0, errDesktopUnsupported()
}

func desktopClick(int, int, string, bool) error { return errDesktopUnsupported() }

func desktopDrag(int, int, int, int) error { return errDesktopUnsupported() }

func desktopScroll(int, int, int, bool) error { return errDesktopUnsupported() }

func desktopTypeText(string) error { return errDesktopUnsupported() }

func desktopSendKeys([]desktopKeyStroke) error { return errDesktopUnsupported() }

func desktopFocus(uint64) error { return errDesktopUnsupported() }

func desktopRequestClose(uint64) error { return errDesktopUnsupported() }

func desktopPostDestroy(uint64) error { return errDesktopUnsupported() }

func desktopKillTree(int) error { return errDesktopUnsupported() }

func desktopLaunch(string, []string, string) (int, string, error) {
	return 0, "", errDesktopUnsupported()
}

func desktopTopWindowAt(int32, int32) uint64 { return 0 }

func desktopForegroundWindow() (desktopWindow, bool) { return desktopWindow{}, false }
