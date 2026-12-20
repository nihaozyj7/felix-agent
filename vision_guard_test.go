package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/*
 * ### 测试文件:图片入口的「这不是图片」闸门
 *
 * 真实事故:PowerShell 5.1 用 `adb exec-out screencap -p > n1.png` 写出了
 * UTF-16 文本,这类「解码不了但以前会原样透传」的文件被当成 image/png 送进
 * 视觉通道,上游返回 400 `.messages[x].image[0]: You have uploaded an
 * unsupported image`,整轮对话直接失败,而工具还回报「已附加」。
 * 这里锁住「认不出就报错、不透传」这条判据。
 */

// writeUTF16FakePNG 造一个带 .png 后缀的 UTF-16 文本(模拟 PowerShell `>` 重定向产物)。
func writeUTF16FakePNG(t *testing.T, path string) {
	t.Helper()
	data := append([]byte{0xFF, 0xFE}, []byte("P\x00N\x00G\x00\r\x00\n\x00\x1a\x00\n\x00")...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写入伪 png 失败:%v", err)
	}
}

// TestPrepareViewImageRejectsFakePNG 校验伪 png(UTF-16 文本)必须报错,且报错要说明根因。
func TestPrepareViewImageRejectsFakePNG(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "n1.png")
	writeUTF16FakePNG(t, path)

	_, err := prepareViewImage(path)
	if err == nil {
		t.Fatal("伪 png 必须报错,不能原样透传给上游")
	}
	if !strings.Contains(err.Error(), "UTF-16") {
		t.Fatalf("报错应指出 UTF-16 文本根因,实际:%v", err)
	}
}

// TestPrepareViewImageRejectsBMP 校验 BMP 报错:上游视觉通道只认 PNG/JPEG/GIF/WebP,
// 透传 BMP 只会换来同样的 400。
func TestPrepareViewImageRejectsBMP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.bmp")
	// 足够长的 BMP 头,确保走的是「认得出格式但解码不了」的分支而不是长度判定
	data := append([]byte("BM\x36\x00\x00\x00\x00\x00\x00\x00\x36\x00\x00\x00\x28\x00\x00\x00"), bytes.Repeat([]byte{0x00}, 32)...)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写入 bmp 失败:%v", err)
	}

	_, err := prepareViewImage(path)
	if err == nil {
		t.Fatal("BMP 必须报错,不能原样透传(上游不接受 BMP)")
	}
	if !strings.Contains(err.Error(), "BMP") {
		t.Fatalf("报错应点明 BMP,实际:%v", err)
	}
}

// TestPrepareViewImageKeepsWebP 校验 WebP 仍然原样透传(上游接受的格式,不能被新闸门误伤)。
func TestPrepareViewImageKeepsWebP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tiny.webp")
	if err := os.WriteFile(path, append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{0x01}, 64)...), 0o644); err != nil {
		t.Fatalf("写入 webp 失败:%v", err)
	}

	got, err := prepareViewImage(path)
	if err != nil {
		t.Fatalf("WebP 不应报错:%v", err)
	}
	if got.Mime != "image/webp" {
		t.Fatalf("Mime = %q,期望 image/webp", got.Mime)
	}
}

// TestImageThumbRejectsFakePNG 校验气泡缩略图对伪 png 返回错误(前端据此显示文件名占位)。
func TestImageThumbRejectsFakePNG(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app3.png")
	writeUTF16FakePNG(t, path)

	if mt, data, err := thumbBytes(path, thumbMaxSide, thumbJPEGQuality); err == nil || mt != "" || len(data) != 0 {
		t.Fatalf("伪 png 不应生成缩略图,实际 mime=%q len=%d err=%v", mt, len(data), err)
	}
}
