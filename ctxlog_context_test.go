package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felix/agent"
	"felix/ctxlog"
)

// readLogKinds 读取埋点目录下所有记录的 kind 集合(测试用)。
func readLogKinds(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取埋点目录失败: %v", err)
	}
	var kinds []string
	for _, e := range entries {
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("打开 %s 失败: %v", e.Name(), err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			var rec map[string]any
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
				t.Fatalf("日志行不是合法 JSON: %v", err)
			}
			k, _ := rec["kind"].(string)
			kinds = append(kinds, k)
		}
		if err := sc.Err(); err != nil {
			f.Close()
			t.Fatalf("扫描日志失败: %v", err)
		}
		f.Close()
	}
	return kinds
}

// TestCompactEmitsLog 压缩时应写入 compact 埋点(含触发原因)。
func TestCompactEmitsLog(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")

	app := &App{}
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)},
		{"role": "assistant", "content": "r1"},
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	ctx := agent.WithCompactReason(context.Background(), "threshold")
	if removed, _, _ := app.compactMessages(ctx, "ct-log", "", "", Settings{}, &messages, 1000); removed == 0 {
		t.Fatal("未触发压缩,埋点用例无效")
	}
	ctxlog.Flush(2 * time.Second)

	var found bool
	for _, k := range readLogKinds(t, logDir) {
		if k == "compact" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未写入 compact 埋点;记录类型 = %v", readLogKinds(t, logDir))
	}
}

// TestFeedResultEmitsLog 工具结果回填应写入体积埋点(原文 vs 回填,是否落盘)。
func TestFeedResultEmitsLog(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	logDir := t.TempDir()
	ctxlog.SetDir(logDir)
	defer ctxlog.SetDir("")
	agent.ResetContextPressure()

	app := &App{}
	big := strings.Repeat("x", 120000) // 超 readMaxChars(100000),read 结果才会落盘
	feed, path := app.feedResult("ct-feed", "read", json.RawMessage(`{}`), big, nil)
	if path == "" {
		t.Fatal("超阈值结果应落盘")
	}
	if len([]rune(feed)) >= len(big) {
		t.Fatalf("回填未裁剪: %d >= %d", len([]rune(feed)), len(big))
	}
	ctxlog.Flush(2 * time.Second)

	entries, _ := os.ReadDir(logDir)
	if len(entries) == 0 {
		t.Fatal("未写入 tool_result 埋点")
	}
	// 校验字段:ratio < 1、cached=true
	f, _ := os.Open(filepath.Join(logDir, entries[0].Name()))
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	seen := false
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec["kind"] != "tool_result" {
			continue
		}
		seen = true
		if cached, _ := rec["cached"].(bool); !cached {
			t.Error("cached 应为 true")
		}
		if ratio, _ := rec["ratio"].(float64); ratio <= 0 || ratio >= 1 {
			t.Errorf("ratio = %v, want (0,1)", ratio)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("扫描日志失败: %v", err)
	}
	if !seen {
		t.Fatal("没有 tool_result 记录")
	}
}

// TestCtxLogDisabledBySetting 设置关闭埋点时不写文件。
func TestCtxLogDisabledBySetting(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	app := &App{}
	app.SaveConfig(Settings{DisableCtxLog: true})
	app.initCtxLog()
	defer ctxlog.SetDir("")
	if ctxlog.Enabled() {
		t.Fatal("disableCtxLog=true 时埋点应关闭")
	}
}
