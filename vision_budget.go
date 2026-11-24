package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"

	// 注册常见格式的解码器(PNG/JPEG/GIF 首帧);webp/bmp 无标准库解码器:
	// webp 上游直接接受,原样透传;bmp 上游不认,报错并提示转换
	_ "image/gif"
)

/* ================= view_image 限额:缩放与体积控制 =================
 *
 * 模型可能连续调用 view_image 看多张图(实测有过 ffmpeg 抽 21 帧的先例),
 * 原图直接 base64 塞进上下文会迅速撑爆预算或让服务端 400。这里统一在
 * 「图进上下文之前」做两道闸:
 *   1) 长边超过 maxViewImageSide 就等比缩小,编码时尽量保留原格式;
 *   2) 处理完仍超过 maxViewImageBytes 则拒绝,提示模型先裁剪/缩小。
 * 张数上限由引擎侧 agent.MaxAttachedImages 控制(见 agent/toolcontext.go)。
 *
 * 关于格式:不对图片做无差别格式转换。用户传 PNG 往往就是要那点信息(截图、
 * 透明背景、精确像素、文字边缘),强转 JPEG 会丢 alpha 并产生色带,所以只在
 * 「原格式怎么压都进不了体积限额」时才降级为 JPEG。
 */

const (
	// maxViewImageSide 送入视觉通道的长边上限。主流多模态模型的高细节档位约
	// 1568px,超过这个尺寸只是白烧 token(有些服务端还会直接拒绝)。
	maxViewImageSide = 1568
	// maxViewImageBytes 处理后的单张字节上限(约 4MB,base64 编码后约 5.4MB)。
	maxViewImageBytes = 4 << 20
	// maxViewImagePixels 解码前的像素数上限:防止超大尺寸图片在解码阶段吃掉几百 MB 内存。
	// 32MP 解码后按 RGBA 约 128MB(最坏情况),既能接受常见手机高像素照片,
	// 又不会因为一张 8000 万像素(约 320MB)的图让进程内存抖一下。
	maxViewImagePixels = 32 << 20
	// viewImageJPEGQuality 降级为 JPEG 时的质量(仍超限时降到 viewImageJPEGQualityLow)。
	viewImageJPEGQuality    = 85
	viewImageJPEGQualityLow = 70
	// pngRetryScalePercent PNG 首次编码超体积限额后,再按此百分比缩小长边重试一次;
	// 仍超限才降级 JPEG。高噪点大截图的体积通常随像素数平方级下降,这一步大多足够。
	pngRetryScalePercent = 60
)

// preparedImage 读取并限额处理后的图片。
type preparedImage struct {
	DataURI   string // data URI(base64),可直接作为 image_url part
	Mime      string // 处理后实际使用的 MIME(可能与源文件不同,见 Converted)
	Width     int    // 处理后的像素宽
	Height    int    // 处理后的像素高
	SrcW      int    // 原图像素宽(0 表示无法解码、按原样透传)
	SrcH      int    // 原图像素高
	Scaled    bool   // 是否经过缩放/重编码
	Converted bool   // 原格式压不进体积限额,已降级为 JPEG
	// TranscodedFrom 原格式标签(GIF 等):非空表示上游不接受该格式、已转码,
	// 用于在 Note() 里向模型说明「你看到的是转码后的图」。
	TranscodedFrom string
}

// Note 返回给模型看的处理说明(空字符串 = 原样读取)。
func (p preparedImage) Note() string {
	if p.TranscodedFrom != "" {
		extra := ""
		if p.Scaled {
			extra = fmt.Sprintf(",并已从 %d×%d 缩小到 %d×%d", p.SrcW, p.SrcH, p.Width, p.Height)
		}
		return fmt.Sprintf("%s 已转为 %s(视觉通道只接受 PNG/JPEG/WebP,且 GIF 只取第一帧)%s",
			p.TranscodedFrom, imageFormatLabel(p.Mime), extra)
	}
	if !p.Scaled {
		return ""
	}
	s := fmt.Sprintf("已从 %d×%d 缩小到 %d×%d", p.SrcW, p.SrcH, p.Width, p.Height)
	if p.Converted {
		s += "(原格式体积超出上限,已转为 JPEG,透明区域合成白底)"
	} else {
		s += "(" + imageFormatLabel(p.Mime) + " 原格式保留)"
	}
	return s
}

// imageFormatLabel 把 MIME 转成给模型看的短格式名。
func imageFormatLabel(mimeType string) string {
	switch mimeType {
	case "image/png":
		return "PNG"
	case "image/jpeg":
		return "JPEG"
	case "image/gif":
		return "GIF"
	case "image/webp":
		return "WebP"
	case "image/bmp":
		return "BMP"
	}
	return mimeType
}

// preferLossless 该格式缩放后是否优先用 PNG 编码:PNG/GIF 常带透明或精确像素
// (截图、图标、图表),转 JPEG 会丢 alpha 并引入色带,因此只有压不进限额时才降级。
func preferLossless(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/gif", "image/webp":
		return true
	}
	return false
}

// describeNonImage 生成「这个文件为什么不能当图片用」的可读说明。
//
// 只取开头几个字节做判断,绝不把文件内容塞进上下文;文案要给出可执行的下一步,
// 因为这条错误会原样回到模型手里,含糊的报错会让它反复重试同一张坏图。
func describeNonImage(data []byte) string {
	head := data
	if len(head) > 8 {
		head = head[:8]
	}
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		return fmt.Sprintf("文件不是有效图片:开头字节 % X 是 UTF-16 文本的标记(BOM),内容是文本而不是图片。"+
			"常见原因是用 Windows PowerShell 5.1 的 `>` 重定向保存二进制输出(它按 UTF-16 文本写出)。"+
			"PowerShell 的 `>`/`Out-File` 是文本重定向,任何版本都不适合保存二进制:请改用 `cmd /c adb exec-out screencap -p > x.png`(按原始字节写)或让程序自己写出文件,再重新查看", head)
	}
	return fmt.Sprintf("文件不是有效图片:开头字节 % X 不属于 PNG/JPEG/GIF/WebP/BMP 任何一种格式", head)
}

// prepareViewImage 读取图片并按限额处理:
//   - 尺寸与体积都合规 → 原样透传,不重编码;
//   - 尺寸超限或体积超限 → 等比缩小,优先保持原格式(PNG 仍为 PNG);
//   - 原格式压不进体积上限 → 才降级为 JPEG;
//   - GIF → 一律转 PNG(上游只接受 PNG/JPEG/WebP,且只取第一帧);
//   - 没有标准库解码器只有 WebP(上游能直接接收)→ 体积合规则原样透传;
//   - 魔数认不出(带 .png 后缀的文本等)、或上游不认的格式(BMP)→ 明确报错,不透传。
func prepareViewImage(path string) (preparedImage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return preparedImage{}, fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return preparedImage{}, fmt.Errorf("不是文件")
	}
	if info.Size() > maxImageBytes {
		return preparedImage{}, fmt.Errorf("图片超过 %d MB 上限", maxImageBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return preparedImage{}, fmt.Errorf("读取失败:%v", err)
	}
	// 扩展名不可信:PowerShell 用 `>` 重定向会把文本写成 .png(见 sniffImageMime),
	// 这里必须先按魔数确认真是图片,不能猜不出也照样往上游送。
	mt := sniffImageMime(data)
	if mt == "" {
		return preparedImage{}, fmt.Errorf("%s", describeNonImage(data))
	}

	// 先用 DecodeConfig 拿尺寸(不全解码),据此决定是否值得解码大图
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil {
		// 认得出格式但没有标准库解码器:WebP 上游能直接接收,体积合规则原样透传
		if mt == "image/webp" {
			if len(data) > maxViewImageBytes {
				return preparedImage{}, fmt.Errorf("WebP 图片体积 %d KB 超过单张 %d MB 上限,且本机无法自动缩放,请先转换为 PNG 或 JPEG",
					len(data)>>10, maxViewImageBytes>>20)
			}
			return preparedImage{DataURI: encodeImageDataURI(mt, data), Mime: mt}, nil
		}
		// BMP 等:视觉通道只接受 PNG/JPEG/WebP,原样透传只会换来上游 400
		return preparedImage{}, fmt.Errorf("图片格式 %s 不被视觉通道接受(只支持 PNG/JPEG/WebP),请先转换为 PNG 或 JPEG",
			imageFormatLabel(mt))
	}
	if cfg.Width*cfg.Height > maxViewImagePixels {
		return preparedImage{}, fmt.Errorf("图片尺寸 %d×%d 过大(超过 %d 万像素),请先缩小后再查看",
			cfg.Width, cfg.Height, maxViewImagePixels/10000)
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return preparedImage{}, fmt.Errorf("解码失败:%v", err)
	}
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return preparedImage{}, fmt.Errorf("图片尺寸无效")
	}

	longSide := sw
	if sh > longSide {
		longSide = sh
	}
	// GIF 一律转 PNG:上游视觉通道只接受 PNG/JPEG/WebP,GIF 原样透传只会换来
	// "http 400 unsupported image"(历史 8 次)。GIF 有标准库解码器,而我们本来也只取
	// 第一帧(多帧动图已在 view_image 入口按 isAnimatedGIF 拦截并引导 view_video),
	// 所以转 PNG 不丢信息(无损、保留透明),与「不无差别转码」的原则不冲突。
	if mt == "image/gif" {
		dw, dh := sw, sh
		if longSide > maxViewImageSide {
			dw, dh = fitWithin(sw, sh, maxViewImageSide)
		}
		enc, err := encodeScaledImage(img, true, dw, dh)
		if err != nil {
			return preparedImage{}, err
		}
		return preparedImage{
			DataURI:        encodeImageDataURI(enc.Mime, enc.Data),
			Mime:           enc.Mime,
			Width:          enc.Width,
			Height:         enc.Height,
			SrcW:           sw,
			SrcH:           sh,
			Scaled:         dw != sw || dh != sh,
			Converted:      enc.Converted,
			TranscodedFrom: "GIF",
		}, nil
	}
	if longSide <= maxViewImageSide && len(data) <= maxViewImageBytes {
		return preparedImage{DataURI: encodeImageDataURI(mt, data), Mime: mt, Width: sw, Height: sh, SrcW: sw, SrcH: sh}, nil
	}

	// 尺寸或体积超限:等比缩小,并尽量沿用原格式
	dw, dh := sw, sh
	if longSide > maxViewImageSide {
		dw, dh = fitWithin(sw, sh, maxViewImageSide)
	}
	enc, err := encodeScaledImage(img, preferLossless(mt), dw, dh)
	if err != nil {
		return preparedImage{}, err
	}
	return preparedImage{
		DataURI:   encodeImageDataURI(enc.Mime, enc.Data),
		Mime:      enc.Mime,
		Width:     enc.Width,
		Height:    enc.Height,
		SrcW:      sw,
		SrcH:      sh,
		Scaled:    true,
		Converted: enc.Converted,
	}, nil
}

// encodedImage 缩放后的编码结果。
type encodedImage struct {
	Data      []byte
	Mime      string
	Width     int
	Height    int
	Converted bool // 原格式压不进限额,已降级为 JPEG
}

// encodeScaledImage 把 img 缩放到 dw×dh 后编码,尽量保持原格式:
//   - keepLossless → 先 PNG(保真且保留透明);PNG 超限则再按 60% 长边重试一次;
//   - 仍超限(大尺寸照片类)→ 才降级 JPEG(质量 85,必要时 70,透明合成白底);
//   - 非 keepLossless(JPEG 源)→ 直接按质量 85/70 编码。
func encodeScaledImage(img image.Image, keepLossless bool, dw, dh int) (encodedImage, error) {
	if keepLossless {
		if data, ok := encodePNGWithin(resizeImage(img, dw, dh, false)); ok {
			return encodedImage{Data: data, Mime: "image/png", Width: dw, Height: dh}, nil
		}
		longSide := dw
		if dh > longSide {
			longSide = dh
		}
		lw, lh := fitWithin(dw, dh, longSide*pngRetryScalePercent/100)
		if lw != dw || lh != dh {
			if data, ok := encodePNGWithin(resizeImage(img, lw, lh, false)); ok {
				return encodedImage{Data: data, Mime: "image/png", Width: lw, Height: lh}, nil
			}
		}
		if data, ok := encodeJPEGWithin(resizeImage(img, dw, dh, true)); ok {
			return encodedImage{Data: data, Mime: "image/jpeg", Width: dw, Height: dh, Converted: true}, nil
		}
		return encodedImage{}, fmt.Errorf("图片压缩后仍超过 %d MB 上限,请先裁剪或缩小后再查看", maxViewImageBytes>>20)
	}
	if data, ok := encodeJPEGWithin(resizeImage(img, dw, dh, true)); ok {
		return encodedImage{Data: data, Mime: "image/jpeg", Width: dw, Height: dh}, nil
	}
	return encodedImage{}, fmt.Errorf("图片压缩后仍超过 %d MB 上限,请先裁剪或缩小后再查看", maxViewImageBytes>>20)
}

// fitWithin 等比计算长边不超过 limit 的目标尺寸(至少 1 像素)。
func fitWithin(w, h, limit int) (int, int) {
	longSide := w
	if h > longSide {
		longSide = h
	}
	if longSide <= limit {
		return w, h
	}
	dw := w * limit / longSide
	dh := h * limit / longSide
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	return dw, dh
}

// encodePNGWithin PNG 编码一次,结果不超过上限才返回 true(PNG 无法调质量,只能靠尺寸控制)。
func encodePNGWithin(img image.Image) ([]byte, bool) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, false
	}
	if buf.Len() <= maxViewImageBytes {
		return buf.Bytes(), true
	}
	return nil, false
}

// encodeJPEGWithin 依次用质量 85 / 70 编码,返回第一个不超过上限的结果。
func encodeJPEGWithin(img image.Image) ([]byte, bool) {
	for _, q := range []int{viewImageJPEGQuality, viewImageJPEGQualityLow} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, false
		}
		if buf.Len() <= maxViewImageBytes {
			return buf.Bytes(), true
		}
	}
	return nil, false
}

// resizeImage 把 src 双线性缩放到 dw×dh。flatten 为 true 时把透明像素合成到白底
// (JPEG 无 alpha 通道,不做合成会变黑);为 false 时原样保留 alpha(PNG 用)。
func resizeImage(src image.Image, dw, dh int, flatten bool) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		// 目标像素中心映射回源坐标(半像素对齐,避免整体偏移)
		fy := (float64(y)+0.5)*float64(sh)/float64(dh) - 0.5
		if fy < 0 {
			fy = 0
		}
		y0 := int(fy)
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		dy := fy - float64(y0)
		for x := 0; x < dw; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(dw) - 0.5
			if fx < 0 {
				fx = 0
			}
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			dx := fx - float64(x0)

			r00, g00, b00, a00 := sampleNRGBA(src, sb.Min.X+x0, sb.Min.Y+y0)
			r10, g10, b10, a10 := sampleNRGBA(src, sb.Min.X+x1, sb.Min.Y+y0)
			r01, g01, b01, a01 := sampleNRGBA(src, sb.Min.X+x0, sb.Min.Y+y1)
			r11, g11, b11, a11 := sampleNRGBA(src, sb.Min.X+x1, sb.Min.Y+y1)

			// 先横向插值再纵向插值
			rt := lerp(lerp(r00, r10, dx), lerp(r01, r11, dx), dy)
			gt := lerp(lerp(g00, g10, dx), lerp(g01, g11, dx), dy)
			bt := lerp(lerp(b00, b10, dx), lerp(b01, b11, dx), dy)
			at := lerp(lerp(a00, a10, dx), lerp(a01, a11, dx), dy)
			if flatten {
				af := at / 255
				rt = rt*af + 255*(1-af)
				gt = gt*af + 255*(1-af)
				bt = bt*af + 255*(1-af)
				at = 255
			}
			dst.SetNRGBA(x, y, color.NRGBA{R: clamp8(rt), G: clamp8(gt), B: clamp8(bt), A: clamp8(at)})
		}
	}
	return dst
}

// sampleNRGBA 取源像素的非预乘 RGBA 分量(0~255),便于插值后统一合成。
func sampleNRGBA(src image.Image, x, y int) (float64, float64, float64, float64) {
	c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
	return float64(c.R), float64(c.G), float64(c.B), float64(c.A)
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func clamp8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// encodeImageDataURI 把图片字节拼成 data URI(base64)。
func encodeImageDataURI(mimeType string, data []byte) string {
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
}
