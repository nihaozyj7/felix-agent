package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	// 支持读图的模型:url/path/html 三选一,required 里不该出现任何一个
	schema := tool.DynamicSchema(agent.ToolView{Model: "vision", VisionCapable: true})
	var parsed struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatalf("schema 不是合法 JSON: %v", err)
	}
	for _, name := range []string{"url", "path", "html", "baseDir", "viewports", "fullPage", "maxHeight"} {
		if _, ok := parsed.Properties[name]; !ok {
			t.Fatalf("schema 缺少 %s", name)
		}
	}
	if len(parsed.Required) != 0 {
		t.Fatalf("三选一入口不该把任何一个列进 required,实际 %v", parsed.Required)
	}
	// 不支持读图且已配读图模型:prompt 必填,且仍不该把 url 列成必填
	schema2 := tool.DynamicSchema(agent.ToolView{Model: "text", HelperModel: "helper"})
	var parsed2 struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(schema2, &parsed2); err != nil {
		t.Fatalf("schema2 不是合法 JSON: %v", err)
	}
	if _, ok := parsed2.Properties["prompt"]; !ok {
		t.Fatalf("读图模型代看时应提供 prompt 参数:\n%s", schema2)
	}
	if len(parsed2.Required) != 1 || parsed2.Required[0] != "prompt" {
		t.Fatalf("读图模型代看时 required 应只有 prompt,实际 %v", parsed2.Required)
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

/* ---------------- R4:视口上限与整页截图 ---------------- */

func TestClampViewportArgs(t *testing.T) {
	// 超过 4 个:只保留前 4 个,并报告丢弃个数
	args := []shotViewportArg{
		{Width: 375, Height: 812},
		{Width: 768, Height: 1024},
		{Width: 1024, Height: 768},
		{Width: 1280, Height: 800},
		{Width: 1440, Height: 900},
	}
	vps, dropped := clampViewportArgs(args)
	if len(vps) != screenshotMaxViewports || dropped != 1 {
		t.Fatalf("应保留 %d 个并丢弃 1 个,实际 %d 个、丢弃 %d", screenshotMaxViewports, len(vps), dropped)
	}
	if vps[0].Width != 375 || vps[3].Width != 1280 {
		t.Fatalf("应保持顺序截取前 4 个,实际 %+v", vps)
	}
	// 越界值在这里就被夹紧(不等到 webdoc 层)
	vps, dropped = clampViewportArgs([]shotViewportArg{{Width: 10, Height: 10}})
	if dropped != 0 {
		t.Fatalf("未超限不应报告丢弃,实际 %d", dropped)
	}
	if vps[0].Width != 375 && vps[0].Width < 320 {
		t.Fatalf("过小的宽应被夹紧,实际 %d", vps[0].Width)
	}
	if empty, dropped := clampViewportArgs(nil); len(empty) != 0 || dropped != 0 {
		t.Fatalf("没有视口时应返回空切片(由 webdoc 用默认视口),实际 %+v 丢弃 %d", empty, dropped)
	}
}

// 端到端:fullPage 截整页,且 maxHeight 生效。
func TestScreenshotToolFullPageEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器端到端")
	}
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	defer clearAttachments("shot-full")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8">
		<meta name="viewport" content="width=device-width, initial-scale=1"><title>长页</title>
		<style>body{margin:0}#tail{height:2000px;background:#eee}</style></head>
		<body><h1>首屏</h1><div id="tail">页尾</div></body></html>`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var imgs []agent.VisionImage
	ctx = context.WithValue(ctx, agent.ConvIdKey, "shot-full")
	ctx = context.WithValue(ctx, agent.VisionCapableKey, true)
	ctx = context.WithValue(ctx, agent.AttachImagesKey, &imgs)

	args, _ := json.Marshal(map[string]any{
		"url":       srv.URL,
		"viewports": []map[string]any{{"width": 800, "height": 600}},
		"fullPage":  true,
		"maxHeight": 1200,
	})
	out, err := runScreenshot(ctx, args)
	if err != nil {
		skipIfNoBrowser(t, err)
		t.Fatalf("整页截图失败: %v", err)
	}
	// 页面高约 2000+,被 maxHeight=1200 夹紧并注明
	if !strings.Contains(out, "已按 maxHeight 截断") {
		t.Fatalf("超过 maxHeight 应注明已截断:\n%s", out)
	}
	if len(imgs) != 1 {
		t.Fatalf("应附图 1 张,实际 %d", len(imgs))
	}
}

/* ---------------- R3:path / html 入口与工作区外授权 ---------------- */

func TestFileURL(t *testing.T) {
	cases := map[string]string{
		`C:\proj\dist\index.html`: "file:///C:/proj/dist/index.html",
		`C:\a b\页面.html`:          "file:///C:/a%20b/%E9%A1%B5%E9%9D%A2.html",
		`/usr/local/x.html`:       "file:///usr/local/x.html",
	}
	for in, want := range cases {
		if got := fileURL(in); got != want {
			t.Fatalf("fileURL(%q) = %q,期望 %q", in, got, want)
		}
	}
}

func TestWrapHTMLFragment(t *testing.T) {
	// 裸片段:套骨架 + 注入 base
	out := wrapHTMLFragment(`<div class="x">hi</div>`, "file:///C:/proj/")
	for _, want := range []string{"<!doctype html>", `<base href="file:///C:/proj/">`, `<div class="x">hi</div>`, "viewport"} {
		if !strings.Contains(out, want) {
			t.Fatalf("裸片段包裹结果缺少 %q:\n%s", want, out)
		}
	}
	// 完整文档:不重复套骨架,只把 base 插进 head
	doc := `<!doctype html><html><head><title>t</title></head><body>x</body></html>`
	got := wrapHTMLFragment(doc, "file:///C:/proj/")
	if strings.Count(got, "<html") != 1 {
		t.Fatalf("完整文档不应再套一层骨架:\n%s", got)
	}
	if !strings.Contains(got, `<head><base href="file:///C:/proj/">`) {
		t.Fatalf("base 应插在 head 开标签之后:\n%s", got)
	}
	// 无 base 时保持原样
	if got := wrapHTMLFragment(doc, ""); got != doc {
		t.Fatalf("没有 baseDir 时不应改动文档:\n%s", got)
	}
}

func TestScreenshotLocalFileResolution(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agent.WorkspaceKey, ws)

	// 工作区内的目录:自动取 index.html
	sub := filepath.Join(ws, "dist")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(sub, "index.html")
	if err := os.WriteFile(index, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := screenshotLocalFile(ctx, "dist")
	if err != nil {
		t.Fatalf("工作区内目录应自动取 index.html: %v", err)
	}
	if got != index {
		t.Fatalf("解析结果 = %q,期望 %q", got, index)
	}

	// 目录里没有 index.html:明确报错
	empty := filepath.Join(ws, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := screenshotLocalFile(ctx, "empty"); err == nil || !strings.Contains(err.Error(), "index.html") {
		t.Fatalf("空目录应提示缺少 index.html,实际: %v", err)
	}
}

func TestScreenshotLocalFileOutsideNeedsApproval(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "page.html")
	if err := os.WriteFile(outside, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), agent.WorkspaceKey, ws)

	// 未授权:拒绝,并引导用户点确认条
	if _, err := screenshotLocalFile(ctx, outside); err == nil || !strings.Contains(err.Error(), "工作区之外") {
		t.Fatalf("工作区外文件未授权时应报错并提示确认,实际: %v", err)
	}
	// 授权后放行(引擎在确认条放行后会带上这个标记)
	approved := context.WithValue(ctx, agent.OutsideWriteKey, true)
	got, err := screenshotLocalFile(approved, outside)
	if err != nil {
		t.Fatalf("授权后应放行: %v", err)
	}
	if got != outside {
		t.Fatalf("授权后解析结果 = %q,期望 %q", got, outside)
	}
	// 工作区内的文件不需要授权
	inside := filepath.Join(ws, "a.html")
	if err := os.WriteFile(inside, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := screenshotLocalFile(ctx, inside); err != nil {
		t.Fatalf("工作区内文件不应需要授权: %v", err)
	}
}

func TestOutsideWriteTargetCoversScreenshot(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "page.html")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(ws, "a.html")
	if err := os.WriteFile(inside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := func(p string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": p})
		return b
	}
	if got := outsideWriteTarget("screenshot", args(outside), ws); got != outside {
		t.Fatalf("screenshot 越界应被识别(触发确认条),实际 %q", got)
	}
	if got := outsideWriteTarget("screenshot", args(inside), ws); got != "" {
		t.Fatalf("工作区内不应要求确认,实际 %q", got)
	}
	// 只给 url 时没有 path,不该被当成越界
	if got := outsideWriteTarget("screenshot", json.RawMessage(`{"url":"http://localhost:5173"}`), ws); got != "" {
		t.Fatalf("只有 url 时不应要求确认,实际 %q", got)
	}
}

func TestScreenshotHTMLTempWritesAndCleans(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agent.WorkspaceKey, ws)
	target, cleanup, err := screenshotHTMLTemp(ctx, `<div>片段</div>`, "")
	if err != nil {
		t.Fatalf("生成临时页面失败: %v", err)
	}
	if !strings.HasPrefix(target, "file:///") {
		t.Fatalf("临时页面地址应是 file:// 开头,实际 %q", target)
	}
	u, perr := url.Parse(target)
	if perr != nil {
		t.Fatalf("地址无法解析: %v", perr)
	}
	file := filepath.FromSlash(strings.TrimPrefix(u.Path, "/"))
	data, rerr := os.ReadFile(file)
	if rerr != nil {
		t.Fatalf("临时页面未写入: %v", rerr)
	}
	// baseDir 默认取工作区:片段里的相对资源要能按工作区解析
	if !strings.Contains(string(data), "<base href=") || !strings.Contains(string(data), fileURL(ws)) {
		t.Fatalf("临时页面缺少指向工作区的 base:\n%s", data)
	}
	cleanup()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("cleanup 后临时页面应被删除: %v", err)
	}
}

// 端到端:path 入口截本地文件(与 AI 改完前端后验证构建产物的场景一致)。
func TestScreenshotToolLocalFileEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过浏览器端到端")
	}
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	defer clearAttachments("shot-local")

	ws := t.TempDir()
	page := filepath.Join(ws, "index.html")
	if err := os.WriteFile(page, []byte(`<!doctype html><html><head><meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1"><title>本地页</title>
	<style>body{background:#123;color:#fff;margin:0}#box{height:200px;background:#0a0}</style></head>
	<body><div id="box">本地文件渲染</div></body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var imgs []agent.VisionImage
	ctx = context.WithValue(ctx, agent.ConvIdKey, "shot-local")
	ctx = context.WithValue(ctx, agent.WorkspaceKey, ws)
	ctx = context.WithValue(ctx, agent.VisionCapableKey, true)
	ctx = context.WithValue(ctx, agent.AttachImagesKey, &imgs)

	args, _ := json.Marshal(map[string]any{"path": "index.html"})
	out, err := runScreenshot(ctx, args)
	if err != nil {
		skipIfNoBrowser(t, err)
		t.Fatalf("截本地文件失败: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("应附图 1 张,实际 %d", len(imgs))
	}
	if !strings.HasPrefix(imgs[0].DataURI, "data:image/") {
		t.Fatalf("附图不是 data URI: %.40s", imgs[0].DataURI)
	}
	if !strings.Contains(out, "index-1440x900") {
		t.Fatalf("文件名应取自本地文件主体,实际结果:\n%s", out)
	}
}
