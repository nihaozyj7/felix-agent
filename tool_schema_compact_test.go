package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// TestShortDescription 截短优先按首句切开。
func TestShortDescription(t *testing.T) {
	long := "第一句说明用途。" + strings.Repeat("后续的冗长说明。", 50)
	got := shortDescription(long, compactToolDescChars)
	if len([]rune(got)) > compactToolDescChars {
		t.Fatalf("截短后仍超限: %d 字符", len([]rune(got)))
	}
	if got != "第一句说明用途。" {
		t.Fatalf("应按首句切开, got %q", got)
	}
}

// TestCompactToolSchemas 开关关闭时原样返回,开启时只截短描述(名字/参数不动)。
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
	agent.SetCompactToolSchemas(false)
	if compactToolSchemas(tools)[0]["function"].(map[string]any)["description"] != long {
		t.Fatal("开关关闭时不应改动描述")
	}

	agent.SetCompactToolSchemas(true)
	defer agent.SetCompactToolSchemas(false)
	out := compactToolSchemas(tools)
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
}

// TestCompactToolSchemasKeepsShort 短描述原样保留。
func TestCompactToolSchemasKeepsShort(t *testing.T) {
	agent.SetCompactToolSchemas(true)
	defer agent.SetCompactToolSchemas(false)
	tools := []map[string]any{{
		"type":     "function",
		"function": map[string]any{"name": "ls", "description": "列出目录内容。"},
	}}
	out := compactToolSchemas(tools)
	if out[0]["function"].(map[string]any)["description"] != "列出目录内容。" {
		t.Fatal("短描述不应改动")
	}
}
