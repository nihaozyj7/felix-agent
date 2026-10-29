package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// TestAttachPrefixFilesFirst 文件与文件夹的路径清单要拼在用户原话**前面**,
// 并给目录标注「(文件夹)」,让模型知道该用 ls 而不是 read。
func TestAttachPrefixFilesFirst(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(file, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	req := &agent.StreamRequest{
		Prompt: "帮我看看这些",
		Files: []agent.FileInput{
			{Path: file, Name: "notes.md"},
			{Path: sub, Name: "folder", IsDir: true},
		},
	}
	a := &App{}
	a.prepareFiles(req)
	attachAttachmentPrefix(req)

	if !strings.Contains(req.Prompt, file) || !strings.Contains(req.Prompt, sub) {
		t.Fatalf("清单应含两个路径,实际 %q", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "(文件夹)") {
		t.Errorf("目录应标注「(文件夹)」,实际 %q", req.Prompt)
	}
	// 用户原话必须在清单之后
	idxPrompt := strings.Index(req.Prompt, "帮我看看这些")
	idxFile := strings.Index(req.Prompt, file)
	if idxPrompt < idxFile {
		t.Errorf("用户原话应在附件清单之后,实际 %q", req.Prompt)
	}
}

// TestAttachPrefixMissingFileNoted 路径已不存在时如实标注,免得模型对着空路径反复调工具。
func TestAttachPrefixMissingFileNoted(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone.txt")
	req := &agent.StreamRequest{Prompt: "读一下", Files: []agent.FileInput{{Path: gone, Name: "gone.txt"}}}
	a := &App{}
	a.prepareFiles(req)
	attachAttachmentPrefix(req)

	if !strings.Contains(req.Prompt, "已不存在") {
		t.Fatalf("应标注路径不存在,实际 %q", req.Prompt)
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
