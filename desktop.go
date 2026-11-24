package main

/* ================= 内置工具 desktop:操作本机桌面 GUI =================
 *
 * 用途:把「让 AI 真的去点、去敲、去看别人家窗口」这件事固化成结构化调用。
 * 以前这类活只能靠模型临时写 PowerShell(CopyFromScreen / mouse_event /
 * SetCursorPos / SendKeys / EnumWindows + GetWindowThreadProcessId / taskkill),
 * 每次都要重踩一遍 DPI 缩放、查窗口拿不到 hwnd、脚本异常后窗口残留等坑,
 * 调试脚本的时间远超验证本身。本工具把这些坑固化进 Go 实现。
 *
 * 分工:命令工具 跑命令行(静默)、screenshot 拍浏览器页面、desktop 操作真实窗口。
 *
 * 安全模型(刻意保守):
 *   - 读类(windows / shot / wait)标 ReadOnly,免确认;
 *   - 写类(click / drag / type / key / focus / launch / close)要用户确认;
 *   - 鼠标只接受「hwnd + 客户区相对坐标」,不接受纯屏幕绝对坐标:
 *     接口层面就不给「盲点屏幕」留口子,窗口挪了也不会点错地方;
 *   - launch 只启动真实可执行文件(不做 shell 解释),close 只能关指定 hwnd/pid。
 *
 * 平台实现见 desktop_windows.go(非 Windows 由 desktop_other.go 返回不支持)。
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"felix/agent"
)

// 动作名常量(写错一处就是静默不生效,统一引用)。
const (
	desktopActWindows = "windows"
	desktopActShot    = "shot"
	desktopActWait    = "wait"
	desktopActClick   = "click"
	desktopActDrag    = "drag"
	desktopActType    = "type"
	desktopActKey     = "key"
	desktopActFocus   = "focus"
	desktopActLaunch  = "launch"
	desktopActClose   = "close"
	desktopActOcr     = "ocr"
	desktopActScroll  = "scroll"
	desktopActBatch   = "batch"
)

// desktopReadOnlyActions 只读动作:不做任何输入注入与进程操作,免确认。
var desktopReadOnlyActions = map[string]bool{
	desktopActWindows: true,
	desktopActShot:    true,
	desktopActWait:    true,
	desktopActOcr:     true,
}

const (
	// desktopWaitDefaultSec wait/close 的默认等待秒数。
	desktopWaitDefaultSec = 10
	// desktopWaitMaxSec 等待上限:再久就该怀疑目标根本没起来,而不是继续占线程。
	desktopWaitMaxSec = 60
	// desktopShotDefaultPrompt 未传 prompt 时给读图模型的检查清单。
	desktopShotDefaultPrompt = "这是本机桌面程序窗口的截图。请只报告视觉问题:" +
		"界面是否渲染异常(空白、花屏、文字乱码或被截断)、控件是否错位重叠、是否有报错弹窗;" +
		"没有发现问题就回答「界面正常」。"
)

/* ---------------- 窗口元信息(平台无关) ---------------- */

// desktopRect 屏幕坐标矩形(物理像素;进程已声明 Per-Monitor-V2 DPI 感知)。
type desktopRect struct {
	X int
	Y int
	W int
	H int
}

// desktopWindow 一个顶层窗口的快照。
type desktopWindow struct {
	Hwnd       uint64 // 窗口句柄
	PID        int    // 所属进程 id
	Proc       string // 进程可执行文件名(取不到时为空)
	Class      string // 窗口类名
	Title      string // 窗口标题
	Rect       desktopRect
	Client     desktopRect // 客户区(屏幕坐标),鼠标坐标的参照系
	Visible    bool
	Minimized  bool
	Foreground bool
	Self       bool // 是否属于 Felix 自己
}

// desktopParams desktop 工具入参。一个工具多种动作,字段按 action 取用。
type desktopParams struct {
	Action  string   `json:"action"`
	Hwnd    string   `json:"hwnd"`
	PID     int      `json:"pid"`
	X       int      `json:"x"`
	Y       int      `json:"y"`
	ToX     int      `json:"to_x"`
	ToY     int      `json:"to_y"`
	Button  string   `json:"button"`
	Double  bool     `json:"double"`
	Text    string   `json:"text"`
	Keys    string   `json:"keys"`
	Title   string   `json:"title"`
	Filter  string   `json:"filter"`
	Gone    bool     `json:"gone"`
	Force   bool     `json:"force"`
	Path    string   `json:"path"`
	Args    []string `json:"args"`
	Workdir string   `json:"workdir"`
	Timeout float64  `json:"timeout"`
	Prompt  string   `json:"prompt"`
	All     bool     `json:"all"`

	// OCR / 文字定位(见 desktop_ocr.go):click 与 wait 也接受 text。
	Match    string            `json:"match"`     // ocr:只显示包含该子串的行
	MinScore float64           `json:"min_score"` // ocr:置信度阈值,默认 0.40
	Index    int               `json:"index"`     // click/wait 命中多行时选第几个,默认 0(最可信)
	Amount   int               `json:"amount"`    // scroll:滚动格数,正=向下,默认 3
	Horizontal bool            `json:"horizontal"`// scroll:true=左右滚
	Steps    []json.RawMessage `json:"steps"`     // batch:步骤列表
	Delay    int               `json:"delay"`     // batch:每步之间的等待毫秒数,默认 0
}

// desktopHwnd 解析 hwnd:接受十进制与 0x 十六进制两种写法(模型抄返回值时两种都可能)。
func desktopHwnd(raw string) (uint64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("hwnd 不能为空(先用 action=windows 取窗口句柄)")
	}
	base := 10
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		s = s[2:]
		base = 16
	}
	v, err := strconv.ParseUint(s, base, 64)
	if err != nil || v == 0 {
		return 0, fmt.Errorf("hwnd %q 不是合法句柄(要 windows 动作返回的十进制或 0x 十六进制值)", raw)
	}
	return v, nil
}

// desktopTimeout 取等待秒数并夹到 [1, max]。
func desktopTimeout(sec float64) time.Duration {
	if sec <= 0 {
		sec = desktopWaitDefaultSec
	}
	if sec > desktopWaitMaxSec {
		sec = desktopWaitMaxSec
	}
	return time.Duration(sec * float64(time.Second))
}

/* ---------------- 键盘序列解析(纯函数,可在任意平台单测) ---------------- */

// 常用虚拟键码(Win32 常量;解析层不依赖 syscall,便于跨平台单测)。
const (
	desktopVKShift   = 0x10
	desktopVKControl = 0x11
	desktopVKAlt     = 0x12
	desktopVKLWin    = 0x5B
)

// desktopNamedKeys {Name} 形式的命名键表(大小写不敏感)。
var desktopNamedKeys = map[string]uint16{
	"ENTER": 0x0D, "RETURN": 0x0D, "TAB": 0x09, "ESC": 0x1B, "ESCAPE": 0x1B,
	"SPACE": 0x20, "BACKSPACE": 0x08, "BKSP": 0x08, "DELETE": 0x2E, "DEL": 0x2E,
	"INSERT": 0x2D, "HOME": 0x24, "END": 0x23, "PAGEUP": 0x21, "PAGEDOWN": 0x22,
	"UP": 0x26, "DOWN": 0x28, "LEFT": 0x25, "RIGHT": 0x27,
	"PRINTSCREEN": 0x2C, "CAPSLOCK": 0x14,
}

// desktopModifierKeys {Name} 形式的修饰键(累积到后续按键上)。
var desktopModifierKeys = map[string]uint16{
	"CTRL": desktopVKControl, "CONTROL": desktopVKControl,
	"ALT": desktopVKAlt, "SHIFT": desktopVKShift, "WIN": desktopVKLWin,
}

// desktopKeyStroke 一次按键:先按下 Mods 里的修饰键,再按 VK 或 Char,然后反向释放。
type desktopKeyStroke struct {
	Mods []uint16
	VK   uint16 // 非 0 时按虚拟键;为 0 时按 Char 走 VkKeyScanW(布局相关)
	Char rune
}

// parseDesktopKeys 解析按键序列。
//
// 语法(与 Windows SendKeys 的 ^%- 写法不同,这里要求修饰键显式花括号,避免歧义):
//   - 命名键:`{Enter}` `{F5}` `{Esc}` `{Up}` `{PageDown}`
//   - 修饰键:`{Ctrl}` `{Alt}` `{Shift}` `{Win}`,作用于紧随其后的按键:`{Ctrl}c` `{Ctrl}{Shift}s`
//   - 普通字符按原样逐个敲入:`abc`、`你好`
func parseDesktopKeys(seq string) ([]desktopKeyStroke, error) {
	runes := []rune(seq)
	var out []desktopKeyStroke
	var mods []uint16
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r != '{' {
			out = append(out, desktopKeyStroke{Mods: mods, Char: r})
			mods = nil
			continue
		}
		end := -1
		for j := i + 1; j < len(runes); j++ {
			if runes[j] == '}' {
				end = j
				break
			}
		}
		if end < 0 {
			return nil, fmt.Errorf("按键序列里 { 没有配对的 }: %q", seq)
		}
		name := strings.ToUpper(strings.TrimSpace(string(runes[i+1 : end])))
		i = end
		if name == "" {
			return nil, fmt.Errorf("按键序列里有空的 {}: %q", seq)
		}
		if vk, ok := desktopModifierKeys[name]; ok {
			mods = append(mods, vk)
			continue
		}
		if vk, ok := desktopNamedKeys[name]; ok {
			out = append(out, desktopKeyStroke{Mods: mods, VK: vk})
			mods = nil
			continue
		}
		if vk, ok := desktopFnKey(name); ok {
			out = append(out, desktopKeyStroke{Mods: mods, VK: vk})
			mods = nil
			continue
		}
		return nil, fmt.Errorf("未知按键名 {%s}(支持 Enter/Tab/Esc/F1-F24/方向键/Ctrl/Alt/Shift/Win 等)", name)
	}
	if len(mods) > 0 {
		return nil, fmt.Errorf("按键序列以修饰键结尾,没有作用对象: %q", seq)
	}
	return out, nil
}

// desktopFnKey F1..F24 → 0x70..0x87。
func desktopFnKey(name string) (uint16, bool) {
	if !strings.HasPrefix(name, "F") || len(name) > 3 {
		return 0, false
	}
	n, err := strconv.Atoi(name[1:])
	if err != nil || n < 1 || n > 24 {
		return 0, false
	}
	return uint16(0x6F + n), true
}

/* ---------------- 结果排版(纯函数,便于单测) ---------------- */

// desktopFilterWindows 按动作参数筛选窗口:默认只看可见且有标题的。
func desktopFilterWindows(list []desktopWindow, p desktopParams) []desktopWindow {
	var out []desktopWindow
	needle := strings.ToLower(strings.TrimSpace(p.Filter))
	for _, w := range list {
		if !p.All && !w.Visible {
			continue
		}
		if !p.All && strings.TrimSpace(w.Title) == "" {
			continue
		}
		if needle != "" {
			hay := strings.ToLower(w.Title + " " + w.Class + " " + w.Proc)
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, w)
	}
	// 前台窗口排最前,其余按 pid/标题稳定排序,避免每次调用顺序乱跳
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Foreground != out[j].Foreground {
			return out[i].Foreground
		}
		if out[i].Self != out[j].Self {
			return !out[i].Self
		}
		if out[i].Proc != out[j].Proc {
			return out[i].Proc < out[j].Proc
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// formatWindowTable 把窗口列表排成对齐文本(模型按列读,比 JSON 省一大截 token)。
func formatWindowTable(list []desktopWindow) string {
	if len(list) == 0 {
		return "没有匹配的窗口。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "共 %d 个窗口(坐标是屏幕物理像素,rect=x,y,w,h):\n", len(list))
	fmt.Fprintf(&b, "%-11s %-6s %-22s %-20s %-22s %s\n", "hwnd", "pid", "proc", "class", "rect", "title")
	for _, w := range list {
		marks := desktopWindowMarks(w)
		fmt.Fprintf(&b, "0x%08X %-6d %-22s %-20s %-22s %s%s\n",
			w.Hwnd, w.PID, clipStr(w.Proc, 22), clipStr(w.Class, 20),
			fmt.Sprintf("%d,%d,%d,%d", w.Rect.X, w.Rect.Y, w.Rect.W, w.Rect.H),
			marks, clipStr(w.Title, 80))
	}
	return b.String()
}

// desktopWindowMarks 状态标记:* 前台、m 最小化、s Felix 自身。
func desktopWindowMarks(w desktopWindow) string {
	var m string
	if w.Foreground {
		m += "* "
	}
	if w.Minimized {
		m += "m "
	}
	if w.Self {
		m += "s "
	}
	return m
}

// clipStr 截断过长的列(中文按 rune 计,避免切出半个字)。
func clipStr(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

/* ---------------- 工具注册 ---------------- */

func init() {
	registerTool(&Tool{
		Name:     "desktop",
		ReadOnly: false,
		// 写类动作会真的动用户的电脑(点鼠标、敲键盘、开关程序),与 命令工具
		// 同级:auto/ask 模式必须确认一次;yolo 模式放行(见 command_policy.go)。
		AlwaysAsk: true,
		ReadOnlyByArgs: func(args json.RawMessage) bool {
			var p struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return false
			}
			return desktopReadOnlyActions[strings.TrimSpace(p.Action)]
		},
		Schema:  desktopSchema(),
		Handler: runDesktop,
	})
}

// desktopSchema 工具参数 schema:所有字段可选,由各动作在代码里校验必填项。
func desktopSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": { "type": "string", "enum": ["windows", "shot", "ocr", "wait", "click", "drag", "type", "key", "scroll", "focus", "launch", "close", "batch"], "description": "动作:windows 列窗口、shot 截图、ocr 读界面文字(带坐标)、wait 等窗口或文字、click/drag 鼠标、type/key 键盘、scroll 滚轮、focus 置前、launch 启动、close 关闭、batch 一次执行多步" },
			"hwnd": { "type": "string", "description": "窗口句柄(windows 动作返回的十进制或 0x 十六进制)" },
			"pid": { "type": "number", "description": "进程 id(wait/close 可用 pid 定位)" },
			"x": { "type": "number", "description": "click/drag:客户区相对横坐标(不是屏幕坐标);click 传了 text 时忽略 x/y" },
			"y": { "type": "number", "description": "click/drag:客户区相对纵坐标" },
			"to_x": { "type": "number", "description": "drag:终点客户区横坐标" },
			"to_y": { "type": "number", "description": "drag:终点客户区纵坐标" },
			"button": { "type": "string", "enum": ["left", "right", "middle"], "description": "click 的鼠标键,默认 left" },
			"double": { "type": "boolean", "description": "click 是否双击,默认 false" },
			"text": { "type": "string", "description": "type 要输入的文本(逐字符注入,不支持输入法);click/wait 传 text 时改为按界面文字定位(需 SnapCpp)" },
			"keys": { "type": "string", "description": "key 的按键序列,如 {Ctrl}c、{Enter}、{F5}、{Alt}{Tab};普通字符直接写" },
			"title": { "type": "string", "description": "wait:按标题子串匹配窗口" },
			"filter": { "type": "string", "description": "windows:标题/类名/进程名子串过滤" },
			"gone": { "type": "boolean", "description": "wait:true 等窗口(或文字,配合 text)消失,默认等出现" },
			"match": { "type": "string", "description": "ocr:只显示包含该子串的行" },
			"min_score": { "type": "number", "description": "ocr:置信度阈值,默认 0.4;文字太淡时降到 0.2" },
			"index": { "type": "number", "description": "click/wait 命中多行时选第几个(0=最可信,默认)" },
			"amount": { "type": "number", "description": "scroll:滚动格数,正=向下,默认 3" },
			"horizontal": { "type": "boolean", "description": "scroll:true 时左右滚" },
			"steps": { "type": "array", "items": { "type": "object" }, "description": "batch:步骤列表,每项是 {\"action\":..., 其余字段同普通调用};不能嵌套 batch" },
			"delay": { "type": "number", "description": "batch:每步之间的等待毫秒数,默认 0" },
			"force": { "type": "boolean", "description": "close:温和关闭超时后是否强杀进程树" },
			"path": { "type": "string", "description": "launch:可执行文件路径(相对路径锚定当前工作区)" },
			"args": { "type": "array", "items": { "type": "string" }, "description": "launch:命令行参数" },
			"workdir": { "type": "string", "description": "launch:工作目录" },
			"timeout": { "type": "number", "description": "wait/launch/close 的等待秒数,默认 10,上限 60" },
			"prompt": { "type": "string", "description": "shot:想让读图模型确认的视觉问题(不传用内置检查清单)" },
			"all": { "type": "boolean", "description": "windows:true 连隐藏窗口和空标题窗口一起列" }
		},
		"required": ["action"]
	}`)
}

/* ---------------- 工具入口与分派 ---------------- */

// runDesktop 工具入口:解析参数 → 按 action 分派 → 排版结果。
func runDesktop(ctx context.Context, args json.RawMessage) (string, error) {
	var p desktopParams
	if err := json.Unmarshal(args, &p); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	p.Action = strings.ToLower(strings.TrimSpace(p.Action))
	if p.Action == "" {
		return "", fmt.Errorf("缺少 action(可选 windows/shot/ocr/wait/click/drag/type/key/scroll/focus/launch/close/batch)")
	}
	// 一旦要操作桌面就把 DPI 感知切到 Per-Monitor-V2,否则高 DPI 屏上
	// 枚举出来的 rect 与 GetCursorPos/BitBlt 的坐标不在同一坐标系。
	desktopInitDPI()

	return desktopDispatch(ctx, p)
}

// desktopDispatch 按 action 分派到具体实现(batch 内部复用同一套分派)。
func desktopDispatch(ctx context.Context, p desktopParams) (string, error) {
	switch p.Action {
	case desktopActWindows:
		return desktopActionWindows(p)
	case desktopActShot:
		return desktopActionShot(ctx, p)
	case desktopActOcr:
		return desktopActionOcr(ctx, p)
	case desktopActWait:
		return desktopActionWait(ctx, p)
	case desktopActClick:
		return desktopActionClick(ctx, p)
	case desktopActDrag:
		return desktopActionDrag(p)
	case desktopActType:
		return desktopActionType(p)
	case desktopActKey:
		return desktopActionKey(p)
	case desktopActScroll:
		return desktopActionScroll(p)
	case desktopActFocus:
		return desktopActionFocus(p)
	case desktopActLaunch:
		return desktopActionLaunch(ctx, p)
	case desktopActClose:
		return desktopActionClose(ctx, p)
	case desktopActBatch:
		return desktopActionBatch(ctx, p)
	}
	return "", fmt.Errorf("未知 action %q(可选 windows/shot/ocr/wait/click/drag/type/key/scroll/focus/launch/close/batch)", p.Action)
}

// desktopActionWindows 列窗口。
func desktopActionWindows(p desktopParams) (string, error) {
	list, err := desktopListWindows()
	if err != nil {
		return "", err
	}
	picked := desktopFilterWindows(list, p)
	out := formatWindowTable(picked)
	if !p.All {
		out += "\n(默认只列可见且有标题的窗口;要看隐藏窗口传 all:true)"
	}
	return out, nil
}

// desktopActionShot 截屏(全屏或指定窗口)并交给视觉通道。
func desktopActionShot(ctx context.Context, p desktopParams) (string, error) {
	var (
		img   *image.RGBA
		label string
		name  string
		meta  string
		err   error
	)
	if strings.TrimSpace(p.Hwnd) == "" {
		img, err = desktopCaptureScreen()
		if err != nil {
			return "", err
		}
		label = "全屏"
		name = fmt.Sprintf("desktop-screen-%s.png", time.Now().Format("150405"))
		cfg := desktopScreenRect()
		meta = fmt.Sprintf("截了全屏 %d×%d", cfg.W, cfg.H)
	} else {
		hwnd, herr := desktopHwnd(p.Hwnd)
		if herr != nil {
			return "", herr
		}
		w, ok := desktopWindowByHwnd(hwnd)
		if !ok {
			return "", fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
		}
		img, err = desktopCaptureWindow(hwnd)
		if err != nil {
			return "", err
		}
		label = "窗口 " + clipStr(w.Title, 40)
		name = fmt.Sprintf("desktop-win-%08X-%s.png", hwnd, time.Now().Format("150405"))
		meta = fmt.Sprintf("截图取自窗口 0x%08X「%s」(进程 %s,客户区 %d×%d);"+
			"算点击坐标时 x∈[0,%d)、y∈[0,%d)",
			hwnd, clipStr(w.Title, 40), w.Proc, w.Client.W, w.Client.H, w.Client.W, w.Client.H)
	}
	saved, err := saveDesktopShot(ctx, img, name, label)
	if err != nil {
		return "", err
	}
	review := reviewShots(ctx, []savedShot{saved}, desktopShotPrompt(p.Prompt))
	return fmt.Sprintf("%s。截图已存到 %s。%s", meta, saved.Name, review), nil
}

// desktopActionOcr 读界面文字:截图 → SnapCpp OCR → 带坐标的文本行。
// 相比 shot 的优势是走文本通道而不是视觉通道:几百毫秒出结果,不耗图片 token。
func desktopActionOcr(ctx context.Context, p desktopParams) (string, error) {
	src, err := desktopOcrPrepare(p)
	if err != nil {
		return "", err
	}
	if err := src.run(ctx); err != nil {
		return "", err
	}
	return formatDesktopOcr(&src, p), nil
}

// desktopActionWait 等窗口出现或消失;带 text 时改为等界面文字出现或消失。
func desktopActionWait(ctx context.Context, p desktopParams) (string, error) {
	if target := strings.TrimSpace(p.Text); target != "" {
		if strings.TrimSpace(p.Hwnd) == "" {
			return "", fmt.Errorf("等文字要给 hwnd(全屏文字太杂、也分不清是哪家的界面);只想等窗口出现就用 title")
		}
		return desktopWaitText(ctx, p, target)
	}
	if strings.TrimSpace(p.Hwnd) == "" && strings.TrimSpace(p.Title) == "" && p.PID == 0 {
		return "", fmt.Errorf("wait 至少要给 hwnd、title、pid 之一,否则不知道等什么")
	}
	var hwnd uint64
	if strings.TrimSpace(p.Hwnd) != "" {
		v, err := desktopHwnd(p.Hwnd)
		if err != nil {
			return "", err
		}
		hwnd = v
	}
	timeout := desktopTimeout(p.Timeout)
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		w, found := desktopFindWindow(hwnd, p.Title, p.PID)
		satisfied := found
		if p.Gone {
			satisfied = !found
		}
		if satisfied {
			elapsed := time.Since(start).Round(time.Millisecond)
			if p.Gone {
				return fmt.Sprintf("已确认目标窗口消失(用时 %s)。", elapsed), nil
			}
			return fmt.Sprintf("窗口已出现:0x%08X pid=%d «%s» 状态[%s],客户区 %d×%d。\n"+
				"后续 click/type/key 直接用这个 hwnd。",
				w.Hwnd, w.PID, clipStr(w.Title, 60), desktopWindowMarks(w), w.Client.W, w.Client.H), nil
		}
		if time.Now().After(deadline) {
			if p.Gone {
				return "", fmt.Errorf("等窗口消失超时(%s),目标窗口仍然存在", timeout)
			}
			return "", fmt.Errorf("等窗口出现超时(%s);可用 action=windows 看看现在的窗口列表", timeout)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
}

// desktopActionClick 客户区坐标点击;给了 text 则改为按界面文字定位。
func desktopActionClick(ctx context.Context, p desktopParams) (string, error) {
	if target := strings.TrimSpace(p.Text); target != "" {
		return desktopClickText(ctx, p, target)
	}
	hwnd, w, sx, sy, err := desktopResolvePoint(p)
	if err != nil {
		return "", err
	}
	button := strings.ToLower(strings.TrimSpace(p.Button))
	if button == "" {
		button = "left"
	}
	switch button {
	case "left", "right", "middle":
	default:
		return "", fmt.Errorf("button 只能是 left/right/middle,收到 %q", p.Button)
	}
	if err := desktopClick(int(sx), int(sy), button, p.Double); err != nil {
		return "", err
	}
	kind := "点击"
	if p.Double {
		kind = "双击"
	}
	return fmt.Sprintf("已在窗口 0x%08X«%s»客户区 (%d,%d) %s %s键(屏幕坐标 %d,%d)。",
		hwnd, clipStr(w.Title, 40), p.X, p.Y, kind, button, sx, sy), nil
}

// desktopActionDrag 客户区坐标拖动。
func desktopActionDrag(p desktopParams) (string, error) {
	hwnd, w, sx, sy, err := desktopResolvePoint(p)
	if err != nil {
		return "", err
	}
	tx, ty, err := desktopClientToScreen(hwnd, p.ToX, p.ToY)
	if err != nil {
		return "", err
	}
	if err := desktopDrag(int(sx), int(sy), int(tx), int(ty)); err != nil {
		return "", err
	}
	return fmt.Sprintf("已在窗口 0x%08X«%s»内从 (%d,%d) 拖到 (%d,%d)(屏幕 %d,%d → %d,%d)。",
		hwnd, clipStr(w.Title, 40), p.X, p.Y, p.ToX, p.ToY, sx, sy, tx, ty), nil
}

// desktopClickText 按界面文字定位并点击:OCR 出坐标 → 点文字框中心。
//
// 这一步替代了「shot 截图 → 视觉模型看位置 → 模型算坐标 → 再 click」的整条链路,
// 模型只需要说「点『确定』」。
func desktopClickText(ctx context.Context, p desktopParams, target string) (string, error) {
	if strings.TrimSpace(p.Hwnd) == "" {
		return "", fmt.Errorf("按文字点击必须给 hwnd:文字坐标要换算成客户区相对坐标才能点;" +
			"不知道是哪个窗口时先用 windows 或 wait{title} 定位")
	}
	src, err := desktopOcrPrepare(p)
	if err != nil {
		return "", err
	}
	if err := src.run(ctx); err != nil {
		return "", err
	}
	hits := desktopMatchText(&src, target)
	if len(hits) == 0 {
		return "", fmt.Errorf("窗口里没找到文字「%s」(OCR 耗时 %s)。%s",
			target, src.CostNote, desktopOcrCandidatesHint(&src, target))
	}
	idx := p.Index
	if idx < 0 || idx >= len(hits) {
		idx = 0
	}
	hit := hits[idx]
	// 复用坐标换算与遮挡校验(desktopResolvePoint 会先置前,并拒绝盲点被遮挡的位置)。
	cp := p
	cp.X, cp.Y = hit.CX, hit.CY
	hwnd, w, sx, sy, err := desktopResolvePoint(cp)
	if err != nil {
		return "", err
	}
	button := strings.ToLower(strings.TrimSpace(p.Button))
	if button == "" {
		button = "left"
	}
	switch button {
	case "left", "right", "middle":
	default:
		return "", fmt.Errorf("button 只能是 left/right/middle,收到 %q", p.Button)
	}
	if err := desktopClick(int(sx), int(sy), button, p.Double); err != nil {
		return "", err
	}
	kind := "点击"
	if p.Double {
		kind = "双击"
	}
	注 := ""
	if len(hits) > 1 {
		注 = fmt.Sprintf("(画面上还有 %d 处含「%s」的文字,已取最可信的一处;要别的传 index)", len(hits)-1, target)
	}
	return fmt.Sprintf("已在窗口 0x%08X«%s»%s文字「%s」(%d,%d,OCR 置信度 %.2f,耗时 %s)%s键。%s",
		hwnd, clipStr(w.Title, 40), kind, clipStr(hit.Line.Text, 30), hit.CX, hit.CY,
		hit.Line.Score, src.CostNote, button, 注), nil
}

// desktopWaitText 轮询 OCR,等某行文字出现(或消失)。
// 取代「固定 sleep 几秒再截图看」:文字一出来就返回,顺带给坐标。
func desktopWaitText(ctx context.Context, p desktopParams, target string) (string, error) {
	src, err := desktopOcrPrepare(p)
	if err != nil {
		return "", err
	}
	timeout := desktopTimeout(p.Timeout)
	start := time.Now()
	deadline := start.Add(timeout)
	var lastErr error
	for {
		lastErr = nil
		if err := src.run(ctx); err != nil {
			lastErr = err
		} else {
			hits := desktopMatchText(&src, target)
			found := len(hits) > 0
			if found != p.Gone {
				elapsed := time.Since(start).Round(time.Millisecond)
				if p.Gone {
					return fmt.Sprintf("已确认文字「%s」从窗口消失(用时 %s,OCR 耗时 %s)。",
						target, elapsed, src.CostNote), nil
				}
				return fmt.Sprintf("文字「%s」已出现(%d,%d,置信度 %.2f;客户区相对坐标可直接 click)。用时 %s,OCR 耗时 %s。",
					target, hits[0].CX, hits[0].CY, hits[0].Line.Score, elapsed, src.CostNote), nil
			}
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return "", fmt.Errorf("等文字「%s」超时(%s),期间 OCR 一直失败: %v", target, timeout, lastErr)
			}
			if p.Gone {
				return "", fmt.Errorf("等文字「%s」消失超时(%s),它还在界面上", target, timeout)
			}
			return "", fmt.Errorf("等文字「%s」出现超时(%s)。%s",
				target, timeout, desktopOcrCandidatesHint(&src, target))
		}
		// OCR 一次要几百毫秒,轮询间隔不宜太小(会把 CPU 吃满)。
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

// desktopResolvePoint 把 hwnd + 客户区坐标换算成屏幕坐标(写类动作的公共前置)。
func desktopResolvePoint(p desktopParams) (uint64, desktopWindow, int32, int32, error) {
	hwnd, err := desktopHwnd(p.Hwnd)
	if err != nil {
		return 0, desktopWindow{}, 0, 0, err
	}
	w, ok := desktopWindowByHwnd(hwnd)
	if !ok {
		return 0, desktopWindow{}, 0, 0, fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	sx, sy, err := desktopClientToScreen(hwnd, p.X, p.Y)
	if err != nil {
		return 0, desktopWindow{}, 0, 0, err
	}
	// 尽量先把目标置前:键盘类动作依赖前台,鼠标动作也能因此对准。
	// focus 失败时:若该屏幕坐标处最上层窗口就是目标(没被遮挡),真实点击
	// 自身会激活它,可以继续;若被别的窗口盖住,点下去就会点到别人身上。
	if ferr := desktopFocus(hwnd); ferr != nil {
		if top := desktopTopWindowAt(sx, sy); top != hwnd {
			return 0, desktopWindow{}, 0, 0, fmt.Errorf("%v;且该坐标处最上层窗口是 0x%08X(目标被遮挡),拒绝盲点", ferr, top)
		}
	}
	return hwnd, w, sx, sy, nil
}

// desktopActionScroll 在窗口内滚动滚轮(光标必须落在目标窗口上,故先置前并校验遮挡)。
func desktopActionScroll(p desktopParams) (string, error) {
	hwnd, err := desktopHwnd(p.Hwnd)
	if err != nil {
		return "", err
	}
	w, ok := desktopWindowByHwnd(hwnd)
	if !ok {
		return "", fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	amount := p.Amount
	if amount == 0 {
		amount = 3
	}
	sp := p
	if p.X == 0 && p.Y == 0 {
		sp.X, sp.Y = w.Client.W/2, w.Client.H/2
	}
	_, w, sx, sy, err := desktopResolvePoint(sp)
	if err != nil {
		return "", err
	}
	if err := desktopScroll(int(sx), int(sy), amount, p.Horizontal); err != nil {
		return "", err
	}
	dir := "向下"
	if p.Horizontal {
		dir = "向右"
	}
	n := amount
	if n < 0 {
		n = -n
		if p.Horizontal {
			dir = "向左"
		} else {
			dir = "向上"
		}
	}
	return fmt.Sprintf("已在窗口 0x%08X«%s»客户区 (%d,%d) 处%s滚动 %d 格。",
		hwnd, clipStr(w.Title, 40), sp.X, sp.Y, dir, n), nil
}

// desktopActionBatch 一次调用执行多步动作。
//
// 这是为了解决「每做一步都要截图 → 等模型看 → 再决定下一步」的往返开销:
// 一串确定的操作(点输入框 → 输入 → 回车 → 等结果文字)合成一次调用,
// 中间不再回到模型,最后由某一步的 ocr/wait 结果作验收。
func desktopActionBatch(ctx context.Context, p desktopParams) (string, error) {
	if len(p.Steps) == 0 {
		return "", fmt.Errorf("batch 需要 steps:[{action:..., ...}, ...](每项字段与普通调用相同)")
	}
	var done strings.Builder
	for i, raw := range p.Steps {
		var sp desktopParams
		if err := json.Unmarshal(raw, &sp); err != nil {
			return "", fmt.Errorf("第 %d 步参数解析失败: %w", i+1, err)
		}
		sp.Action = strings.ToLower(strings.TrimSpace(sp.Action))
		if sp.Action == "" {
			return "", fmt.Errorf("第 %d 步缺少 action", i+1)
		}
		if sp.Action == desktopActBatch {
			return "", fmt.Errorf("batch 不能嵌套 batch")
		}
		// hwnd 继承:整批操作同一个窗口时不必每步重复写。
		if strings.TrimSpace(sp.Hwnd) == "" && strings.TrimSpace(p.Hwnd) != "" {
			sp.Hwnd = p.Hwnd
		}
		out, err := desktopDispatch(ctx, sp)
		if err != nil {
			return "", fmt.Errorf("batch 第 %d/%d 步(%s)失败: %v\n已完成的部分:\n%s",
				i+1, len(p.Steps), sp.Action, err, strings.TrimRight(done.String(), "\n"))
		}
		fmt.Fprintf(&done, "  %d. %s → %s\n", i+1, sp.Action, indentLines(out, "     "))
		delay := sp.Delay
		if delay <= 0 {
			delay = p.Delay
		}
		if delay > 0 && i+1 < len(p.Steps) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(delay) * time.Millisecond):
			}
		}
	}
	return fmt.Sprintf("batch %d 步全部完成:\n%s", len(p.Steps), strings.TrimRight(done.String(), "\n")), nil
}

// indentLines 给多行结果加缩进,让 batch 的逐步输出可读。
func indentLines(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

// desktopActionType 逐字符输入文本。
func desktopActionType(p desktopParams) (string, error) {
	if p.Text == "" {
		return "", fmt.Errorf("text 不能为空")
	}
	if err := desktopMaybeFocus(p.Hwnd); err != nil {
		return "", err
	}
	if err := desktopTypeText(p.Text); err != nil {
		return "", err
	}
	return fmt.Sprintf("已向%s输入 %d 个字符。", desktopForegroundLabel(), len([]rune(p.Text))), nil
}

// desktopActionKey 发送按键序列。
func desktopActionKey(p desktopParams) (string, error) {
	if strings.TrimSpace(p.Keys) == "" {
		return "", fmt.Errorf("keys 不能为空(如 {Ctrl}c、{Enter}、{F5})")
	}
	strokes, err := parseDesktopKeys(p.Keys)
	if err != nil {
		return "", err
	}
	if err := desktopMaybeFocus(p.Hwnd); err != nil {
		return "", err
	}
	if err := desktopSendKeys(strokes); err != nil {
		return "", err
	}
	return fmt.Sprintf("已向%s发送 %d 次按键:%s", desktopForegroundLabel(), len(strokes), p.Keys), nil
}

// desktopForegroundLabel 当前前台窗口的可读描述(动作结果里带上,便于核对
// 键盘输入到底落到了哪个窗口 —— 焦点不对是最难察觉的失败)。
func desktopForegroundLabel() string {
	w, ok := desktopForegroundWindow()
	if !ok {
		return "当前前台窗口"
	}
	return fmt.Sprintf("前台窗口 0x%08X«%s»(%s)", w.Hwnd, clipStr(w.Title, 30), w.Proc)
}

// desktopMaybeFocus hwnd 可选的动作:给了就先置前。
func desktopMaybeFocus(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	hwnd, err := desktopHwnd(raw)
	if err != nil {
		return err
	}
	return desktopFocus(hwnd)
}

// desktopActionFocus 把窗口置前(最小化的先还原)。
func desktopActionFocus(p desktopParams) (string, error) {
	hwnd, err := desktopHwnd(p.Hwnd)
	if err != nil {
		return "", err
	}
	w, ok := desktopWindowByHwnd(hwnd)
	if !ok {
		return "", fmt.Errorf("窗口 0x%08X 不存在(可能已关闭)", hwnd)
	}
	if err := desktopFocus(hwnd); err != nil {
		return "", err
	}
	return fmt.Sprintf("已置前窗口 0x%08X«%s»(pid %d,进程 %s)。", hwnd, clipStr(w.Title, 40), w.PID, w.Proc), nil
}

// desktopActionLaunch 启动可执行文件并等窗口出现。
func desktopActionLaunch(ctx context.Context, p desktopParams) (string, error) {
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return "", fmt.Errorf("path 不能为空")
	}
	pid, exe, err := desktopLaunch(path, p.Args, p.Workdir)
	if err != nil {
		return "", err
	}
	// 启动后等窗口出现:多数 GUI 程序首屏要几百毫秒,立刻返回会让下一步 click 落空
	timeout := desktopTimeout(p.Timeout)
	deadline := time.Now().Add(timeout)
	for {
		if w, found := desktopFindWindow(0, "", pid); found {
			return fmt.Sprintf("已启动 %s(pid %d),窗口已就绪:0x%08X«%s»,客户区 %d×%d。\n"+
				"后续用这个 hwnd 做 shot/click/type,结束时用 close 关掉(不要留着窗口)。",
				exe, pid, w.Hwnd, clipStr(w.Title, 60), w.Client.W, w.Client.H), nil
		}
		if time.Now().After(deadline) {
			return fmt.Sprintf("已启动 %s(pid %d),但 %s 内没等到窗口出现(无窗口的控制台程序属正常;"+
				"GUI 程序可稍后用 wait{pid} 再等,或 windows 动作里过滤进程名)。", exe, pid, timeout), nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
}

// desktopActionClose 先温和关闭,超时按 force 决定是否强杀。
func desktopActionClose(ctx context.Context, p desktopParams) (string, error) {
	var (
		hwnd uint64
		pid  int
	)
	if strings.TrimSpace(p.Hwnd) != "" {
		v, err := desktopHwnd(p.Hwnd)
		if err != nil {
			return "", err
		}
		hwnd = v
		if w, ok := desktopWindowByHwnd(hwnd); ok {
			pid = w.PID
		}
	} else if p.PID != 0 {
		pid = p.PID
		if w, found := desktopFindWindow(0, "", pid); found {
			hwnd = w.Hwnd
		}
	}
	if hwnd == 0 && pid == 0 {
		return "", fmt.Errorf("close 要给 hwnd 或 pid(先用 windows 动作定位)")
	}

	timeout := desktopTimeout(p.Timeout)
	if hwnd == 0 {
		// 只有 pid:没有窗口可发 WM_CLOSE,直接进入强杀分支
		if !p.Force {
			return "", fmt.Errorf("pid %d 没有可关闭的窗口;要终止进程请传 force:true", pid)
		}
		if err := desktopKillTree(pid); err != nil {
			return "", err
		}
		return fmt.Sprintf("已强制终止进程 pid %d。", pid), nil
	}

	if err := desktopRequestClose(hwnd); err != nil {
		return "", err
	}
	deadline := time.Now().Add(timeout)
	for {
		if _, ok := desktopWindowByHwnd(hwnd); !ok {
			return fmt.Sprintf("窗口 0x%08X 已关闭(温和关闭成功,进程 pid %d)。", hwnd, pid), nil
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	if !p.Force {
		return "", fmt.Errorf("已发送关闭请求,但 %s 后窗口 0x%08X 仍在(程序可能在弹「是否保存」);"+
			"可先 shot 看看,再决定是否传 force:true 强杀", timeout, hwnd)
	}
	if pid != 0 {
		if err := desktopKillTree(pid); err != nil {
			return "", err
		}
		return fmt.Sprintf("窗口 0x%08X 未响应关闭请求,已强制终止进程树 pid %d。", hwnd, pid), nil
	}
	if err := desktopPostDestroy(hwnd); err != nil {
		return "", err
	}
	return fmt.Sprintf("窗口 0x%08X 未响应关闭请求,已强制销毁(取不到 pid,未杀进程)。", hwnd), nil
}

/* ---------------- 截图落盘(与 screenshot 共用附件目录约定) ---------------- */

// saveDesktopShot 把截图写进对话附件目录并返回落盘信息。
// 不写 %TEMP%:temp 文件会被保留期清扫,而历史消息里只留路径,清掉就是死链。
func saveDesktopShot(ctx context.Context, img *image.RGBA, name, label string) (savedShot, error) {
	dir, err := attachmentDir(agent.ConvId(ctx))
	if err != nil {
		return savedShot{}, fmt.Errorf("截图落盘失败: %w", err)
	}
	full := uniqueFilePath(dir, sanitizeFileName(name))
	f, err := os.Create(full)
	if err != nil {
		return savedShot{}, fmt.Errorf("保存截图失败: %w", err)
	}
	encErr := png.Encode(f, img)
	closeErr := f.Close()
	if encErr != nil {
		return savedShot{}, fmt.Errorf("保存截图失败: %w", encErr)
	}
	if closeErr != nil {
		return savedShot{}, fmt.Errorf("保存截图失败: %w", closeErr)
	}
	return savedShot{
		Path:  full,
		Name:  relToWorkspace(ctx, full),
		Label: label,
	}, nil
}

// desktopShotPrompt 读图模型代看时的默认问题(与 screenshot 一致的兜底文案)。
func desktopShotPrompt(prompt string) string {
	if s := strings.TrimSpace(prompt); s != "" {
		return s
	}
	return desktopShotDefaultPrompt
}
