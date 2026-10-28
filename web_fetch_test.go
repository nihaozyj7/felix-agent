package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWebFetchToolRegistered(t *testing.T) {
	tool := findBuiltinTool("web_fetch")
	if tool == nil {
		t.Fatal("内置工具列表缺少 web_fetch")
	}
	if !tool.ReadOnly {
		t.Fatal("web_fetch 应为只读工具(默认放行)")
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(tool.Schema, &schema); err != nil {
		t.Fatalf("schema 非法: %v", err)
	}
	if _, ok := schema.Properties["url"]; !ok {
		t.Fatal("schema 缺少 url 参数")
	}
	found := false
	for _, r := range schema.Required {
		if r == "url" {
			found = true
		}
	}
	if !found {
		t.Fatal("url 应为必填参数")
	}
}

func TestRunWebFetchStaticPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>抓取测试页</title></head><body>
			<article><h1>大标题</h1><p>正文第一段内容。</p></article>
			<footer>页脚噪音</footer></body></html>`))
	}))
	defer srv.Close()

	args, _ := json.Marshal(map[string]any{"url": srv.URL, "mode": "http"})
	out, err := runWebFetch(context.Background(), args)
	if err != nil {
		t.Fatalf("runWebFetch 报错: %v", err)
	}
	for _, want := range []string{"标题: 抓取测试页", "地址: " + srv.URL, "状态: HTTP 200", "# 大标题", "正文第一段内容"} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "页脚噪音") {
		t.Fatalf("页脚噪音应被剪枝:\n%s", out)
	}
}

func TestRunWebFetchErrors(t *testing.T) {
	if _, err := runWebFetch(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺少 url 应报错")
	}
	if _, err := runWebFetch(context.Background(), json.RawMessage(`not-json`)); err == nil {
		t.Fatal("参数非法 JSON 应报错")
	}
}

func TestRunWebFetchMaxChars(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><p>" + strings.Repeat("正文内容。", 2000) + "</p></body></html>"))
	}))
	defer srv.Close()

	args, _ := json.Marshal(map[string]any{"url": srv.URL, "mode": "http", "maxChars": 200})
	out, err := runWebFetch(context.Background(), args)
	if err != nil {
		t.Fatalf("runWebFetch 报错: %v", err)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("应提示正文被截断:\n%s", out)
	}
	if n := len([]rune(out)); n > 600 {
		t.Fatalf("输出未按 maxChars 收敛,长度 %d", n)
	}
}

// web_fetch 结果超过阈值时落盘 + 头部预览(结果文件即「输出文件地址」);
// 阈值内仍全文回填,避免小结果多一次 read 往返。
func TestFeedResultWebFetchSpill(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	app := &App{}
	convId := "ct-web-fetch"
	defer clearToolCache(convId)

	small := strings.Repeat("短正文。", 10)
	feed, path := app.feedResult(convId, "web_fetch", json.RawMessage(`{"url":"https://example.com"}`), small, nil)
	if path != "" || feed != small {
		t.Fatalf("阈值内的 web_fetch 结果应全文回填,实际 path=%q feed=%q", path, feed)
	}

	big := strings.Repeat("抓取到的网页正文。", 900) // 远超 toolCacheThreshold
	feed, path = app.feedResult(convId, "web_fetch", json.RawMessage(`{"url":"https://example.com"}`), big, nil)
	if path == "" {
		t.Fatal("超阈值的 web_fetch 结果应落盘")
	}
	if !strings.Contains(feed, "[结果已保存]") || !strings.Contains(feed, path) {
		t.Fatalf("回填应给出结果文件路径,实际:%s", feed)
	}
	if len([]rune(feed)) >= len([]rune(big)) {
		t.Fatalf("回填应被压成预览,实际长度 %d", len([]rune(feed)))
	}
	if !strings.Contains(feed, "抓取到的网页正文") {
		t.Fatalf("预览应保留正文头部,实际:%s", feed)
	}
}

// 确认 web_fetch 出现在发给模型的工具 schema 里。
func TestWebFetchInSchemas(t *testing.T) {
	names := make([]string, 0, len(builtinToolSchemas()))
	for _, s := range builtinToolSchemas() {
		if fn, ok := s["function"].(map[string]any); ok {
			if name, ok := fn["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	for _, n := range names {
		if n == "web_fetch" {
			return
		}
	}
	t.Fatalf("schema 列表缺少 web_fetch: %v", names)
}
