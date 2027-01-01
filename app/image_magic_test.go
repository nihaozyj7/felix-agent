package main

import "testing"

/*
 * ### 测试文件:图片格式魔数嗅探
 *
 * 为什么需要它:旧实现只按扩展名判定图片 MIME。真实事故是 PowerShell 5.1
 * 用 `adb exec-out screencap -p > n1.png` 写出 UTF-16 文本(FF FE 开头),扩展名
 * 是 .png、内容是文本,被当成 image/png 发给上游,换来 400 与整轮失败。
 * 这里锁住「魔数说了算」这条判据。
 */

// UTF16FakePNG PowerShell `>` 重定向写出的伪 PNG:UTF-16LE BOM + "PNG" 的宽字符。
func utf16FakePNG() []byte {
	return append([]byte{0xFF, 0xFE}, []byte("P\x00N\x00G\x00\r\x00\n\x00")...)
}

// TestSniffImageMime 校验常见格式的魔数判定,以及把文本文件伪装成 .png 时必须认不出。
func TestSniffImageMime(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", []byte("\x89PNG\r\n\x1a\n" + "rest"), "image/png"},
		{"jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00}, "image/jpeg"},
		{"gif87", []byte("GIF87a\x01\x00"), "image/gif"},
		{"gif89", []byte("GIF89a\x01\x00"), "image/gif"},
		{"webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 "), "image/webp"},
		{"bmp", []byte("BM\x36\x00\x00\x00"), "image/bmp"},
		{"utf16 text with png in name", utf16FakePNG(), ""},
		{"utf8 json", []byte(`{"a":1}`), ""},
		{"empty", nil, ""},
		{"riff but not webp", []byte("RIFF\x24\x00\x00\x00WAVEfmt "), ""},
	}
	for _, c := range cases {
		if got := sniffImageMime(c.data); got != c.want {
			t.Errorf("%s: sniffImageMime = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestImageMimeTypePrefersMagic 校验魔数优先于扩展名:.png 后缀里放 JPEG 数据,
// 必须报 image/jpeg(否则按扩展名声明的类型与实际字节不符,上游同样会拒绝)。
func TestImageMimeTypePrefersMagic(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	if got := imageMimeType("looks-like.png", jpeg); got != "image/jpeg" {
		t.Errorf("魔数优先失效: got %q, want image/jpeg", got)
	}
}
