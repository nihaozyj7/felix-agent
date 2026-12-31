package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReadStreamPastLargeLine(t *testing.T) {
	ws := t.TempDir()
	text := strings.Repeat("x", 3<<20) + "\r\n第二行\n\r\n最后一行"
	if err := os.WriteFile(filepath.Join(ws, "large.txt"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		start, end int
		want       string
	}{
		{2, 3, "2: 第二行\n3: \n"}, {4, 4, "4: 最后一行"}, {5, 6, "超出范围;文件总行数 4"},
	} {
		out, err := callTool(t, "read", ws, map[string]any{"path": "large.txt", "start_line": tc.start, "end_line": tc.end})
		if err != nil || !strings.Contains(out, tc.want) || strings.Contains(out, "version=") {
			t.Errorf("第 %d-%d 行: %.200q, %v", tc.start, tc.end, out, err)
		}
	}
	out, err := callTool(t, "read", ws, map[string]any{"path": "large.txt"})
	if err != nil || !strings.Contains(out, "start_line=1, start_column=") || len(out) > readMaxChars {
		t.Fatalf("大文件首页缺少续读位置或超限: %d, %v", len(out), err)
	}
}

func TestReadLongLineRoundTripAndFeed(t *testing.T) {
	ws := t.TempDir()
	line := strings.Repeat("中文😀", 40000) + "尾"
	raw := []byte("\ufeff标题\r\n" + line + "\r\n不应输出\n")
	if err := os.WriteFile(filepath.Join(ws, "x"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": "x", "start_line": 2, "end_line": 2}
	first, err := callTool(t, "read", ws, args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "version="+fileVersion(raw)+"\n") || !utf8.ValidString(first) || utf8.RuneCountInString(first) > readMaxChars {
		t.Fatal("首页版本、编码或长度错误")
	}
	feed, path := new(App).feedResult(context.Background(), "", "read", marshalArgs(t, args), first, nil)
	if feed != first || path != "" {
		t.Fatal("回填裁掉了续读提示")
	}
	_, body, ok := strings.Cut(first, "\n2: ")
	text, _, more := strings.Cut(body, "\n…(")
	next := utf8.RuneCountInString(text) + 1
	if !ok || !more || next <= 1 || !strings.Contains(first, fmt.Sprintf("start_line=2, start_column=%d, end_line=2", next)) {
		t.Fatalf("续读位置错误,期望第 %d 列", next)
	}
	args["start_column"] = next
	second, err := callTool(t, "read", ws, args)
	_, tail, ok := strings.Cut(second, "\n2: ")
	if err != nil || !ok || text+strings.TrimSuffix(tail, "\n") != line {
		t.Fatalf("两页不能还原原行: %v", err)
	}
}

func TestReadVersionAndPageDedup(t *testing.T) {
	ctx := convCtx(t.Name())
	defer forgetReadsByConv(t.Name())
	path := filepath.Join(t.TempDir(), "data.txt")
	raw := []byte(strings.Repeat("a", readVersionBytes))
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(force bool) string {
		t.Helper()
		out, err := findBuiltinTool("read").Handler(ctx, marshalArgs(t, map[string]any{"path": path, "force": force}))
		if err != nil || !strings.Contains(out, "version="+fileVersion(raw)) || !strings.Contains(out, "start_column=") {
			t.Fatalf("版本或续读位置丢失: %.160q, %v", out, err)
		}
		return out
	}
	first := read(false)
	if read(true) != first || !strings.Contains(read(false), "读取结果未变化") || read(false) != first {
		t.Fatal("强制读取或一次性占位错误")
	}
	// 同大小、同时间、同首页、但最后一字节不同:版本必须更新且不能命中去重。
	raw[len(raw)-1] = 'z'
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(false), "读取结果未变化") {
		t.Fatal("版本已变不应去重")
	}
}

func TestReadInvalidAndCanceled(t *testing.T) {
	ws := t.TempDir()
	for name, data := range map[string]string{"valid": "x\n", "binary": "x\x00", "invalid": "x\xff"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range []map[string]any{
		{"path": "binary"}, {"path": "invalid"}, {"path": "valid", "start_line": 0}, {"path": "valid", "end_line": -1}, {"path": "valid", "start_column": 0}, {"path": "valid", "start_column": 2},
	} {
		if _, err := callTool(t, "read", ws, args); err == nil {
			t.Errorf("未拒绝 %v", args)
		}
	}
	ctx, cancel := context.WithCancel(toolWorkspaceCtx(ws))
	cancel()
	if _, err := handleRead(ctx, marshalArgs(t, map[string]any{"path": "valid"})); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消后返回 %v", err)
	}
}

func TestReadPageAtLineBoundary(t *testing.T) {
	ws := t.TempDir()
	row := strings.Repeat("x", readBodyChars/2)
	if err := os.WriteFile(filepath.Join(ws, "rows"), []byte(row+"\r\n"+row+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := callTool(t, "read", ws, map[string]any{"path": "rows", "start_line": 1})
	if err != nil || !strings.Contains(first, "行号区间 1-1,共 1 行;文件总行数 2") || !strings.Contains(first, "start_line=2") || strings.Contains(first, "start_column=") || strings.Count(first, row) != 1 {
		t.Fatalf("完整行翻页错误: %.160q, %v", first, err)
	}
	second, err := callTool(t, "read", ws, map[string]any{"path": "rows", "start_line": 2})
	if err != nil || !strings.HasSuffix(second, "2: "+row+"\n") {
		t.Fatalf("第二页内容错误: %.160q, %v", second, err)
	}
}
