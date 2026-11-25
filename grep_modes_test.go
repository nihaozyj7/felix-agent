package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// grep 三种模式:content(默认,带行号内容)/files(只列文件)/count(只给数量)。
func TestGrepModes(t *testing.T) {
	ws := t.TempDir()
	for i, body := range []string{"alpha needle here\n", "beta needle here\n", "no match\n"} {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("f%d.txt", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("grep")
	if tool == nil {
		t.Fatal("grep 缺失")
	}

	// content:默认模式,保留行号与内容
	res, err := tool.Handler(ctx, json.RawMessage(`{"pattern":"needle"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "共 2 条匹配") || !strings.Contains(res, "f0.txt:1: alpha needle here") {
		t.Fatalf("content 模式结果 = %q", res)
	}

	// files:只列文件,不含行文本
	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"files"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "共 2 个文件命中") || !strings.Contains(res, "f0.txt") || !strings.Contains(res, "f1.txt") {
		t.Fatalf("files 模式结果 = %q", res)
	}
	if strings.Contains(res, "needle here") {
		t.Fatalf("files 模式不应带行内容:%q", res)
	}

	// count:只给数量
	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"count"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "共 2 条匹配,分布在 2 个文件") {
		t.Fatalf("count 模式结果 = %q", res)
	}

	// 非法 mode 直接报错(不静默降级,避免模型以为拿到了 files 结果)
	if _, err := tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"lines"}`)); err == nil ||
		!strings.Contains(err.Error(), "mode") {
		t.Fatalf("非法 mode 应报错,got %v", err)
	}
}

// 触顶时仍继续计数并给出真实总命中数与文件数:模型据此判断结果完整性。
func TestGrepModeTruncationHints(t *testing.T) {
	ws := t.TempDir()
	const n = 250
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(ws, fmt.Sprintf("g%d.txt", i)), []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("grep")

	res, err := tool.Handler(ctx, json.RawMessage(`{"pattern":"needle"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, fmt.Sprintf("共 %d 条匹配", n)) ||
		!strings.Contains(res, "本次列出前 200 条") ||
		!strings.Contains(res, "其余 50 条未列出") {
		t.Fatalf("content 触顶应给真实总数与收窄建议:%q", res)
	}

	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"files"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, fmt.Sprintf("共 %d 个文件命中", n)) || !strings.Contains(res, "本次列出前 200 个") {
		t.Fatalf("files 触顶应给出真实文件总数:%q", res)
	}

	// count 不受列出上限影响
	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"count"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, fmt.Sprintf("共 %d 条匹配", n)) {
		t.Fatalf("count 模式应给出全量计数:%q", res)
	}
}
