package main

import (
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestBoundedOutputSmallUnchanged(t *testing.T) {
	var b boundedOutput
	if _, err := b.Write([]byte("hello ")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("世界")); err != nil {
		t.Fatal(err)
	}
	head, tail, dropped := b.snapshot()
	if dropped != 0 {
		t.Fatalf("小输出不应丢弃字节,got dropped=%d", dropped)
	}
	if got := string(head) + string(tail); got != "hello 世界" {
		t.Fatalf("内容被改动: %q", got)
	}
	if got := b.text(); got != "hello 世界" {
		t.Fatalf("text() = %q", got)
	}
}

func TestBoundedOutputBoundedMemory(t *testing.T) {
	var b boundedOutput
	// 写 16MB,远超捕获上限
	chunk := []byte(strings.Repeat("a", 64<<10))
	for i := 0; i < 256; i++ {
		if _, err := b.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	head, tail, dropped := b.snapshot()
	if len(head) != commandCaptureHead {
		t.Fatalf("head 长度 = %d, 期望 %d", len(head), commandCaptureHead)
	}
	if len(tail) != commandCaptureTail {
		t.Fatalf("tail 长度 = %d, 期望 %d", len(tail), commandCaptureTail)
	}
	wantDropped := int64(16<<20) - commandCaptureHead - commandCaptureTail
	if dropped != wantDropped {
		t.Fatalf("dropped = %d, 期望 %d", dropped, wantDropped)
	}
	out := b.text()
	if !strings.Contains(out, "已省略中间") {
		t.Fatalf("缺少省略提示: %q", out[:60])
	}
	if n := utf8.RuneCountInString(out); n > commandTruncHeadRunes+commandTruncTailRunes+80 {
		t.Fatalf("返回文本仍过大: %d rune", n)
	}
}

func TestBoundedOutputTruncByRunes(t *testing.T) {
	var b boundedOutput
	// 未超捕获上限但超过返回字符上限:只保留前缀 8000 字符
	text := strings.Repeat("中文", 6000) // 12000 字符,36KB 字节
	if _, err := b.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	out := b.text()
	if !strings.HasSuffix(out, "…(输出过长,已截断)") {
		t.Fatalf("缺少截断提示, 长度 = %d", utf8.RuneCountInString(out))
	}
	body := strings.TrimSuffix(out, "\n…(输出过长,已截断)")
	if n := utf8.RuneCountInString(body); n != commandOutputLimit {
		t.Fatalf("正文长度 = %d, 期望 %d", n, commandOutputLimit)
	}
	if !utf8.ValidString(body) {
		t.Fatal("截断后不是合法 UTF-8")
	}
}

func TestBoundedOutputKeepsTail(t *testing.T) {
	var b boundedOutput
	// 头部填满 + 结尾写入关键报错信息
	if _, err := b.Write([]byte(strings.Repeat("x", commandCaptureHead))); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte(strings.Repeat("y", commandCaptureTail*2))); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("\nError: build failed")); err != nil {
		t.Fatal(err)
	}
	out := b.text()
	if !strings.Contains(out, "Error: build failed") {
		t.Fatal("尾部报错信息应保留在返回文本里")
	}
}

func TestBoundedOutputConcurrentWrite(t *testing.T) {
	var b boundedOutput
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			line := []byte(strings.Repeat("ab", 1000) + "\n")
			// 每 goroutine 15 行:8 × 15 × 2001 = 240KB,低于捕获总上限,不应触发丢弃
			for j := 0; j < 15; j++ {
				if _, err := b.Write(line); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	head, tail, dropped := b.snapshot()
	if dropped != 0 {
		t.Fatalf("未超上限不应丢弃,dropped=%d", dropped)
	}
	want := 8 * 15 * (2001)
	if got := len(head) + len(tail); got != want {
		t.Fatalf("捕获字节数 = %d, 期望 %d(并发写丢失)", got, want)
	}
}

func TestCutAndKeepRunes(t *testing.T) {
	cases := []struct {
		in      string
		n       int
		wantCut string
		wantOk  bool
		wantTap string
	}{
		{"", 5, "", false, ""},
		{"abc", 5, "abc", false, "abc"},
		{"abcde", 3, "abc", true, "cde"},
		{"中文测试", 2, "中文", true, "测试"},
		{"中文测试", 0, "", true, ""},
	}
	for _, c := range cases {
		got, ok := cutRunesTail(c.in, c.n)
		if got != c.wantCut || ok != c.wantOk {
			t.Errorf("cutRunesTail(%q,%d) = (%q,%v), 期望 (%q,%v)", c.in, c.n, got, ok, c.wantCut, c.wantOk)
		}
		if got := keepRunesTail(c.in, c.n); got != c.wantTap {
			t.Errorf("keepRunesTail(%q,%d) = %q, 期望 %q", c.in, c.n, got, c.wantTap)
		}
	}
}

func TestCutPartialUTF8(t *testing.T) {
	full := []byte("中文")
	// 末尾切掉 1 字节 → 尾部残缺,应回退到合法边界
	if got := string(cutPartialUTF8Tail(full[:len(full)-1])); got != "中" {
		t.Fatalf("cutPartialUTF8Tail = %q, 期望 中", got)
	}
	// 开头切掉 1 字节 → 开头是续字节,应跳过
	if got := string(cutPartialUTF8Head(full[1:])); got != "文" {
		t.Fatalf("cutPartialUTF8Head = %q, 期望 文", got)
	}
	if got := cutPartialUTF8Tail(nil); got != nil {
		t.Fatalf("空输入应返回 nil, got %v", got)
	}
}
