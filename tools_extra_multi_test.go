package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditToolMultiHitHint(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "a.txt")
	orig := "x = 1\ny = 2\nx = 1\n"
	if err := os.WriteFile(full, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": "a.txt", "old": "x = 1", "new": "x = 9"}
	if _, err := callTool(t, "edit", ws, args); err == nil || !strings.Contains(err.Error(), "第 1、3 行") || !strings.Contains(err.Error(), "replace_all") {
		t.Fatalf("多处命中应提示行号与消歧方法: %v", err)
	}
	for _, n := range []int{-1, 0, 3} {
		args["occurrence"] = n
		if _, err := callTool(t, "edit", ws, args); err == nil {
			t.Errorf("occurrence=%d 未拒绝", n)
		}
	}
	args["occurrence"] = 2
	args["replace_all"] = true
	if _, err := callTool(t, "edit", ws, args); err == nil {
		t.Error("occurrence 与 replace_all 不能同时使用")
	}
	if got := readFileString(t, full); got != orig {
		t.Fatalf("失败不应改变内容:%q", got)
	}
	delete(args, "replace_all")
	if _, err := callTool(t, "edit", ws, args); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, full); got != "x = 1\ny = 2\nx = 9\n" {
		t.Errorf("应只改第二处:%q", got)
	}
}

func TestEditBatchOriginalCoordinates(t *testing.T) {
	ws := t.TempDir()
	full := filepath.Join(ws, "a.txt")
	orig := "\ufeffone\r\ntwo\r\none\ntwo\ntail\n"
	if err := os.WriteFile(full, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"old":"one\ntwo","new":"bad"}`,
		`{"edits":[]}`,
		`{"edits":[{"old":"tail","new":"a"}],"old":"two","new":"x"}`,
		`{"edits":[{"old":"tail","new":"a"},{"old":"missing","new":"x"}]}`,
		`{"edits":[{"old":"tail","new":"a"},{"old":"ail","new":"b"}]}`,
		`{"edits":[{"old":"tail","new":null}]}`,
		`{"edits":[{"old":"tail"}]}`,
		`{"edits":[{"path":"another","old":"tail","new":"x"}]}`,
		`{"old":"tail","new":"tail"}`,
	} {
		args := `{"path":"a.txt",` + raw[1:]
		if _, err := findBuiltinTool("edit").Handler(toolWorkspaceCtx(ws), []byte(args)); err == nil {
			t.Errorf("不应允许 %s", args)
		}
		if got := readFileString(t, full); got != orig {
			t.Fatalf("批量失败改动原文:%q", got)
		}
	}
	out, err := callTool(t, "edit", ws, map[string]any{"path": "a.txt", "expected_version": fileVersion([]byte(orig)), "edits": []map[string]any{
		{"old": "tail", "new": ""},
		{"old": "one\ntwo", "replace_all": true, "new": "tail"},
	}})
	want := "\ufefftail\r\ntail\n\n"
	if err != nil || !strings.Contains(out, fileVersion([]byte(want))) || !strings.Contains(out, "已替换 3 处") || readFileString(t, full) != want {
		t.Fatalf("未按原始坐标编辑:%s err=%v", out, err)
	}
}

func TestEditOverlapAndLooseTrailingEOL(t *testing.T) {
	if _, _, _, err := applyReplace("aaa", "aa", "b", false); err == nil {
		t.Error("重叠候选也应判歧义")
	}
	out, _, _, err := applyReplace("a \r\nb \r\ntail\r\n", "a\nb\n", "", false)
	if err != nil || out != "tail\r\n" {
		t.Errorf("宽松匹配应消耗明确给出的换行:%q %v", out, err)
	}
}
