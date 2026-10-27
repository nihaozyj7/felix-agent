package webdoc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestNormalizeURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "example.com/a?b=1", want: "https://example.com/a?b=1"},
		{in: " http://example.com ", want: "http://example.com"},
		{in: "https://example.com/x#frag", want: "https://example.com/x#frag"},
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "file:///c:/windows/win.ini", wantErr: true},
		{in: "ftp://example.com/f", wantErr: true},
		{in: "https:///nohost", wantErr: true},
	}
	for _, c := range cases {
		got, err := normalizeURL(c.in)
		if c.wantErr {
			if err == nil {
				t.Fatalf("normalizeURL(%q) 期望报错,实际返回 %q", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("normalizeURL(%q) 意外报错: %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("normalizeURL(%q) = %q,期望 %q", c.in, got, c.want)
		}
	}
}

func TestFetchStaticHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" || strings.Contains(r.Header.Get("User-Agent"), "Go-http-client") {
			t.Errorf("请求 UA 未伪装: %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>示例文章</title>
			<style>.x{color:red}</style><script>var a = "不应该出现";</script></head>
			<body><h1>标题一</h1><p>第一段文字。</p><p>第二段文字。</p>
			<ul><li>条目 A</li><li>条目 B</li></ul></body></html>`))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL + "/post", Mode: ModeHTTP})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if res.Title != "示例文章" {
		t.Fatalf("标题 = %q", res.Title)
	}
	for _, want := range []string{"标题一", "第一段文字", "第二段文字", "条目 A", "条目 B"} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("正文缺少 %q:\n%s", want, res.Markdown)
		}
	}
	for _, bad := range []string{"不应该出现", "color:red"} {
		if strings.Contains(res.Markdown, bad) {
			t.Fatalf("正文不应包含脚本/样式内容 %q:\n%s", bad, res.Markdown)
		}
	}
	if res.StatusCode != 200 {
		t.Fatalf("状态码 = %d", res.StatusCode)
	}
	if res.URL != srv.URL+"/post" {
		t.Fatalf("最终 URL = %q", res.URL)
	}
}

func TestFetchGBKByHeader(t *testing.T) {
	page := `<html><head><title>中文页面</title></head><body><p>简体中文内容测试</p></body></html>`
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(page))
	if err != nil {
		t.Fatalf("编码 GBK 失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		_, _ = w.Write(encoded)
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if !strings.Contains(res.Markdown, "简体中文内容测试") {
		t.Fatalf("GBK 未正确解码:\n%s", res.Markdown)
	}
}

func TestFetchGBKByMetaCharset(t *testing.T) {
	page := `<html><head><meta charset="gbk"><title>元信息编码</title></head><body><p>元信息声明编码</p></body></html>`
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(page))
	if err != nil {
		t.Fatalf("编码 GBK 失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 故意不在响应头声明 charset,逼迫嗅探 meta
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(encoded)
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if !strings.Contains(res.Markdown, "元信息声明编码") {
		t.Fatalf("meta charset 未生效:\n%s", res.Markdown)
	}
}

func TestFetchPlainText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("纯文本内容\n第二行"))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if res.Markdown != "纯文本内容\n第二行" {
		t.Fatalf("纯文本应原样返回,实际 %q", res.Markdown)
	}
}

func TestFetchHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer srv.Close()

	if _, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP}); err == nil {
		t.Fatal("403 应当返回错误")
	} else if !strings.Contains(err.Error(), "403") {
		t.Fatalf("错误信息应包含状态码: %v", err)
	}
}

func TestFetchTruncate(t *testing.T) {
	body := "<html><body><p>" + strings.Repeat("内容", 500) + "</p></body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP, MaxChars: 100})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if !res.Truncated {
		t.Fatal("超长正文应标记 Truncated")
	}
	if n := len([]rune(res.Markdown)); n > 200 {
		t.Fatalf("截断后长度异常: %d", n)
	}
	if !strings.Contains(res.Markdown, "正文已截断") {
		t.Fatalf("截断提示缺失:\n%s", res.Markdown)
	}
}

func TestFetchDynamicNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="app"></div>
			<noscript>You need to enable JavaScript to run this app.</noscript></body></html>`))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), Options{URL: srv.URL, Mode: ModeHTTP})
	if err != nil {
		t.Fatalf("Fetch 报错: %v", err)
	}
	if res.Note == "" || !strings.Contains(res.Note, "JS") {
		t.Fatalf("空壳页面应提示需要 JS 渲染,note=%q", res.Note)
	}
}
