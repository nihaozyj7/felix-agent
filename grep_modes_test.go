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

// 触顶时给出收窄建议:content 提示可换 files/count,files 提示已达文件数上限。
func TestGrepModeTruncationHints(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 70; i++ {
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
	if !strings.Contains(res, "已截断到 60 条") || !strings.Contains(res, "mode=files") {
		t.Fatalf("content 触顶应给收窄建议:%q", res)
	}

	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"files"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "已达 60 个文件上限") {
		t.Fatalf("files 触顶应提示上限:%q", res)
	}

	// count 不受 60 条限制
	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"needle","mode":"count"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "共 70 条匹配") {
		t.Fatalf("count 模式应给出全量计数:%q", res)
	}
}
