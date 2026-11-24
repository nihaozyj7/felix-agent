package main

/* desktop 工具的纯函数测试:参数解析、按键解析、窗口过滤与排版都是纯函数,
 * 与真实桌面无关,可在 CI/无桌面环境跑;真正的键鼠注入只能实机验证。
 */

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"felix/agent"
)

// TestDesktopSchemaValid schema 必须是合法 JSON 对象,且 action 枚举覆盖全部动作。
func TestDesktopSchemaValid(t *testing.T) {
	var doc struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(desktopSchema(), &doc); err != nil {
		t.Fatalf("schema 不是合法 JSON: %v", err)
	}
	if doc.Type != "object" {
		t.Fatalf("schema type = %q,期望 object", doc.Type)
	}
	var act struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(doc.Properties["action"], &act); err != nil {
		t.Fatalf("action 字段解析失败: %v", err)
	}
	want := []string{
		desktopActWindows, desktopActShot, desktopActOcr, desktopActWait,
		desktopActClick, desktopActDrag, desktopActType, desktopActKey,
		desktopActScroll, desktopActFocus, desktopActLaunch, desktopActClose,
		desktopActBatch,
	}
	if len(act.Enum) != len(want) {
		t.Fatalf("action 枚举 %v,期望 %v", act.Enum, want)
	}
	for i, w := range want {
		if act.Enum[i] != w {
			t.Fatalf("action 枚举第 %d 项 = %q,期望 %q", i, act.Enum[i], w)
		}
	}
	if len(doc.Required) != 1 || doc.Required[0] != "action" {
		t.Fatalf("required = %v,期望只含 action", doc.Required)
	}
}

// TestDesktopReadOnlyByArgs 读类动作免确认,写类动作必须确认。
func TestDesktopReadOnlyByArgs(t *testing.T) {
	tool := desktopToolForTest(t)
	cases := []struct {
		action string
		want   bool
	}{
		{desktopActWindows, true},
		{desktopActShot, true},
		{desktopActWait, true},
		{desktopActOcr, true},
		{desktopActClick, false},
		{desktopActDrag, false},
		{desktopActType, false},
		{desktopActKey, false},
		{desktopActScroll, false},
		{desktopActFocus, false},
		{desktopActLaunch, false},
		{desktopActClose, false},
		{desktopActBatch, false},
	}
	for _, c := range cases {
		args := json.RawMessage(`{"action":"` + c.action + `"}`)
		if got := tool.IsReadOnly(args); got != c.want {
			t.Fatalf("%s: IsReadOnly = %v,期望 %v", c.action, got, c.want)
		}
	}
	// 参数坏掉时按「写」处理(宁可多问一次,不能误放行)
	if tool.IsReadOnly(json.RawMessage(`{`)) {
		t.Fatalf("非法参数应判定为非只读")
	}
}

// desktopToolForTest 从已注册工具里取 desktop。
func desktopToolForTest(t *testing.T) *Tool {
	t.Helper()
	for _, tool := range builtinTools {
		if tool.Name == "desktop" {
			return tool
		}
	}
	t.Fatalf("desktop 工具未注册")
	return nil
}

// TestParseDesktopKeys 按键序列解析:命名键、修饰键、普通字符、非法输入。
func TestParseDesktopKeys(t *testing.T) {
	cases := []struct {
		seq     string
		want    []desktopKeyStroke
		wantErr string
	}{
		{seq: "{Enter}", want: []desktopKeyStroke{{VK: 0x0D}}},
		{seq: "{enter}", want: []desktopKeyStroke{{VK: 0x0D}}}, // 大小写不敏感
		{seq: "{F5}", want: []desktopKeyStroke{{VK: 0x74}}},
		{seq: "{F12}", want: []desktopKeyStroke{{VK: 0x7B}}},
		{seq: "{Ctrl}c", want: []desktopKeyStroke{{Mods: []uint16{desktopVKControl}, Char: 'c'}}},
		{seq: "{Ctrl}{Shift}s", want: []desktopKeyStroke{{Mods: []uint16{desktopVKControl, desktopVKShift}, Char: 's'}}},
		{seq: "ab", want: []desktopKeyStroke{{Char: 'a'}, {Char: 'b'}}},
		{seq: "{Alt}{Tab}", want: []desktopKeyStroke{{Mods: []uint16{desktopVKAlt}, VK: 0x09}}},
		{seq: "", want: nil},
		{seq: "{Ctrl", wantErr: "配对"},
		{seq: "{}", wantErr: "空的"},
		{seq: "{Ctrl}", wantErr: "修饰键结尾"},
		{seq: "{NoSuchKey}", wantErr: "未知按键名"},
		{seq: "{F25}", wantErr: "未知按键名"},
	}
	for _, c := range cases {
		got, err := parseDesktopKeys(c.seq)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("%q: 期望错误含 %q,得到 %v", c.seq, c.wantErr, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%q: 解析失败 %v", c.seq, err)
		}
		if len(got) != len(c.want) {
			t.Fatalf("%q: 得到 %d 个按键,期望 %d 个(%+v)", c.seq, len(got), len(c.want), got)
		}
		for i := range c.want {
			if got[i].VK != c.want[i].VK || got[i].Char != c.want[i].Char {
				t.Fatalf("%q 第 %d 个按键 = %+v,期望 %+v", c.seq, i, got[i], c.want[i])
			}
			if len(got[i].Mods) != len(c.want[i].Mods) {
				t.Fatalf("%q 第 %d 个按键修饰键 = %v,期望 %v", c.seq, i, got[i].Mods, c.want[i].Mods)
			}
		}
	}
}

// TestDesktopHwnd hwnd 支持十进制与 0x 十六进制,非法值要报错。
func TestDesktopHwnd(t *testing.T) {
	ok := map[string]uint64{
		"1234":     1234,
		"0x4D2":    1234,
		"0X4d2":    1234,
		" 0x1A2B ": 0x1A2B,
	}
	for raw, want := range ok {
		got, err := desktopHwnd(raw)
		if err != nil || got != want {
			t.Fatalf("%q → %d(err %v),期望 %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "  ", "abc", "0", "0x0", "-5", "12x"} {
		if _, err := desktopHwnd(raw); err == nil {
			t.Fatalf("%q 应报错", raw)
		}
	}
}

// TestDesktopFilterWindows 默认只留可见且有标题的窗口;all 与 filter 生效。
func TestDesktopFilterWindows(t *testing.T) {
	list := []desktopWindow{
		{Hwnd: 1, PID: 10, Proc: "Code.exe", Title: "main.go - 项目", Visible: true},
		{Hwnd: 2, PID: 20, Proc: "notepad.exe", Title: "", Visible: true},
		{Hwnd: 3, PID: 30, Proc: "hidden.exe", Title: "隐藏窗口", Visible: false},
		{Hwnd: 4, PID: 40, Proc: "chrome.exe", Class: "Chrome_WidgetWin_1", Title: "新标签页", Visible: true, Foreground: true},
	}
	got := desktopFilterWindows(list, desktopParams{})
	if len(got) != 2 {
		t.Fatalf("默认过滤得到 %d 个,期望 2 个", len(got))
	}
	// 前台窗口排最前
	if got[0].Hwnd != 4 {
		t.Fatalf("前台窗口应排在首位,得到 hwnd %d", got[0].Hwnd)
	}
	if all := desktopFilterWindows(list, desktopParams{All: true}); len(all) != 4 {
		t.Fatalf("all=true 得到 %d 个,期望 4 个", len(all))
	}
	// 过滤按标题/类名/进程名任一匹配(进程名匹配要带 all,否则空标题窗口会被默认过滤掉)
	for _, needle := range []string{"chrome", "Chrome_Widget", "标签页"} {
		res := desktopFilterWindows(list, desktopParams{Filter: needle})
		if len(res) != 1 {
			t.Fatalf("filter=%q 得到 %d 个,期望 1 个", needle, len(res))
		}
	}
	if res := desktopFilterWindows(list, desktopParams{Filter: "NOTEPAD", All: true}); len(res) != 1 {
		t.Fatalf("filter=NOTEPAD(all) 得到 %d 个,期望 1 个", len(res))
	}
}

// TestFormatWindowTable 排版带状态标记,且 hwnd 用 0x 形式(模型可原样回传)。
func TestFormatWindowTable(t *testing.T) {
	if s := formatWindowTable(nil); !strings.Contains(s, "没有匹配") {
		t.Fatalf("空列表文案异常: %s", s)
	}
	list := []desktopWindow{
		{Hwnd: 0x1A2B, PID: 4321, Proc: "notepad.exe", Class: "Notepad", Title: "无标题 - 记事本",
			Rect: desktopRect{X: 100, Y: 120, W: 800, H: 600}, Client: desktopRect{W: 784, H: 561},
			Visible: true, Foreground: true},
		{Hwnd: 0x77, PID: 9, Proc: "x.exe", Title: "最小化的", Visible: true, Minimized: true, Self: true},
	}
	out := formatWindowTable(list)
	for _, want := range []string{"共 2 个窗口", "0x00001A2B", "notepad.exe", "100,120,800,600", "m s", "0x00000077", "* 无标题 - 记事本"} {
		if !strings.Contains(out, want) {
			t.Fatalf("表格缺少 %q:\n%s", want, out)
		}
	}
}

// TestClipStr 按 rune 截断,不切出半个中文。
func TestClipStr(t *testing.T) {
	if got := clipStr("  记事本  ", 10); got != "记事本" {
		t.Fatalf("clipStr 去空白失败: %q", got)
	}
	if got := clipStr("一二三四五", 3); got != "一二…" {
		t.Fatalf("clipStr 截断 = %q,期望 一二…", got)
	}
	if got := clipStr("abc", 10); got != "abc" {
		t.Fatalf("短串不应截断: %q", got)
	}
}

// TestDesktopTimeout 等待秒数默认 10s、上限 60s、下限 1s。
func TestDesktopTimeout(t *testing.T) {
	if d := desktopTimeout(0); d != 10*time.Second {
		t.Fatalf("默认 = %v,期望 10s", d)
	}
	if d := desktopTimeout(999); d != 60*time.Second {
		t.Fatalf("上限 = %v,期望 60s", d)
	}
	if d := desktopTimeout(3); d != 3*time.Second {
		t.Fatalf("3 → %v", d)
	}
}

// TestDesktopActionsRequireTarget click/drag 缺 hwnd 必须直接报错,不能盲点屏幕。
func TestDesktopActionsRequireTarget(t *testing.T) {
	if _, err := runDesktop(t.Context(), json.RawMessage(`{"action":"click","x":10,"y":10}`)); err == nil ||
		!strings.Contains(err.Error(), "hwnd") {
		t.Fatalf("click 缺 hwnd 应报 hwnd 错误,得到 %v", err)
	}
	if _, err := runDesktop(t.Context(), json.RawMessage(`{"action":"unknown"}`)); err == nil ||
		!strings.Contains(err.Error(), "未知 action") {
		t.Fatalf("未知 action 应报错,得到 %v", err)
	}
	if _, err := runDesktop(t.Context(), json.RawMessage(`{}`)); err == nil ||
		!strings.Contains(err.Error(), "action") {
		t.Fatalf("缺 action 应报错,得到 %v", err)
	}
	if _, err := runDesktop(t.Context(), json.RawMessage(`{"action":"wait"}`)); err == nil ||
		!strings.Contains(err.Error(), "至少") {
		t.Fatalf("wait 无目标应报错,得到 %v", err)
	}
}

// TestDesktopDynamicDescription 说明文案随模型能力变化(能读图/有读图模型/都没有)。
// 描述来自提示词文件,按同一组变量分档渲染。
func TestDesktopDynamicDescription(t *testing.T) {
	self := toolDescription("desktop", agent.ToolView{Model: "v", VisionCapable: true})
	if !strings.Contains(self, "附加到本轮上下文") {
		t.Fatalf("能读图时说明异常: %s", self)
	}
	helper := toolDescription("desktop", agent.ToolView{Model: "t", HelperModel: "helper-model"})
	if !strings.Contains(helper, "helper-model") || !strings.Contains(helper, "代看") {
		t.Fatalf("有读图模型时说明异常: %s", helper)
	}
	none := toolDescription("desktop", agent.ToolView{Model: "t"})
	if !strings.Contains(none, "读图模型") || !strings.Contains(none, "尚未配置") {
		t.Fatalf("无读图能力时说明异常: %s", none)
	}
}
