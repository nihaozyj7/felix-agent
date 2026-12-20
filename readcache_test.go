package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// convCtx 构造带对话 id 的工具执行上下文。
func convCtx(conv string) context.Context {
	return context.WithValue(context.Background(), agent.ConvIdKey, conv)
}

func dedupRead(ctx context.Context, full string, start, end int, body string) string {
	return dedupReadPage(ctx, full, readRange{start: start, end: end, column: 1, numbered: start > 0 || end > 0}, false, textPage{body: body})
}

// TestDedupReadRepeat 同一文件同一区间第二次读取回一行提示,第三次恢复全文
// (只提示一次,避免上文被清理后模型反复读到占位)。
func TestDedupReadRepeat(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.go")
	content := "package a\n" + strings.Repeat("// 填充行,模拟一个真实源文件的体量\n", 40) + "\nfunc A() {}\n"
	if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := convCtx("conv-1")

	if got := dedupRead(ctx, f, 0, 0, content); got != content {
		t.Fatalf("首次读取应返回全文, got %q", got)
	}
	dup := dedupRead(ctx, f, 0, 0, content)
	if !strings.Contains(dup, "读取结果未变化") {
		t.Fatalf("第二次读取应命中去重, got %q", dup)
	}
	if len(dup) >= len(content) {
		t.Fatalf("去重提示应比全文短, got %d vs %d", len(dup), len(content))
	}
	if got := dedupRead(ctx, f, 0, 0, content); got != content {
		t.Fatalf("命中一次后应恢复全文(否则模型会反复拿到占位), got %q", got)
	}
}

// TestDedupReadDifferentRange 不同行号区间互不影响。
func TestDedupReadDifferentRange(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "b.go")
	content := strings.Repeat("line\n", 100)
	if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := convCtx("conv-2")
	seg1 := strings.Repeat("1: line\n", 100)
	seg2 := strings.Repeat("20: line\n", 100)
	dedupRead(ctx, f, 1, 10, seg1)
	if got := dedupRead(ctx, f, 20, 30, seg2); got != seg2 {
		t.Fatalf("不同区间不应命中去重, got %q", got)
	}
	if got := dedupRead(ctx, f, 1, 10, seg1); !strings.Contains(got, "读取结果未变化") {
		t.Fatalf("同一区间第二次应命中去重, got %q", got)
	}
}

// TestDedupReadFileChanged 文件被改动(size/mtime 变化)后不命中去重。
func TestDedupReadFileChanged(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "c.go")
	if err := os.WriteFile(f, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := convCtx("conv-3")
	oldText := strings.Repeat("old\n", 200)
	newText := strings.Repeat("new content\n", 200)
	dedupRead(ctx, f, 0, 0, oldText)
	if err := os.WriteFile(f, []byte(newText), 0o644); err != nil {
		t.Fatal(err)
	}
	// 确保 mtime 有变化(部分文件系统时间精度较粗)
	info, _ := os.Stat(f)
	_ = os.Chtimes(f, info.ModTime(), info.ModTime().Add(2e9))
	if got := dedupRead(ctx, f, 0, 0, newText); got != newText {
		t.Fatalf("文件已改动应返回全文, got %q", got)
	}
}

// TestForgetReads 写操作后记录失效(不再回填「未变化」)。
func TestForgetReads(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "d.go")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := convCtx("conv-4")
	body := strings.Repeat("x", 600)
	dedupRead(ctx, f, 0, 0, body)
	forgetReadPath(ctx, f)
	if got := dedupRead(ctx, f, 0, 0, body); got != body {
		t.Fatalf("写操作后应返回全文, got %q", got)
	}
	// 同对话其它路径不受影响
	otherPath := filepath.Join(dir, "e.go")
	dedupRead(ctx, otherPath, 0, 0, body)
	forgetReadPath(ctx, f)
	if got := dedupRead(ctx, otherPath, 0, 0, body); !strings.Contains(got, "读取结果未变化") {
		t.Fatalf("其它路径的记录不应被清掉, got %q", got)
	}
	// 其它对话的记录不受影响
	other := convCtx("conv-5")
	dedupRead(other, f, 0, 0, body)
	forgetReadPath(ctx, f)
	if got := dedupRead(other, f, 0, 0, body); !strings.Contains(got, "读取结果未变化") {
		t.Fatalf("别的对话的记录不应被清掉, got %q", got)
	}
}

// TestForgetReadsByConv 删除对话时按对话 id 清记录:表不再只增不减。
func TestForgetReadsByConv(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "f.go")
	if err := os.WriteFile(f, []byte("z"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("z", 600)
	dedupRead(convCtx("conv-del"), f, 0, 0, body)
	dedupRead(convCtx("conv-keep"), f, 0, 0, body)

	forgetReadsByConv("conv-del")
	readSeenCache.Lock()
	for k := range readSeenCache.m {
		if k.conv == "conv-del" {
			readSeenCache.Unlock()
			t.Fatal("forgetReadsByConv 应清掉该对话的全部记录")
		}
	}
	readSeenCache.Unlock()
	if got := dedupRead(convCtx("conv-keep"), f, 0, 0, body); !strings.Contains(got, "读取结果未变化") {
		t.Fatalf("其它对话的记录不应被清掉, got %q", got)
	}
}

// TestDedupReadNoConv 无对话 id 时不去重(工具手工调用/测试场景)。
func TestDedupReadNoConv(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "e.go")
	if err := os.WriteFile(f, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	body := strings.Repeat("y", 600)
	dedupRead(ctx, f, 0, 0, body)
	if got := dedupRead(ctx, f, 0, 0, body); got != body {
		t.Fatalf("无对话 id 时不应去重, got %q", got)
	}
}
