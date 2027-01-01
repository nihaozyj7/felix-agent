package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= 图片解码的像素总数上限(R2) =================
 *
 * 标准库解码器按文件头**声明的尺寸**直接分配内存(image/png 读完 IHDR 就
 * image.NewRGBA(w×h))。几百字节、IHDR 写着 65535×65535 的「PNG」足以让进程
 * 尝试分配十几 GB → fatal error: runtime: out of memory(不是 panic,recover 兜不住,
 * 进程直接消失)。字节数上限(maxImageBytes)拦不住它。
 *
 * 这里锁住三点:统一判定函数本身;view_image 与气泡缩略图两条路径都在 decode
 * 前拒绝;正常的图不受影响。超限只报错,不做自动缩放/压缩。
 */

// fakeHugePNG 构造「PNG 签名 + IHDR」的文件(声明 w×h,不含任何 IDAT)。
// 只要 CRC 正确,DecodeConfig 就会认它并报出声明尺寸。
func fakeHugePNG(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // 位深
	ihdr[9] = 2 // 颜色类型:真彩
	var b bytes.Buffer
	b.Write([]byte("\x89PNG\r\n\x1a\n"))
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], 13)
	b.Write(n[:])
	b.WriteString("IHDR")
	b.Write(ihdr)
	binary.BigEndian.PutUint32(n[:], crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))
	b.Write(n[:])
	return b.Bytes()
}

func TestCheckImagePixels(t *testing.T) {
	if err := checkImagePixels(1920, 1080); err != nil {
		t.Fatalf("正常尺寸被拒: %v", err)
	}
	if err := checkImagePixels(0, 100); err == nil {
		t.Fatal("零尺寸应报错")
	}
	if err := checkImagePixels(65535, 65535); err == nil {
		t.Fatal("65535×65535 应超上限")
	}
	// 刚超过上限
	w := 10000
	h := int(maxImagePixels/int64(w)) + 1
	if err := checkImagePixels(w, h); err == nil {
		t.Fatalf("%d×%d 应超上限(maxImagePixels=%d)", w, h, maxImagePixels)
	}
}

// TestHugePNGDeclaredSizeRejected view_image 与气泡缩略图都必须在解码前拒绝
// 声明尺寸超限的图(否则就是 OOM 闪退),且错误里说明是像素上限。
func TestHugePNGDeclaredSizeRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.png")
	if err := os.WriteFile(path, fakeHugePNG(0xFFFF, 0xFFFF), 0o644); err != nil {
		t.Fatal(err)
	}
	if len(fakeHugePNG(0xFFFF, 0xFFFF)) > 1024 {
		t.Fatal("构造的超限 PNG 应当只有几百字节(说明 maxImageBytes 拦不住它)")
	}

	if _, err := prepareViewImage(path); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("view_image 应因像素上限拒绝, got err=%v", err)
	}
	if _, err := prepareViewImageWithGrid(path, viewGridSpec{Enabled: true, Step: 100, Labels: true}); err == nil ||
		!strings.Contains(err.Error(), "像素") {
		t.Fatalf("view_image(带网格)应因像素上限拒绝, got err=%v", err)
	}
	if _, _, err := thumbBytes(path, thumbMaxSide, thumbJPEGQuality); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("气泡缩略图应因像素上限拒绝, got err=%v", err)
	}
	if uri := (&App{}).ImageThumbURL(path); uri != "" {
		t.Fatalf("ImageThumbURL 超限应返回空串(前端占位), got %q", uri)
	}
}

// TestNormalImageStillAccepted 正常尺寸的图不受像素上限影响。
func TestNormalImageStillAccepted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ok.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 64, 48))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareViewImage(path); err != nil {
		t.Fatalf("正常图片被拒: %v", err)
	}
	if mt, data, err := thumbBytes(path, thumbMaxSide, thumbJPEGQuality); err != nil || len(data) == 0 {
		t.Fatalf("正常图片缩略图失败: mime=%q err=%v", mt, err)
	}
}
