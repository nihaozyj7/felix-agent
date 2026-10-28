package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"

	// 注册常见格式的解码器(PNG/JPEG/GIF 首帧);webp/bmp 无标准库解码器,按原样透传
	_ "image/gif"
	_ "image/png"
)

/* ================= view_image 限额:缩放与体积控制 =================
 *
 * 模型可能连续调用 view_image 看多张图(实测有过 ffmpeg 抽 21 帧的先例),
 * 原图直接 base64 塞进上下文会迅速撑爆预算或让服务端 400。这里统一在
 * 「图进上下文之前」做两道闸:
 *   1) 长边超过 maxViewImageSide 就等比缩小,并转成 JPEG(质量 85,必要时降到 70);
 *   2) 处理完仍超过 maxViewImageBytes 则拒绝,提示模型先转换格式/裁剪。
 * 张数上限由引擎侧 agent.MaxAttachedImages 控制(见 agent/toolcontext.go)。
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
	// viewImageJPEGQuality 缩放后重新编码的 JPEG 质量(仍超限时降到 viewImageJPEGQualityLow)。
	viewImageJPEGQuality    = 85
	viewImageJPEGQualityLow = 70
)

// preparedImage view_image 读取并限额处理后的图片。
type preparedImage struct {
	DataURI string // data URI(base64),可直接作为 image_url part
	Width   int    // 处理后的像素宽
	Height  int    // 处理后的像素高
	SrcW    int    // 原图像素宽(0 表示无法解码、按原样透传)
	SrcH    int    // 原图像素高
	Scaled  bool   // 是否经过缩放/重编码
}

// Note 返回给模型看的处理说明(空字符串 = 原样读取)。
func (p preparedImage) Note() string {
	if !p.Scaled {
		return ""
	}
	return fmt.Sprintf("已从 %d×%d 缩小到 %d×%d 并转为 JPEG", p.SrcW, p.SrcH, p.Width, p.Height)
}

// prepareViewImage 读取图片并按限额处理:
//   - 尺寸超限 → 等比缩小 + 转 JPEG;
//   - 尺寸合规但体积超限(高噪点 PNG 等)→ 只转 JPEG;
//   - 无标准库解码器(webp/bmp 等)→ 体积合规则原样透传,超限则报错要求转换格式。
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
	mt := imageMimeType(path, data)

	// 先用 DecodeConfig 拿尺寸(不全解码),据此决定是否值得解码大图
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil {
		// 无标准库解码器:体积合规则原样透传
		if len(data) > maxViewImageBytes {
			return preparedImage{}, fmt.Errorf("图片体积 %d KB 超过单张 %d MB 上限,且该格式无法自动缩放(支持 PNG/JPEG/GIF),请先转换为 PNG 或 JPEG",
				len(data)>>10, maxViewImageBytes>>20)
		}
		return preparedImage{DataURI: encodeImageDataURI(mt, data)}, nil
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
	if longSide <= maxViewImageSide && len(data) <= maxViewImageBytes {
		return preparedImage{DataURI: encodeImageDataURI(mt, data), Width: sw, Height: sh, SrcW: sw, SrcH: sh}, nil
	}

	// 需要缩放和/或压缩体积:等比缩放后转 JPEG(JPEG 不支持透明,统一合成到白底)
	dw, dh := sw, sh
	if longSide > maxViewImageSide {
		dw, dh = fitWithin(sw, sh, maxViewImageSide)
	}
	rgba := resizeImage(img, dw, dh)
	out, ok := encodeJPEGWithin(rgba)
	if !ok {
		return preparedImage{}, fmt.Errorf("图片压缩后仍超过 %d MB 上限,请先裁剪或缩小后再查看", maxViewImageBytes>>20)
	}
	return preparedImage{
		DataURI: encodeImageDataURI("image/jpeg", out),
		Width:   dw, Height: dh, SrcW: sw, SrcH: sh,
		Scaled: dw != sw || dh != sh || len(data) > maxViewImageBytes,
	}, nil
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

// resizeImage 把 src 双线性缩放到 dw×dh,并把透明像素合成到白底(JPEG 无 alpha 通道)。
func resizeImage(src image.Image, dw, dh int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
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

			r00, g00, b00 := whiteBaseRGB(src, sb.Min.X+x0, sb.Min.Y+y0)
			r10, g10, b10 := whiteBaseRGB(src, sb.Min.X+x1, sb.Min.Y+y0)
			r01, g01, b01 := whiteBaseRGB(src, sb.Min.X+x0, sb.Min.Y+y1)
			r11, g11, b11 := whiteBaseRGB(src, sb.Min.X+x1, sb.Min.Y+y1)

			// 先横向插值再纵向插值
			rt := lerp(lerp(r00, r10, dx), lerp(r01, r11, dx), dy)
			gt := lerp(lerp(g00, g10, dx), lerp(g01, g11, dx), dy)
			bt := lerp(lerp(b00, b10, dx), lerp(b01, b11, dx), dy)
			dst.SetRGBA(x, y, color.RGBA{R: clamp8(rt), G: clamp8(gt), B: clamp8(bt), A: 255})
		}
	}
	return dst
}

// whiteBaseRGB 取源像素并合成到白底,返回 0~255 范围的 RGB。
func whiteBaseRGB(src image.Image, x, y int) (float64, float64, float64) {
	c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
	a := float64(c.A) / 255
	r := float64(c.R)*a + 255*(1-a)
	g := float64(c.G)*a + 255*(1-a)
	b := float64(c.B)*a + 255*(1-a)
	return r, g, b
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
