package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felix/agent"
	"felix/webdoc"
)

/* screenshot 工具的测试:参数解析、文件名、结果排版与落盘都是纯函数断言;
 * 端到端那条需要本机浏览器(没有则 Skip)。 */

func TestScreenshotTargetURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "example.com/a", want: "https://example.com/a"},
		{in: "http://localhost:5173", want: "http://localhost:5173"},
		{in: "file:///C:/x/index.html", want: "file:///C:/x/index.html"},
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "ftp://example.com/f", wantErr: true},
		{in: "javascript:alert(1)", wantErr: true},
	}
	for _, c := range cases {
		got, err := screenshotTargetURL(c.in)
		if c.wantErr {
			if err == nil {
				t.Fatalf("screenshotTargetURL(%q) 期望报错,实际 %q", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("screenshotTargetURL(%q) 意外报错: %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("screenshotTargetURL(%q) = %q,期望 %q", c.in, got, c.want)
		}
	}
}

func TestURLHostLabel(t *testing.T) {
	cases := map[string]string{
		"https://example.com/a":           "example.com",
		"http://localhost:5173":           "localhost-5173",
		"file:///C:/proj/dist/index.html": "index",
		"about:blank":                     "page",
		"":                                "page",
	}
	for in, want := range cases {
		if got := urlHostLabel(in); got != want {
			t.Fatalf("urlHostLabel(%q) = %q,期望 %q", in, got, want)
		}
	}
}

func TestShotFileName(t *testing.T) {
	png := webdoc.Shot{Mime: "image/png", Viewport: webdoc.Viewport{Width: 375, Height: 812, DPR: 2}}
	if got := shotFileName("http://localhost:5173/", png); got != "localhost-5173-375x812.png" {
		t.Fatalf("PNG 文件名 = %q", got)
	}
	jpg := webdoc.Shot{Mime: "image/jpeg", Viewport: webdoc.Viewport{Width: 1280, Height: 800}}
	if got := shotFileName("https://example.com/", jpg); got != "example.com-1280x800.jpg" {
		t.Fatalf("JPEG 文件名 = %q", got)
	}
}

func TestViewportLabel(t *testing.T) {
	cases := []struct {
		vp   webdoc.Viewport
		want string
	}{
		{webdoc.Viewport{Width: 1440, Height: 900, DPR: 1}, "1440×900"},
		{webdoc.Viewport{Width: 375, Height: 812, DPR: 2, Mobile: true}, "375×812 dpr2 mobile"},
		{webdoc.Viewport{Width: 1280, Height: 800, DPR: 1.5}, "1280×800 dpr1.5"},
	}
	for _, c := range cases {
		if got := viewportLabel(c.vp); got != c.want {
			t.Fatalf("viewportLabel(%+v) = %q,期望 %q", c.vp, got, c.want)
		}
	}
}

func TestFormatScreenshotResult(t *testing.T) {
	res := &webdoc.ShotResult{
		URL:   "http://localhost:5173/",
		Title: "示例页",
		Note:  "字体未就绪",
		Shots: []webdoc.Shot{
			{Viewport: webdoc.Viewport{Width: 375, Height: 812, DPR: 2}, PixelW: 750, PixelH: 1624, CSSWidth: 375},
			{Viewport: webdoc.Viewport{Width: 1280, Height: 800}, PixelW: 1280, PixelH: 800, Truncated: true, Overflow: true},
		},
	}
	saved := []savedShot{
		{Path: `C:\a\1.png`, Name: `attachments\c1\localhost-5173-375x812.png`, Shot: res.Shots[0], Label: "375×812 dpr2"},
		{Path: `C:\a\2.png`, Name: `attachments\c1\localhost-5173-1280x800.png`, Shot: res.Shots[1], Label: "1280×800"},
	}
	out := formatScreenshotResult(res, saved, "\n已把 2 张截图附加到你的上下文(本轮可见),请直接查看图片内容。", 2)
	for _, want := range []string{
		"标题: 示例页", "地址: http://localhost:5173/", "截图: 2 张",
		"750×1624 像素", "375×812 dpr2", "已按 maxHeight 截断", "横向溢出",
		"视口超过 4 个", "字体未就绪", "已把 2 张截图附加",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("结果缺少 %q:\n%s", want, out)
		}
	}
}

func TestScreenshotToolRegistered(t *testing.T) {
	tool := findBuiltinTool("screenshot")
	if tool == nil {
		t.Fatal("screenshot 未注册为内置工具")
	}
	if !tool.ReadOnly {
		t.Fatal("screenshot 只读取页面,应标记为只读(否则每次都弹确认)")
	}
	// 支持读图的模型:只需 url,不该出现必填 prompt
	_, schema := tool.Dynamic(agent.ToolView{Model: "vision", VisionCapable: true})
	var parsed struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("schema 不是合法 JSON: %v", err)
	}
	if _, ok := parsed.Properties["viewports"]; !ok {
		t.Fatal("schema 缺少 viewports")
	}
	if len(parsed.Required) != 1 || parsed.Required[0] != "url" {
		t.Fatalf("支持读图时 required 应只有 url,实际 %v", parsed.Required)
	}
	// 不支持读图且已配读图模型:prompt 必填
	_, schema2 := tool.Dynamic(agent.ToolView{Model: "text", HelperModel: "helper"})
	if !strings.Contains(string(schema2), `"prompt"`) || !strings.Contains(string(schema2), `"url", "prompt"`) {
		t.Fatalf("读图模型代看时 prompt 应为必填参数:\n%s", schema2)
	}
}

func TestSaveShotsWritesAttachments(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	defer clearAttachments("shot-save-test")

	ctx := context.WithValue(context.Background(), agent.ConvIdKey, "shot-save-test")
	res := &webdoc.ShotResult{
		URL:   "http://localhost:5173/",
		Shots: []webdoc.Shot{{Data: []byte("PNGDATA"), Mime: "image/png", Viewport: webdoc.Viewport{Width: 375, Height: 812}}},
	}
	saved, err := saveShots(ctx, res)
	if err != nil {
		t.Fatalf("saveShots 失败: %v", err)
	}
	if len(saved) != 1 {
		t.Fatalf("应落盘 1 张,实际 %d", len(saved))
	}
	dir, _ := attachmentDir("shot-save-test")
	if filepath.Dir(saved[0].Path) != dir {
		t.Fatalf("截图应落在对话附件目录 %q,实际 %q", dir, saved[0].Path)
	}
	if !strings.HasSuffix(saved[0].Path, "localhost-5173-375x812.png") {
		t.Fatalf("文件名不符: %q", saved[0].Path)
	}
	data, err := os.ReadFile(saved[0].Path)
	if err != nil || string(data) != "PNGDATA" {
		t.Fatalf("落盘内容不符: %q, %v", string(data), err)
	}
	// 再存一次不应覆盖:同名追加序号
	saved2, err := saveShots(ctx, res)
	if err != nil {
		t.Fatalf("第二次 saveShots 失败: %v", err)
	}
	if saved2[0].Path == saved[0].Path {
		t.Fatal("同名截图不应覆盖已有文件")
	}
}

// 端到端:真实浏览器截图 → 落盘 → 无读图能力时提示可打开文件(不因缺少读图模型而失败)。
func TestScreenshotToolEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器端到端")
	}
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	defer clearAttachments("shot-e2e")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8">
		<meta name="viewport" content="width=device-width, initial-scale=1"><title>E2E</title></head>
		<body><h1>端到端截图</h1></body></html>`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, agent.ConvIdKey, "shot-e2e")
	ctx = context.WithValue(ctx, agent.VisionCapableKey, false)

	args, _ := json.Marshal(map[string]any{
		"url":       srv.URL,
		"viewports": []map[string]any{{"width": 375, "height": 812}, {"width": 1280, "height": 800}},
	})
	out, err := runScreenshot(ctx, args)
	if err != nil {
		skipIfNoBrowser(t, err)
		t.Fatalf("截图失败: %v", err)
	}
	for _, want := range []string{"截图: 2 张", "375×812", "1280×800", "shot-e2e"} {
		if !strings.Contains(out, want) {
			t.Fatalf("结果缺少 %q:\n%s", want, out)
		}
	}
	// 没有读图模型也没有宿主:应明确告知图已落盘、无法自动查看,而不是报错中断
	if !strings.Contains(out, "无法自动查看") && !strings.Contains(out, "读图") {
		t.Fatalf("无读图能力时应提示无法自动查看:\n%s", out)
	}
}

// 支持读图的模型:截图应作为视觉输入登记到本轮附图收集器。
func TestScreenshotToolAttachesImage(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器端到端")
	}
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	defer clearAttachments("shot-attach")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8">
		<meta name="viewport" content="width=device-width, initial-scale=1"><title>附图</title></head>
		<body><h1>附图测试</h1></body></html>`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var imgs []agent.VisionImage
	ctx = context.WithValue(ctx, agent.ConvIdKey, "shot-attach")
	ctx = context.WithValue(ctx, agent.VisionCapableKey, true)
	ctx = context.WithValue(ctx, agent.AttachImagesKey, &imgs)

	args, _ := json.Marshal(map[string]any{"url": srv.URL})
	out, err := runScreenshot(ctx, args)
	if err != nil {
		skipIfNoBrowser(t, err)
		t.Fatalf("截图失败: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("支持读图时应附图 1 张,实际 %d 张", len(imgs))
	}
	if !strings.HasPrefix(imgs[0].DataURI, "data:image/") {
		t.Fatalf("附图不是 data URI: %.40s", imgs[0].DataURI)
	}
	if !strings.Contains(out, "已把 1 张截图附加到你的上下文") {
		t.Fatalf("结果应说明已附图:\n%s", out)
	}
}

// skipIfNoBrowser 本机没有可用浏览器时跳过(CI 环境常见),其余错误照常失败。
func skipIfNoBrowser(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), "未找到可用的 Edge/Chrome") {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
}
