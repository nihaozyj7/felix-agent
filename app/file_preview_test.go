package main

/*
 * ### 测试文件:工具读过的文件 → 气泡内查看入口
 *
 * 为什么需要它:`read` / `view_image` 的参数路径是相对工作区的,前端自己打不开,
 * 只能由宿主 PreviewConversationFile 解析 + 判定类型。这里锁住三类结论:
 *   - 相对路径按对话工作区解析,未登记工作区时明确报错(不懒创建);
 *   - 图片以魔数为准回本地图片 URL(localimage.go),文本给内容,其余降级成 other 交给默认程序;
 *   - 超出体积/不存在时不抛错,而是回一个前端能读的 Error/降级结果。
 */

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPreviewConversationFileResolvesRelative 校验相对路径按对话工作区解析。
func TestPreviewConversationFileResolvesRelative(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	ws := t.TempDir()
	if err := (&workspaceIndex{}).set("conv-1", ws); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(ws, "src", "a.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := a.PreviewConversationFile("conv-1", "src/a.go")
	if r.Error != "" {
		t.Fatalf("不应报错:%s", r.Error)
	}
	if r.Kind != "text" || r.Content != "package main\n" {
		t.Fatalf("应识别为文本并回内容: kind=%q content=%q", r.Kind, r.Content)
	}
	if r.Path != file || r.Title != "a.go" {
		t.Fatalf("路径/文件名不符: path=%q title=%q", r.Path, r.Title)
	}
}

// TestPreviewConversationFileImage 校验图片按魔数判定并回本地图片 URL(长边受上限约束)。
func TestPreviewConversationFileImage(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	ws := t.TempDir()
	if err := (&workspaceIndex{}).set("conv-1", ws); err != nil {
		t.Fatal(err)
	}
	// 扩展名故意写成 .txt:判定必须走魔数,不看后缀
	writeTestPNG(t, ws, "shot.txt", 2000, 1000)

	r := a.PreviewConversationFile("conv-1", "shot.txt")
	if r.Error != "" || r.Kind != "image" {
		t.Fatalf("应按魔数识别为图片: %+v", r)
	}
	mt, data := getLocalImage(t, localImages, r.URL)
	if mt != "image/png" {
		t.Fatalf("带透明通道的 PNG 应保持 PNG,实际 %s", mt)
	}
	w, h := imageDims(t, data)
	if w != imagePreviewMaxSide || h != imagePreviewMaxSide/2 {
		t.Fatalf("预览图应等比缩到 %d×%d,实际 %d×%d", imagePreviewMaxSide, imagePreviewMaxSide/2, w, h)
	}
}

// TestPreviewConversationFileOther 校验二进制文件降级成 other(前端改用默认程序打开)。
func TestPreviewConversationFileOther(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	path := filepath.Join(t.TempDir(), "blob.bin")
	if err := os.WriteFile(path, []byte{0x00, 0x01, 0x02, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.PreviewConversationFile("conv-x", path)
	if r.Error != "" || r.Kind != "other" {
		t.Fatalf("二进制文件应为 other: %+v", r)
	}
	if r.Path != path || r.Title != "blob.bin" {
		t.Fatalf("other 也要回绝对路径: %+v", r)
	}
}

// TestPreviewConversationFileErrors 校验失败路径都回可读 Error(不 panic、不静默)。
func TestPreviewConversationFileErrors(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	cases := []struct {
		name   string
		convId string
		path   string
		want   string
	}{
		{"空路径", "conv-1", "  ", "路径为空"},
		{"相对路径但没有工作区", "conv-none", "a.go", "工作区"},
		{"文件不存在", "conv-1", filepath.Join(t.TempDir(), "nope.txt"), "不存在"},
		{"目录", "conv-1", t.TempDir(), "目录"},
	}
	for _, c := range cases {
		r := a.PreviewConversationFile(c.convId, c.path)
		if !strings.Contains(r.Error, c.want) {
			t.Errorf("%s: Error = %q, want 含 %q", c.name, r.Error, c.want)
		}
	}
}

// TestPreviewConversationFileTruncates 校验超出 1MB 的文本只回 1MB 并标记截断。
func TestPreviewConversationFileTruncates(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	path := filepath.Join(t.TempDir(), "big.log")
	body := strings.Repeat("a", textPreviewMax+1024)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.PreviewConversationFile("conv-1", path)
	if r.Kind != "text" || !r.Truncated {
		t.Fatalf("超 1MB 文本应截断: kind=%q truncated=%v", r.Kind, r.Truncated)
	}
	if len(r.Content) != textPreviewMax {
		t.Fatalf("截断长度应为 %d,实际 %d", textPreviewMax, len(r.Content))
	}
}

// TestImagePreview 校验大图预览接口:有效图给本地图片 URL,坏路径给空串。
func TestImagePreview(t *testing.T) {
	app := &App{}
	path := writeTestPNG(t, t.TempDir(), "pic.png", 64, 32)
	u := app.ImagePreviewURL(path)
	if !strings.HasPrefix(u, localImagePrefix) {
		t.Fatalf("应回本地图片 URL(前缀 %s),实际 %q", localImagePrefix, u)
	}
	mt, data := getLocalImage(t, localImages, u)
	if mt != "image/png" {
		t.Fatalf("应回 PNG 字节,实际 MIME %q", mt)
	}
	if w, h := imageDims(t, data); w != 64 || h != 32 {
		t.Fatalf("图片尺寸应为 64×32,实际 %d×%d", w, h)
	}
	if got := app.ImagePreviewURL(filepath.Join(t.TempDir(), "nope.png")); got != "" {
		t.Fatalf("文件不存在应返回空串,实际 %q", got)
	}
	// 文本伪装成 .png(魔数认不出):同样返回空串,前端提示改用默认程序
	fake := filepath.Join(t.TempDir(), "fake.png")
	if err := os.WriteFile(fake, []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := app.ImagePreviewURL(fake); got != "" {
		t.Fatalf("伪 PNG 应返回空串,实际 %q", got)
	}
}

// TestConversationImageURL 校验正文里的本地图片路径按对话工作区解析并换成 URL。
func TestConversationImageURL(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)

	ws := t.TempDir()
	if err := (&workspaceIndex{}).set("conv-1", ws); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "frames"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestPNG(t, ws, "frames/t01.png", 64, 32)

	u := a.ConversationImageURL("conv-1", "frames/t01.png")
	if !strings.HasPrefix(u, localImagePrefix) {
		t.Fatalf("相对路径应解析成可显示 URL,实际 %q", u)
	}
	mt, data := getLocalImage(t, localImages, u)
	if mt != "image/png" {
		t.Fatalf("应回 PNG 字节,实际 MIME %q", mt)
	}
	if w, h := imageDims(t, data); w != 64 || h != 32 {
		t.Fatalf("图片尺寸应为 64×32,实际 %d×%d", w, h)
	}

	// 绝对路径同样可用
	abs := writeTestPNG(t, t.TempDir(), "abs.png", 16, 16)
	if got := a.ConversationImageURL("conv-1", abs); !strings.HasPrefix(got, localImagePrefix) {
		t.Fatalf("绝对路径应可用,实际 %q", got)
	}

	// 中文目录:Markdown 渲染会把非 ASCII 做 percent 编码(markdown-it 的 normalizeLink),
	// 宿主拿编码后的路径也要能找到文件(见 previewFilePath 的解码回退)
	cnDir := filepath.Join(ws, "截图", "2024-06")
	if err := os.MkdirAll(cnDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cnAbs := writeTestPNG(t, cnDir, "21_210753.png", 20, 10)
	encodedRel := "%E6%88%AA%E5%9B%BE/2024-06/21_210753.png"
	if un, err := url.PathUnescape(encodedRel); err != nil || un != "截图/2024-06/21_210753.png" {
		t.Fatalf("测试构造有误:%q %v", un, err)
	}
	for _, p := range []string{encodedRel, strings.ReplaceAll(cnAbs, "截图", "%E6%88%AA%E5%9B%BE")} {
		if got := a.ConversationImageURL("conv-1", p); !strings.HasPrefix(got, localImagePrefix) {
			t.Fatalf("percent 编码的中文路径应可用(%s),实际 %q", p, got)
		}
	}

	// 失败路径一律空串:不是图片 / 不存在 / 无工作区的相对路径
	for _, p := range []string{"frames/missing.png", "main.go"} {
		if got := a.ConversationImageURL("conv-1", p); got != "" {
			t.Fatalf("%s 不应给 URL,实际 %q", p, got)
		}
	}
	if got := a.ConversationImageURL("conv-none", "frames/t01.png"); got != "" {
		t.Fatalf("未登记工作区的相对路径应空串,实际 %q", got)
	}
}
