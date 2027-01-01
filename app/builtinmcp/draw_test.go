package builtinmcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

/* ================= AI 绘图内置 MCP 测试 ================= */

// testPNG 生成一张 w×h 的纯色 PNG(测试用最小合法图片)
func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 10, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

// newDrawRequest 构造一次 draw 工具调用
func newDrawRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "draw", Arguments: args}}
}

func TestDrawSpecRegistered(t *testing.T) {
	specs := Specs()
	var found bool
	for _, s := range specs {
		if s.Name == DrawName {
			found = true
			if s.Title == "" || s.Description == "" {
				t.Errorf("绘图 spec 缺 title/description: %+v", s)
			}
		}
	}
	if !found {
		t.Fatalf("Specs 未包含内置绘图 server: %+v", specs)
	}
	if !IsBuiltin(DrawName) {
		t.Error("IsBuiltin 未识别 draw")
	}
	if _, ok := Build(DrawName, nil); !ok {
		t.Error("Build(draw) 失败")
	}
}

// TestDrawGenerateB64 文生图:b64 响应直接落盘,结果里给出绝对路径与尺寸
func TestDrawGenerateB64(t *testing.T) {
	pngData := testPNG(t, 32, 48)
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		b64 := base64.StdEncoding.EncodeToString(pngData)
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + b64 + `"},{"b64_json":"` + b64 + `"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := func() Config {
		return Config{
			DrawBaseURL: srv.URL, DrawAPIKey: "sk-draw",
			DrawOutDir: func(context.Context) string { return dir },
		}
	}
	res, err := runDraw(context.Background(), cfg, newDrawRequest(map[string]any{
		"prompt": "一只橘猫", "ratio": "16:9", "resolution": "2K", "n": float64(2), "quality": "medium",
	}))
	if err != nil {
		t.Fatalf("调用报错: %v", err)
	}
	if res.IsError {
		t.Fatalf("应为成功结果: %s", toolText(t, res))
	}
	if gotPath != drawGeneratePath {
		t.Errorf("请求路径 = %q", gotPath)
	}
	if gotAuth != "Bearer sk-draw" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotBody["model"] != drawDefaultModel || gotBody["prompt"] != "一只橘猫" {
		t.Errorf("请求体 model/prompt 不符: %+v", gotBody)
	}
	if gotBody["size"] != "2048x1152" {
		t.Errorf("16:9 + 2K 应算出 2048x1152,实际 %v", gotBody["size"])
	}
	if gotBody["response_format"] != "b64_json" || gotBody["quality"] != "medium" || gotBody["n"] != float64(2) {
		t.Errorf("请求体字段不符: %+v", gotBody)
	}
	if _, has := gotBody["complexity"]; has {
		t.Errorf("complexity=auto 不应下发: %+v", gotBody)
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("应落盘 2 张图,实际 %d", len(entries))
	}
	text := toolText(t, res)
	for _, e := range entries {
		full, _ := filepath.Abs(filepath.Join(dir, e.Name()))
		if !strings.Contains(text, full) {
			t.Errorf("结果缺少图片绝对路径 %s:\n%s", full, text)
		}
		data, _ := os.ReadFile(full)
		if !bytes.Equal(data, pngData) {
			t.Errorf("落盘内容与响应不一致: %s", full)
		}
	}
	for _, want := range []string{"已生成 2 张图片", "2048x1152", "32x48", "PNG", "view_image"} {
		if !strings.Contains(text, want) {
			t.Errorf("结果缺少 %q:\n%s", want, text)
		}
	}
}

// TestDrawURLResponse 接口回 URL 时由工具自己下载(same-origin 带鉴权)
func TestDrawURLResponse(t *testing.T) {
	pngData := testPNG(t, 16, 16)
	var gotImgAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/img.png" {
			gotImgAuth = r.Header.Get("Authorization")
			_, _ = w.Write(pngData)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"url":"` + "http://" + r.Host + `/img.png"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := func() Config {
		return Config{DrawBaseURL: srv.URL, DrawAPIKey: "sk-draw", DrawOutDir: func(context.Context) string { return dir }}
	}
	res, err := runDraw(context.Background(), cfg, newDrawRequest(map[string]any{"prompt": "海边日落"}))
	if err != nil {
		t.Fatalf("调用报错: %v", err)
	}
	if res.IsError {
		t.Fatalf("应为成功结果: %s", toolText(t, res))
	}
	if gotImgAuth != "Bearer sk-draw" {
		t.Errorf("同源图片下载应带鉴权,实际 %q", gotImgAuth)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".png") {
		t.Fatalf("应落盘 1 张 png: %v", entries)
	}
}

// TestDrawEditsMultipart 带参考图 → 走 /v1/images/edits 的 multipart(字段 + image + mask)
func TestDrawEditsMultipart(t *testing.T) {
	pngData := testPNG(t, 20, 20)
	ref := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(ref, pngData, 0o644); err != nil {
		t.Fatal(err)
	}
	maskPath := filepath.Join(t.TempDir(), "mask.png")
	if err := os.WriteFile(maskPath, pngData, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotPath, gotAuth string
	var fields map[string]string
	var imageParts, maskParts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("multipart Content-Type 异常: %v", err)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		fields = map[string]string{}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("读 multipart 失败: %v", err)
				return
			}
			data, _ := io.ReadAll(part)
			switch part.FormName() {
			case "image":
				imageParts++
			case "mask":
				maskParts++
				if !bytes.Equal(data, pngData) {
					t.Errorf("mask 内容不符")
				}
			default:
				fields[part.FormName()] = string(data)
			}
		}
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(pngData) + `"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := func() Config {
		return Config{DrawBaseURL: srv.URL, DrawAPIKey: "k", DrawOutDir: func(context.Context) string { return dir }}
	}
	res, err := runDraw(context.Background(), cfg, newDrawRequest(map[string]any{
		"prompt": "把背景换成雪山", "images": []any{ref}, "mask": maskPath, "format": "jpeg",
	}))
	if err != nil {
		t.Fatalf("调用报错: %v", err)
	}
	if res.IsError {
		t.Fatalf("应为成功结果: %s", toolText(t, res))
	}
	if gotPath != drawEditPath {
		t.Errorf("请求路径 = %q,期望 %q", gotPath, drawEditPath)
	}
	if gotAuth != "Bearer k" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if imageParts != 1 || maskParts != 1 {
		t.Errorf("image=%d mask=%d,期望各 1", imageParts, maskParts)
	}
	for k, want := range map[string]string{
		"model": drawDefaultModel, "prompt": "把背景换成雪山", "size": "1024x1024",
		"response_format": "b64_json", "output_format": "jpeg", "n": "1",
	} {
		if fields[k] != want {
			t.Errorf("multipart 字段 %s = %q,期望 %q", k, fields[k], want)
		}
	}
	if _, has := fields["background"]; has {
		t.Error("edits 不应传 background")
	}
	if _, has := fields["svg"]; has {
		t.Error("edits 不应传 svg")
	}
}

// TestDrawArgumentErrors 参数/配置校验:出错时不发任何请求
func TestDrawArgumentErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("校验失败时不应发出请求")
	}))
	defer srv.Close()

	cases := []struct {
		name string
		args map[string]any
		key  string
		dir  string
		want string
	}{
		{name: "缺密钥", args: map[string]any{"prompt": "a"}, key: "", want: "未配置绘图密钥"},
		{name: "prompt 为空", args: map[string]any{"prompt": "  "}, key: "k", want: "prompt 不能为空"},
		{name: "n 超限", args: map[string]any{"prompt": "a", "n": float64(9)}, key: "k", want: "n 最大 4"},
		{name: "ratio 非法", args: map[string]any{"prompt": "a", "ratio": "5:4"}, key: "k", want: "ratio 只能是"},
		{name: "resolution 非法", args: map[string]any{"prompt": "a", "resolution": "8K"}, key: "k", want: "resolution 只能是"},
		{name: "quality 非法", args: map[string]any{"prompt": "a", "quality": "ultra"}, key: "k", want: "quality 只能是"},
		{name: "format 非法", args: map[string]any{"prompt": "a", "format": "bmp"}, key: "k", want: "format 只能是"},
		{name: "size 格式错", args: map[string]any{"prompt": "a", "size": "很大"}, key: "k", want: "size 格式应为"},
		{name: "size 越界", args: map[string]any{"prompt": "a", "size": "9999x9999"}, key: "k", want: "64~3840"},
		{name: "mask 没有参考图", args: map[string]any{"prompt": "a", "mask": "m.png"}, key: "k", want: "mask 只能配合 images"},
		{name: "svg 不能编辑", args: map[string]any{"prompt": "a", "images": []any{"x.png"}, "format": "svg"}, key: "k", want: "SVG 输出只支持文生图"},
		{name: "没有工作区", args: map[string]any{"prompt": "a"}, key: "k", dir: "-", want: "找不到当前对话的工作区"},
	}
	for _, c := range cases {
		dir := c.dir
		if dir == "" {
			dir = t.TempDir()
		}
		cfg := func() Config {
			out := dir
			if out == "-" {
				out = ""
			}
			return Config{DrawBaseURL: srv.URL, DrawAPIKey: c.key, DrawOutDir: func(context.Context) string { return out }}
		}
		res, err := runDraw(context.Background(), cfg, newDrawRequest(c.args))
		if err != nil {
			t.Fatalf("%s: 调用报错 %v", c.name, err)
		}
		if !res.IsError || !strings.Contains(toolText(t, res), c.want) {
			t.Errorf("%s: 期望错误含 %q,实际 %s", c.name, c.want, toolText(t, res))
		}
	}
}

// TestDrawHTTPErrors HTTP 错误码 → 可执行的中文提示
func TestDrawHTTPErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{status: http.StatusUnauthorized, body: `{"error":{"message":"invalid key"}}`, want: "检查密钥"},
		{status: http.StatusPaymentRequired, body: ``, want: "余额不足"},
		{status: http.StatusBadRequest, body: `{"error":{"message":"safety system"}}`, want: "safety system"},
		{status: http.StatusTooManyRequests, body: ``, want: "过于频繁"},
		{status: http.StatusBadGateway, body: `bad gateway`, want: "服务端错误"},
	}
	for _, c := range cases {
		status, body := c.status, c.body
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		cfg := func() Config {
			return Config{DrawBaseURL: srv.URL, DrawAPIKey: "k", DrawOutDir: func(context.Context) string { return t.TempDir() }}
		}
		res, err := runDraw(context.Background(), cfg, newDrawRequest(map[string]any{"prompt": "a"}))
		srv.Close()
		if err != nil {
			t.Fatalf("HTTP %d: 调用报错 %v", status, err)
		}
		if !res.IsError || !strings.Contains(toolText(t, res), c.want) {
			t.Errorf("HTTP %d: 期望错误提示含 %q,实际 %s", status, c.want, toolText(t, res))
		}
	}
}

// TestDrawBaseURLNormalize 用户把 /v1 一起粘进服务地址时也能拼出正确端点
func TestDrawBaseURLNormalize(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(testPNG(t, 8, 8)) + `"}]}`))
	}))
	defer srv.Close()
	cfg := func() Config {
		return Config{DrawBaseURL: srv.URL + "/v1/", DrawAPIKey: "k", DrawOutDir: func(context.Context) string { return t.TempDir() }}
	}
	res, err := runDraw(context.Background(), cfg, newDrawRequest(map[string]any{"prompt": "a"}))
	if err != nil || res.IsError {
		t.Fatalf("调用失败: %v %s", err, toolText(t, res))
	}
	if gotPath != drawGeneratePath {
		t.Errorf("路径 = %q,期望 %q", gotPath, drawGeneratePath)
	}
}

// TestDrawHelpers 尺寸换算 / payload 联动的小工具
func TestDrawHelpers(t *testing.T) {
	sizes := []struct{ ratio, res, want string }{
		{"1:1", "1K", "1024x1024"},
		{"16:9", "1K", "1024x576"},
		{"9:16", "2K", "1152x2048"},
		{"4:3", "4K", "3840x2880"},
		{"21:9", "2K", "2048x880"}, // 878.5 取 16 倍数 → 880
		{"auto", "2K", ""},
	}
	for _, c := range sizes {
		if got := drawSizeFor(c.ratio, c.res); got != c.want {
			t.Errorf("drawSizeFor(%s,%s) = %q,期望 %q", c.ratio, c.res, got, c.want)
		}
	}
	if got := drawClampSide(1); got != 64 {
		t.Errorf("下限应为 64,实际 %d", got)
	}
	if got := drawClampSide(5000); got != drawMaxSide {
		t.Errorf("上限应为 %d,实际 %d", drawMaxSide, got)
	}

	// svg:n 强制为 1 且带 svg.model;gif:带帧参数、去掉 background
	r := drawRequest{Prompt: "p", Model: drawDefaultModel, Ratio: "1:1", Resolution: "1K", Quality: "high",
		Complexity: "auto", Background: "transparent", Format: "svg", N: 3}
	p, err := r.payload()
	if err != nil {
		t.Fatal(err)
	}
	if p["n"] != 1 {
		t.Errorf("svg 的 n 应强制为 1,实际 %v", p["n"])
	}
	if svg, ok := p["svg"].(map[string]any); !ok || svg["model"] != drawDefaultSVGModel {
		t.Errorf("svg.model 不符: %v", p["svg"])
	}
	if _, has := p["background"]; has {
		t.Error("svg 不应带 background")
	}

	g := drawRequest{Prompt: "p", Model: drawDefaultModel, Ratio: "1:1", Resolution: "1K", Quality: "high",
		Complexity: "high", Background: "opaque", Format: "gif", N: 1}
	pg, _ := g.payload()
	if pg["output_format"] != "gif" || pg["frame_count"] != 9 || pg["frame_duration_ms"] != 200 {
		t.Errorf("gif 参数不符: %+v", pg)
	}
	if pg["complexity"] != "high" {
		t.Errorf("2.6 模型应下发 complexity: %+v", pg)
	}
	if _, has := pg["background"]; has {
		t.Error("gif 不应带 background")
	}
	j := drawRequest{Prompt: "p", Model: "other-model", Ratio: "1:1", Resolution: "1K", Quality: "auto",
		Complexity: "high", Background: "auto", Format: "jpeg", N: 1, Compress: 70}
	pj, _ := j.payload()
	if pj["output_compression"] != 70 {
		t.Errorf("jpeg 应带 output_compression: %+v", pj)
	}
	if _, has := pj["complexity"]; has {
		t.Error("非 2.6 模型不下发 complexity")
	}
	if _, has := pj["quality"]; has {
		t.Error("quality=auto 不应下发")
	}
}

// TestDrawInProcessEndToEnd 走真实进程内 MCP 链路:列工具(非只读)并调用成功
func TestDrawInProcessEndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(testPNG(t, 8, 8)) + `"}]}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	srvMCP, ok := Build(DrawName, func() Config {
		return Config{DrawBaseURL: srv.URL, DrawAPIKey: "k", DrawOutDir: func(context.Context) string { return dir }}
	})
	if !ok {
		t.Fatal("Build 失败")
	}
	c, err := client.NewInProcessClient(srvMCP)
	if err != nil {
		t.Fatalf("创建进程内 client 失败: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx := context.Background()
	if _, err := c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
		ClientInfo:      mcp.Implementation{Name: "felix-test", Version: "0.1.0"},
	}}); err != nil {
		t.Fatalf("握手失败: %v", err)
	}
	list, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("列出工具失败: %v", err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "draw" {
		t.Fatalf("工具列表异常: %+v", list.Tools)
	}
	if ro := list.Tools[0].Annotations.ReadOnlyHint; ro == nil || *ro {
		t.Error("draw 不应标只读(会花钱、会写文件)")
	}
	res, err := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "draw", Arguments: map[string]any{"prompt": "测试图"},
	}})
	if err != nil {
		t.Fatalf("调用工具失败: %v", err)
	}
	if res.IsError {
		t.Fatalf("工具返回错误: %s", toolText(t, res))
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("应落盘 1 张图,实际 %d", len(entries))
	}
}
