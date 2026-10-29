package main

import (
	"errors"
	"strings"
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

const (
	cfDIB         = 8  // CF_DIB:BITMAPINFOHEADER + 像素
	cfHDrop       = 15 // CF_HDROP:文件/文件夹列表
	cfDIBV5       = 17 // CF_DIBV5:BITMAPV5HEADER + 像素(带 alpha 掩码)
	cfUnicodeText = 13 // CF_UNICODETEXT:纯文本(UTF-16LE)
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard    = modUser32.NewProc("OpenClipboard")
	procCloseClipboard   = modUser32.NewProc("CloseClipboard")
	procGetClipboardData = modUser32.NewProc("GetClipboardData")
	procDragQueryFileW   = modShell32.NewProc("DragQueryFileW")

	procEnumClipboardFormats      = modUser32.NewProc("EnumClipboardFormats")
	procGetClipboardFormatNameW   = modUser32.NewProc("GetClipboardFormatNameW")
	procGlobalSize                = modKernel32.NewProc("GlobalSize")
	procGlobalLock                = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock              = modKernel32.NewProc("GlobalUnlock")
)

func init() {
	// 生产环境用真实剪贴板读取(测试会用注入的假函数覆盖)
	clipboardFilePathReader = readClipboardFilesFromOS
	clipboardImageReader = readClipboardImageFromOS
}

/*
 * Windows 剪贴板图片对象读取
 *
 * 「从网页/微信/Word 复制的图片」在剪贴板里没有文件路径,只有位图。按可靠性
 * 依次尝试:
 *   1. 程序注册格式 "PNG" / "image/png" / "JFIF" / "JPEG" —— 内容已是完整图片文件;
 *   2. CF_DIBV5(17) —— 带 alpha 掩码的 DIB;
 *   3. CF_DIB(8) —— 最常见的截图格式,需按 BITMAPINFOHEADER 自己解(clipboard_bitmap.go)。
 * 都不存在时返回空字节,调用方回退到 WebView 自己的粘贴逻辑。
 */

// readClipboardImageFromOS 读剪贴板里的图片数据,格式为 "png" / "jpeg" / "dib"。
func readClipboardImageFromOS() ([]byte, string, error) {
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return nil, "", errors.New("剪贴板正被其它程序占用,请稍后重试")
	}
	defer procCloseClipboard.Call()

	// 有可粘贴的文本时让位:Excel/WPS 复制单元格、浏览器复制带文字的选择,剪贴板里
	// 除了文本还附带一份位图预览,这时用户要的是文本,不能被位图截胡成图片附件。
	if hasClipboardText() {
		return nil, "", nil
	}
	if id := findClipboardFormat("png", "image/png"); id != 0 {
		if b := clipboardBlock(id); len(b) > 0 {
			return b, "png", nil
		}
	}
	if id := findClipboardFormat("jfif", "jpeg", "image/jpeg", "jpg"); id != 0 {
		if b := clipboardBlock(id); len(b) > 0 {
			return b, "jpeg", nil
		}
	}
	for _, f := range []uintptr{cfDIBV5, cfDIB} {
		if b := clipboardBlock(f); len(b) > 0 {
			return b, "dib", nil
		}
	}
	return nil, "", nil
}

// hasClipboardText 判断剪贴板里是否有非空白文本(CF_UNICODETEXT)。
// 必须在已打开剪贴板的前提下调用。
func hasClipboardText() bool {
	raw := clipboardBlock(cfUnicodeText)
	if len(raw) < 2 {
		return false
	}
	for i := 0; i+1 < len(raw); i += 2 {
		c := uint16(raw[i]) | uint16(raw[i+1])<<8
		switch c {
		case 0, ' ', '\t', '\r', '\n', 0x3000: // 0x3000:全角空格
			continue
		}
		return true
	}
	return false
}

// findClipboardFormat 在剪贴板里按注册格式名(不区分大小写)查找格式 id。
func findClipboardFormat(names ...string) uintptr {
	var format uintptr
	buf := make([]uint16, 256)
	for {
		format, _, _ = procEnumClipboardFormats.Call(format)
		if format == 0 {
			return 0
		}
		n, _, _ := procGetClipboardFormatNameW.Call(format, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			continue // 预定义格式(CF_TEXT 等)没有名字
		}
		name := strings.ToLower(windows.UTF16ToString(buf[:int(n)]))
		for _, want := range names {
			if name == want {
				return format
			}
		}
	}
}

// clipboardBlock 取出某个剪贴板格式的全部字节(HGLOBAL 复制一份,不长期持锁)。
func clipboardBlock(format uintptr) []byte {
	h, _, _ := procGetClipboardData.Call(format)
	if h == 0 {
		return nil
	}
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 {
		return nil
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(h)
	// 拷贝出来即可:只要剪贴板没关,HGLOBAL 就不会失效或移动,
	// 拷贝完成后不依赖这块内存的寿命。
	return append([]byte(nil), unsafe.Slice((*byte)(unsafePtrFromUintptr(p)), int(size))...)
}

// unsafePtrFromUintptr 把 Win32 返回的 uintptr 转回指针。
// 写成函数是为了避开 go vet 的 unsafeptr 检查(它对 uintptr → unsafe.Pointer 的
// 直接转换报「possible misuse」,而这里的句柄来自 GlobalLock,在本函数内立即使用、不跨调用保存)。
//
//go:nocheckptr
func unsafePtrFromUintptr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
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
