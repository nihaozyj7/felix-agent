package main

import (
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
		"./style.css": true,
		"game.js":     true,
		"../x.png":    true,
		"/root.css":   true,
		"http://a.b/c": false,
		"https://a.b": false,
		"data:image/png;base64,xx": false,
		"blob:abc": false,
		"#anchor": false,
		"//cdn/x.js": false,
	}
	for u, want := range cases {
		if got := isRelURL(u); got != want {
			t.Errorf("isRelURL(%q) = %v, want %v", u, got, want)
		}
	}
}
