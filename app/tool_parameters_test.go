package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 直接检查注册时的参数,避免渲染层对非法 JSON 的 object 兜底掩盖问题。
type toolParamSchema struct {
	Type        string                     `json:"type"`
	Required    []string                   `json:"required"`
	Properties  map[string]toolParamSchema `json:"properties"`
	Description string                     `json:"description"`
	Enum        []string                   `json:"enum"`
	MinItems    int                        `json:"minItems"`
}

func registeredParams(t *testing.T, name string) toolParamSchema {
	t.Helper()
	tool := findBuiltinTool(name)
	if tool == nil {
		t.Fatalf("未注册 %s", name)
	}
	var params toolParamSchema
	if err := json.Unmarshal(tool.Schema, &params); err != nil {
		t.Fatalf("%s 参数解析失败: %v", name, err)
	}
	return params
}

func TestToolMutationRequiresExplicitString(t *testing.T) {
	for _, tc := range []struct {
		tool, field, afterEmpty string
	}{
		{"edit", "new", "ac"},
		{"write", "content", ""},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			params := registeredParams(t, tc.tool)
			if params.Properties[tc.field].Type != "string" {
				t.Fatalf("%s 必须声明为字符串", tc.field)
			}
			// edit 的 old/new 与 edits 二选一,不能全列为顶层必填。
			if tc.tool == "write" && !slices.Contains(params.Required, tc.field) {
				t.Fatalf("%s 必须声明为必填", tc.field)
			}
			if tc.tool == "edit" && (slices.Contains(params.Required, tc.field) || params.Properties["edits"].MinItems != 1) {
				t.Fatal("edit 必须允许改传非空 edits 数组")
			}
			ws := t.TempDir()
			path := filepath.Join(ws, "x.txt")
			if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"path": "x.txt"}
			if tc.tool == "edit" {
				args["old"] = "b"
			}
			for _, step := range []string{"missing", "null", "empty"} {
				want := "abc"
				switch step {
				case "null":
					args[tc.field] = nil
				case "empty":
					args[tc.field] = ""
					want = tc.afterEmpty
				}
				_, err := callTool(t, tc.tool, ws, args)
				if step == "empty" {
					if err != nil {
						t.Fatalf("显式空字符串应成功: %v", err)
					}
				} else if err == nil || !strings.Contains(err.Error(), tc.field) {
					t.Errorf("%s 应报 %s 参数错误,得到 %v", step, tc.field, err)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Fatalf("%s 后文件内容 = %q, err=%v,想要 %q", step, data, err, want)
				}
			}
		})
	}
}

func TestToolNumericParameters(t *testing.T) {
	for _, tc := range []struct{ tool, field, want string }{
		{"ls", "depth", "integer"}, {"ls", "offset", "integer"},
		{"read", "start_line", "integer"}, {"read", "end_line", "integer"},
		{"background", "offset", "integer"},
		{"agent_inbox", "limit", "integer"}, {"agent_transcript", "limit", "integer"},
		{shellToolName(), "timeout", "number"}, {"background", "timeout", "number"},
		{"agent_wait", "timeout_sec", "number"},
	} {
		if got := registeredParams(t, tc.tool).Properties[tc.field].Type; got != tc.want {
			t.Errorf("%s.%s 类型 = %q,想要 %q", tc.tool, tc.field, got, tc.want)
		}
	}
}

func TestWaitEventParameterSupportsCombinations(t *testing.T) {
	event := registeredParams(t, "agent_wait").Properties["event"]
	if event.Type != "string" || len(event.Enum) != 0 {
		t.Fatal("event 必须支持逗号分隔的事件组合,不能只列举部分组合")
	}
	for _, ev := range []string{collabWaitAny, collabWaitMessage, collabWaitReport, collabWaitDone, collabWaitRound, collabWaitStatus} {
		if !strings.Contains(event.Description, ev) {
			t.Errorf("event 描述未列出 %s", ev)
		}
	}
}

func TestToolNonEmptyLists(t *testing.T) {
	for _, tc := range []struct{ tool, field string }{{"plan", "tasks"}, {"show_files", "files"}, {"ask_user", "questions"}} {
		if got := registeredParams(t, tc.tool).Properties[tc.field].MinItems; got != 1 {
			t.Errorf("%s.%s 的 minItems = %d,想要 1", tc.tool, tc.field, got)
		}
	}
}
