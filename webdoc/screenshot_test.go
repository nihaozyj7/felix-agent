package webdoc

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

/* 截图能力的测试:参数夹紧与启动参数是纯函数断言,真实截图需要本机浏览器
 * (没有则 Skip —— CI 环境通常装不了 Edge)。 */

func TestClampViewport(t *testing.T) {
	cases := []struct {
		name string
		in   Viewport
		want Viewport
	}{
		{name: "零值补默认", in: Viewport{}, want: DefaultViewport},
		{name: "宽太小收边", in: Viewport{Width: 100, Height: 800}, want: Viewport{Width: minViewportWidth, Height: 800, DPR: 1}},
		{name: "宽太大收边", in: Viewport{Width: 99999, Height: 800}, want: Viewport{Width: maxViewportWidth, Height: 800, DPR: 1}},
		{name: "高太大收边", in: Viewport{Width: 800, Height: 99999}, want: Viewport{Width: 800, Height: maxViewportHeight, DPR: 1}},
		{name: "dpr 上限", in: Viewport{Width: 800, Height: 600, DPR: 9}, want: Viewport{Width: 800, Height: 600, DPR: maxViewportDPR}},
		{name: "负 dpr 归一", in: Viewport{Width: 800, Height: 600, DPR: -2}, want: Viewport{Width: 800, Height: 600, DPR: 1}},
		{name: "移动端保留", in: Viewport{Width: 375, Height: 812, DPR: 2, Mobile: true}, want: Viewport{Width: 375, Height: 812, DPR: 2, Mobile: true}},
	}
	for _, c := range cases {
		if got := ClampViewport(c.in); got != c.want {
			t.Fatalf("%s: ClampViewport(%+v) = %+v,期望 %+v", c.name, c.in, got, c.want)
		}
	}
}

func TestBrowserArgsFileAccessAndWindowSize(t *testing.T) {
	args := strings.Join(browserArgs(`C:\temp\profile`), " ")
	for _, want := range []string{"--allow-file-access-from-files", fmt.Sprintf("--window-size=%d,%d", DefaultViewport.Width, DefaultViewport.Height), "--headless=new"} {
		if !strings.Contains(args, want) {
			t.Fatalf("启动参数缺少 %q:\n%s", want, args)
		}
	}
}

func TestIsHTMLContentType(t *testing.T) {
	cases := map[string]bool{
		"":                         true,
		"text/html":                true,
		"text/html; charset=utf-8": true,
		"application/xhtml+xml":    true,
		"application/pdf":          false,
		"image/png":                false,
		"application/octet-stream": false,
	}
	for ct, want := range cases {
		if got := isHTMLContentType(ct); got != want {
			t.Fatalf("isHTMLContentType(%q) = %v,期望 %v", ct, got, want)
		}
	}
}

// responsivePage 返回一个按 media query 改变布局的页面:窄屏时标题变蓝且高度不同。
// 必须带 viewport meta:移动端模拟下不声明它,Chromium 会按 980px 布局视口渲染
// (真实手机同样如此),那测到的就不是 375 断点。
func responsivePage() string {
	return `<!doctype html><html><head><meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>响应式页</title>
	<style>
	  body { margin:0; font-family: sans-serif; }
	  #hero { height: 300px; background:#eee; }
	  @media (max-width: 600px) { #hero { height: 120px; } }
	</style></head>
	<body><div id="hero">响应式内容</div>
	<div style="height:1200px">下半页内容</div>
	</body></html>`
}

func newShotTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/doc.pdf") {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.4 fake"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(responsivePage()))
	}))
}

func TestScreenshotViewportPixels(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := newShotTestServer(t)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	res, err := Screenshot(ctx, ShotOptions{
		URL: srv.URL,
		Viewports: []Viewport{
			{Width: 375, Height: 812, DPR: 2, Mobile: true},
			{Width: 1280, Height: 800},
		},
		Timeout: 120 * time.Second,
	})
	if err != nil {
		t.Fatalf("截图失败: %v", err)
	}
	if len(res.Shots) != 2 {
		t.Fatalf("应生成 2 张截图,实际 %d", len(res.Shots))
	}
	// 375 CSS 宽 × dpr 2 = 750 像素;dpr 1 的 1280 视口 = 1280 像素
	if got := res.Shots[0].PixelW; got != 750 {
		t.Fatalf("375×dpr2 的输出宽应为 750,实际 %d(Media 类型 %s)", got, http.DetectContentType(res.Shots[0].Data))
	}
	if got := res.Shots[0].PixelH; got != 812*2 {
		t.Fatalf("375×dpr2 的输出高应为 %d,实际 %d", 812*2, got)
	}
	if got := res.Shots[1].PixelW; got != 1280 {
		t.Fatalf("1280×dpr1 的输出宽应为 1280,实际 %d", got)
	}
	for i, s := range res.Shots {
		if len(s.Data) < 1000 {
			t.Fatalf("第 %d 张截图字节过少(%d),疑似空白", i, len(s.Data))
		}
		if s.Mime != "image/png" && s.Mime != "image/jpeg" {
			t.Fatalf("第 %d 张 MIME 异常: %q", i, s.Mime)
		}
	}
}

func TestScreenshotFullPageClamped(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := newShotTestServer(t)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	res, err := Screenshot(ctx, ShotOptions{
		URL:       srv.URL,
		Viewports: []Viewport{{Width: 800, Height: 600}},
		FullPage:  true,
		MaxHeight: 500, // 故意小于页面高度(≈1500)
		Timeout:   120 * time.Second,
	})
	if err != nil {
		t.Fatalf("全页截图失败: %v", err)
	}
	shot := res.Shots[0]
	if !shot.Truncated {
		t.Fatalf("超过 maxHeight 应标记 Truncated,实际 CSS 高 %d", shot.CSSHeight)
	}
	if shot.CSSHeight != 500 {
		t.Fatalf("CSS 高应被夹到 500,实际 %d", shot.CSSHeight)
	}
	if shot.PixelH != 500 {
		t.Fatalf("dpr=1 时输出高应等于 CSS 高 500,实际 %d", shot.PixelH)
	}
}

func TestScreenshotRejectsNonHTML(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := newShotTestServer(t)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, err := Screenshot(ctx, ShotOptions{URL: srv.URL + "/doc.pdf", Timeout: 90 * time.Second})
	if err == nil {
		t.Fatal("非 HTML 目标应报错,而不是截一张空白图")
	}
	if !strings.Contains(err.Error(), "不是 HTML") {
		t.Fatalf("错误信息应说明目标不是 HTML,实际: %v", err)
	}
}

func TestScreenshotEmptyURL(t *testing.T) {
	if _, err := Screenshot(context.Background(), ShotOptions{}); err == nil {
		t.Fatal("缺少 url 应报错")
	}
}

// 保证图片字节确实是可解码图片(而不是一段错误页的文本)。
func TestShotBytesAreImage(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := newShotTestServer(t)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := Screenshot(ctx, ShotOptions{URL: srv.URL, Timeout: 90 * time.Second})
	if err != nil {
		t.Fatalf("截图失败: %v", err)
	}
	data := res.Shots[0].Data
	pngMagic := []byte{0x89, 'P', 'N', 'G'}
	jpegMagic := []byte{0xFF, 0xD8, 0xFF}
	if !bytes.HasPrefix(data, pngMagic) && !bytes.HasPrefix(data, jpegMagic) {
		t.Fatalf("截图数据既不是 PNG 也不是 JPEG,头 8 字节: %x", data[:minInt(8, len(data))])
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
