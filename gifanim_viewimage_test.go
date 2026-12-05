package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestViewImageAnimatedGIFNotesFirstFrame 多帧 GIF 仍走图片通道(只能取首帧),
// 但结果必须点明帧数并说明只能看到第一帧,避免模型把第一格当全貌。
func TestViewImageAnimatedGIFNotesFirstFrame(t *testing.T) {
	ws := t.TempDir()
	anim := filepath.Join(ws, "demo.gif")
	if err := os.WriteFile(anim, makeGIF(t, 6, 6, 7), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := findBuiltinTool("view_image")
	if tool == nil {
		t.Fatal("view_image 未注册")
	}
	var sink []agent.VisionImage
	res, err := tool.Handler(viewImageCtx(ws, true, &sink), json.RawMessage(`{"path":"demo.gif"}`))
	if err != nil {
		t.Fatalf("执行失败:%v", err)
	}
	for _, want := range []string{"demo.gif", "7 帧", "第一帧"} {
		if !strings.Contains(res, want) {
			t.Fatalf("结果应包含 %q,实际 = %q", want, res)
		}
	}
	if len(sink) != 1 {
		t.Fatalf("动图应作为图片附进上下文,实际 %d 张", len(sink))
	}
}
