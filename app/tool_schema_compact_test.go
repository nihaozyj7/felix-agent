package main

import (
	"strings"
	"testing"
)

func TestShortDescription(t *testing.T) {
	for _, prefix := range []string{"首句。plan.md 支持 3.14。", "One. Two."} {
		if got := shortDescription(prefix+" more data", len([]rune(prefix))+3); got != prefix {
			t.Errorf("got %q, want %q", got, prefix)
		}
	}
	if got := shortDescription("plan.md 3.14 abc", 13); got != "plan.md 3.14…" {
		t.Fatal(got)
	}
}

// TestCompactToolSchemas compact=false 时原样返回,compact=true 时只截短描述(名字/参数不动)。
func TestCompactToolSchemas(t *testing.T) {
	long := strings.Repeat("很长的说明文字", 100)
	tools := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "grep",
				"description": long,
				"parameters":  map[string]any{"type": "object"},
			},
		},
	}
	if compactToolSchemas(tools, false)[0]["function"].(map[string]any)["description"] != long {
		t.Fatal("compact=false 时不应改动描述")
	}

	out := compactToolSchemas(tools, true)
	fn := out[0]["function"].(map[string]any)
	if fn["name"] != "grep" {
		t.Fatalf("工具名不应改动: %v", fn["name"])
	}
	if _, ok := fn["parameters"]; !ok {
		t.Fatal("参数 schema 不应丢失")
	}
	desc, _ := fn["description"].(string)
	if len([]rune(desc)) > compactToolDescChars {
		t.Fatalf("描述未截短: %d 字符", len([]rune(desc)))
	}
	// 原 schema 不被就地修改
	if tools[0]["function"].(map[string]any)["description"] != long {
		t.Fatal("不应就地修改输入 schema")
	}
	// 精简档位只影响本次调用:随后再按 compact=false 取,必须还是完整描述
	// (旧实现写包级开关,一次 true 会把之后所有请求的描述都留在精简档)
	if again := compactToolSchemas(tools, false)[0]["function"].(map[string]any)["description"]; again != long {
		t.Fatal("精简档位不应残留到下一次调用")
	}
}

// TestCompactToolSchemasKeepsShort 短描述原样保留。
func TestCompactToolSchemasKeepsShort(t *testing.T) {
	tools := []map[string]any{{
		"type":     "function",
		"function": map[string]any{"name": "ls", "description": "列出目录内容。"},
	}}
	out := compactToolSchemas(tools, true)
	if out[0]["function"].(map[string]any)["description"] != "列出目录内容。" {
		t.Fatal("短描述不应改动")
	}
}

// TestToolSchemasCompactIsPerCall 宿主组装 schema 的档位只由传入参数决定:
// 同一 App 交替用 true / false 组装,完整档不能沾上精简档的残留。
func TestToolSchemasCompactIsPerCall(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	// 用自定义提示词把 read 的描述改长(超过 compactToolDescChars),让精简档确实有东西可截:
	// 覆盖文件只有这一段,其余段落照常回落内置默认。
	if err := writePromptOverrideDocs(map[string]string{"tool.read": strings.Repeat("很长的工具使用说明。", 60)}); err != nil {
		t.Fatalf("写提示词覆盖失败: %v", err)
	}
	full := a.ToolSchemas(nil, "m", false)
	compacted := a.ToolSchemas(nil, "m", true)
	if len(full) == 0 || len(full) != len(compacted) {
		t.Fatalf("两次组装工具数不一致: %d vs %d", len(full), len(compacted))
	}
	changed := false
	for i := range full {
		fd, _ := full[i]["function"].(map[string]any)["description"].(string)
		cd, _ := compacted[i]["function"].(map[string]any)["description"].(string)
		if fd != cd {
			changed = true
			if len([]rune(cd)) > compactToolDescChars {
				t.Fatalf("compact=true 的描述未截短: %d 字符", len([]rune(cd)))
			}
		}
	}
	if !changed {
		t.Fatal("应至少有一个工具描述在精简档被截短(否则用例无效)")
	}
	// 再按完整档取一次:精简档调用不能污染后续请求
	fullAgain := a.ToolSchemas(nil, "m", false)
	for i := range fullAgain {
		fd, _ := full[i]["function"].(map[string]any)["description"].(string)
		ad, _ := fullAgain[i]["function"].(map[string]any)["description"].(string)
		if fd != ad {
			t.Fatalf("第 %d 个工具的完整描述被精简档污染了", i)
		}
	}
}
