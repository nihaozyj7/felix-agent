package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 内置工具描述:默认用代码内描述,用户覆盖 prompts/tool.<name>.md 后整段替换
func TestToolDescriptionOverride(t *testing.T) {
	isolateAppData(t)
	ls := findBuiltinTool("ls")
	if ls == nil {
		t.Fatal("缺少内置工具 ls")
	}
	if got := toolDescription(ls); got != ls.Description {
		t.Fatalf("未覆盖时应返回代码内描述,got %q", got)
	}
	dir, err := promptOverrideDir()
	if err != nil {
		t.Fatal(err)
	}
	want := "自定义 ls 描述:只列文件名"
	if err := os.WriteFile(filepath.Join(dir, "tool.ls.md"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := toolDescription(ls); got != want {
		t.Fatalf("工具描述覆盖未生效,got %q", got)
	}
	// 覆盖应体现在发给模型的 schema 里
	var found bool
	for _, s := range builtinToolSchemas() {
		fn, _ := s["function"].(map[string]any)
		if fn["name"] == "ls" {
			if fn["description"] != want {
				t.Fatalf("schema 描述未覆盖,got %v", fn["description"])
			}
			found = true
		}
	}
	if !found {
		t.Fatal("schema 中找不到 ls")
	}
	// 空文件视为未覆盖
	if err := os.WriteFile(filepath.Join(dir, "tool.ls.md"), []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := toolDescription(ls); got != ls.Description {
		t.Fatalf("空覆盖应回落默认,got %q", got)
	}
}

// 所有内置工具都能用 tool.<name> 作为片段名(合法 key)
func TestToolDescKeysValid(t *testing.T) {
	for _, tool := range builtinTools {
		key := toolDescKey(tool.Name)
		if !isValidPromptKey(key) {
			t.Errorf("工具 %s 的片段名 %q 不合法", tool.Name, key)
		}
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("工具 %s 缺少默认描述", tool.Name)
		}
	}
}
