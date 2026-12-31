package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

// plan 工具的测试上下文:工作区指向临时目录(不需要 modal/前端)。
func planTestCtx(ws string) context.Context {
	return context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
}

func callPlanTool(t *testing.T, ws string, args any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	tool := findBuiltinTool("plan")
	if tool == nil {
		t.Fatal("缺少内置工具 plan")
	}
	return tool.Handler(planTestCtx(ws), raw)
}

func readPlanFile(t *testing.T, ws string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ws, planFile))
	if err != nil {
		t.Fatalf("读取 plan.md: %v", err)
	}
	return string(data)
}

// 用应用现有解析器读回磁盘内容,确认 plan 工具写出的格式与任务面板兼容。
func parsedPlanOnDisk(t *testing.T, ws string) PlanSnapshot {
	t.Helper()
	var snap PlanSnapshot
	parsePlan(readPlanFile(t, ws), &snap)
	snap.Exists = true
	return snap
}

// 工具属性:get 只读、写操作不走确认条(应用元数据),schema 合法。
func TestPlanToolRegistration(t *testing.T) {
	tool := findBuiltinTool("plan")
	if tool == nil {
		t.Fatal("缺少内置工具 plan")
	}
	if !tool.NoConfirm {
		t.Error("plan 工具应 NoConfirm:目标固定为工作区 plan.md,不应让用户逐次确认")
	}
	if !tool.ReadOnlyByArgs(json.RawMessage(`{"action":"get"}`)) {
		t.Error("action=get 应判定为只读")
	}
	for _, act := range []string{"set", "check", "clear"} {
		if tool.ReadOnlyByArgs(json.RawMessage(`{"action":"` + act + `"}`)) {
			t.Errorf("action=%s 不应判定为只读", act)
		}
	}
	if len(tool.Schema) == 0 || !json.Valid(tool.Schema) {
		t.Error("plan 工具 schema 不是合法 JSON")
	}
	if got := toolDescription("plan", agent.ToolView{}); strings.TrimSpace(got) == "" {
		t.Error("tool.plan 描述为空")
	}
}

// set 创建清单:宿主序列化成 plan.go 能解析的格式;下标自动生成、字段清理换行/竖线。
func TestPlanToolSetAndRead(t *testing.T) {
	ws := t.TempDir()
	out, err := callPlanTool(t, ws, map[string]any{
		"action":     "set",
		"goal":       "给滚动加动画",
		"assume":     "不改自动跟随",
		"unverified": "手感需用户确认",
		"tasks": []map[string]any{
			{"id": "R1", "text": "点按钮平滑到底 | 带竖线", "verify": "e2e-smooth-scroll", "dep": "-"},
			{"text": "滚轮打断动画", "verify": "npm run build"},
		},
	})
	if err != nil {
		t.Fatalf("set 失败: %v", err)
	}
	if !strings.Contains(out, "(0/2 完成)") || !strings.Contains(out, "未完成: R1, R2") {
		t.Fatalf("set 返回值缺少进度/未完成列表:\n%s", out)
	}
	// 磁盘内容必须是标准格式,并能被应用现有解析器读回。
	snap := parsedPlanOnDisk(t, ws)
	if !snap.Exists || snap.Goal != "给滚动加动画" || len(snap.Tasks) != 2 || snap.Done != 0 {
		t.Fatalf("解析结果不符: %+v", snap)
	}
	if snap.Tasks[0].Id != "R1" || snap.Tasks[0].Text != "点按钮平滑到底 ｜ 带竖线" || snap.Tasks[0].Verify != "e2e-smooth-scroll" {
		t.Fatalf("条目 1 不符: %+v", snap.Tasks[0])
	}
	if snap.Tasks[1].Id != "R2" || snap.Tasks[1].Dep != "-" {
		t.Fatalf("条目 2 编号/默认依赖不符: %+v", snap.Tasks[1])
	}
	if strings.Contains(readPlanFile(t, ws), "| 带竖线") {
		t.Error("文本里的半角竖线应被替换,避免破坏字段分隔")
	}

	// 再次 set 省略头部字段时沿用旧值,不会把目标/假设清空。
	if _, err := callPlanTool(t, ws, map[string]any{
		"action": "set",
		"tasks":  []map[string]any{{"id": "R1", "text": "新任务", "verify": "go test"}},
	}); err != nil {
		t.Fatalf("第二次 set 失败: %v", err)
	}
	snap = parsedPlanOnDisk(t, ws)
	if snap.Goal != "给滚动加动画" || snap.Assume != "不改自动跟随" || snap.Unverified != "手感需用户确认" {
		t.Fatalf("省略头部字段应沿用旧值: %+v", snap)
	}
	if len(snap.Tasks) != 1 || snap.Tasks[0].Text != "新任务" {
		t.Fatalf("set 应整份替换任务列表: %+v", snap.Tasks)
	}
}

// check 勾选/取消与 get 读回。
func TestPlanToolCheckGetClear(t *testing.T) {
	ws := t.TempDir()
	ctx := planTestCtx(ws)
	if _, err := handlePlanTool(ctx, json.RawMessage(`{"action":"set","goal":"目标","tasks":[{"id":"R1","text":"A","verify":"v1"},{"id":"R2","text":"B","verify":"v2"}]}`)); err != nil {
		t.Fatal(err)
	}
	out, err := callPlanTool(t, ws, map[string]any{"action": "check", "id": "r1"})
	if err != nil {
		t.Fatalf("check 失败: %v", err)
	}
	if !strings.Contains(out, "(1/2 完成)") || !strings.Contains(out, "未完成: R2") {
		t.Fatalf("check 返回值不对:\n%s", out)
	}
	snap := parsedPlanOnDisk(t, ws)
	if snap.Done != 1 || !snap.Tasks[0].Done || snap.Tasks[1].Done {
		t.Fatalf("勾选状态不对: %+v", snap)
	}
	// 取消完成标记
	if _, err := callPlanTool(t, ws, map[string]any{"action": "check", "id": "R1", "done": false}); err != nil {
		t.Fatalf("取消勾选失败: %v", err)
	}
	if snap = parsedPlanOnDisk(t, ws); snap.Done != 0 || snap.Tasks[0].Done {
		t.Fatalf("取消勾选未生效: %+v", snap)
	}
	// 未知编号报错并列出当前编号
	if _, err := callPlanTool(t, ws, map[string]any{"action": "check", "id": "R9"}); err == nil || !strings.Contains(err.Error(), "R1, R2") {
		t.Fatalf("未知编号应报错并列出当前编号: %v", err)
	}
	// get 返回当前清单
	getOut, err := callPlanTool(t, ws, map[string]any{"action": "get"})
	if err != nil || !strings.Contains(getOut, "当前任务清单(0/2 完成)") || !strings.Contains(getOut, "目标: 目标") {
		t.Fatalf("get 返回值不对: %q err=%v", getOut, err)
	}
	// clear 删除文件
	if _, err := callPlanTool(t, ws, map[string]any{"action": "clear"}); err != nil {
		t.Fatalf("clear 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, planFile)); !os.IsNotExist(err) {
		t.Fatal("clear 后 plan.md 应不存在")
	}
	// 已无清单时 get 安静返回空状态,check 明确提示先 set
	if getOut, err := callPlanTool(t, ws, map[string]any{"action": "get"}); err != nil || !strings.Contains(getOut, "尚未创建") {
		t.Fatalf("无清单 get 返回值不对: %q err=%v", getOut, err)
	}
	if _, err := callPlanTool(t, ws, map[string]any{"action": "check", "id": "R1"}); err == nil || !strings.Contains(err.Error(), "action=set") {
		t.Fatalf("无清单 check 应提示先 set: %v", err)
	}
}

// 参数校验:空任务、空文本、重复编号、非法编号、非法 action、无工作区。
func TestPlanToolValidation(t *testing.T) {
	ws := t.TempDir()
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"空 tasks", map[string]any{"action": "set", "goal": "x"}, "tasks 不能为空"},
		{"空文本", map[string]any{"action": "set", "tasks": []map[string]any{{"text": "  "}}}, "text 不能为空"},
		{"重复编号", map[string]any{"action": "set", "tasks": []map[string]any{
			{"id": "R1", "text": "a"}, {"id": "r1", "text": "b"},
		}}, "重复"},
		{"非法编号", map[string]any{"action": "set", "tasks": []map[string]any{{"id": "任务一", "text": "a"}}}, "格式不对"},
		{"缺 id", map[string]any{"action": "check"}, "需要传 id"},
		{"非法 action", map[string]any{"action": "upsert"}, "action 必须是"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := callPlanTool(t, ws, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
	if _, err := callPlanTool(t, "", map[string]any{"action": "get"}); err == nil || !strings.Contains(err.Error(), "无工作区") {
		t.Fatalf("无工作区应报错: %v", err)
	}
}

// 协同 agent 不能读写主对话的 plan 工具。
func TestPlanToolCollabHidden(t *testing.T) {
	a := newCollabTestApp(t)
	h := &collabHost{app: a, mainConv: "main-plan", agentId: "cl-plan"}
	for _, s := range h.ToolSchemas(nil, "m", false) {
		fn, _ := s["function"].(map[string]any)
		if fn["name"] == "plan" {
			t.Fatal("协同 agent 的 tool schema 不应包含 plan")
		}
	}
	if _, ok := h.FindTool("plan"); ok {
		t.Fatal("协同 agent 不应 FindTool(plan)")
	}
	if _, err := h.ExecuteTool(context.Background(), "plan", json.RawMessage(`{"action":"get"}`)); err == nil {
		t.Fatal("协同 agent 调用 plan 应被拒绝")
	}
}
