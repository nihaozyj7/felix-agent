package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// TestWithAnimatedGIFNote 校验含 GIF 动图时补「这是动图、按视频处理、用 view_video 抽帧」的说明;
// 纯视频列表不补,避免给正常视频路径加噪音。
func TestWithAnimatedGIFNote(t *testing.T) {
	dir := t.TempDir()
	anim := writeTestGIF(t, dir, "anim.gif", 4)
	still := writeTestGIF(t, dir, "still.gif", 1)
	mp4 := dir + "/clip.mp4" // 仅用于路径判定(不读文件)

	out := withAnimatedGIFNote("用户说看看这个", []agent.VideoInput{{Path: anim, Name: "anim.gif"}})
	if !strings.Contains(out, "anim.gif") {
		t.Fatalf("动图说明里应含文件名,实际 = %q", out)
	}
	if !strings.Contains(out, "动图") || !strings.Contains(out, "view_video") {
		t.Fatalf("动图说明应点明「动图」并引导 view_video,实际 = %q", out)
	}
	if !strings.Contains(out, "用户说看看这个") {
		t.Fatal("原 prompt 应保留")
	}

	// 单帧 GIF 是普通图片,不会被转到视频链路;万一出现在视频列表也不该当动图
	if got := withAnimatedGIFNote("x", []agent.VideoInput{{Path: still, Name: "still.gif"}}); got != "x" {
		t.Fatalf("单帧 gif 不应触发动图说明,实际 = %q", got)
	}
	if got := withAnimatedGIFNote("x", []agent.VideoInput{{Path: mp4, Name: "clip.mp4"}}); got != "x" {
		t.Fatalf("普通视频不应触发动图说明,实际 = %q", got)
	}
	if got := withAnimatedGIFNote("x", nil); got != "x" {
		t.Fatalf("空列表不应改动 prompt,实际 = %q", got)
	}
}
