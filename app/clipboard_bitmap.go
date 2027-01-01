package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

/* ================= 剪贴板位图(DIB)转 PNG =================
 *
 * 「剪贴板里是图片对象」——从网页、微信、Word、截图工具里复制的图片,剪贴板里
 * 没有本地文件路径,只有一块位图:CF_DIB(8)/CF_DIBV5(17),或某个程序注册的
 * "PNG" 格式。前两者是 DIB —— 也就是**去掉 14 字节文件头的 BMP**,不能直接当
 * 图片文件保存,要按 BITMAPINFOHEADER 自己解析像素。
 *
 * 这里只做「解成 image.Image 再编成 PNG」这一件事,不碰剪贴板 API
 * (取字节在 clipboard_windows.go),便于表驱动测试。
 *
 * 支持范围:BI_RGB 的 8/24/32 位、BI_BITFIELDS/BI_ALPHABITFIELDS 的 16/32 位,
 * 以及 BITMAPCOREHEADER 的老格式;1/4 位与 BI_JPEG/BI_PNG 压缩的 DIB 直接报错。
 */

const (
	biRGB            = 0
	biBitfields      = 3
	biAlphabitfields = 6
)

// dibToPNG 把 DIB 字节(BITMAPINFOHEADER 起头,不含 BMP 文件头)解成 PNG 字节。
func dibToPNG(data []byte) ([]byte, error) {
	img, err := decodeDIB(data)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("PNG 编码失败:%w", err)
	}
	return buf.Bytes(), nil
}

// decodeDIB 解析 DIB 像素数据,返回自上而下的 NRGBA 图。
func decodeDIB(data []byte) (*image.NRGBA, error) {
	hdr, err := parseDIBHeader(data)
	if err != nil {
		return nil, err
	}
	stride := ((hdr.width*hdr.bitCount + 31) / 32) * 4
	if hdr.width <= 0 || hdr.height <= 0 {
		return nil, fmt.Errorf("位图尺寸非法:%dx%d", hdr.width, hdr.height)
	}
	need := hdr.dataOffset + stride*hdr.height
	if len(data) < need {
		// 部分来源的 DIB 尾部被截断(行数不够):能解多少解多少,少的行留透明
		if hdr.dataOffset+stride > len(data) {
			return nil, errors.New("位图数据不完整")
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, hdr.width, hdr.height))
	anyAlpha := false
	for row := 0; row < hdr.height; row++ {
		// DIB 默认 bottom-up(height 为正数时),自上而下的图用负 height 表示
		srcRow := row
		if !hdr.topDown {
			srcRow = hdr.height - 1 - row
		}
		lineOff := hdr.dataOffset + srcRow*stride
		if lineOff+stride > len(data) {
			continue
		}
		line := data[lineOff : lineOff+stride]
		for x := 0; x < hdr.width; x++ {
			c, hasAlpha := hdr.pixelAt(line, x)
			if hasAlpha && c.A != 0 {
				anyAlpha = true
			}
			img.SetNRGBA(x, row, c)
		}
	}
	if !anyAlpha {
		// 32 位 BI_RGB 的 DIB 常把 alpha 全填 0(用 XOR 画完再 AND 掩码的旧习惯),
		// 直接当透明会让整张图看不见 —— 没有任何非零 alpha 时一律按不透明处理。
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 0xff
		}
	}
	return img, nil
}

// dibInfo 解析后的位图头信息。
type dibInfo struct {
	width       int
	height      int
	topDown     bool
	bitCount    int
	compression uint32
	dataOffset  int           // 像素数据起始偏移
	palette     []color.NRGBA // 8 位索引色
	masks       [4]uint32     // R,G,B,A 掩码(BI_BITFIELDS 系列)
}

// parseDIBHeader 解析 BITMAPCOREHEADER / BITMAPINFOHEADER 家族的头与调色板。
func parseDIBHeader(data []byte) (dibInfo, error) {
	var h dibInfo
	if len(data) < 12 {
		return h, errors.New("位图数据为空或不完整")
	}
	biSize := int(binary.LittleEndian.Uint32(data[0:4]))
	switch {
	case biSize == 12: // BITMAPCOREHEADER(OS/2 老格式)
		h.width = int(int16(binary.LittleEndian.Uint16(data[4:6])))
		rawH := int(int16(binary.LittleEndian.Uint16(data[6:8])))
		h.bitCount = int(binary.LittleEndian.Uint16(data[10:12]))
		h.topDown, h.height = splitHeight(rawH)
		off := 12
		if h.bitCount <= 8 {
			n := 1 << h.bitCount
			if len(data) < off+n*3 {
				return h, errors.New("位图调色板不完整")
			}
			h.palette = readPalette(data, off, n, 3)
			off += n * 3
		}
		h.dataOffset = off
		return h, nil
	case biSize < 40 || len(data) < biSize:
		return h, fmt.Errorf("不支持的位图头长度:%d", biSize)
	}
	h.width = int(int32(binary.LittleEndian.Uint32(data[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	h.bitCount = int(binary.LittleEndian.Uint16(data[14:16]))
	h.compression = binary.LittleEndian.Uint32(data[16:20])
	h.topDown, h.height = splitHeight(rawH)
	clrUsed := int(binary.LittleEndian.Uint32(data[32:36]))

	off := biSize
	// BI_BITFIELDS 系列的通道掩码固定写在头之后的 40、44、48、52 偏移处,
	// V4/V5 头把这些字段包含在头里,所以起始偏移取两者较大值。
	if h.compression == biBitfields || h.compression == biAlphabitfields {
		// 掩码固定写在头之后的 40/44/48/52 偏移;V4/V5 头把它们算进头里,
		// BI_BITFIELDS 单独出现(40 字节头)时只有 RGB 三个掩码。
		maskCount := 3
		if h.compression == biAlphabitfields || biSize > 40 {
			maskCount = 4
		}
		need := 40 + maskCount*4
		if len(data) < need {
			return h, errors.New("位图掩码不完整")
		}
		for i := 0; i < maskCount; i++ {
			h.masks[i] = binary.LittleEndian.Uint32(data[40+i*4:])
		}
		if off < need {
			off = need
		}
	}
	if h.compression != biRGB && h.compression != biBitfields && h.compression != biAlphabitfields {
		return h, fmt.Errorf("不支持的位图压缩方式:%d", h.compression)
	}
	switch h.bitCount {
	case 8, 16, 24, 32:
	case 1, 4:
		return h, fmt.Errorf("暂不支持 %d 位索引位图", h.bitCount)
	default:
		return h, fmt.Errorf("不支持的位图色深:%d", h.bitCount)
	}
	if h.bitCount <= 8 {
		n := 1 << h.bitCount
		if clrUsed > 0 && clrUsed < n {
			n = clrUsed
		}
		if len(data) < off+n*4 {
			return h, errors.New("位图调色板不完整")
		}
		h.palette = readPalette(data, off, n, 4)
		off += n * 4
	}
	h.dataOffset = off
	return h, nil
}

// splitHeight 把 BMP 的带符号高度拆成「绝对高度 + 是否自上而下」。
func splitHeight(raw int) (topDown bool, height int) {
	if raw < 0 {
		return true, -raw
	}
	return false, raw
}

// readPalette 读 n 项调色板,每项 step 字节(B,G,R[,A])。
func readPalette(data []byte, off, n, step int) []color.NRGBA {
	out := make([]color.NRGBA, n)
	for i := 0; i < n; i++ {
		p := data[off+i*step : off+(i+1)*step]
		c := color.NRGBA{R: p[2], G: p[1], B: p[0], A: 0xff}
		if step == 4 && p[3] != 0 {
			c.A = p[3]
		}
		out[i] = c
	}
	return out
}

// pixelAt 取一行内的第 x 个像素;第二个返回值表示该像素是否带可信 alpha。
func (h dibInfo) pixelAt(line []byte, x int) (color.NRGBA, bool) {
	var v uint32
	switch h.bitCount {
	case 8:
		idx := int(line[x])
		if idx < len(h.palette) {
			return h.palette[idx], false
		}
		return color.NRGBA{A: 0xff}, false
	case 24:
		o := x * 3
		return color.NRGBA{R: line[o+2], G: line[o+1], B: line[o], A: 0xff}, false
	case 16:
		o := x * 2
		v = uint32(binary.LittleEndian.Uint16(line[o:]))
		if h.compression == biRGB {
			// BI_RGB 的 16 位是 X1R5G5B5
			return color.NRGBA{R: scale5((v >> 10) & 0x1f), G: scale5((v >> 5) & 0x1f), B: scale5(v & 0x1f), A: 0xff}, false
		}
	case 32:
		o := x * 4
		v = binary.LittleEndian.Uint32(line[o:])
		if h.compression == biRGB {
			return color.NRGBA{R: line[o+2], G: line[o+1], B: line[o], A: line[o+3]}, true
		}
	}
	r, g, b := extractChannel(v, h.masks[0]), extractChannel(v, h.masks[1]), extractChannel(v, h.masks[2])
	a := uint8(0xff)
	hasAlpha := false
	if h.masks[3] != 0 {
		a = extractChannel(v, h.masks[3])
		hasAlpha = true
	}
	return color.NRGBA{R: r, G: g, B: b, A: a}, hasAlpha
}

// extractChannel 按掩码取出一个通道并拉伸到 0..255。
func extractChannel(v, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	shift := 0
	for shift < 32 && (mask>>uint(shift))&1 == 0 {
		shift++
	}
	bits := 0
	for shift+bits < 32 && (mask>>uint(shift+bits))&1 == 1 {
		bits++
	}
	if bits <= 0 {
		return 0
	}
	if bits >= 32 {
		return uint8(v >> 24)
	}
	c := (v & mask) >> uint(shift)
	maxv := uint32(1)<<uint(bits) - 1
	return uint8(c * 255 / maxv)
}

// scale5 把 5 位通道值拉到 0..255。
func scale5(v uint32) uint8 {
	return uint8(v * 255 / 31)
}
