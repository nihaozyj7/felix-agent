package agent

import (
	"encoding/json"
	"testing"
)

// mkCall 构造一个工具调用(便于表驱动测试)
func mkCall(name, args string) ToolCall {
	var tc ToolCall
	tc.Function.Name = name
	tc.Function.Arguments = args
	return tc
}

func TestToolRoundFingerprint(t *testing.T) {
	a := []ToolCall{mkCall("read", `{"path":"a"}`)}
	b := []ToolCall{mkCall("read", `{"path":"b"}`)}
	if toolRoundFingerprint(nil) != "" {
		t.Errorf("空调用应返回空指纹")
	}
	if toolRoundFingerprint(a) == toolRoundFingerprint(b) {
		t.Errorf("不同参数的指纹应不同")
	}
	if toolRoundFingerprint(a) == "" {
		t.Errorf("非空调用指纹不应为空")
	}
}

func TestResultFingerprint(t *testing.T) {
	if resultFingerprint(nil) != "" {
		t.Errorf("空结果应返回空指纹")
	}
	if resultFingerprint([]string{"a"}) == resultFingerprint([]string{"b"}) {
		t.Errorf("不同结果指纹应不同")
	}
	if resultFingerprint([]string{"ab", "c"}) == resultFingerprint([]string{"a", "bc"}) {
		t.Errorf("顺序/切分不同的结果指纹应不同")
	}
}

// TestLoopGuardCases 循环检测:只有「完全重复」才提示。
func TestLoopGuardCases(t *testing.T) {
	cases := []struct {
		name string
		// rounds 每轮:(工具调用, 结果)
		rounds  [][]ToolCall
		results [][]string
		want    bool // 是否应在某轮触发提示
		wantAt  int  // 期望触发的轮次下标(-1 表示不触发)
	}{
		{
			name: "连续4轮同参数同结果触发",
			rounds: [][]ToolCall{
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
			},
			results: [][]string{{"x"}, {"x"}, {"x"}, {"x"}},
			want:    true,
			wantAt:  3,
		},
		{
			name: "同参数但结果在变化不触发(正常重试)",
			rounds: [][]ToolCall{
				{mkCall("run_command", `{"command":"npm run build"}`)},
				{mkCall("run_command", `{"command":"npm run build"}`)},
				{mkCall("run_command", `{"command":"npm run build"}`)},
				{mkCall("run_command", `{"command":"npm run build"}`)},
				{mkCall("run_command", `{"command":"npm run build"}`)},
			},
			results: [][]string{{"e1"}, {"e2"}, {"e3"}, {"e4"}, {"e5"}},
			want:    false,
			wantAt:  -1,
		},
		{
			name: "同名工具但参数不同不触发(正常开发)",
			rounds: [][]ToolCall{
				{mkCall("edit", `{"path":"a.go","old":"1","new":"2"}`)},
				{mkCall("edit", `{"path":"a.go","old":"2","new":"3"}`)},
				{mkCall("edit", `{"path":"a.go","old":"3","new":"4"}`)},
				{mkCall("edit", `{"path":"a.go","old":"4","new":"5"}`)},
				{mkCall("edit", `{"path":"a.go","old":"5","new":"6"}`)},
				{mkCall("edit", `{"path":"a.go","old":"6","new":"7"}`)},
				{mkCall("edit", `{"path":"a.go","old":"7","new":"8"}`)},
				{mkCall("edit", `{"path":"a.go","old":"8","new":"9"}`)},
				{mkCall("edit", `{"path":"a.go","old":"9","new":"10"}`)},
			},
			results: [][]string{{"ok"}, {"ok"}, {"ok"}, {"ok"}, {"ok"}, {"ok"}, {"ok"}, {"ok"}, {"ok"}},
			want:    false,
			wantAt:  -1,
		},
		{
			name: "中间插入不同调用则重新计数",
			rounds: [][]ToolCall{
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("ls", `{"path":"."}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
			},
			results: [][]string{{"x"}, {"x"}, {"d"}, {"x"}, {"x"}},
			want:    false,
			wantAt:  -1,
		},
		{
			name: "无工具调用的一轮中断计数",
			rounds: [][]ToolCall{
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
			},
			results: [][]string{{"x"}, {"x"}, {}, {"x"}, {"x"}},
			want:    false,
			wantAt:  -1,
		},
		{
			name: "同参数连续8轮(结果变化)触发兜底",
			rounds: [][]ToolCall{
				{mkCall("read", `{"path":"a.txt"}`)}, {mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)}, {mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)}, {mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)}, {mkCall("read", `{"path":"a.txt"}`)},
			},
			results: [][]string{{"1"}, {"2"}, {"3"}, {"4"}, {"5"}, {"6"}, {"7"}, {"8"}},
			want:    true,
			wantAt:  7,
		},
		{
			name: "reset 后重新积累(继续后不会立刻再弹)",
			rounds: [][]ToolCall{
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
				{mkCall("read", `{"path":"a.txt"}`)},
			},
			results: [][]string{{"x"}, {"x"}, {"x"}, {"x"}, {"x"}},
			want:    true,
			wantAt:  3, // 第 4 轮触发;reset 后第 5 轮不触发
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := &loopGuard{}
			gotAt := -1
			for i, calls := range c.rounds {
				if detail := g.observe(calls, c.results[i]); detail != "" {
					gotAt = i
					g.reset() // 模拟用户选择「继续」
				}
			}
			if c.want && gotAt != c.wantAt {
				t.Fatalf("期望第 %d 轮触发,实际 %d", c.wantAt, gotAt)
			}
			if !c.want && gotAt != -1 {
				t.Fatalf("不应触发,实际在第 %d 轮触发", gotAt)
			}
		})
	}
}

// TestLoopGuardDetail 提示文案应包含工具名与参数,便于用户判断
func TestLoopGuardDetail(t *testing.T) {
	g := &loopGuard{}
	calls := []ToolCall{mkCall("read", `{"path":"a.txt"}`)}
	var detail string
	for i := 0; i < loopRepeatTimes; i++ {
		detail = g.observe(calls, []string{"x"})
	}
	if detail == "" {
		t.Fatal("应给出循环提示")
	}
	if !containsAll(detail, "read", "a.txt") {
		t.Fatalf("提示应包含工具名与参数,实际: %s", detail)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestDecidePermission(t *testing.T) {
	ro := &Tool{Name: "read", ReadOnly: true}
	wr := &Tool{Name: "write", ReadOnly: false}
	danger := &Tool{Name: "run_command", ReadOnly: false, AlwaysAsk: true}

	// 只读工具:任意模式直接放行(含单工具 ask 覆盖)
	if ok, _ := DecidePermission(ro, Config{PermissionMode: "auto", ToolPermissions: map[string]string{"read": "ask"}}, false); !ok {
		t.Errorf("只读工具应放行")
	}
	// 写工具:auto 放行、yolo 放行、ask 拒绝
	if ok, _ := DecidePermission(wr, Config{PermissionMode: "auto"}, false); !ok {
		t.Errorf("auto 模式写工具应放行")
	}
	if ok, _ := DecidePermission(wr, Config{PermissionMode: "yolo"}, false); !ok {
		t.Errorf("yolo 模式写工具应放行")
	}
	if ok, why := DecidePermission(wr, Config{PermissionMode: "ask"}, false); ok || why != "ask" {
		t.Errorf("ask 模式未确认应拒绝, got ok=%v why=%q", ok, why)
	}
	// 单工具 ask 覆盖:优先于全局 yolo
	if ok, why := DecidePermission(wr, Config{PermissionMode: "yolo", ToolPermissions: map[string]string{"write": "ask"}}, false); ok || why != "ask" {
		t.Errorf("单工具 ask 覆盖应优先, got ok=%v why=%q", ok, why)
	}
	// AlwaysAsk:未确认拒绝(why=always),已确认放行
	if ok, why := DecidePermission(danger, Config{PermissionMode: "yolo"}, false); ok || why != "always" {
		t.Errorf("AlwaysAsk 未确认应拒绝, got ok=%v why=%q", ok, why)
	}
	if ok, _ := DecidePermission(danger, Config{PermissionMode: "yolo"}, true); !ok {
		t.Errorf("AlwaysAsk 已确认应放行")
	}
}

// 按参数判定只读:同一工具 action=read/wait 放行、action=kill 走写语义
func TestDecidePermissionByArgs(t *testing.T) {
	bg := &Tool{
		Name: "background",
		ReadOnlyByArgs: func(args json.RawMessage) bool {
			var p struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return false
			}
			return p.Action == "read" || p.Action == "wait"
		},
	}
	ask := Config{PermissionMode: "ask"}

	if ok, why := DecidePermissionArgs(bg, json.RawMessage(`{"action":"read","task_id":"bg-1"}`), ask, false); !ok {
		t.Errorf("read 应视为只读直接放行, got why=%q", why)
	}
	if ok, why := DecidePermissionArgs(bg, json.RawMessage(`{"action":"wait","task_id":"bg-1"}`), ask, false); !ok {
		t.Errorf("wait 应视为只读直接放行, got why=%q", why)
	}
	if ok, why := DecidePermissionArgs(bg, json.RawMessage(`{"action":"kill","task_id":"bg-1"}`), ask, false); ok || why != "ask" {
		t.Errorf("kill 属写操作,ask 模式未确认应拒绝, got ok=%v why=%q", ok, why)
	}
	if ok, _ := DecidePermissionArgs(bg, json.RawMessage(`{"action":"kill","task_id":"bg-1"}`), ask, true); !ok {
		t.Errorf("kill 已确认应放行")
	}
	// 参数非法/缺失:回落到写语义(要求确认),不放行
	if ok, _ := DecidePermissionArgs(bg, json.RawMessage(`{}`), ask, false); ok {
		t.Errorf("缺 action 应按写语义拒绝")
	}
}
