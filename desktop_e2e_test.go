//go:build windows && desktop_e2e

package main

/* desktop 工具的实机端到端测试(手动/可选,不进常规 go test):
 *
 *   go test -tags desktop_e2e -run TestDesktopE2E -v .
 *
 * 它会真的启动一个记事本窗口、往里输入文本、复制回来比对、截图、再关掉。
 * 之所以要单独一个 tag:
 *   - 需要真实交互桌面(session 0 的服务进程跑不了);
 *   - 会短暂占用前台与交互(键入内容进记事本);
 *   - 会覆盖系统剪贴板(测试结束前不恢复:恢复其中文内容需要额外写剪贴板实现)。
 *
 * 安全性:只操作「自己 launch 出来的那个 pid」的窗口;若记事本被系统复用到已有
 * 实例(pid 不匹配),则跳过键入与关闭,只做枚举与截图,避免误伤用户的未保存文本。
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"felix/agent"
)

// e2eForeground 当前前台窗口的可读描述(调试用)。
func e2eForeground() string {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 {
		return "(无)"
	}
	w := desktopWindowFromHwnd(uint64(fg))
	return fmt.Sprintf("0x%08X pid=%d «%s» %s", w.Hwnd, w.PID, w.Proc, w.Title)
}

// e2eNotepadPath 取系统记事本的绝对路径。
func e2eNotepadPath(t *testing.T) string {
	t.Helper()
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	p := filepath.Join(root, "System32", "notepad.exe")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("找不到记事本 %s: %v", p, err)
	}
	return p
}

// e2eClipboardText 读剪贴板纯文本(CF_UNICODETEXT)。
func e2eClipboardText(t *testing.T) string {
	t.Helper()
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		t.Fatalf("打开剪贴板失败")
	}
	defer procCloseClipboard.Call()
	raw := clipboardBlock(cfUnicodeText)
	if len(raw) < 2 {
		return ""
	}
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		c := uint16(raw[i]) | uint16(raw[i+1])<<8
		if c == 0 {
			break
		}
		units = append(units, c)
	}
	return string(utf16.Decode(units))
}

// e2eWaitWindow 等某个 pid 的可视窗口出现,超时返回 false。
func e2eWaitWindow(pid int, timeout time.Duration) (desktopWindow, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if w, ok := desktopFindWindow(0, "", pid); ok {
			return w, true
		}
		if time.Now().After(deadline) {
			return desktopWindow{}, false
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// savePNGForDebug 调试用:把图片写到指定路径。
func savePNGForDebug(img *image.RGBA, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// TestDesktopE2EDebug 只做「launch → focus → type → 窗口截图」,把截图写到 %TEMP%
// 供人眼确认键入是否真的进了目标窗口(排查输入链路用)。
func TestDesktopE2EDebug(t *testing.T) {
	desktopInitDPI()
	pid, _, err := desktopLaunch(e2eNotepadPath(t), nil, "")
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer func() { desktopKillTree(pid) }()
	w, ok := e2eWaitWindow(pid, 15*time.Second)
	if !ok {
		t.Skipf("等不到 pid %d 的窗口", pid)
	}
	t.Logf("窗口 0x%08X «%s» client=%+v rect=%+v", w.Hwnd, w.Title, w.Client, w.Rect)
	t.Logf("focus 前前台: %s", e2eForeground())
	if err := desktopFocus(w.Hwnd); err != nil {
		t.Fatalf("focus: %v", err)
	}
	t.Logf("focus 后前台: %s", e2eForeground())
	sx, sy, err := desktopClientToScreen(w.Hwnd, w.Client.W/2, w.Client.H/3)
	if err != nil {
		t.Fatalf("坐标换算: %v", err)
	}
	if err := desktopClick(int(sx), int(sy), "left", false); err != nil {
		t.Fatalf("click: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	t.Logf("click 后前台: %s", e2eForeground())
	if err := desktopTypeText("desktop e2e 中文 123"); err != nil {
		t.Fatalf("type: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	t.Logf("type 后前台: %s", e2eForeground())
	// 逐步验证 VK 按键路径:Ctrl+A 全选、Ctrl+C 复制,再读剪贴板
	for _, keys := range []string{"{Ctrl}a", "{Ctrl}c"} {
		strokes, perr := parseDesktopKeys(keys)
		if perr != nil {
			t.Fatalf("解析 %s: %v", keys, perr)
		}
		if err := desktopSendKeys(strokes); err != nil {
			t.Fatalf("发送 %s: %v", keys, err)
		}
		time.Sleep(400 * time.Millisecond)
		t.Logf("已发送 %s,剪贴板现在: %q", keys, e2eClipboardText(t))
	}
	img, err := desktopCaptureWindow(w.Hwnd)
	if err != nil {
		t.Fatalf("截图: %v", err)
	}
	dst := filepath.Join(os.TempDir(), "desk-e2e-debug.png")
	if err := savePNGForDebug(img, dst); err != nil {
		t.Fatalf("保存截图: %v", err)
	}
	t.Logf("截图已保存 %s(blank=%v)", dst, desktopImageBlank(img))
}

// TestDesktopE2E 真机全链路:launch → wait → focus → type → key → shot → click → close。
func TestDesktopE2E(t *testing.T) {
	ctx := context.WithValue(context.Background(), agent.ConvIdKey, "desktop-e2e")
	desktopInitDPI()

	// 0) 枚举窗口:真实的桌面至少要能列出一个窗口
	list, err := desktopListWindows()
	if err != nil {
		t.Fatalf("枚举窗口失败: %v", err)
	}
	if len(list) == 0 {
		t.Fatalf("一个窗口都没枚举到,当前会话可能没有可交互桌面")
	}
	t.Logf("枚举到 %d 个顶层窗口", len(list))

	// 1) 截图(全屏):能抓到非全黑画面
	img, err := desktopCaptureScreen()
	if err != nil {
		t.Fatalf("全屏截图失败: %v", err)
	}
	r := desktopScreenRect()
	if img.Bounds().Dx() != r.W || img.Bounds().Dy() != r.H {
		t.Fatalf("截图尺寸 %v 与屏幕 %dx%d 不一致(DPI 感知可能没生效)",
			img.Bounds().Size(), r.W, r.H)
	}
	if desktopImageBlank(img) {
		t.Fatalf("全屏截图是纯黑,抓屏失败")
	}

	// 2) 启动记事本并等窗口
	notepad := e2eNotepadPath(t)
	pid, exe, err := desktopLaunch(notepad, nil, "")
	if err != nil {
		t.Fatalf("启动记事本失败: %v", err)
	}
	t.Logf("已启动 %s(pid %d)", exe, pid)
	w, ok := e2eWaitWindow(pid, 15*time.Second)
	if !ok {
		// 记事本可能被系统复用到别的实例上,此时不再继续(避免误伤)
		t.Skipf("pid %d 没等到窗口(记事本可能复用了已有实例),跳过键入与关闭", pid)
	}
	t.Logf("窗口 0x%08X «%s» 客户区 %dx%d", w.Hwnd, w.Title, w.Client.W, w.Client.H)

	// 3) 置前 + 键入 + 全选复制,用剪贴板验证键鼠链路真的生效
	hwndArg := fmt.Sprintf("0x%08X", w.Hwnd)
	text := "desktop e2e 中文 123"
	if out, err := runDesktop(ctx, json.RawMessage(`{"action":"focus","hwnd":"`+hwndArg+`"}`)); err != nil {
		t.Fatalf("focus 失败: %v", err)
	} else {
		t.Logf("focus: %s", out)
	}
	// 点一下客户区中间,确保键盘焦点在文本区
	clickArgs, _ := json.Marshal(map[string]any{
		"action": "click", "hwnd": hwndArg,
		"x": w.Client.W / 2, "y": w.Client.H / 2,
	})
	if out, err := runDesktop(ctx, clickArgs); err != nil {
		t.Fatalf("click 失败: %v", err)
	} else {
		t.Logf("click: %s", out)
	}
	time.Sleep(250 * time.Millisecond) // 点击激活与光标落位需要一点时间
	typeArgs, _ := json.Marshal(map[string]any{"action": "type", "text": text})
	if out, err := runDesktop(ctx, typeArgs); err != nil {
		t.Fatalf("type 失败: %v", err)
	} else {
		t.Logf("type: %s", out)
	}
	for _, keys := range []string{"{Ctrl}a", "{Ctrl}c"} {
		keyArgs, _ := json.Marshal(map[string]any{"action": "key", "keys": keys})
		if out, err := runDesktop(ctx, keyArgs); err != nil {
			t.Fatalf("key %s 失败: %v", keys, err)
		} else {
			t.Logf("key %s: %s", keys, out)
		}
	}
	time.Sleep(300 * time.Millisecond)
	got := e2eClipboardText(t)
	if !strings.Contains(got, text) {
		t.Fatalf("剪贴板内容 %q 不含刚输入的 %q(type/key 可能没生效)", got, text)
	}
	t.Logf("剪贴板校验通过: %q", got)

	// 4) 窗口截图:落盘 + 非全黑
	shotArgs, _ := json.Marshal(map[string]any{"action": "shot", "hwnd": hwndArg,
		"prompt": "这是记事本窗口截图,只说有没有渲染异常"})
	out, err := runDesktop(ctx, shotArgs)
	if err != nil {
		t.Fatalf("窗口截图失败: %v", err)
	}
	t.Logf("shot: %s", out)
	winImg, err := desktopCaptureWindow(w.Hwnd)
	if err != nil {
		t.Fatalf("窗口截图数据失败: %v", err)
	}
	if desktopImageBlank(winImg) {
		t.Fatalf("窗口截图是纯黑(PrintWindow 与回退 BitBlt 都失败)")
	}

	// 5) 关闭:温和关闭优先,超时强杀(只针对自己的 pid)
	closeArgs, _ := json.Marshal(map[string]any{"action": "close", "hwnd": hwndArg,
		"pid": pid, "timeout": 5, "force": true})
	if _, err := runDesktop(ctx, closeArgs); err != nil {
		t.Logf("close 返回错误(窗口可能已被用户关闭): %v", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, still := desktopWindowByHwnd(w.Hwnd); !still {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("窗口 0x%08X 未关闭,残留窗口", w.Hwnd)
		}
		time.Sleep(150 * time.Millisecond)
	}
	if _, still := desktopWindowByHwnd(w.Hwnd); still {
		t.Fatalf("窗口仍在")
	}
	t.Logf("窗口已干净关闭")
}
