package main

import (
	"strings"
	"testing"
)

// TestAnimatedGIFViewImageHint 校验 view_image 命中多帧 GIF 时的提示:
// 点明帧数、说明只取首帧的原因、并引导改用 view_video 抽帧。
func TestAnimatedGIFViewImageHint(t *testing.T) {
	hint := animatedGIFViewImageHint("demo.gif", 7)
	for _, want := range []string{"demo.gif", "7 帧", "第一帧", "view_video"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("提示应包含 %q,实际 = %q", want, hint)
		}
	}
	if strings.Contains(hint, "无法作为图片读取") {
		t.Fatalf("动图提示不应表现为错误,实际 = %q", hint)
	}
}
