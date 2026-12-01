package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestPrepareFilesDedup 同一路径重复附带时只保留一条。
func TestPrepareFilesDedup(t *testing.T) {
	req := &agent.StreamRequest{Files: []agent.FileInput{
		{Path: `C:\a\b.txt`}, {Path: `C:\a\b.txt`}, {Path: `C:\a\c.txt`},
	}}
	a := &App{}
	a.prepareFiles(req)
	if len(req.Files) != 2 {
		t.Fatalf("应去重到 2 条,实际 %+v", req.Files)
	}
	if req.Files[0].Name == "" {
		t.Error("缺 Name 时应回填路径")
	}
}

// TestAttachPrefixNoAttachments prompt 不含附件时原样不动。
func TestAttachPrefixNoAttachments(t *testing.T) {
	req := &agent.StreamRequest{Prompt: "普通提问"}
	attachAttachmentPrefix(req)
	if req.Prompt != "普通提问" {
		t.Fatalf("无附件时不应改 prompt,实际 %q", req.Prompt)
	}
}

// TestAttachPrefixEmptyPrompt 只有附件、用户没写字时,清单本身就是整条消息。
func TestAttachPrefixEmptyPrompt(t *testing.T) {
	// 断言的是出厂嵌入模板的前缀文案;把 %AppData% 指到临时目录,避免本机
	// prompts\attach_note.md 的用户覆盖把默认模板顶掉导致假红。
	t.Setenv("APPDATA", t.TempDir())
	dir := t.TempDir()
	file := filepath.Join(dir, "a.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := &agent.StreamRequest{Files: []agent.FileInput{{Path: file}}}
	attachAttachmentPrefix(req)
	// 只断言结构(路径 + 代码围栏),不绑定清单标题的具体文案:attach_note 是可编辑片段
	if !strings.Contains(req.Prompt, file) || !strings.Contains(req.Prompt, "```") {
		t.Fatalf("空提问时应只留清单(路径 + 代码块),实际 %q", req.Prompt)
	}
	for _, bad := range []string{"view_image", "用 read", "已复制"} {
		if strings.Contains(req.Prompt, bad) {
			t.Fatalf("清单不应带使用指导 %q:%s", bad, req.Prompt)
		}
	}
}
