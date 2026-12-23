package main

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"os"
	"strings"
	"testing"
)

// 只截取测试进程创建的唯一标题窗口，普通 CI 不依赖桌面。
func TestLoopWindowCapture(t *testing.T) {
	title := os.Getenv("FELIX_LOOP_TEST_WINDOW")
	if !strings.HasPrefix(title, "Felix-Loop-Test-") {
		t.Skip("需要专用测试窗口")
	}
	img, e := captureLoopWindow(title)
	if e != nil {
		t.Fatal(e)
	}
	data, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(img.DataURI, "data:image/png;base64,"))
	if e != nil {
		t.Fatal(e)
	}
	frame, e := png.Decode(bytes.NewReader(data))
	if e != nil {
		t.Fatal(e)
	}
	bounds := frame.Bounds()
	r, g, b, _ := frame.At(bounds.Dx()/2, bounds.Dy()/2).RGBA()
	if r < 60000 || b < 60000 || g > 1000 {
		t.Fatal("测试窗口中心不是品红色")
	}
}
