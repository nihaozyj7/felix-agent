package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"felix/agent"
)

func TestWriteModesAndVersion(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "x")
	orig := "\ufeffabc\r\n"
	version := fileVersion([]byte(orig))
	for _, args := range []map[string]any{
		{"mode": "other"}, {"mode": "overwrite"}, {"expected_version": version}, {"mode": "create", "expected_version": version},
	} {
		args["path"], args["content"] = "x", "bad"
		if _, err := callTool(t, "write", ws, args); err == nil {
			t.Errorf("不应允许: %v", args)
		}
	}
	if _, err := os.Stat(full); !os.IsNotExist(err) {
		t.Fatalf("意外建文件: %v", err)
	}
	out, err := callTool(t, "write", ws, map[string]any{"mode": "create", "path": "x", "content": orig})
	if err != nil || !strings.Contains(out, "version="+version) {
		t.Fatalf("新建版本错误:%s %v", out, err)
	}
	if _, err := callTool(t, "write", ws, map[string]any{"mode": "create", "path": "x", "content": "bad"}); err == nil {
		t.Error("create 覆盖已有文件")
	}
	for _, tool := range []string{"write", "edit"} {
		args := map[string]any{"path": "x", "expected_version": fileVersion([]byte("abc\n"))}
		if tool == "edit" {
			args["old"], args["new"] = "abc", "bad"
		} else {
			args["content"] = "bad"
		}
		if _, err := callTool(t, tool, ws, args); err == nil || !strings.Contains(err.Error(), "版本") {
			t.Errorf("%s 未拒绝错误原始版本: %v", tool, err)
		}
	}
	if readFileString(t, full) != orig {
		t.Fatal("失败改动原文")
	}
	if _, err := callTool(t, "write", ws, map[string]any{"path": "x", "content": "updated", "mode": "overwrite", "expected_version": version}); err != nil {
		t.Fatal(err)
	}
	if readFileString(t, full) != "updated" {
		t.Fatal("未覆盖目标")
	}
}

func TestMutationPermission(t *testing.T) {
	ws := t.TempDir()
	outside := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(outside, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := toolWorkspaceCtx(ws)
	approved := context.WithValue(ctx, agent.OutsideWriteKey, true)
	for _, tool := range []string{"write", "edit"} {
		args := map[string]any{"path": outside}
		if tool == "write" {
			args["content"] = "updated"
		} else {
			args["edits"] = []map[string]string{{"old": "updated", "new": "done"}}
		}
		raw := marshalArgs(t, args)
		h := findBuiltinTool(tool).Handler
		if _, err := h(ctx, raw); err == nil {
			t.Fatalf("%s 工作区外未授权写入", tool)
		}
		if _, err := h(approved, raw); err != nil {
			t.Fatalf("%s 已授权仍失败:%v", tool, err)
		}
		if runtime.GOOS != "windows" {
			if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("%s 权限未沿用", tool)
			}
		}
	}
	if err := os.Chmod(outside, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(outside, 0o600)
	if _, err := findBuiltinTool("write").Handler(approved, marshalArgs(t, map[string]any{"path": outside, "content": "bad"})); err == nil {
		t.Fatal("不应覆盖只读文件")
	}
	if readFileString(t, outside) != "done" {
		t.Fatal("只读文件被改动")
	}
}

func TestConcurrentEditAndWriteSameVersion(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "x")
	if err := os.WriteFile(full, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	version := fileVersion([]byte("orig"))
	args := map[string]json.RawMessage{
		"edit":  marshalArgs(t, map[string]any{"path": "x", "old": "orig", "new": "first", "expected_version": version}),
		"write": marshalArgs(t, map[string]any{"path": full, "content": "second", "expected_version": version}),
	}
	start := make(chan struct{})
	done := make(chan error, 2)
	for name, raw := range args {
		go func() { <-start; _, err := findBuiltinTool(name).Handler(toolWorkspaceCtx(ws), raw); done <- err }()
	}
	close(start)
	a, b := <-done, <-done
	if (a == nil) == (b == nil) {
		t.Fatalf("同一版本只能提交一次: %v %v", a, b)
	}
	if got := readFileString(t, full); got != "first" && got != "second" {
		t.Fatalf("提交结果错误:%q", got)
	}
}

func TestMutationCommitRechecksBytes(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "x")
	if err := os.WriteFile(full, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	_, err = mutateFile(toolWorkspaceCtx(ws), "x", "edit", nil, func(_ []byte, _ bool) ([]byte, string, error) {
		if err := os.WriteFile(full, []byte("diff"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		return []byte("bad"), "", nil
	})
	if err == nil || readFileString(t, full) != "diff" {
		t.Fatalf("未保护外部进程改动: %v", err)
	}
	if entries, err := os.ReadDir(ws); err != nil || len(entries) != 1 {
		t.Fatalf("临时文件残留: %v %v", entries, err)
	}
}
