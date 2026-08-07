
package main

import (
	"encoding/json"
	"testing"
)

// 请求体 JSON 合法性:所有内置工具 schema + 组装后的完整 body 必须能 json.Valid
func TestRequestBodyValidJSON(t *testing.T) {
	tools := builtinToolSchemas()
	if len(tools) == 0 {
		t.Fatal("无内置工具")
	}
	// 逐个工具 schema 校验
	for _, tool := range tools {
		fn, ok := tool["function"].(map[string]any)
		if !ok {
			t.Fatalf("工具结构错误: %v", tool)
		}
		params, ok := fn["parameters"]
		if !ok {
			t.Fatalf("工具缺 parameters: %v", fn["name"])
		}
		// parameters 必须已是合法 JSON 对象(Go 类型)→ 序列化后校验
		b, err := json.Marshal(params)
		if err != nil || !json.Valid(b) {
			t.Fatalf("工具 %v 的 parameters 非法: %v err=%v", fn["name"], string(b), err)
		}
	}
	// 组装完整 body 校验
	body := map[string]any{
		"model":    "deepseek-chat",
		"messages": []map[string]any{{"role": "user", "content": "hi"}},
		"stream":   true,
		"tools":    tools,
	}
	full, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(full) {
		t.Fatalf("完整 body 非法 JSON: %s", full)
	}
}
