package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

/* ================= 递归遍历工具(ls / grep / glob)的取消与边界 ================= */

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLooksBinaryBytes(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want bool
	}{
		{"纯文本", []byte("hello 世界\n"), false},
		{"含NUL", []byte("abc\x00def"), true},
		{"空内容", nil, false},
		{"NUL超8KB后", append(bytes.Repeat([]byte("a"), 9000), 0), false},
	}
	for _, c := range cases {
		if got := looksBinaryBytes(c.in); got != c.want {
			t.Errorf("%s: looksBinaryBytes = %v, 期望 %v", c.name, got, c.want)
		}
	}
}

func TestWalkCanceled(t *testing.T) {
	var nilCtx context.Context // 显式用 nil ctx 验证:未取消
	if walkCanceled(nilCtx) {
		t.Fatal("nil ctx 不应视为取消")
	}
	if walkCanceled(context.Background()) {
		t.Fatal("未取消的 ctx 不应中止")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !walkCanceled(ctx) {
		t.Fatal("已取消的 ctx 应中止遍历")
	}
}

// 依赖目录在工作区内按内置忽略清单整体过滤(不再罗列、计入已隐藏);
// 工作区外列出时内置清单不生效,依赖目录仍只列自身不展开(isSkipDir 兜底)。
func TestLsDependencyDirsFiltered(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "node_modules", "pkg", "index.js"), []byte("x"))
	writeTestFile(t, filepath.Join(ws, "src", "main.go"), []byte("package main"))

	out, err := callTool(t, "ls", ws, map[string]any{"depth": 4})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "node_modules") {
		t.Fatalf("依赖目录命中内置清单,不应罗列: %s", out)
	}
	if !strings.Contains(out, "已隐藏 1 项") {
		t.Fatalf("被过滤条目应计入已隐藏: %s", out)
	}
	if !strings.Contains(out, "src/main.go") {
		t.Fatalf("普通目录应正常递归: %s", out)
	}

	// 工作区外:matcher 不生效,依赖目录只列自身不展开
	ext := t.TempDir()
	writeTestFile(t, filepath.Join(ext, "node_modules", "pkg", "index.js"), []byte("x"))
	out, err = callTool(t, "ls", ws, map[string]any{"path": ext, "depth": 4})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "node_modules/") {
		t.Fatalf("工作区外依赖目录本身应列出: %s", out)
	}
	if strings.Contains(out, "node_modules/pkg") || strings.Contains(out, "index.js") {
		t.Fatalf("不应展开依赖目录子树: %s", out)
	}
}

// 触顶后仍继续遍历计数:模型必须拿到真实总数,才敢判断「够了」而不再改用 shell 重列。
func TestLsStopsAtEntryLimit(t *testing.T) {
	ws := t.TempDir()
	const n = 1005
	for i := 0; i < n; i++ {
		writeTestFile(t, filepath.Join(ws, "many", fmt.Sprintf("f%05d.txt", i)), []byte("x"))
	}
	out, err := callTool(t, "ls", ws, map[string]any{"path": "many", "depth": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, fmt.Sprintf("共 %d 项", n)) {
		t.Fatalf("头部应给出真实总数 %d: %s", n, out[:min(200, len(out))])
	}
	if !strings.Contains(out, "本次列出第 1~1000 项") {
		t.Fatalf("应说明本次列出的区间: %s", out[:min(200, len(out))])
	}
	if strings.Contains(out, "项省略") {
		t.Fatalf("旧的 omitted 计数文案不应再出现: %s", out)
	}
}

// filter 按名称收窄,offset 翻页看被截断的剩余条目;size/time 为可选列。
func TestLsFilterOffsetAndMeta(t *testing.T) {
	ws := t.TempDir()
	for _, n := range []string{"a.go", "b.go", "c.txt"} {
		writeTestFile(t, filepath.Join(ws, "src", n), []byte("x"))
	}

	// filter 为 glob:目录不匹配也要下钻,否则 *.go 会把 src/ 剪掉
	out, err := callTool(t, "ls", ws, map[string]any{"depth": 1, "filter": "*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "共 2 项") || !strings.Contains(out, "src/a.go") || strings.Contains(out, "c.txt") {
		t.Fatalf("glob 过滤结果不对: %s", out)
	}

	// filter 为子串
	out, err = callTool(t, "ls", ws, map[string]any{"depth": 1, "filter": "B.G"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "src/b.go") || strings.Contains(out, "a.go") {
		t.Fatalf("子串过滤应大小写不敏感: %s", out)
	}

	// offset 翻页:跳过第一条后应只剩一条,并给出提示
	out, err = callTool(t, "ls", ws, map[string]any{"depth": 1, "filter": "*.go", "offset": 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "共 2 项") || !strings.Contains(out, "本次列出第 2~2 项") || strings.Contains(out, "offset=") || strings.Contains(out, "src/a.go") {
		t.Fatalf("offset 翻页结果不对: %s", out)
	}

	// offset 越界:不报错,给出明确说明
	out, err = callTool(t, "ls", ws, map[string]any{"depth": 1, "offset": 99})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "offset=99 已越过末条") {
		t.Fatalf("offset 越界应明确说明: %s", out)
	}

	// size/time 可选列:默认不带,显式开启才出现
	today := time.Now().Format("2006-01-02")
	out, err = callTool(t, "ls", ws, map[string]any{"path": "src"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "bytes") || strings.Contains(out, today) {
		t.Fatalf("默认不应带大小与时间: %s", out)
	}
	out, err = callTool(t, "ls", ws, map[string]any{"path": "src", "size": true, "time": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "(1 bytes)") || !strings.Contains(out, today) {
		t.Fatalf("开启 size/time 后应带大小与时间: %s", out)
	}
}

// 触顶后仍继续遍历计数:结果里给出真实总数,模型才能判断是否还漏了文件。
func TestGlobReportsRealTotal(t *testing.T) {
	ws := t.TempDir()
	const n = 1005
	for i := 0; i < n; i++ {
		writeTestFile(t, filepath.Join(ws, "src", fmt.Sprintf("f%05d.go", i)), []byte("package x"))
	}
	out, err := callTool(t, "glob", ws, map[string]any{"pattern": "**/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, fmt.Sprintf("共 %d 条匹配,本次列出前 1000 条", n)) {
		t.Fatalf("应给出真实总数与本次条数: %s", out[:min(200, len(out))])
	}
	if !strings.Contains(out, "其余 5 条未列出") {
		t.Fatalf("应说明剩余条数: %s", out[:min(300, len(out))])
	}
}

func TestGrepSkipsBinaryFiles(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte("needle here\n"))
	writeTestFile(t, filepath.Join(ws, "blob.bin"), append([]byte("needle\x00"), 0x01, 0x02))

	out, err := callTool(t, "grep", ws, map[string]any{"pattern": "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt") {
		t.Fatalf("文本文件应命中: %s", out)
	}
	if strings.Contains(out, "blob.bin") {
		t.Fatalf("二进制文件应被跳过: %s", out)
	}
}

func TestGrepReportsLineNumbers(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte("no\nmatch\nneedle\n"))

	out, err := callTool(t, "grep", ws, map[string]any{"pattern": "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt:3: needle") {
		t.Fatalf("行号应为 3: %s", out)
	}
}

func TestGrepCancelledReturnsQuickly(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte("needle\n"))

	tool := findBuiltinTool("grep")
	if tool == nil {
		t.Fatal("grep 未注册")
	}
	ctx, cancel := context.WithCancel(toolWorkspaceCtx(ws))
	cancel()
	out, err := tool.Handler(ctx, marshalArgs(t, map[string]any{"pattern": "needle"}))
	if err != nil {
		t.Fatalf("取消不应报错: %v", err)
	}
	if strings.Contains(out, "a.txt") {
		t.Fatalf("已取消的请求不应继续搜索: %s", out)
	}
}

func TestGlobCancelledReturnsQuickly(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.go"), []byte("package main"))

	tool := findBuiltinTool("glob")
	if tool == nil {
		t.Fatal("glob 未注册")
	}
	ctx, cancel := context.WithCancel(toolWorkspaceCtx(ws))
	cancel()
	out, err := tool.Handler(ctx, marshalArgs(t, map[string]any{"pattern": "**/*.go"}))
	if err != nil {
		t.Fatalf("取消不应报错: %v", err)
	}
	if !strings.Contains(out, "已取消") || strings.Contains(out, "a.go") {
		t.Fatalf("已取消的请求不能当成完整零命中: %s", out)
	}
}

func TestDiscoveryContracts(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, ".gitignore"), []byte("ignored/\n"))
	for _, f := range []string{"ignored/invisible.go", "src/a.go", "src/b.go"} {
		writeTestFile(t, filepath.Join(ws, f), []byte("needle"))
	}
	for _, name := range []string{"ls", "glob", "grep"} {
		root := "dir"
		if name == "ls" {
			root = "path"
		}
		for _, bad := range []string{"missing", "src/a.go"} {
			pattern := "needle"
			if name == "glob" {
				pattern = "**"
			}
			if _, err := callTool(t, name, ws, map[string]any{root: bad, "pattern": pattern}); err == nil {
				t.Errorf("%s 未拒绝 %s", name, bad)
			}
		}
		args := map[string]any{"depth": -1}
		switch name {
		case "glob":
			args["pattern"] = "**/*.go"
		case "grep":
			args["pattern"] = "needle"
		}
		out, err := callTool(t, name, ws, args)
		if err != nil || strings.Contains(out, "invisible.go") || !strings.Contains(out, "src/a.go") {
			t.Errorf("%s 忽略规则: %s %v", name, out, err)
		}
	}
	for _, tc := range []struct{ name, key string }{{"ls", "filter"}, {"glob", "pattern"}, {"grep", "include"}, {"grep", "exclude"}} {
		args := map[string]any{"pattern": "needle"}
		args[tc.key] = "[abc"
		if _, err := callTool(t, tc.name, ws, args); err == nil {
			t.Errorf("%s.%s 接受非法模式", tc.name, tc.key)
		}
	}
}

func TestListingPagination(t *testing.T) {
	ws := t.TempDir()
	for _, f := range []string{"a/x.go", "b.go"} {
		writeTestFile(t, filepath.Join(ws, f), []byte("x"))
	}
	for _, name := range []string{"ls", "glob"} {
		args := map[string]any{"limit": 1}
		if name == "ls" {
			args["filter"] = "*.go"
			args["depth"] = -1
		} else {
			args["pattern"] = "**"
			args["type"] = "file"
		}
		first, err := callTool(t, name, ws, args)
		if err != nil || !strings.Contains(first, "a/x.go") || !strings.Contains(first, "offset=1") {
			t.Fatalf("%s 首页 %s %v", name, first, err)
		}
		args["offset"] = 1
		second, err := callTool(t, name, ws, args)
		if err != nil || !strings.Contains(second, "b.go") || strings.Contains(second, "a/x.go") {
			t.Fatalf("%s 第二页 %s %v", name, second, err)
		}
	}
	p := listingPage{offset: 20000, total: 20000}
	if !p.count() || p.total != 20001 {
		t.Fatal("计数上限阻止翻页")
	}
}

func TestFileToolPromptContracts(t *testing.T) {
	for _, name := range []string{"ls", "read", "grep", "glob", "edit", "write"} {
		if strings.TrimSpace(builtinPromptDefault("tool."+name)) == "" {
			t.Errorf("%s 没有默认工具描述", name)
		}
		params := registeredParams(t, name)
		if len(params.Properties) == 0 {
			t.Errorf("%s 没有有效参数", name)
		}
	}
}
