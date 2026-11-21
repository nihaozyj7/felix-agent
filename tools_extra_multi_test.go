package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 精确匹配命中多处、未传 replace_all 时,结果必须提示「只替换了第一处」,
// 否则调用方会以为目标处已改好,而实际改的是另一处(表现为原文「消失」)。
func TestEditToolMultiHitHint(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "a.txt")
	if err := os.WriteFile(full, []byte("x = 1\ny = 2\nx = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := callTool(t, "edit", ws, map[string]any{
		"path": "a.txt",
		"old":  "x = 1",
		"new":  "x = 9",
	})
	if err != nil {
		t.Fatalf("编辑应成功: %v", err)
	}
	if !strings.Contains(out, "共命中 2 处") {
		t.Errorf("多处命中时结果应提示只替换了第一处,实际: %q", out)
	}
	got, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "x = 9\ny = 2\nx = 1\n" {
		t.Errorf("应只替换第一处,实际: %q", string(got))
	}
}
