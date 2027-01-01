package webdoc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBrowserCandidatesNonEmpty(t *testing.T) {
	cands := browserCandidates()
	if len(cands) == 0 {
		t.Fatal("候选浏览器列表为空")
	}
	if runtime.GOOS == "windows" {
		if !strings.Contains(cands[0], "msedge.exe") {
			t.Fatalf("Windows 应优先 Edge,实际首项 %q", cands[0])
		}
	}
}

// jsPage 返回一个「纯 JS 渲染」的页面:HTML 源里没有正文。
func jsPage(marker string) string {
	return `<!doctype html><html><head><title>动态页</title></head>
	<body><div id="app"></div>
	<script>
		(function(){
			var box = document.createElement('div');
			box.textContent = ` + "`" + marker + "`" + `;
			document.getElementById('app').appendChild(box);
		})();
	</script></body></html>`
}

func TestBrowserRenderExecutesJS(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(jsPage("这是 JS 渲染出来的正文")))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 90 * time.Second})
	if err != nil {
		t.Fatalf("浏览器抓取失败: %v", err)
	}
	if !strings.Contains(res.Markdown, "这是 JS 渲染出来的正文") {
		t.Fatalf("未取到 JS 渲染内容:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Note, "无头浏览器") {
		t.Fatalf("应标注浏览器渲染来源,Note=%q", res.Note)
	}
}

func TestAutoFallsBackToBrowser(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(jsPage("自动回退后拿到的内容")))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := Fetch(ctx, Options{URL: srv.URL, Timeout: 90 * time.Second}) // 默认 auto
	if err != nil {
		t.Fatalf("auto 模式抓取失败: %v", err)
	}
	if !strings.Contains(res.Markdown, "自动回退后拿到的内容") {
		t.Fatalf("auto 未回退到浏览器渲染:\n%s", res.Markdown)
	}
}

func TestModeValidation(t *testing.T) {
	if _, err := Fetch(context.Background(), Options{URL: "https://example.com", Mode: "weird"}); err == nil {
		t.Fatal("非法 mode 应报错")
	}
}

func TestShouldRender(t *testing.T) {
	shortContent := &Result{Markdown: strings.Repeat("这是正常短文内容。", 10)} // ≈90 字
	cases := []struct {
		name    string
		res     *Result
		err     error
		rawHTML string
		want    bool
		contain string
	}{
		{name: "错误触发", err: context.DeadlineExceeded, want: true, contain: "失败"},
		{name: "空正文触发", res: &Result{}, want: true, contain: "无正文"},
		{name: "加载提示触发", res: &Result{Markdown: "Loading..."}, want: true, contain: "JS"},
		{name: "空壳挂载点触发", res: &Result{Markdown: "短内容"}, rawHTML: `<div id="root"></div>`, want: true, contain: "挂载点"},
		{name: "大 HTML 少文本触发", res: shortContent, rawHTML: strings.Repeat("<p>x</p>", 4000), want: true, contain: "JS"},
		{name: "正常短文不触发", res: shortContent, rawHTML: `<html><body><p>短但完整</p></body></html>`, want: false},
		{name: "长正文不触发", res: &Result{Markdown: strings.Repeat("有效内容。", 200)}, rawHTML: `<div id="root"></div>`, want: false},
	}
	for _, c := range cases {
		got, reason := shouldRender(c.res, c.err, c.rawHTML)
		if got != c.want {
			t.Fatalf("%s: 期望 %v,实际 %v(原因 %q)", c.name, c.want, got, reason)
		}
		if c.contain != "" && !strings.Contains(reason, c.contain) {
			t.Fatalf("%s: 原因 %q 应包含 %q", c.name, reason, c.contain)
		}
	}
}
