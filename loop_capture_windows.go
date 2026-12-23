package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"felix/agent"
	"golang.org/x/sys/windows"
	"image"
	"image/png"
	"runtime"
	"strings"
	"unsafe"
)

// 只使用 PrintWindow，不能退回桌面区域截取，以免捕获其他窗口。
func captureLoopWindow(title string) (agent.VisionImage, error) {
	var out agent.VisionImage
	fail := errors.New("指定窗口不可用、已最小化或不支持截图")
	if strings.TrimSpace(title) == "" {
		return out, fail
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	gdi := windows.NewLazySystemDLL("gdi32.dll")
	text, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return out, err
	}
	hwnd, _, _ := user.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(text)))
	if hwnd == 0 {
		return out, fail
	}
	visible, _, _ := user.NewProc("IsWindowVisible").Call(hwnd)
	mini, _, _ := user.NewProc("IsIconic").Call(hwnd)
	if visible == 0 || mini != 0 {
		return out, fail
	}
	var rect [4]int32
	ok, _, _ := user.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&rect)))
	w, h := int(rect[2]-rect[0]), int(rect[3]-rect[1])
	if ok == 0 || w <= 0 || h <= 0 || w > 8192 || h > 8192 || w*h > 16000000 {
		return out, fail
	}
	dc, _, _ := user.NewProc("GetDC").Call(hwnd)
	if dc == 0 {
		return out, fail
	}
	defer user.NewProc("ReleaseDC").Call(hwnd, dc)
	mem, _, _ := gdi.NewProc("CreateCompatibleDC").Call(dc)
	if mem == 0 {
		return out, fail
	}
	defer gdi.NewProc("DeleteDC").Call(mem)
	bmp, _, _ := gdi.NewProc("CreateCompatibleBitmap").Call(dc, uintptr(w), uintptr(h))
	if bmp == 0 {
		return out, fail
	}
	defer gdi.NewProc("DeleteObject").Call(bmp)
	selectObj := gdi.NewProc("SelectObject")
	old, _, _ := selectObj.Call(mem, bmp)
	if old == 0 {
		return out, fail
	}
	ok, _, _ = user.NewProc("PrintWindow").Call(hwnd, mem, 2)
	selectObj.Call(mem, old)
	if ok == 0 {
		return out, fail
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	header := [11]int32{40, int32(w), -int32(h), 32<<16 | 1}
	n, _, _ := gdi.NewProc("GetDIBits").Call(mem, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&header)), 0)
	if n != uintptr(h) {
		return out, fail
	}
	p := img.Pix
	var varied bool
	for i := 0; i < len(p); i += 4 {
		p[i], p[i+2], p[i+3] = p[i+2], p[i], 255
		if p[i] != p[0] || p[i+1] != p[1] || p[i+2] != p[2] {
			varied = true
		}
	}
	if !varied {
		return out, fail
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return out, err
	}
	out.Name = title
	out.DataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	return out, nil
}
