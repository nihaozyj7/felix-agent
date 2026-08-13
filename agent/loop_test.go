package agent

import "testing"

func TestSameToolNames(t *testing.T) {
	if !sameToolNames([]string{"a", "b"}, []string{"a", "b"}) {
		t.Errorf("相同列表应相等")
	}
	if sameToolNames([]string{"a", "b"}, []string{"b", "a"}) {
		t.Errorf("顺序不同应不等")
	}
	if sameToolNames([]string{"a"}, []string{"a", "b"}) {
		t.Errorf("长度不同应不等")
	}
}

func TestToolNamesOf(t *testing.T) {
	calls := []ToolCall{{Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: "a", Arguments: "{}"}}}
	names := toolNamesOf(calls)
	if len(names) != 1 || names[0] != "a" {
		t.Errorf("toolNamesOf = %v", names)
	}
}

func TestToolRoundFingerprint(t *testing.T) {
	a := []ToolCall{{Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: "read", Arguments: `{"path":"a"}`}}}
	b := []ToolCall{{Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: "read", Arguments: `{"path":"b"}`}}}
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

func TestDecidePermission(t *testing.T) {
	ro := &Tool{Name: "read", ReadOnly: true}
	wr := &Tool{Name: "write_files", ReadOnly: false}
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
	if ok, why := DecidePermission(wr, Config{PermissionMode: "yolo", ToolPermissions: map[string]string{"write_files": "ask"}}, false); ok || why != "ask" {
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
