package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// 原来 Scanner 只容纳 1MB,且截断总从行首取,长行里的匹配即使被找到也看不见。
func TestGrepLongLineSnippet(t *testing.T) {
	ws := t.TempDir()
	line := strings.Repeat("前", 360000) + "命中位置" + strings.Repeat("后", 500)
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte(line+"\r\n命中位置"))
	out, err := callTool(t, "grep", ws, map[string]any{"pattern": "命中位置"})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out) || len(out) > 2000 || !strings.Contains(out, "a.txt:1:") || !strings.Contains(out, "前命中位置后") || !strings.Contains(out, "a.txt:2: 命中位置") {
		t.Fatalf("长行及后续行都应显示匹配位置: %q", truncate(out, 500))
	}
}

func TestGrepPagingAndOptions(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte("\ufeffA.B\r\na.b\r\naxb\r\nend"))
	writeTestFile(t, filepath.Join(ws, "b.txt"), []byte("a.b\n"))
	for _, tc := range []struct {
		name         string
		opts         map[string]any
		want, absent string
	}{
		{"默认正则", map[string]any{"mode": "count"}, "共 4 条匹配,分布在 2 个文件", "a.txt"},
		{"纯文本", map[string]any{"literal": true}, "共 3 条匹配", "axb"},
		{"区分大小写", map[string]any{"literal": true, "case_sensitive": true}, "共 2 条匹配", "A.B"},
		{"首页", map[string]any{"limit": 1}, "offset=1", "a.txt:2:"},
		{"第二页", map[string]any{"limit": 1, "offset": 1}, "a.txt:2: a.b", "a.txt:1:"},
		{"文件翻页", map[string]any{"mode": "files", "limit": 1, "offset": 1}, "b.txt", "a.txt"},
		{"越界", map[string]any{"offset": 5}, "offset=5", "未找到匹配"},
		{"上下文合并", map[string]any{"context": 1, "limit": 2, "offset": 1}, "a.txt-1- A.B\na.txt:2: a.b\na.txt:3: axb\na.txt-4- end", "b.txt"},
	} {
		tc.opts["pattern"] = "a.b"
		out, err := callTool(t, "grep", ws, tc.opts)
		if err != nil || !strings.Contains(out, tc.want) || strings.Contains(out, tc.absent) {
			t.Errorf("%s: %s %v", tc.name, out, err)
		}
	}
}

func TestGrepInvalidOptions(t *testing.T) {
	ws := t.TempDir()
	for _, args := range []map[string]any{{"dir": "missing"}, {"limit": 0}, {"limit": 201}, {"offset": -1}, {"context": -1}, {"context": 11}} {
		args["pattern"] = "needle"
		if _, err := callTool(t, "grep", ws, args); err == nil {
			t.Errorf("应拒绝 %v", args)
		}
	}
}

func TestGrepSkippedFiles(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "large.txt"), make([]byte, grepFileLimit+1))
	writeTestFile(t, filepath.Join(ws, "binary.txt"), []byte("xx\x00"))
	writeTestFile(t, filepath.Join(ws, "ok.txt"), []byte("needle"))
	for _, mode := range []string{"content", "files", "count"} {
		out, err := callTool(t, "grep", ws, map[string]any{"mode": mode, "pattern": "no such text"})
		if err != nil || !strings.Contains(out, "结果不完整") || !strings.Contains(out, "二进制") || !strings.Contains(out, "2 MB") {
			t.Errorf("%s: %s %v", mode, out, err)
		}
	}
}

// 直接构造预算临界状态,无需在磁盘上铺 32 MB 的测试数据。
func TestGrepResumeAtFirstUnscannedFile(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), []byte("needle1"))
	writeTestFile(t, filepath.Join(ws, "b.txt"), []byte("needle2"))
	entries, err := os.ReadDir(ws)
	if err != nil {
		t.Fatal(err)
	}
	s := grepSearch{bytesScanned: grepScanBytesLimit - 1}
	if err := s.scanFile(t.Context(), filepath.Join(ws, "b.txt"), "b.txt", entries[1]); err != nil {
		t.Fatal(err)
	}
	if !s.stopped || s.nextFile != "b.txt" || !strings.Contains(s.render(0), "cursor=") {
		t.Fatalf("未返回续扫线索: %s", s.render(0))
	}
	out, err := callTool(t, "grep", ws, map[string]any{"pattern": "needle", "cursor": s.nextFile})
	if err != nil || !strings.Contains(out, "needle2") || strings.Contains(out, "needle1") {
		t.Fatalf("续扫范围错误: %s %v", out, err)
	}
	if _, err := callTool(t, "grep", ws, map[string]any{"pattern": "needle", "cursor": "deleted.txt"}); err == nil {
		t.Fatal("失效的续扫起点被接受")
	}
}
