package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ================= diff 与 Add 的规模闸门(R2) =================
 *
 * ch.Patch() 是纯 CPU 且无上限,一轮提交若涉及几百个大文件,生成 unified diff
 * 会把「回复收尾」拖成十几秒。这里确认两道闸都生效:文件数上限与单文件体积上限。
 */

func TestWorkspaceDiffFileCountLimit(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-diff-limit"
	a.CreateWorkspace(conv)
	ws := testWorkspacePath(conv)

	// 首次提交建立父提交(diff 需要对比基准)
	if err := os.WriteFile(filepath.Join(ws, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "基线", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("基线提交失败: %+v", r)
	}

	// 第二轮:变更文件数超过 diffMaxFiles
	n := diffMaxFiles + 50
	for i := 0; i < n; i++ {
		p := filepath.Join(ws, fmt.Sprintf("f%04d.txt", i))
		if err := os.WriteFile(p, []byte("line\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := a.CommitWorkspace(conv, "批量", "", json.RawMessage(`[]`))
	if !r.Committed || r.Diff == nil {
		t.Fatalf("应产生带 diff 的提交: %+v", r)
	}
	if r.Diff.Total != n {
		t.Fatalf("变更文件总数应为 %d, got %d", n, r.Diff.Total)
	}
	if r.Diff.Skipped != 50 {
		t.Fatalf("应有 50 个文件被跳过 diff 生成, got %d", r.Diff.Skipped)
	}
	withPatch := 0
	for _, f := range r.Diff.Files {
		if f.Diff != "" {
			withPatch++
		}
	}
	if withPatch != diffMaxFiles {
		t.Fatalf("生成 diff 的文件数应为 %d, got %d", diffMaxFiles, withPatch)
	}
	// 被跳过的那批必须带原因,前端才能解释「为什么没有内容」
	noted := 0
	for _, f := range r.Diff.Files {
		if strings.Contains(f.Note, "变更文件过多") {
			noted++
		}
	}
	if noted != 50 {
		t.Fatalf("应有 50 个文件带「变更文件过多」说明, got %d", noted)
	}
}

func TestWorkspaceDiffFileSizeLimit(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-diff-size"
	a.CreateWorkspace(conv)
	ws := testWorkspacePath(conv)

	if err := os.WriteFile(filepath.Join(ws, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.CommitWorkspace(conv, "基线", "", json.RawMessage(`[]`)); !r.Committed {
		t.Fatalf("基线提交失败: %+v", r)
	}

	// 超过 diffMaxFileBytes 的文本文件:不生成 diff,只报文件名 + 原因
	big := strings.Repeat("0123456789abcdef", (diffMaxFileBytes/(16))+1024)
	if err := os.WriteFile(filepath.Join(ws, "big.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	small := "x\n"
	if err := os.WriteFile(filepath.Join(ws, "small.txt"), []byte(small), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.CommitWorkspace(conv, "大文件", "", json.RawMessage(`[]`))
	if !r.Committed || r.Diff == nil {
		t.Fatalf("应产生带 diff 的提交: %+v", r)
	}
	if r.Diff.Skipped != 1 {
		t.Fatalf("应只有大文件被跳过, got skipped=%d", r.Diff.Skipped)
	}
	for _, f := range r.Diff.Files {
		switch f.Path {
		case "big.txt":
			if f.Diff != "" {
				t.Fatalf("大文件不应生成 diff, got %d 字节", len(f.Diff))
			}
			if !strings.Contains(f.Note, "未生成 diff") {
				t.Fatalf("大文件应带未生成原因, got %q", f.Note)
			}
		case "small.txt":
			if f.Diff == "" || !strings.Contains(f.Diff, "+x") {
				t.Fatalf("小文件应正常生成 diff, got %q", f.Diff)
			}
		}
	}
}
