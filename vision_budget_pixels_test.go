package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPrepareViewImagePixelBudget 校验解码前的像素上限:超过上限的图直接拒绝
// (不让解码吃掉大块内存),上限内的图正常处理。
func TestPrepareViewImagePixelBudget(t *testing.T) {
	// 上限常量本身:32MP 区间(既覆盖常见手机高像素照片,又不至于解码出几百 MB)
	if maxViewImagePixels != 32<<20 {
		t.Fatalf("maxViewImagePixels = %d, 期望 32<<20", maxViewImagePixels)
	}

	dir := t.TempDir()
	// 构造一张声明尺寸超过上限的 PNG 头(不真正编码像素,只让 DecodeConfig 读到超大尺寸)
	path := filepath.Join(dir, "huge-header.png")
	hdr := &pngHeader{width: 10000, height: 10000} // 1 亿像素 > 32MP
	if err := os.WriteFile(path, hdr.bytes(), 0o644); err != nil {
		t.Fatalf("写文件失败:%v", err)
	}
	if _, err := prepareViewImage(path); err == nil {
		t.Fatalf("超过像素上限的图片应被拒绝")
	} else if !strings.Contains(err.Error(), "过大") {
		t.Errorf("错误文案应提示尺寸过大,实际 %q", err.Error())
	}

	// 上限内的普通图片照常处理
	ok := writeTestPNG(t, dir, "ok.png", 120, 80)
	got, err := prepareViewImage(ok)
	if err != nil {
		t.Fatalf("合规图片应处理成功:%v", err)
	}
	if got.Width != 120 || got.Height != 80 {
		t.Errorf("处理结果尺寸 = %d×%d, 期望 120×80", got.Width, got.Height)
	}
}

// pngHeader 生成一个只含 IHDR 的最小 PNG 字节流(足够 DecodeConfig 读取尺寸)。
type pngHeader struct {
	width, height int
}

func (h *pngHeader) bytes() []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(h.width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(h.height))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // color type: truecolor
	writePNGChunk(&buf, "IHDR", ihdr)
	return buf.Bytes()
}

func writePNGChunk(buf *bytes.Buffer, typ string, data []byte) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(data)))
	buf.Write(length[:])
	buf.WriteString(typ)
	buf.Write(data)
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte(typ))
	_, _ = crc.Write(data)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	buf.Write(sum[:])
}

// 确保 image / color 包被使用(测试里只用到 DecodeConfig,避免未使用导入)
var _ = image.DecodeConfig
var _ color.Color
