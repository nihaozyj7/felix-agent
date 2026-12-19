package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"io"
	"os"
	"path/filepath"

	// 常见图片格式解码器(PNG/JPEG/GIF 首帧);与 view_image 同源。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

/* ================= 内置工具 ocr:图片文字识别(返回文本 + 坐标) =================
 *
 * 默认关闭(设置 OCREnabled=false),且软件不打包推理引擎与模型:
 * 首次启用时由 ocr_install.go 按需下载 onnxruntime.dll 与 PP-OCRv6 Tiny 模型到
 * %AppData%\Felix\ocr\;未安装时该工具不出现在模型的工具清单里。
 *
 * 返回结果是一个 JSON:
 *   {"width":W,"height":H,"line_count":N,"text":"...","lines":[
 *     {"text":"...","score":0.98,"box":{"left":..,"top":..,"right":..,"bottom":..},
 *      "quad":[[x0,y0],[x1,y1],[x2,y2],[x3,y3]]}
 *   ]}
 * 坐标均为原图像素(左上为原点),quad 顺序 左上→右上→右下→左下。
 */

type ocrBox struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

type ocrLine struct {
	Text  string   `json:"text"`
	Score float64  `json:"score"`
	Box   ocrBox   `json:"box"`
	Quad  [][2]int `json:"quad"`
}

type ocrRawResult struct {
	Width  int       `json:"width"`
	Height int       `json:"height"`
	Lines  []ocrLine `json:"lines"`
}

type ocrToolResult struct {
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	LineCount int       `json:"line_count"`
	Text      string    `json:"text"`
	Lines     []ocrLine `json:"lines"`
}

func init() {
	registerTool(&Tool{
		Name:     "ocr",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "要识别的图片路径(相对工作区或绝对路径;支持 PNG/JPEG/GIF)" }
			},
			"required": ["path"]
		}`),
		Handler: runOCRTool,
	})
}

func runOCRTool(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	dir, derr := ocrDir()
	if derr != nil || !ocrInstalledIn(dir) {
		return "", fmt.Errorf("OCR 引擎与模型尚未下载:请在「设置 → 工具」中启用 OCR 并下载推理引擎与模型")
	}
	full, err := resolveInWorkspace(ctx, p.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s 是目录,不是图片", p.Path)
	}
	if info.Size() > maxImageBytes {
		return "", fmt.Errorf("图片超过 %d MB 上限", maxImageBytes>>20)
	}
	f, err := os.Open(full)
	if err != nil {
		return "", err
	}
	// 解码前先按文件头声明的尺寸判像素上限:image.Decode 会按声明尺寸直接分配内存,
	// 伪造的巨型头能让整进程 OOM 退出(见 checkImagePixels)。
	cfg, _, cfgErr := image.DecodeConfig(f)
	if cfgErr != nil {
		_ = f.Close()
		return "", fmt.Errorf("%s 无法解码为图片(支持 PNG/JPEG/GIF):%v", p.Path, cfgErr)
	}
	if err := checkImagePixels(cfg.Width, cfg.Height); err != nil {
		_ = f.Close()
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return "", err
	}
	img, _, decErr := image.Decode(f)
	_ = f.Close()
	if decErr != nil {
		return "", fmt.Errorf("%s 无法解码为图片(支持 PNG/JPEG/GIF):%v", p.Path, decErr)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", fmt.Errorf("图片尺寸无效")
	}
	// 转成引擎要求的 ARGB32(内存字节序 B,G,R,A),再交给 C++ 推理。
	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(nrgba, nrgba.Bounds(), img, b.Min, draw.Src)
	pix := make([]uint32, w*h)
	for i := 0; i < w*h; i++ {
		r, g, bl, a := nrgba.Pix[i*4], nrgba.Pix[i*4+1], nrgba.Pix[i*4+2], nrgba.Pix[i*4+3]
		pix[i] = uint32(bl) | uint32(g)<<8 | uint32(r)<<16 | uint32(a)<<24
	}

	ocrEngineMu.Lock()
	loadErr := ocrEngineLoad(filepath.Clean(dir))
	var rawJSON string
	var recErr error
	if loadErr == nil {
		rawJSON, recErr = ocrEngineRecognize(pix, w, h)
	}
	ocrEngineMu.Unlock()
	if loadErr != nil {
		return "", fmt.Errorf("OCR 引擎加载失败: %v(可在「设置 → 工具」中重新下载 OCR 引擎与模型)", loadErr)
	}
	if recErr != nil {
		return "", recErr
	}
	var raw ocrRawResult
	if err := json.Unmarshal([]byte(rawJSON), &raw); err != nil {
		return "", fmt.Errorf("OCR 结果解析失败: %v", err)
	}
	out := ocrToolResult{Width: w, Height: h, Lines: raw.Lines}
	if out.Lines == nil {
		out.Lines = []ocrLine{}
	}
	out.LineCount = len(out.Lines)
	parts := make([]string, 0, len(out.Lines))
	for _, ln := range out.Lines {
		parts = append(parts, ln.Text)
	}
	if len(parts) > 0 {
		out.Text = joinLines(parts)
	}
	res, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(res), nil
}

// joinLines 把识别行按换行拼成整段文本(保持识别顺序:上到下、左到右)。
func joinLines(lines []string) string {
	n := 0
	for _, s := range lines {
		n += len(s) + 1
	}
	buf := make([]byte, 0, n)
	for i, s := range lines {
		if i > 0 {
			buf = append(buf, '\n')
		}
		buf = append(buf, s...)
	}
	return string(buf)
}
