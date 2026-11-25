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

// include/exclude 按文件 glob 收窄:原先要限定文件类型只能改用 shell 的 Select-String -Path。
func TestGrepIncludeExclude(t *testing.T) {
	ws := t.TempDir()
	for _, p := range []string{"src/a.go", "src/b.ts", "test/a_test.go"} {
		full := filepath.Join(ws, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("grep")
	run := func(args string) string {
		t.Helper()
		res, err := tool.Handler(ctx, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		return res
	}

	// 不含 / 的模式按文件名匹配,任意层都算
	res := run(`{"pattern":"needle","include":"*.go"}`)
	if !strings.Contains(res, "src/a.go") || !strings.Contains(res, "test/a_test.go") || strings.Contains(res, "b.ts") {
		t.Fatalf("include *.go 结果不对: %q", res)
	}

	// 含 / 的模式按相对路径匹配
	res = run(`{"pattern":"needle","include":"src/*.go"}`)
	if !strings.Contains(res, "src/a.go") || strings.Contains(res, "a_test.go") {
		t.Fatalf("include src/*.go 结果不对: %q", res)
	}

	// exclude 优先级同 include,两者都不匹配则该文件不参与扫描
	res = run(`{"pattern":"needle","exclude":"*_test.go"}`)
	if strings.Contains(res, "a_test.go") || !strings.Contains(res, "src/b.ts") {
		t.Fatalf("exclude *_test.go 结果不对: %q", res)
	}

	// 过滤同样作用于 mode=count
	res = run(`{"pattern":"needle","mode":"count","include":"*.go"}`)
	if !strings.Contains(res, "共 2 条匹配") {
		t.Fatalf("count 模式也应受 include 约束: %q", res)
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
