package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"strconv"
	"strings"

	// 注册常见格式的解码器(PNG/JPEG/GIF 首帧);webp/bmp 无标准库解码器:
	// webp 上游直接接受,原样透传;bmp 上游不认,报错并提示转换
	_ "image/gif"
)

/* ================= view_image 图片准备:原图透传 + 可选网格参考线 =================
 *
 * 不做自动裁切/缩放/体积压缩:原图直接编码成 data URI 交给视觉通道,
 * 模型看到的就是真实像素(需要缩小或裁剪时由调用方自己决定)。
 * 仍保留两道与缩放无关的闸:
 *   - 文件不是有效图片(魔数校验,防 UTF-16 文本冒充 png)→ 明确报错;
 *   - 上游不认的格式(GIF 转 PNG 首帧;WebP 原样透传;BMP 无解码器 → 报错提示转换)。
 *
 * 可选网格:调用方传 grid 参数(像素间距,如 100;或 {step,labels} / true)时,
 * 在发送前把带坐标刻度的参考线画到图上,便于模型按坐标定位目标。
 * 张数上限仍由引擎侧 agent.MaxAttachedImages 控制(见 agent/toolcontext.go)。
 */

// defaultViewGridStep 网格开启但没给间距时的默认像素间距。
const defaultViewGridStep = 100

// preparedImage 读取并准备好的图片。
type preparedImage struct {
	DataURI   string // data URI(base64),可直接作为 image_url part
	Mime      string // 实际使用的 MIME(可能与源文件不同,见 TranscodedFrom)
	Width     int    // 图片像素宽
	Height    int    // 图片像素高
	SrcW      int    // 原图像素宽(0 表示无法解码、按原样透传)
	SrcH      int    // 原图像素高
	Scaled    bool   // 保留字段:不再自动缩放,恒为 false
	Converted bool   // 保留字段:不再因体积转码,恒为 false
	// TranscodedFrom 原格式标签(GIF):非空表示上游不接受该格式、已转码,
	// 用于在 Note() 里向模型说明「你看到的是转码后的图」。
	TranscodedFrom string
	// GridStep > 0 表示已叠加间距为 GridStep 像素的网格参考线。
	GridStep   int
	GridLabels bool
}

// Note 返回给模型看的处理说明(空字符串 = 原样读取)。
func (p preparedImage) Note() string {
	var parts []string
	if p.TranscodedFrom != "" {
		parts = append(parts, fmt.Sprintf("%s 已转为 %s(视觉通道只接受 PNG/JPEG/WebP,且 GIF 只取第一帧)",
			p.TranscodedFrom, imageFormatLabel(p.Mime)))
	}
	if p.GridStep > 0 {
		parts = append(parts, fmt.Sprintf("已叠加网格参考线:间距 %dpx,坐标即原图像素", p.GridStep))
	}
	return strings.Join(parts, ";")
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

// viewGridSpec 网格参考线参数。
type viewGridSpec struct {
	Enabled bool
	Step    int  // 像素间距(>0)
	Labels  bool // 是否在网格线上标注坐标刻度
}

// parseViewGridArgument 解析 view_image 的可选 grid 参数:
//   - 缺省 / null / false → 不加网格
//   - 数字(>0)          → 间距为 N 像素,带坐标标签
//   - true               → 默认间距 100 像素,带坐标标签
//   - {step, labels}     → 自定义间距与是否标注坐标
func parseViewGridArgument(raw json.RawMessage) (viewGridSpec, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return viewGridSpec{}, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		if !b {
			return viewGridSpec{}, nil
		}
		return viewGridSpec{Enabled: true, Step: defaultViewGridStep, Labels: true}, nil
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err == nil {
		step := int(n)
		if step <= 0 {
			return viewGridSpec{}, fmt.Errorf("grid 间距必须是大于 0 的像素数,收到 %v", n)
		}
		return viewGridSpec{Enabled: true, Step: step, Labels: true}, nil
	}
	var obj struct {
		Step   *float64 `json:"step"`
		Labels *bool    `json:"labels"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return viewGridSpec{}, fmt.Errorf("grid 参数应为像素间距数字,或 {step, labels} 对象")
	}
	step := defaultViewGridStep
	if obj.Step != nil {
		step = int(*obj.Step)
		if step <= 0 {
			return viewGridSpec{}, fmt.Errorf("grid.step 必须是大于 0 的像素数,收到 %v", *obj.Step)
		}
	}
	labels := true
	if obj.Labels != nil {
		labels = *obj.Labels
	}
	return viewGridSpec{Enabled: true, Step: step, Labels: labels}, nil
}

// prepareViewImage 读取图片并按原样准备(不加网格)。
func prepareViewImage(path string) (preparedImage, error) {
	return prepareViewImageWithGrid(path, viewGridSpec{})
}

// prepareViewImageWithGrid 读取图片:原格式/原尺寸透传;GIF 转 PNG 首帧;
// grid.Enabled 时先在图上叠加网格参考线再编码。不再自动缩放/裁剪/压缩体积。
func prepareViewImageWithGrid(path string, grid viewGridSpec) (preparedImage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return preparedImage{}, fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return preparedImage{}, fmt.Errorf("不是文件")
	}
	// 读取保护:避免把超大文件整份读进内存(与模型侧缩放无关)。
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

	// 先用 DecodeConfig 拿尺寸(不全解码),仅用于回执与网格绘制。
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil {
		// 认得出格式但没有标准库解码器:WebP 上游能直接接收,原样透传
		if mt == "image/webp" {
			if grid.Enabled {
				return preparedImage{}, fmt.Errorf("WebP 图片无法解码叠加网格,请先转换为 PNG 或 JPEG 再查看")
			}
			return preparedImage{DataURI: encodeImageDataURI(mt, data), Mime: mt}, nil
		}
		// BMP 等:视觉通道只接受 PNG/JPEG/WebP,原样透传只会换来上游 400
		return preparedImage{}, fmt.Errorf("图片格式 %s 不被视觉通道接受(只支持 PNG/JPEG/WebP),请先转换为 PNG 或 JPEG",
			imageFormatLabel(mt))
	}
	sw, sh := cfg.Width, cfg.Height
	if sw <= 0 || sh <= 0 {
		return preparedImage{}, fmt.Errorf("图片尺寸无效")
	}
	// 像素总数上限:下面的 image.Decode 会按声明尺寸分配内存(见 maxImagePixels)。
	// 这里在 DecodeConfig 之后统一判定,透传分支也一起拦,行为不随「有没有加 grid」变化。
	if err := checkImagePixels(sw, sh); err != nil {
		return preparedImage{}, err
	}

	// GIF 一律转 PNG(上游只接受 PNG/JPEG/WebP,且只取第一帧);有网格时其他格式也需解码绘制。
	if mt == "image/gif" || grid.Enabled {
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return preparedImage{}, fmt.Errorf("解码失败:%v", err)
		}
		out := img
		if grid.Enabled {
			out = applyViewGrid(img, grid)
		}
		var buf bytes.Buffer
		mime := "image/png"
		if mt == "image/jpeg" && grid.Enabled {
			if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 95}); err != nil {
				return preparedImage{}, fmt.Errorf("编码失败:%v", err)
			}
			mime = "image/jpeg"
		} else {
			if err := png.Encode(&buf, out); err != nil {
				return preparedImage{}, fmt.Errorf("编码失败:%v", err)
			}
		}
		res := preparedImage{
			DataURI: encodeImageDataURI(mime, buf.Bytes()),
			Mime:    mime,
			Width:   sw,
			Height:  sh,
			SrcW:    sw,
			SrcH:    sh,
		}
		if mt == "image/gif" {
			res.TranscodedFrom = "GIF"
		}
		if grid.Enabled {
			res.GridStep = grid.Step
			res.GridLabels = grid.Labels
		}
		return res, nil
	}

	// PNG / JPEG:原样透传原始字节,不重编码、不缩放。
	return preparedImage{
		DataURI: encodeImageDataURI(mt, data),
		Mime:    mt,
		Width:   sw,
		Height:  sh,
		SrcW:    sw,
		SrcH:    sh,
	}, nil
}

/* ---------------- 网格参考线绘制 ---------------- */

// viewGridLineColor 网格线颜色(半透明红:在亮/暗背景上都可见且不遮死底图)。
var viewGridLineColor = color.NRGBA{R: 255, G: 32, B: 32, A: 255}

// applyViewGrid 在图片上叠加间距为 spec.Step 像素的参考线;spec.Labels 时在
// 上边/左边标注每条线的像素坐标(坐标为原图像素,原点在左上角)。
func applyViewGrid(src image.Image, spec viewGridSpec) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	if !spec.Enabled || spec.Step <= 0 || w <= 0 || h <= 0 {
		return dst
	}
	// 半透明混合:保留底图信息,又让网格线清晰可辨(透明度 0.45)。
	const lineAlpha = 0.45
	for x := 0; x < w; x += spec.Step {
		for y := 0; y < h; y++ {
			blendViewGridPixel(dst, x, y, lineAlpha)
		}
	}
	for y := 0; y < h; y += spec.Step {
		for x := 0; x < w; x++ {
			blendViewGridPixel(dst, x, y, lineAlpha)
		}
	}
	if spec.Labels {
		// 间距太密时标签会糊成一片:小于 24px 间距只画线不标数字。
		if spec.Step >= 24 {
			scale := 1
			if spec.Step >= 60 {
				scale = 2
			}
			for x := spec.Step; x < w; x += spec.Step {
				drawGridText(dst, x+3, 3, strconv.Itoa(x), scale)
			}
			for y := spec.Step; y < h; y += spec.Step {
				drawGridText(dst, 3, y+3, strconv.Itoa(y), scale)
			}
		}
	}
	return dst
}

// blendViewGridPixel 把网格线颜色按 alpha 混合到目标像素(保持 alpha 通道)。
func blendViewGridPixel(dst *image.NRGBA, x, y int, alpha float64) {
	if !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	c := dst.NRGBAAt(x, y)
	c.R = clamp8(float64(c.R)*(1-alpha) + float64(viewGridLineColor.R)*alpha)
	c.G = clamp8(float64(c.G)*(1-alpha) + float64(viewGridLineColor.G)*alpha)
	c.B = clamp8(float64(c.B)*(1-alpha) + float64(viewGridLineColor.B)*alpha)
	dst.SetNRGBA(x, y, c)
}

// gridGlyphs 5x7 点阵数字(只画坐标数字,避免引入字体依赖)。
var gridGlyphs = map[byte][7]string{
	'0': {"01110", "10001", "10011", "10101", "11001", "10001", "01110"},
	'1': {"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
	'2': {"01110", "10001", "00001", "00010", "00100", "01000", "11111"},
	'3': {"11110", "00001", "00001", "01110", "00001", "00001", "11110"},
	'4': {"00010", "00110", "01010", "10010", "11111", "00010", "00010"},
	'5': {"11111", "10000", "11110", "00001", "00001", "10001", "01110"},
	'6': {"00110", "01000", "10000", "11110", "10001", "10001", "01110"},
	'7': {"11111", "00001", "00010", "00100", "01000", "01000", "01000"},
	'8': {"01110", "10001", "10001", "01110", "10001", "10001", "01110"},
	'9': {"01110", "10001", "10001", "01111", "00001", "00010", "01100"},
}

// drawGridText 画一段坐标数字:先画黑色描边再画白字,任何底图上都清晰。
func drawGridText(dst *image.NRGBA, x, y int, text string, scale int) {
	if scale < 1 {
		scale = 1
	}
	drawText := func(dx, dy int, c color.NRGBA) {
		cx := x + dx
		for i := 0; i < len(text); i++ {
			g, ok := gridGlyphs[text[i]]
			if !ok {
				cx += 6 * scale
				continue
			}
			for row := 0; row < 7; row++ {
				for col := 0; col < 5; col++ {
					if g[row][col] != '1' {
						continue
					}
					for sy := 0; sy < scale; sy++ {
						for sx := 0; sx < scale; sx++ {
							px, py := cx+col*scale+sx, y+dy+row*scale+sy
							if image.Pt(px, py).In(dst.Bounds()) {
								dst.SetNRGBA(px, py, c)
							}
						}
					}
				}
			}
			cx += 6 * scale
		}
	}
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	// 1px 黑色描边(四向),再覆盖白色本体。
	drawText(1, 0, black)
	drawText(-1, 0, black)
	drawText(0, 1, black)
	drawText(0, -1, black)
	drawText(0, 0, white)
}

// fitWithin 等比计算长边不超过 limit 的目标尺寸(至少 1 像素)。
// 缩略图(message_image.go)仍使用它;view_image 本身不再自动缩放。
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

// resizeImage 把 src 双线性缩放到 dw×dh。flatten 为 true 时把透明像素合成到白底
// (JPEG 无 alpha 通道,不做合成会变黑);为 false 时原样保留 alpha(PNG 用)。
// 目前仅历史缩略图(message_image.go)使用。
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
