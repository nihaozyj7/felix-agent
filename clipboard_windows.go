package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

/*
 * Windows 剪贴板文件路径读取(CF_HDROP)
 *
 * 资源管理器「复制」文件或文件夹时,剪贴板里写的是 CF_HDROP 格式:
 * 一块由 shell 分配的 DROPFILES 结构 + 若干以 0 结尾的宽字符路径。
 * 用 DragQueryFileW 依次取出即可,不需要打开或读取文件内容,
 * 所以文件夹、超大文件都不会带来额外开销。
 */

const cfHDrop = 15 // CF_HDROP:文件/文件夹列表

var (
	modUser32  = windows.NewLazySystemDLL("user32.dll")
	modShell32 = windows.NewLazySystemDLL("shell32.dll")

	procOpenClipboard    = modUser32.NewProc("OpenClipboard")
	procCloseClipboard   = modUser32.NewProc("CloseClipboard")
	procGetClipboardData = modUser32.NewProc("GetClipboardData")
	procDragQueryFileW   = modShell32.NewProc("DragQueryFileW")
)

func init() {
	// 生产环境用真实剪贴板读取(测试会用注入的假函数覆盖)
	clipboardFilePathReader = readClipboardFilesFromOS
}

// readClipboardFilesFromOS 读出剪贴板 CF_HDROP 里的全部路径。
// 剪贴板没有该格式时返回空切片与 nil——这属于正常情况(纯文本/截图),
// 由调用方回退到原来的粘贴逻辑;只有真正打不开剪贴板才返回错误。
func readClipboardFilesFromOS() ([]string, error) {
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return nil, errors.New("剪贴板正被其它程序占用,请稍后重试")
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipboardData.Call(cfHDrop)
	if h == 0 {
		return nil, nil // 剪贴板里没有文件格式
	}
	// 传入 0xFFFFFFFF 表示查询条目数量
	n, _, _ := procDragQueryFileW.Call(h, 0xFFFFFFFF, 0, 0)
	count := int(n)
	if count <= 0 {
		return nil, nil
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		// 先取该条目的字符数(不含结尾 0)
		ln, _, _ := procDragQueryFileW.Call(h, uintptr(i), 0, 0)
		if ln == 0 {
			continue
		}
		buf := make([]uint16, int(ln)+1)
		if r, _, _ := procDragQueryFileW.Call(h, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); r == 0 {
			continue
		}
		if p := windows.UTF16ToString(buf); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}
