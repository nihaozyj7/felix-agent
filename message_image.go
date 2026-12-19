package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"

	// 注册常见格式的解码器(与 vision_budget.go 一致;webp/bmp 无标准库解码器,按原样透传)
	_ "image/gif"
)

/* ================= 历史消息附图:气泡缩略图 =================
 *
 * 用户在输入区附加的图片只在本轮请求里以 vision content 进入模型上下文,历史消息
 * 里只保留「路径 + 文件名」(见前端 types.ts MessageImage)。气泡渲染时再按路径
 * 向宿主取一张缩略图 data URI:base64 若写进 conversation.json,uistate 会被整体
 * 读写,几十张图就能把状态文件撑到几十 MB。
 *
 * 这里的限额只为「看得清且够小」,与模型限额无关(那条链路见 vision_budget.go)。
 */

const (
	// thumbMaxSide 气泡缩略图长边上限(px)。展示区约 96px,CSS 还会再裁,
	// 320 已足够 2x 屏清晰,同时把 base64 体积压在几十 KB 量级。
	thumbMaxSide = 320
	// thumbJPEGQuality 无透明通道时用 JPEG 编码的质量(比 PNG 明显小)。
	thumbJPEGQuality = 82
	// thumbRawLimit 无法解码的格式(webp/bmp 等)原样返回时的字节上限;
	// 超过就放弃(前端显示文件名占位),避免把大文件塞进 webview。
	thumbRawLimit = 2 << 20
)

// ImageThumb 返回图片的缩略图 data URI(长边不超过 320px),供历史消息气泡展示附件。
// 读不到文件或体积过大时返回空字符串(前端显示文件名占位,不弹错误)。
func (a *App) ImageThumb(path string) string {
	uri, err := imageThumbDataURI(path)
	if err != nil {
		return ""
	}
	return uri
}

// imageThumbDataURI 用气泡缩略图的默认参数(长边 320px、质量 82)生成 data URI。
func imageThumbDataURI(path string) (string, error) {
	return thumbDataURI(path, thumbMaxSide, thumbJPEGQuality)
}

// thumbDataURI 读取图片并生成缩略图 data URI(长边不超过 maxSide):
//   - 长边已不超过 maxSide → 原样转 data URI,不重编码;
//   - 可解码且超尺寸 → 等比缩小:带透明通道用 PNG(图标/截图不该白底),否则 JPEG;
//   - 无标准库解码器(webp/bmp)→ 体积在 thumbRawLimit 内原样透传(WebView2 能显示);
//   - 魔数认不出(带 .png 后缀的文本等)→ 返回错误,前端回落成文件名占位。
func thumbDataURI(path string, maxSide, quality int) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("不是文件")
	}
	if info.Size() > maxImageBytes {
		return "", fmt.Errorf("图片超过 %d MB 上限", maxImageBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取失败:%v", err)
	}
	// 魔数认不出就不是图片(例如带 .png 后缀、实际是 PowerShell 写出的 UTF-16 文本):
	// 直接放弃,让前端回落成文件名占位,不要在气泡里塞一张破图。
	mt := sniffImageMime(data)
	if mt == "" {
		return "", fmt.Errorf("不是有效图片:%s", describeNonImage(data))
	}

	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil {
		// 认得出格式但无标准库解码器(WebP/BMP):WebView2 能显示,体积合规则原样透传
		if len(data) > thumbRawLimit {
			return "", fmt.Errorf("该格式无法生成缩略图且体积过大")
		}
		return encodeImageDataURI(mt, data), nil
	}
	// 像素总数上限:下面的 image.Decode 会按声明尺寸分配内存(见 maxImagePixels)。
	if err := checkImagePixels(cfg.Width, cfg.Height); err != nil {
		return "", err
	}
	longSide := cfg.Width
	if cfg.Height > longSide {
		longSide = cfg.Height
	}
	if longSide <= maxSide {
		return encodeImageDataURI(mt, data), nil
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		if len(data) > thumbRawLimit {
			return "", fmt.Errorf("该格式无法生成缩略图且体积过大")
		}
		return encodeImageDataURI(mt, data), nil
	}
	dw, dh := fitWithin(cfg.Width, cfg.Height, maxSide)
	scaled := resizeImage(img, dw, dh, false)

	var buf bytes.Buffer
	if hasAlphaChannel(img) {
		if err := png.Encode(&buf, scaled); err == nil && buf.Len() <= thumbRawLimit {
			return encodeImageDataURI("image/png", buf.Bytes()), nil
		}
	} else {
		buf.Reset()
		if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: quality}); err == nil && buf.Len() <= thumbRawLimit {
			return encodeImageDataURI("image/jpeg", buf.Bytes()), nil
		}
	}
	// 兜底:不缩放,原样返回(体积已知合规,否则上面已拦住)
	return encodeImageDataURI(mt, data), nil
}

// hasAlphaChannel 判断图片是否带透明通道(PNG 常见形态),用于选择缩略图编码格式。
func hasAlphaChannel(img image.Image) bool {
	switch img.(type) {
	case *image.NRGBA, *image.RGBA, *image.NRGBA64, *image.RGBA64:
		return true
	}
	return false
}
