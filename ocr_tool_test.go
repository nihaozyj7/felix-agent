package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 准备一套假的 OCR 运行文件(按 ocrKitFiles 期望的大小截断),用于测试启用/隐藏逻辑。
func writeFakeOCRKit(t *testing.T) {
	t.Helper()
	dir, err := ocrDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range ocrKitFiles {
		p := filepath.Join(dir, f.Name)
		fh, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := fh.Truncate(f.Size); err != nil {
			fh.Close()
			t.Fatal(err)
		}
		fh.Close()
	}
}

func TestOCRToolRegisteredAndDefaultDisabled(t *testing.T) {
	if findBuiltinTool("ocr") == nil {
		t.Fatal("缺少内置工具 ocr")
	}
	isolateAppData(t)
	a := newTestApp(t)

	// 默认配置:OCREnabled=false,模型清单里不出现 ocr
	cfg := defaultSettings()
	if cfg.OCREnabled {
		t.Fatal("OCR 应默认关闭")
	}
	writeAppConfig(t, a, "http://127.0.0.1:1", func(c *Settings) { c.OCREnabled = false })

	hasOCR := func() bool {
		for _, s := range a.ToolSchemas(nil, "m", false) {
			if fn, _ := s["function"].(map[string]any); fn["name"] == "ocr" {
				return true
			}
		}
		return false
	}
	if hasOCR() {
		t.Fatal("OCR 关闭时不应出现在工具 schema 中")
	}
	// 启用但未下载:仍不可见,直接调用要给出可操作报错
	writeAppConfig(t, a, "http://127.0.0.1:1", func(c *Settings) { c.OCREnabled = true })
	if hasOCR() {
		t.Fatal("OCR 启用但引擎/模型未下载时不应出现在工具 schema 中")
	}
	if _, err := a.ExecuteTool(context.Background(), "ocr", json.RawMessage(`{"path":"x.png"}`)); err == nil || !strings.Contains(err.Error(), "尚未下载") {
		t.Fatalf("未下载时调用应提示下载: %v", err)
	}
	// 下载齐全后:启用才可见且可调用到 handler(不存在的图片会报路径错误而不是未下载)
	writeFakeOCRKit(t)
	if !hasOCR() {
		t.Fatal("OCR 启用且引擎/模型齐全时应出现在工具 schema 中")
	}
	if _, err := a.ExecuteTool(context.Background(), "ocr", json.RawMessage(`{"path":"missing.png"}`)); err == nil || strings.Contains(err.Error(), "尚未下载") {
		t.Fatalf("已安装后应进入 OCR handler(缺图报文件错误): %v", err)
	}
	// 关闭后即使已安装也不可见
	writeAppConfig(t, a, "http://127.0.0.1:1", func(c *Settings) { c.OCREnabled = false })
	if hasOCR() {
		t.Fatal("关闭 OCR 后不应再出现在工具 schema 中")
	}
	if _, err := a.ExecuteTool(context.Background(), "ocr", json.RawMessage(`{"path":"missing.png"}`)); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("关闭时调用应提示未启用: %v", err)
	}
}

func TestOCRStatusAndInstalledCheck(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	st := a.OCRStatus()
	if st.Enabled || st.Installed || st.Downloading || st.Error != "" {
		t.Fatalf("初始状态不对: %+v", st)
	}
	if st.Dir == "" || !strings.HasSuffix(st.Dir, string(os.PathSeparator)+"ocr") {
		t.Fatalf("Dir 应为 %%AppData%%\\Felix\\ocr: %q", st.Dir)
	}
	writeAppConfig(t, a, "http://127.0.0.1:1", func(c *Settings) { c.OCREnabled = true })
	if st = a.OCRStatus(); !st.Enabled || st.Installed {
		t.Fatalf("启用后但未安装状态不对: %+v", st)
	}
	writeFakeOCRKit(t)
	if st = a.OCRStatus(); !st.Installed {
		t.Fatalf("写入完整文件后 Installed 应为 true: %+v", st)
	}
	// 缺一个文件或大小不对 → 未安装
	p := filepath.Join(st.Dir, "rec.onnx")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if st = a.OCRStatus(); st.Installed {
		t.Fatal("缺少 rec.onnx 时 Installed 应为 false")
	}
	if err := os.WriteFile(p, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st = a.OCRStatus(); st.Installed {
		t.Fatal("文件大小不符时 Installed 应为 false")
	}
}

// 构造一个内存 npm tarball(用于替换远端下载,不触网)。
func makeOCRTarball(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// downloadOCRKit 全流程:从(本地假服务器)两个 tarball 提取四个文件、校验哈希/大小、原子落盘。
func TestDownloadOCRKitSuccess(t *testing.T) {
	isolateAppData(t)
	contents := map[string][]byte{}
	for _, name := range []string{"onnxruntime.dll", "det.onnx", "rec.onnx", "dictionary.json"} {
		contents[name] = []byte("fake-" + name + "-content")
	}
	oldFiles := ocrKitFiles
	oldRuntime, oldModel := ocrRuntimeTarballURL, ocrModelTarballURL
	defer func() {
		ocrKitFiles = oldFiles
		ocrRuntimeTarballURL, ocrModelTarballURL = oldRuntime, oldModel
	}()
	newSpecs := make([]ocrKitFile, 0, len(contents))
	for _, name := range []string{"onnxruntime.dll", "det.onnx", "rec.onnx", "dictionary.json"} {
		sum := sha256.Sum256(contents[name])
		newSpecs = append(newSpecs, ocrKitFile{Name: name, Size: int64(len(contents[name])), SHA256: hex.EncodeToString(sum[:])})
	}
	ocrKitFiles = newSpecs

	runtimeTar := makeOCRTarball(t, map[string][]byte{
		"package/native/onnxruntime.dll": contents["onnxruntime.dll"],
		"package/native/unused.txt":      []byte("skip"),
	})
	modelTar := makeOCRTarball(t, map[string][]byte{
		"package/bundle/det/inference.onnx":  contents["det.onnx"],
		"package/bundle/rec/inference.onnx":  contents["rec.onnx"],
		"package/bundle/rec/dictionary.json": contents["dictionary.json"],
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runtime.tgz":
			_, _ = w.Write(runtimeTar)
		case "/model.tgz":
			_, _ = w.Write(modelTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ocrRuntimeTarballURL = srv.URL + "/runtime.tgz"
	ocrModelTarballURL = srv.URL + "/model.tgz"

	if err := downloadOCRKit(); err != nil {
		t.Fatalf("downloadOCRKit 失败: %v", err)
	}
	dir, _ := ocrDir()
	for name, want := range contents {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("缺少落盘文件 %s: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s 内容不符: got %q want %q", name, got, want)
		}
	}
	// 不应残留 .download 临时文件
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".download") {
			t.Fatalf("残留临时文件 %s", e.Name())
		}
	}
	if st := (&App{}).OCRStatus(); st.Downloading || st.Error != "" {
		// OCRStatus 只读状态;downloadOCRKit 直接调用不经过后台完成态,这里只确认文件齐全
		_ = st
	}
}

// 哈希不符:报错且不落盘、不残留临时文件。
func TestDownloadOCRKitHashMismatchCleansUp(t *testing.T) {
	isolateAppData(t)
	oldFiles := ocrKitFiles
	oldRuntime, oldModel := ocrRuntimeTarballURL, ocrModelTarballURL
	defer func() {
		ocrKitFiles = oldFiles
		ocrRuntimeTarballURL, ocrModelTarballURL = oldRuntime, oldModel
	}()
	ocrKitFiles = []ocrKitFile{
		{Name: "onnxruntime.dll", Size: int64(len("dll")), SHA256: strings.Repeat("0", 64)},
		{Name: "det.onnx", Size: 3, SHA256: strings.Repeat("0", 64)},
		{Name: "rec.onnx", Size: 3, SHA256: strings.Repeat("0", 64)},
		{Name: "dictionary.json", Size: 3, SHA256: strings.Repeat("0", 64)},
	}
	runtimeTar := makeOCRTarball(t, map[string][]byte{"package/native/onnxruntime.dll": []byte("dll")})
	modelTar := makeOCRTarball(t, map[string][]byte{
		"package/bundle/det/inference.onnx":  []byte("det"),
		"package/bundle/rec/inference.onnx":  []byte("rec"),
		"package/bundle/rec/dictionary.json": []byte("dic"),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runtime.tgz" {
			_, _ = w.Write(runtimeTar)
			return
		}
		_, _ = w.Write(modelTar)
	}))
	defer srv.Close()
	ocrRuntimeTarballURL = srv.URL + "/runtime.tgz"
	ocrModelTarballURL = srv.URL + "/model.tgz"

	err := downloadOCRKit()
	if err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("哈希不符应报错: %v", err)
	}
	dir, _ := ocrDir()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("失败后不应残留文件: %v", entries)
	}
}

func TestRunOCRToolMissingKit(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("ocr")
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"x.png"}`)); err == nil || !strings.Contains(err.Error(), "尚未下载") {
		t.Fatalf("未下载时 handler 应提示: %v", err)
	}
	if _, err := tool.Handler(ctx, json.RawMessage(`no-json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

// TestOCRRecognizeIntegration 真引擎集成验证(默认跳过;设置 FELIX_OCR_TEST_DIR
// 指向含 onnxruntime.dll/det.onnx/rec.onnx/dictionary.json 的目录后运行)。
func TestOCRRecognizeIntegration(t *testing.T) {
	src := os.Getenv("FELIX_OCR_TEST_DIR")
	if src == "" {
		t.Skip("未设置 FELIX_OCR_TEST_DIR,跳过真实模型集成测试")
	}
	isolateAppData(t)
	t.Cleanup(ocrEngineUnload)
	dir, err := ocrDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range ocrKitFiles {
		data, err := os.ReadFile(filepath.Join(src, f.Name))
		if err != nil {
			t.Fatalf("读取测试引擎文件 %s: %v", f.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, f.Name), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 生成一张带文字的白底 PNG(用系统字体画字;无字体/绘制失败则跳过)
	ws := t.TempDir()
	imgPath := filepath.Join(ws, "ocr.png")
	if err := drawOCRTestImage(imgPath); err != nil {
		t.Skipf("生成 OCR 测试图片失败(跳过集成验证): %v", err)
	}
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("ocr")
	out, err := tool.Handler(ctx, json.RawMessage(`{"path":"ocr.png"}`))
	if err != nil {
		t.Fatalf("OCR 识别失败: %v", err)
	}
	var res ocrToolResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("OCR 返回不是合法 JSON: %v\n%s", err, out)
	}
	if res.Width <= 0 || res.Height <= 0 {
		t.Fatalf("缺少图片尺寸: %+v", res)
	}
	if res.LineCount == 0 || len(res.Lines) == 0 {
		t.Fatalf("未识别到文字: %s", out)
	}
	for _, ln := range res.Lines {
		if len(ln.Quad) != 4 || ln.Box.Right <= ln.Box.Left || ln.Box.Bottom <= ln.Box.Top {
			t.Fatalf("坐标字段不完整: %+v", ln)
		}
	}
	t.Logf("OCR 识别结果: %s", out)
}

// drawOCRTestImage 生成一张白底黑字 PNG(依赖 Windows GDI+;失败交由调用方跳过)。
func drawOCRTestImage(path string) error {
	script := `Add-Type -AssemblyName System.Drawing
$bmp = New-Object System.Drawing.Bitmap 520, 160
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.Clear([System.Drawing.Color]::White)
$font = New-Object System.Drawing.Font('Arial', 36)
$g.DrawString('Hello OCR 12345', $font, [System.Drawing.Brushes]::Black, 20, 50)
$bmp.Save('` + strings.ReplaceAll(path, `'`, `''`) + `', [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose(); $bmp.Dispose()`
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	return cmd.Run()
}

// 保留导入给可能用到的测试辅助(图像解码已在别处注册)。
var (
	_ = image.Rect
	_ = color.Black
	_ = png.Encode
)
