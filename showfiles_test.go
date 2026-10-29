package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

/* ================= show_files 交付文件工具 =================
 *
 * 该工具与「自动罗列变更文件」的关键差别:由模型按用户需求主动调用,
 * 只展示成果文件;工作区外的文件标记 External,前端据此换成「打开所在位置」。
 */

// showFilesCtx 构造带工作区与附件收集器的执行上下文(引擎在 loop 中注入收集器)
func showFilesCtx(ws string) (context.Context, *[]agent.Attachment) {
	files := make([]agent.Attachment, 0)
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	ctx = context.WithValue(ctx, agent.AttachFilesKey, &files)
	return ctx, &files
}

// runShowFiles 执行 show_files 工具
func runShowFiles(t *testing.T, ctx context.Context, args any) (string, error) {
	t.Helper()
	tool := findBuiltinTool("show_files")
	if tool == nil {
		t.Fatal("show_files 未注册")
	}
	return tool.Handler(ctx, marshalArgs(t, args))
}

func TestShowFilesToolSingle(t *testing.T) {
	ws := t.TempDir()
	deck := filepath.Join(ws, "slides.pptx")
	if err := os.WriteFile(deck, []byte("fake-pptx"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, got := showFilesCtx(ws)
	out, err := runShowFiles(t, ctx, map[string]any{"files": []string{"slides.pptx"}, "intro": "给你的 PPT"})
	if err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if !strings.Contains(out, "slides.pptx") {
		t.Fatalf("返回文本应含文件名, got %q", out)
	}
	if len(*got) != 1 {
		t.Fatalf("应收集 1 个附件, got %d", len(*got))
	}
	a := (*got)[0]
	if a.Name != "slides.pptx" || a.Path != deck {
		t.Fatalf("附件路径/名称不对: %+v", a)
	}
	if a.Size != int64(len("fake-pptx")) {
		t.Fatalf("附件大小不对: %d", a.Size)
	}
	if a.Intro != "给你的 PPT" {
		t.Fatalf("intro 未带上: %q", a.Intro)
	}
	if a.External {
		t.Fatal("工作区内文件不应标记为 External")
	}
}

func TestShowFilesToolExternal(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	ext := filepath.Join(outside, "report.pdf")
	if err := os.WriteFile(ext, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, got := showFilesCtx(ws)
	if _, err := runShowFiles(t, ctx, map[string]any{"files": []string{ext}, "intro": "报告"}); err != nil {
		t.Fatalf("工作区外文件应可展示(只读), got %v", err)
	}
	if len(*got) != 1 || !(*got)[0].External {
		t.Fatalf("工作区外文件应标记 External: %+v", *got)
	}
}

func TestShowFilesToolPartiallyInvalid(t *testing.T) {
	ws := t.TempDir()
	ok := filepath.Join(ws, "a.html")
	if err := os.WriteFile(ok, []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, got := showFilesCtx(ws)
	out, err := runShowFiles(t, ctx, map[string]any{
		"files": []string{"a.html", "missing.pptx"},
		"intro": "页面",
	})
	if err != nil {
		t.Fatalf("部分失败的调用不应整体报错: %v", err)
	}
	if len(*got) != 1 {
		t.Fatalf("应只展示存在的文件, got %d", len(*got))
	}
	if !strings.Contains(out, "未展示") {
		t.Fatalf("返回文本应说明未展示的路径, got %q", out)
	}
}

func TestShowFilesToolErrors(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args map[string]any
	}{
		{"空列表", map[string]any{"files": []string{}, "intro": "x"}},
		{"文件不存在", map[string]any{"files": []string{"nope.pptx"}, "intro": "x"}},
		{"目录", map[string]any{"files": []string{"dir"}, "intro": "x"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, got := showFilesCtx(ws)
			if _, err := runShowFiles(t, ctx, c.args); err == nil {
				t.Fatal("应当报错")
			}
			if len(*got) != 0 {
				t.Fatalf("失败时不应收集附件, got %d", len(*got))
			}
		})
	}
}
