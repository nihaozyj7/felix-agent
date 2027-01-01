package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 未知参数必须报错:裸 json.Unmarshal 会把拼错的参数名静默忽略、落回默认值,
// 工具照样「成功」返回,模型只看到结果范围不对却查不出原因。
func TestBuiltinToolsRejectUnknownArgs(t *testing.T) {
	for _, tool := range builtinTools {
		t.Run(tool.Name, func(t *testing.T) {
			_, err := tool.Handler(context.Background(), json.RawMessage(`{"no_such_param":1}`))
			if err == nil || !strings.Contains(err.Error(), "未知字段") || !strings.Contains(err.Error(), "no_such_param") {
				t.Fatalf("未知参数应报错并点名该字段,得到 %v", err)
			}
		})
	}
}

// grep 的目录参数叫 dir,没有 path:传 path 曾会被静默忽略并退化成搜整个工作区。
// 现在必须报错,并在提示里列出可用参数(含 dir)。
func TestGrepRejectsPathInsteadOfDir(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "src", "a.go"), []byte("needle"))
	tool := findBuiltinTool("grep")
	if tool == nil {
		t.Fatal("grep 未注册")
	}
	_, err := tool.Handler(toolWorkspaceCtx(ws), json.RawMessage(`{"pattern":"needle","path":"src"}`))
	if err == nil {
		t.Fatal("给 grep 传 path 应报错,不能静默搜整个工作区")
	}
	for _, want := range []string{`未知字段 "path"`, "dir"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误信息应含 %q,得到 %v", want, err)
		}
	}
	// 正确参数仍照常工作,且确实收窄到 src/(命中路径相对 dir 显示)。
	out, err := tool.Handler(toolWorkspaceCtx(ws), json.RawMessage(`{"pattern":"needle","dir":"src"}`))
	if err != nil || !strings.Contains(out, "a.go") {
		t.Fatalf("dir 参数失效: %q %v", out, err)
	}
}

// 嵌套参数对象(view_image 的 crop / grid)也拒绝未知字段:拼错 width 曾经
// 会静默退化成「看整张图」。
func TestNestedArgsRejectUnknownFields(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "shot.png"), minPNG)
	for _, tc := range []struct{ args, field string }{
		{`{"path":"shot.png","crop":{"width":10}}`, "width"},
		{`{"path":"shot.png","grid":{"step":10,"sizes":1}}`, "sizes"},
	} {
		tool := findBuiltinTool("view_image")
		_, err := tool.Handler(viewImageCtx(ws, true, nil), json.RawMessage(tc.args))
		if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), "未知字段") {
			t.Errorf("%s 应报未知字段 %s,得到 %v", tc.args, tc.field, err)
		}
	}
}

// ask_user 嵌套在 questions 里的字段同样严格校验。
func TestAskFormRejectsUnknownQuestionField(t *testing.T) {
	_, err := parseAskForm(json.RawMessage(`{"questions":[{"id":"a","title":"x","type":"text","requiredFlag":true}]}`))
	if err == nil || !strings.Contains(err.Error(), "requiredFlag") || !strings.Contains(err.Error(), "未知字段") {
		t.Fatalf("问句里的未知字段应报错,得到 %v", err)
	}
}

// 未知字段错误要列出这一层接受的参数,模型才能自查拼写。
func TestUnknownArgErrorListsKnownFields(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := callTool(t, "ls", ws, map[string]any{"pth": "."})
	if err == nil {
		t.Fatal("ls 未知参数应报错")
	}
	for _, want := range []string{`未知字段 "pth"`, "path", "depth", "filter"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误信息应含 %q,得到 %v", want, err)
		}
	}
}
