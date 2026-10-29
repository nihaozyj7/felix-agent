package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPickAttachmentsNoCtx 浏览器预览模式(无 runtime 上下文)下不 panic,返回空结果。
func TestPickAttachmentsNoCtx(t *testing.T) {
	a := &App{}
	res := a.PickAttachments("conv1")
	if len(res.Images) != 0 || len(res.Videos) != 0 || len(res.Paths) != 0 || len(res.Errors) != 0 {
		t.Fatalf("无 ctx 时应返回空结果,实际 %+v", res)
	}
	if dir := a.PickFolder(); dir != "" {
		t.Fatalf("无 ctx 时 PickFolder 应返回空串,实际 %q", dir)
	}
}

// TestClassifyPathsShared 附件选择与拖放共用分流规则:图片/视频进附件,其它文件与目录转路径。
func TestClassifyPathsShared(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir()) // 附件目录落在临时区
	a := newTestApp(t)
	dir := t.TempDir()

	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txt, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	res := a.classifyPaths("conv1", []string{img, txt, sub})
	attDir, err := attachmentDir("conv1")
	if err != nil {
		t.Fatalf("attachmentDir: %v", err)
	}
	if len(res.Images) != 1 || filepath.Dir(res.Images[0].Path) != attDir {
		t.Fatalf("图片应复制进对话附件目录: %+v (dir=%q)", res.Images, attDir)
	}
	if filepath.Base(res.Images[0].Path) != "shot.png" {
		t.Fatalf("附件应保留原文件名,实际 %q", filepath.Base(res.Images[0].Path))
	}
	if len(res.Paths) != 2 {
		t.Fatalf("文本与目录应作为路径返回,实际 %+v", res.Paths)
	}

	// 与拖放入口结果一致(同一实现,防止两条入口日后分叉)
	dropped := a.HandleDroppedPaths("conv1", []string{img, txt, sub})
	if len(dropped.Images) != len(res.Images) || len(dropped.Paths) != len(res.Paths) {
		t.Fatalf("拖放与选择分流结果不一致: drop=%+v pick=%+v", dropped, res)
	}
}
