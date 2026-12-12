package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInlineHtmlAssets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app.js", "console.log('ok')")
	write("style.css", "body { color: red; background: url(bg.png); }")
	// 1x1 透明 png
	write("bg.png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xcf\xc0\x00\x00\x00\x03\x00\x01\xff\xff\xff\x00\x00\x00\x00IEND\xaeB`\x82")

	html := `<!doctype html><html><head>
<link rel="stylesheet" href="./style.css">
</head><body>
<img src="bg.png" alt="x">
<script src="app.js"></script>
<script src="https://cdn.example.com/lib.js"></script>
</body></html>`

	out := inlineHtmlAssets(html, dir, dir)

	if strings.Contains(out, `<link rel="stylesheet"`) {
		t.Error("stylesheet link 未内联为 <style>")
	}
	if !strings.Contains(out, "body { color: red;") {
		t.Error("style 内容未内联")
	}
	if !strings.Contains(out, "url(\"data:image/png;base64,") {
		t.Error("css url() 未转 data URI")
	}
	if !strings.Contains(out, "console.log('ok')") {
		t.Error("script 未内联")
	}
	if strings.Contains(out, "src=\"app.js\"") {
		t.Error("app.js 引用应被替换")
	}
	if !strings.Contains(out, "https://cdn.example.com/lib.js") {
		t.Error("外部 https 引用不应被改动")
	}
	if strings.Contains(out, "src=\"bg.png\"") {
		t.Error("img 相对路径未转 data URI")
	}

	// 越界资源不得内联:构造一个指向目录外的相对引用
	outer := t.TempDir()
	if err := os.WriteFile(filepath.Join(outer, "secret.txt"), []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 工作区 ws 是 dir 的父目录,但 secret 在更外层 → 应被拒绝
	ws := filepath.Dir(dir)
	esc := `<script src="../../` + filepath.Base(outer) + `/secret.txt"></script>`
	out2 := inlineHtmlAssets(esc, ws, dir)
	if strings.Contains(out2, "TOP-SECRET") {
		t.Error("工作区外文件被内联:路径逃逸未拦截")
	}
}

func TestIsRelURL(t *testing.T) {
	cases := map[string]bool{
		"./style.css":              true,
		"game.js":                  true,
		"../x.png":                 true,
		"/root.css":                true,
		"http://a.b/c":             false,
		"https://a.b":              false,
		"data:image/png;base64,xx": false,
		"blob:abc":                 false,
		"#anchor":                  false,
		"//cdn/x.js":               false,
	}
	for u, want := range cases {
		if got := isRelURL(u); got != want {
			t.Errorf("isRelURL(%q) = %v, want %v", u, got, want)
		}
	}
}

/* ================= 累计内联预算(R7) =================
 *
 * 单资源上限之外必须有总量闸:几十张接近上限的图 base64 后可达数百 MB,
 * 整串作为 srcDoc 进 WebView2 会卡死甚至崩渲染进程。
 */

// TestInlineBudgetStopsAtLimit 预算用尽后持续拒绝,并累计被保留的资源数。
func TestInlineBudgetStopsAtLimit(t *testing.T) {
	// 恰好用满允许,再申请即拒绝
	b := &inlineBudget{}
	if !b.add(inlineTotalMax) {
		t.Fatal("恰好达到上限应放行")
	}
	if b.add(1) {
		t.Fatal("越过累计上限应拒绝")
	}
	if b.skip != 1 {
		t.Fatalf("skip = %d, 期望 1", b.skip)
	}
	if b.add(1) {
		t.Fatal("预算用尽后应持续拒绝(停止继续内联)")
	}
	if b.skip != 2 {
		t.Fatalf("skip = %d, 期望 2", b.skip)
	}
	if b.used != inlineTotalMax {
		t.Fatalf("used = %d, 超限后不应继续增长", b.used)
	}

	// 单次申请越过剩余额度同样拒绝
	b2 := &inlineBudget{}
	if !b2.add(inlineTotalMax - 1) {
		t.Fatal("上限内应放行")
	}
	if b2.add(2) {
		t.Fatal("单次申请超过剩余额度应拒绝")
	}
}

// TestInlineBudgetSharedAcrossResourceTypes script/css 与 img 计入同一个预算。
func TestInlineBudgetSharedAcrossResourceTypes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.js"), bytes.Repeat([]byte("a"), inlineTextMax), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.png"), bytes.Repeat([]byte("x"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	res := newInlineResolver(dir, dir)
	b := &inlineBudget{}

	if _, ok := readInlineText(res, "app.js", b); !ok {
		t.Fatal("1MB script 应可内联")
	}
	if b.used != inlineTextMax {
		t.Fatalf("文本内联后 used = %d, 期望 %d", b.used, inlineTextMax)
	}
	if _, ok := fileDataURI(res, "a.png", b); !ok {
		t.Fatal("1MB 图片应可内联")
	}
	want := inlineTextMax + base64.StdEncoding.EncodedLen(1<<20)
	if b.used != want {
		t.Fatalf("图片按 base64 后长度计入同一预算: used = %d, 期望 %d", b.used, want)
	}
}

// TestInlineHtmlAssetsCumulativeLimit 图片总量超过累计上限:停止内联、保留原引用并给出提示。
func TestInlineHtmlAssetsCumulativeLimit(t *testing.T) {
	dir := t.TempDir()
	img := bytes.Repeat([]byte("x"), 1<<20) // 每张 1MB → base64 后约 1.33MB
	const n = 30                            // 全内联约 40MB,必须被 32MB 预算截住
	var html strings.Builder
	html.WriteString("<!doctype html><html><body>")
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("img%d.png", i)
		if err := os.WriteFile(filepath.Join(dir, name), img, 0o644); err != nil {
			t.Fatal(err)
		}
		html.WriteString(`<img src="` + name + `">`)
	}
	html.WriteString("</body></html>")

	out := inlineHtmlAssets(html.String(), dir, dir)

	inlined := strings.Count(out, "data:image/png;base64,")
	if inlined == 0 {
		t.Fatal("预算内至少应内联一部分图片")
	}
	if inlined >= n {
		t.Fatalf("累计上限未生效: %d 张图全部内联", inlined)
	}
	// 超出预算后的资源必须保留原引用(不能既保留引用又继续内联)
	if !strings.Contains(out, `src="img29.png"`) {
		t.Fatal("超限后的资源应保留原引用")
	}
	// 输出总量必须被预算截住,而不是把 n 张图全 base64 后拼进来
	if len(out) > inlineTotalMax+2<<20 {
		t.Fatalf("内联结果 %d 字节,超过累计上限 %d", len(out), inlineTotalMax)
	}
	// 必须给用户可读提示(降级不是页面坏了)
	if !strings.Contains(out, "预览提示") || !strings.Contains(out, "保留原引用") {
		t.Fatalf("超限后缺少可读提示: %s", out[:min(len(out), 200)])
	}
}
