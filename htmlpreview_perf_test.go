package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 内联相对资源的性能约束 =================
 *
 * 2026 年性能审查:0.34MB / 400 个 <img> 的页面,内联耗时 235ms,其中 185ms 全花在
 * resolveRel 的 filepath.EvalSymlinks 上(Windows 上逐级打开目录取真实路径,单次约
 * 0.45ms,400 个同目录资源就重复了 400 次)。目录级校验结果按目录缓存后整体降到 ~50ms。
 * 这里的用例锁住两件事:缓存不改变安全判定;性能不回退。
 */

// 目录校验缓存不能改变判定:先命中合法目录,也不能让随后越界的引用通过(反之亦然)。
func TestInlineResolverDirectoryCacheConsistency(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "sub", "a.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := newInlineResolver(ws, ws)
	cases := []struct {
		rel  string
		want bool
	}{
		{"sub/a.png", true},                                         // 正常相对引用
		{"../" + filepath.Base(outside) + "/secret.png", false},      // 越界(工作区外)
		{"sub/a.png", true},                                         // 命中缓存后仍为真
		{"sub/../sub/a.png", true},                                  // 归一化后仍在工作区内
		{"../" + filepath.Base(outside) + "/secret.png", false},      // 缓存不改变否定结论
		{"missing.png", false},                                      // 文件不存在
		{"sub", false},                                              // 目录不算资源
	}
	for _, c := range cases {
		_, got := res.resolve(c.rel)
		if got != c.want {
			t.Fatalf("resolver.resolve(%q) = %v, 期望 %v", c.rel, got, c.want)
		}
		// 与「每次新建解析上下文」的结果必须一致(缓存只影响速度)
		if _, want := resolveRel(ws, ws, c.rel); want != got {
			t.Fatalf("缓存版与逐次解析结论不一致: %q 缓存=%v 逐次=%v", c.rel, got, want)
		}
	}
}

// makeInlineFixture 造一个 0.3MB 左右、400 个 <img> + script/css 的页面。
func makeInlineFixture(tb testing.TB) (dir, html string) {
	tb.Helper()
	dir = tb.TempDir()
	img := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xcf\xc0\x00\x00\x00\x03\x00\x01\xff\xff\xff\x00\x00\x00\x00IEND\xaeB`\x82")
	for i := 0; i < 400; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("img%d.png", i)), img, 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte(strings.Repeat("console.log(1)\n", 500)), 0o644); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "style.css"), []byte(strings.Repeat("body { color: red; }\n", 500)), 0o644); err != nil {
		tb.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html><head>\n<link rel=\"stylesheet\" href=\"style.css\">\n</head><body>\n")
	for i := 0; i < 400; i++ {
		b.WriteString(fmt.Sprintf("<img src=\"img%d.png\" alt=\"x\">\n", i))
	}
	b.WriteString("<script src=\"app.js\"></script>\n")
	b.WriteString(strings.Repeat("<div class=\"x\">padding text for size</div>\n", 8000))
	b.WriteString("</body></html>")
	return dir, b.String()
}

// BenchmarkInlineHtmlAssets 锁住内联性能(修复前约 235ms/op,修复后约 50ms/op)。
func BenchmarkInlineHtmlAssets(b *testing.B) {
	dir, html := makeInlineFixture(b)
	b.SetBytes(int64(len(html)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if out := inlineHtmlAssets(html, dir, dir); !strings.Contains(out, "data:image/png;base64,") {
			b.Fatal("内联结果异常")
		}
	}
}
