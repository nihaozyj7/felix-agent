package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

/* ================= ask_user 表单提问工具 ================= */

// TestParseAskForm 表单定义校验
func TestParseAskForm(t *testing.T) {
	cases := []struct {
		name    string
		args    string
		wantErr string // 空表示应通过
	}{
		{
			name:    "合法表单",
			args:    `{"questions":[{"id":"a","title":"选方案","type":"single","options":["x","y"]},{"id":"b","title":"标签","type":"multi","options":["p","q"]},{"id":"c","title":"名称","type":"text"}]}`,
			wantErr: "",
		},
		{"空 questions", `{"questions":[]}`, "至少需要 1 项"},
		{"缺 id", `{"questions":[{"title":"x","type":"text"}]}`, "缺少 id"},
		{"缺 title", `{"questions":[{"id":"a","type":"text"}]}`, "缺少 title"},
		{"single 无 options", `{"questions":[{"id":"a","title":"x","type":"single"}]}`, "需提供 options"},
		{"未知 type 无选项→输入框", `{"questions":[{"id":"a","title":"x","type":"bad"}]}`, ""},
		{"未知 type 有选项→多选", `{"questions":[{"id":"a","title":"x","type":"checkbox","options":["p","q"]}]}`, ""},
		{"大小写归一", `{"questions":[{"id":"a","title":"x","type":"SINGLE","options":["p"]}]}`, ""},
		{"id 重复", `{"questions":[{"id":"a","title":"x","type":"text"},{"id":"a","title":"y","type":"text"}]}`, "id 重复"},
		{"text 题的 allowOther 静默清掉", `{"questions":[{"id":"a","title":"x","type":"text","allowOther":true}]}`, ""},
		{
			name:    "条件题合法",
			args:    `{"questions":[{"id":"a","title":"选方案","type":"single","options":["x","y"],"allowOther":true},{"id":"b","title":"细节","type":"text","showIf":{"id":"a","values":["x"]}}]}`,
			wantErr: "",
		},
		{"条件题父题不存在", `{"questions":[{"id":"a","title":"x","type":"text","showIf":{"id":"zz","values":["x"]}}]}`, "showIf.id 不存在"},
		{"条件题指向自己", `{"questions":[{"id":"a","title":"x","type":"single","options":["x"],"showIf":{"id":"a","values":["x"]}}]}`, "不能指向自己"},
		{"条件题缺 values", `{"questions":[{"id":"a","title":"x","type":"single","options":["x"]},{"id":"b","title":"y","type":"text","showIf":{"id":"a"}}]}`, "showIf.values 不能为空"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseAskForm(json.RawMessage(c.args))
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("应通过,却报错: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("应报含 %q 的错误,got %v", c.wantErr, err)
			}
		})
	}
}

// TestAskUserForm 工具端到端:Handler 发 tool_form 事件并阻塞,AnswerForm 回传回答
func TestAskUserForm(t *testing.T) {
	a := &App{formMap: map[string]*formEntry{}}
	formCh := make(chan StreamEvent, 1)
	a.emitHook = func(ev StreamEvent) { formCh <- ev }

	ctx := context.Background()
	ctx = context.WithValue(ctx, agentCtxKey("app"), a)
	ctx = context.WithValue(ctx, agentCtxKey("convId"), "c1")
	ctx = context.WithValue(ctx, agentCtxKey("callId"), "call-1")
	ctx = context.WithValue(ctx, agentCtxKey("requestId"), "r1")

	tool := findBuiltinTool("ask_user")
	if tool == nil {
		t.Fatal("ask_user 缺失")
	}

	done := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		res, err := tool.Handler(ctx, json.RawMessage(`{"questions":[{"id":"a","title":"方案","type":"single","options":["x","y"]}]}`))
		if err != nil {
			errCh <- err
		} else {
			done <- res
		}
	}()

	// 等待 tool_form 事件
	select {
	case ev := <-formCh:
		if ev.Kind != "tool_form" {
			t.Fatalf("期望 tool_form,got %s", ev.Kind)
		}
		if ev.CallId != "call-1" {
			t.Fatalf("callId = %q,期望 call-1", ev.CallId)
		}
		if ev.Tool != "ask_user" {
			t.Fatalf("tool = %q", ev.Tool)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 tool_form 事件")
	}

	// 回传回答
	a.AnswerForm("call-1", "方案：x")

	select {
	case res := <-done:
		// 末尾会附带「(用户填写耗时 N 秒)」,这里只校验回答正文
		if !strings.HasPrefix(res, "方案：x") {
			t.Fatalf("res = %q,期望以「方案：x」开头", res)
		}
	case err := <-errCh:
		t.Fatalf("Handler 报错: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Handler 未返回")
	}
}

// TestParseAskFormForcesAllowOther 每道选择题一律附带「其他…」自由输入,
// 不取决于模型是否传 allowOther:模型给的选项常不可靠,用户必须能自己写答案。
func TestParseAskFormForcesAllowOther(t *testing.T) {
	out, err := parseAskForm(json.RawMessage(`{"questions":[
		{"id":"a","title":"选方案","type":"single","options":["x","y"]},
		{"id":"b","title":"标签","type":"multi","options":["p"],"allowOther":false},
		{"id":"c","title":"名称","type":"text"}]}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	var form struct {
		Questions []askFormQuestion `json:"questions"`
	}
	if err := json.Unmarshal([]byte(out), &form); err != nil {
		t.Fatalf("回解析失败: %v", err)
	}
	if len(form.Questions) != 3 {
		t.Fatalf("题数 = %d,期望 3", len(form.Questions))
	}
	if !form.Questions[0].AllowOther || !form.Questions[1].AllowOther {
		t.Fatalf("选择题应强制 AllowOther=true,got single=%v multi=%v",
			form.Questions[0].AllowOther, form.Questions[1].AllowOther)
	}
	if form.Questions[2].AllowOther {
		t.Fatal("text 题不应带 allowOther(输入框本来就能自由填写)")
	}
}

// TestAskUserNoEngineTimeout ask_user 必须标记 NoTimeout:
// 引擎对普通工具套 300s 硬超时,而用户填表可能更久——套上去会「用户没提交,
// 工具却已被取消」,agent 自己继续跑,前端表单面板变成点不动的僵尸。
func TestAskUserNoEngineTimeout(t *testing.T) {
	tool := findBuiltinTool("ask_user")
	if tool == nil {
		t.Fatal("ask_user 缺失")
	}
	if !tool.NoTimeout {
		t.Fatal("ask_user 应标记 NoTimeout(等用户填写不受引擎 300s 硬超时限制)")
	}
}

// TestAskUserFormMissingCallId 缺 callId 上下文应直接报错
func TestAskUserFormMissingCallId(t *testing.T) {
	a := &App{formMap: map[string]*formEntry{}}
	a.emitHook = func(ev StreamEvent) {} // 不应发事件

	ctx := context.WithValue(context.Background(), agentCtxKey("app"), a)
	tool := findBuiltinTool("ask_user")
	if tool == nil {
		t.Fatal("ask_user 缺失")
	}
	if _, err := tool.Handler(ctx, json.RawMessage(`{"questions":[{"id":"a","title":"x","type":"text"}]}`)); err == nil ||
		!strings.Contains(err.Error(), "callId") {
		t.Fatalf("缺 callId 应报错,got %v", err)
	}
}
