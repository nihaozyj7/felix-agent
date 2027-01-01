package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

// webFetchTestCtx 带对话 id 的上下文(web_fetch 会把正文落到该对话的 toolcache)。
func webFetchTestCtx(convId string) context.Context {
	return context.WithValue(context.Background(), agentCtxKey("convId"), convId)
}

func TestWebFetchToolRegistered(t *testing.T) {
	tool := findBuiltinTool("web_fetch")
	if tool == nil {
		t.Fatal("内置工具表缺少 web_fetch")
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
	if _, ok := schema.Properties["maxChars"]; ok {
		t.Fatal("web_fetch 不再提供 maxChars(正文全文落盘,不再按上限截断)")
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

// web_fetch 抓取后全文落盘,只返回执行回执(不含正文),模型自行 read 文件。
func TestRunWebFetchStaticPage(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	conv := "conv-web-fetch-static"
	defer clearToolCache(conv)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>抓取的网页</title></head><body>
			<article><h1>正文</h1><p>正文第一段内容。</p></article>
			<footer>页脚垃圾内容</footer></body></html>`))
	}))
	defer srv.Close()

	args, _ := json.Marshal(map[string]any{"url": srv.URL, "mode": "http"})
	out, err := runWebFetch(webFetchTestCtx(conv), args)
	if err != nil {
		t.Fatalf("runWebFetch 失败: %v", err)
	}
	for _, want := range []string{"标题: 抓取的网页", "地址: " + srv.URL, "状态: HTTP 200", "正文字符数:", "正文全文已保存:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("回执缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "正文第一段内容") {
		t.Fatalf("回执不应包含正文内容:\n%s", out)
	}
	path := ""
	for _, ln := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(ln, "正文全文已保存: "); ok {
			path = strings.TrimSpace(v)
		}
	}
	if path == "" {
		t.Fatalf("回执缺少保存路径:\n%s", out)
	}
	if !strings.HasSuffix(path, ".md") {
		t.Fatalf("正文应落盘为 .md 文件,实际 %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	body := string(data)
	if !strings.Contains(body, "# 正文") || !strings.Contains(body, "正文第一段内容") {
		t.Fatalf("落盘文件缺少正文:\n%s", body)
	}
	if strings.Contains(body, "页脚垃圾内容") {
		t.Fatalf("页脚垃圾内容应被正文提取剪掉:\n%s", body)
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

// 长页面不截断:全文写盘、回执不含正文,模型 read 文件能拿到完整内容。
func TestRunWebFetchFullContentNoTruncate(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	conv := "conv-web-fetch-long"
	defer clearToolCache(conv)

	want := strings.Repeat("这是一段很长的正文内容。", 2500) // 3 万字符以上(旧实现上限 30000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><article><p>" + want + "</p></article></body></html>"))
	}))
	defer srv.Close()

	args, _ := json.Marshal(map[string]any{"url": srv.URL, "mode": "http"})
	out, err := runWebFetch(webFetchTestCtx(conv), args)
	if err != nil {
		t.Fatalf("runWebFetch 失败: %v", err)
	}
	if strings.Contains(out, "已截断") || len([]rune(out)) > 2000 {
		t.Fatalf("回执不应再被截断/包含正文,长度 %d:\n%s", len([]rune(out)), out)
	}
	path := ""
	for _, ln := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(ln, "正文全文已保存: "); ok {
			path = strings.TrimSpace(v)
		}
	}
	if path == "" {
		t.Fatalf("缺少保存路径:\n%s", out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, want) {
		t.Fatalf("落盘正文不完整:文件 %d 字符,期望包含 %d 字符的完整内容", len([]rune(body)), len([]rune(want)))
	}
	if !strings.Contains(out, "正文字符数: "+strconv.Itoa(len([]rune(body)))) {
		t.Fatalf("回执正文字符数与落盘不一致:\n%s", out)
	}
}

// feedResult 不再二次缓存/预览 web_fetch 回执(正文已由工具自己落盘,路径必须原样给模型)。
func TestFeedResultWebFetchPassthrough(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	app := &App{}
	convId := "ct-web-fetch"
	defer clearToolCache(convId)

	meta := "标题: 示例\n地址: https://example.com\n状态: HTTP 200\n正文字符数: 100\n正文全文已保存: C:\\x\\web_fetch-1.md\n"
	feed, path := app.feedResult(context.Background(), convId, "web_fetch", json.RawMessage(`{"url":"https://example.com"}`), meta, nil)
	if path != "" || feed != meta {
		t.Fatalf("web_fetch 回执应原样回填,实际 path=%q feed=%q", path, feed)
	}
	// 即便回执异常地很长,也不应被二次截断或改写成另一个缓存文件。
	big := meta + strings.Repeat("x", toolCacheThreshold+500)
	feed, path = app.feedResult(context.Background(), convId, "web_fetch", json.RawMessage(`{"url":"https://example.com"}`), big, nil)
	if path != "" || feed != big {
		t.Fatalf("web_fetch 回执不应二次缓存/截断,长度 %d -> %d path=%q", len([]rune(big)), len([]rune(feed)), path)
	}
}

// 确保 web_fetch 出现在发给模型的工具 schema 里。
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
