package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"testing"
)

// makeDIB 拼一块最小的 DIB 数据(不含 14 字节 BMP 文件头),便于表驱动测试。
// pixels 为自下而上的原始行数据(调用方保证行对齐)。
func makeDIB(width, height, bitCount int, compression uint32, masks [4]uint32, palette []byte, pixels []byte) []byte {
	headerSize := 40
	if compression == biBitfields || compression == biAlphabitfields {
		headerSize = 40 + 16
	}
	buf := make([]byte, headerSize)
	binary.LittleEndian.PutUint32(buf[0:], uint32(headerSize))
	binary.LittleEndian.PutUint32(buf[4:], uint32(int32(width)))
	binary.LittleEndian.PutUint32(buf[8:], uint32(int32(height)))
	binary.LittleEndian.PutUint16(buf[12:], 1)
	binary.LittleEndian.PutUint16(buf[14:], uint16(bitCount))
	binary.LittleEndian.PutUint32(buf[16:], compression)
	binary.LittleEndian.PutUint32(buf[20:], uint32(len(pixels)))
	if headerSize == 56 {
		for i := 0; i < 4; i++ {
			binary.LittleEndian.PutUint32(buf[40+i*4:], masks[i])
		}
	}
	buf = append(buf, palette...)
	return append(buf, pixels...)
}

// decodePNGImage 解出 dibToPNG 的结果,顺带确认它真的是 PNG。
func decodePNGImage(t *testing.T, data []byte) (int, int, func(x, y int) (uint8, uint8, uint8, uint8)) {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("PNG 解码失败: %v", err)
	}
	b := img.Bounds()
	get := func(x, y int) (uint8, uint8, uint8, uint8) {
		// 不能直接用 At().RGBA():它返回预乘 alpha 的值,半透明像素会被"压暗"
		c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
		return c.R, c.G, c.B, c.A
	}
	return b.Dx(), b.Dy(), get
}

func TestDibToPNG_24bitBottomUp(t *testing.T) {
	// 2x2 自下而上:第 0 行(数据里的第 0 行)是图像最后一行
	pixels := []byte{
		0x00, 0x00, 0xff, 0x00, 0xff, 0x00, 0x00, 0x00, // BGR: 红、绿
		0xff, 0x00, 0x00, 0xff, 0xff, 0xff, 0x00, 0x00, // BGR: 蓝、白
	}
	w, h, get := decodePNGImage(t, mustPNG(t, makeDIB(2, 2, 24, biRGB, [4]uint32{}, nil, pixels)))
	if w != 2 || h != 2 {
		t.Fatalf("尺寸 = %dx%d,期望 2x2", w, h)
	}
	// 图像左上角应是数据最后一行 => 蓝色
	if r, g, b, _ := get(0, 0); r != 0 || g != 0 || b != 255 {
		t.Fatalf("左上 = (%d,%d,%d),期望蓝色", r, g, b)
	}
	// 右下角对应数据第 0 行第二像素 => 绿色
	if r, g, b, _ := get(1, 1); r != 0 || g != 255 || b != 0 {
		t.Fatalf("右下 = (%d,%d,%d),期望绿色", r, g, b)
	}
}

func TestDibToPNG_32bitZeroAlphaTreatedOpaque(t *testing.T) {
	// 32 位 BI_RGB 且 alpha 全 0:必须按不透明处理,否则整张图看不见
	pixels := []byte{0x10, 0x20, 0x30, 0x00, 0, 0, 0, 0}
	w, h, get := decodePNGImage(t, mustPNG(t, makeDIB(1, 1, 32, biRGB, [4]uint32{}, nil, pixels)))
	if w != 1 || h != 1 {
		t.Fatalf("尺寸 = %dx%d,期望 1x1", w, h)
	}
	r, g, b, a := get(0, 0)
	if a != 255 {
		t.Fatalf("alpha = %d,期望 255(alpha 全 0 时视为不透明)", a)
	}
	if r != 0x30 || g != 0x20 || b != 0x10 {
		t.Fatalf("颜色 = (%d,%d,%d),期望 (48,32,16)", r, g, b)
	}
}

func TestDibToPNG_32bitBitfields(t *testing.T) {
	masks := [4]uint32{0x00ff0000, 0x0000ff00, 0x000000ff, 0xff000000}
	pixels := []byte{0x78, 0x56, 0x34, 0x12} // A=0x12 R=0x34 G=0x56 B=0x78
	_, _, get := decodePNGImage(t, mustPNG(t, makeDIB(1, 1, 32, biBitfields, masks, nil, pixels)))
	r, g, b, a := get(0, 0)
	if r != 0x34 || g != 0x56 || b != 0x78 {
		t.Fatalf("颜色 = (%d,%d,%d),期望 (0x34,0x56,0x78)", r, g, b)
	}
	if a != 0x12 {
		t.Fatalf("alpha = %d,期望 0x12", a)
	}
}

func TestDibToPNG_8bitPalette(t *testing.T) {
	// 真实 DIB 的 8 位调色板总是 256 项,前两项给出颜色
	palette := make([]byte, 256*4)
	copy(palette[0:], []byte{0x00, 0x00, 0xff, 0x00}) // 索引 0:红
	copy(palette[4:], []byte{0xff, 0x00, 0x00, 0x00}) // 索引 1:蓝
	pixels := []byte{0x01, 0x00, 0x00, 0x00}          // 行对齐后的一行(1 像素,索引 1)
	_, _, get := decodePNGImage(t, mustPNG(t, makeDIB(1, 1, 8, biRGB, [4]uint32{}, palette, pixels)))
	if r, g, b, _ := get(0, 0); r != 0 || g != 0 || b != 255 {
		t.Fatalf("颜色 = (%d,%d,%d),期望蓝色", r, g, b)
	}
}

func TestDibToPNG_TopDown(t *testing.T) {
	pixels := []byte{
		0xff, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // 第一行:蓝、黑
		0x00, 0x00, 0xff, 0x00, 0x00, 0x00, 0x00, 0x00, // 第二行:红、黑
	}
	// 负高度 = 自上而下
	data := makeDIB(2, 2, 24, biRGB, [4]uint32{}, nil, pixels)
	negH := int32(-2)
	binary.LittleEndian.PutUint32(data[8:], uint32(negH))
	_, _, get := decodePNGImage(t, mustPNG(t, data))
	if r, g, b, _ := get(0, 0); r != 0 || g != 0 || b != 255 {
		t.Fatalf("左上 = (%d,%d,%d),期望蓝色(自上而下)", r, g, b)
	}
}

func TestDibToPNG_Invalid(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"空数据", nil},
		{"头不完整", []byte{0x28, 0, 0, 0, 1, 0}},
		{"1 位索引", makeDIB(1, 1, 1, biRGB, [4]uint32{}, []byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte{0, 0, 0, 0})},
	}
	for _, c := range cases {
		if _, err := dibToPNG(c.data); err == nil {
			t.Fatalf("%s:期望报错,实际通过", c.name)
		}
	}
}

func mustPNG(t *testing.T, dib []byte) []byte {
	t.Helper()
	out, err := dibToPNG(dib)
	if err != nil {
		t.Fatalf("dibToPNG 失败: %v", err)
	}
	return out
}
