package main

/* ================= ACP 事件富化测试 =================
 *
 * 覆盖 acp_enrich.go 的三块映射:plan 工具结果 → ACP Plan(复用现有 plan.md)、
 * 工具参数 → 文件位置、edit/write 参数里的现成文本 → diff。
 * 直接调 handleEvent,不需要假模型服务。
 */

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"felix/acp"
)

// acpCaptureClient 收集 session/update 载荷(序列化成 map 后再断言字段名)。
type acpCaptureClient struct {
	mu      sync.Mutex
	updates []map[string]any
}

func (c *acpCaptureClient) Update(_ string, update any) error {
	raw, err := json.Marshal(update)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	c.mu.Lock()
	c.updates = append(c.updates, m)
	c.mu.Unlock()
	return nil
}

func (c *acpCaptureClient) RequestPermission(context.Context, acp.RequestPermissionParams) (string, error) {
	return "allow-once", nil
}

// byKind 返回某类 sessionUpdate 的全部载荷。
func (c *acpCaptureClient) byKind(kind string) []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []map[string]any
	for _, u := range c.updates {
		if u["sessionUpdate"] == kind {
			out = append(out, u)
		}
	}
	return out
}

// last 返回最后一个指定类型的载荷,没有则 nil。
func (c *acpCaptureClient) last(kind string) map[string]any {
	all := c.byKind(kind)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

func TestACPPlanUpdateFromSnapshot(t *testing.T) {
	snap := PlanSnapshot{Tasks: []PlanTask{
		{Id: "R1", Text: "改桥接", Done: true},
		{Id: "R2", Text: "写测试"},
		{Id: "R3", Text: "", Done: false}, // 空文本退回编号
	}}
	up := acpPlanUpdateFromSnapshot(snap)
	if up.SessionUpdate != "plan" {
		t.Fatalf("sessionUpdate = %q, want plan", up.SessionUpdate)
	}
	if len(up.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(up.Entries))
	}
	if up.Entries[0].Content != "改桥接" || up.Entries[0].Status != "completed" || up.Entries[0].Priority != "medium" {
		t.Errorf("第一条映射不符: %+v", up.Entries[0])
	}
	if up.Entries[1].Status != "pending" {
		t.Errorf("未完成任务应为 pending: %+v", up.Entries[1])
	}
	if up.Entries[2].Content != "R3" {
		t.Errorf("空文本应退回编号: %+v", up.Entries[2])
	}
}

// plan 工具成功后按现有 plan.md 推送 ACP Plan;清空清单后推空 entries。
func TestACPPlanUpdateOnPlanToolResult(t *testing.T) {
	isolateAppData(t)
	app := newTestApp(t)
	host := newACPHost(app)
	dir := t.TempDir()
	sessionID, err := host.NewSession(context.Background(), acp.NewSessionParams{Cwd: dir})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	s, _ := host.session(sessionID)
	client := &acpCaptureClient{}

	plan := "目标: 做 ACP\n假设: 无\n未验证项: 无\n\n" +
		"- [x] R1: 第一步 | 验证: go test | 依赖: -\n" +
		"- [ ] R2: 第二步 | 验证: - | 依赖: R1\n"
	if err := os.WriteFile(filepath.Join(dir, planFile), []byte(plan), 0o644); err != nil {
		t.Fatal(err)
	}

	ev := func(kind, result string) StreamEvent {
		return StreamEvent{Kind: kind, ConvId: sessionID, RequestId: "req-1", CallId: "call-plan",
			Tool: "plan", Args: `{"action":"check","id":"R2"}`, Result: result}
	}
	if _, term := host.handleEvent(s, client, ev("tool_begin", "")); term {
		t.Fatal("tool_begin 不应结束本轮")
	}
	// plan 工具的 tool_result 只带 Result(与引擎一致:Args 在 begin 上)
	res := StreamEvent{Kind: "tool_result", ConvId: sessionID, RequestId: "req-1", CallId: "call-plan", Tool: "plan", Result: "ok"}
	if _, term := host.handleEvent(s, client, res); term {
		t.Fatal("tool_result 不应结束本轮")
	}
	up := client.last("plan")
	if up == nil {
		t.Fatalf("未推送 plan 更新, got %v", client.updates)
	}
	entries, _ := up["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries 数量 = %d, want 2 (%v)", len(entries), up)
	}
	e0, _ := entries[0].(map[string]any)
	e1, _ := entries[1].(map[string]any)
	if e0["status"] != "completed" || e0["content"] != "第一步" {
		t.Errorf("第一条 = %v", e0)
	}
	if e1["status"] != "pending" || e1["content"] != "第二步" {
		t.Errorf("第二条 = %v", e1)
	}

	// 清除清单(plan clear 删掉 plan.md)后推空 entries,让客户端清掉旧计划
	if err := os.Remove(filepath.Join(dir, planFile)); err != nil {
		t.Fatal(err)
	}
	_, _ = host.handleEvent(s, client, res)
	up = client.last("plan")
	entries, _ = up["entries"].([]any)
	if len(entries) != 0 {
		t.Fatalf("清单已清空, entries 应为空, got %v", entries)
	}
}

// 工具失败时不发 plan 更新。
func TestACPPlanUpdateSkippedOnError(t *testing.T) {
	isolateAppData(t)
	app := newTestApp(t)
	host := newACPHost(app)
	dir := t.TempDir()
	sessionID, err := host.NewSession(context.Background(), acp.NewSessionParams{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := host.session(sessionID)
	client := &acpCaptureClient{}
	_, _ = host.handleEvent(s, client, StreamEvent{Kind: "tool_result", ConvId: sessionID, RequestId: "r", CallId: "c",
		Tool: "plan", Error: "写不进去"})
	if len(client.byKind("plan")) != 0 {
		t.Fatalf("plan 失败不应推送 plan 更新: %v", client.updates)
	}
}

// tool_begin 的 path 参数映射成 locations(相对路径按会话工作区补全;read 带起始行)。
func TestACPToolCallLocations(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}

	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", CallId: "c-read", Tool: "read",
		Args: `{"path":"sub/a.go","start_line":4}`,
	})
	up := client.last("tool_call")
	if up == nil {
		t.Fatal("缺少 tool_call 通知")
	}
	locs, _ := up["locations"].([]any)
	if len(locs) != 1 {
		t.Fatalf("locations = %v, want 1 条", up["locations"])
	}
	loc, _ := locs[0].(map[string]any)
	wantPath := filepath.Join(dir, "sub", "a.go")
	if loc["path"] != wantPath {
		t.Errorf("path = %v, want %v", loc["path"], wantPath)
	}
	if loc["line"] != float64(4) {
		t.Errorf("line = %v, want 4", loc["line"])
	}

	// show_files 的 files 清单逐个给位置
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", CallId: "c-show", Tool: "show_files",
		Args: `{"files":["out/a.png","out/b.png"],"intro":"看图"}`,
	})
	up = client.last("tool_call")
	locs, _ = up["locations"].([]any)
	if len(locs) != 2 {
		t.Fatalf("show_files locations = %v, want 2 条", up["locations"])
	}
	loc, _ = locs[1].(map[string]any)
	if loc["path"] != filepath.Join(dir, "out", "b.png") {
		t.Errorf("第二个位置 = %v", loc)
	}

	// 与文件无关的工具不带 locations
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", CallId: "c-shell", Tool: "pwsh", Args: `{"command":"dir"}`,
	})
	if up = client.last("tool_call"); up["locations"] != nil {
		t.Errorf("命令工具不应带 locations: %v", up["locations"])
	}
}

// tool_result 靠 tool_begin 记下的参数补 locations(结果事件本身不带 Args),
// 并带上 show_files 附件里的绝对路径。
func TestACPToolResultLocationsFromRememberedArgsAndAttachments(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}

	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "write",
		Args: `{"path":"a.txt","content":"hi"}`,
	})
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "write", Result: "已写入",
		Attachments: []Attachment{{Path: filepath.Join(dir, "out.png")}},
	})
	up := client.last("tool_call_update")
	if up == nil {
		t.Fatal("缺少 tool_call_update 通知")
	}
	locs, _ := up["locations"].([]any)
	if len(locs) != 2 {
		t.Fatalf("locations = %v, want 2 条(参数路径 + 附件)", up["locations"])
	}
	if loc, _ := locs[0].(map[string]any); loc["path"] != filepath.Join(dir, "a.txt") {
		t.Errorf("参数路径 = %v", loc)
	}
	if loc, _ := locs[1].(map[string]any); loc["path"] != filepath.Join(dir, "out.png") {
		t.Errorf("附件路径 = %v", loc)
	}
}

// edit 的 old/new 是现成的前后对照 → tool_call_update 带 diff 内容(文本内容仍在)。
func TestACPEditDiffFromArgs(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}
	args := `{"path":"a.txt","old":"foo","new":"bar"}`
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit", Args: args,
	})
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit", Result: "已替换 1 处",
	})
	up := client.last("tool_call_update")
	if up == nil {
		t.Fatal("缺少 tool_call_update 通知")
	}
	items, _ := up["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("content = %v, want 文本 + diff 两项", up["content"])
	}
	if first, _ := items[0].(map[string]any); first["type"] != "content" {
		t.Errorf("第一项应仍是文本结果: %v", first)
	}
	diff, _ := items[1].(map[string]any)
	if diff["type"] != "diff" {
		t.Fatalf("第二项应为 diff: %v", diff)
	}
	if diff["path"] != filepath.Join(dir, "a.txt") {
		t.Errorf("diff.path = %v", diff["path"])
	}
	if diff["oldText"] != "foo" || diff["newText"] != "bar" {
		t.Errorf("diff 前后文本 = %v → %v", diff["oldText"], diff["newText"])
	}
}

// 批量 edit 的每一对 old/new 各发一条 diff。
func TestACPBatchEditDiffs(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}
	args := `{"path":"a.txt","edits":[{"old":"one","new":"1"},{"old":"two","new":"2"}]}`
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: "c2", Tool: "edit", Args: args,
	})
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: "c2", Tool: "edit", Result: "已替换 2 处",
	})
	items, _ := client.last("tool_call_update")["content"].([]any)
	diffs := 0
	for _, it := range items {
		if m, _ := it.(map[string]any); m["type"] == "diff" {
			diffs++
		}
	}
	if diffs != 2 {
		t.Fatalf("diff 项 = %d, want 2 (%v)", diffs, items)
	}
}

// write 只有 mode=create 能确定文件原先不存在,才发 diff(不写 oldText);
// overwrite/upsert 没有旧内容数据,不发 diff。
func TestACPWriteDiffOnlyWhenCreate(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}

	run := func(callId, args string) map[string]any {
		_, _ = host.handleEvent(s, client, StreamEvent{
			Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: callId, Tool: "write", Args: args,
		})
		_, _ = host.handleEvent(s, client, StreamEvent{
			Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: callId, Tool: "write", Result: "已写入",
		})
		return client.last("tool_call_update")
	}

	up := run("c-create", `{"path":"new.txt","content":"hello","mode":"create"}`)
	items, _ := up["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("mode=create 应带 diff, content = %v", up["content"])
	}
	diff, _ := items[1].(map[string]any)
	if diff["newText"] != "hello" {
		t.Errorf("diff.newText = %v", diff["newText"])
	}
	if _, has := diff["oldText"]; has {
		t.Errorf("新文件不应带 oldText: %v", diff)
	}

	for _, args := range []string{
		`{"path":"a.txt","content":"x","mode":"overwrite"}`,
		`{"path":"a.txt","content":"x"}`,
	} {
		up = run("c-other", args)
		items, _ = up["content"].([]any)
		if len(items) != 1 {
			t.Errorf("没有旧内容数据时不应发 diff(%s): %v", args, up["content"])
		}
	}
}

// 工具失败时不发 diff(参数还在也不发)。
func TestACPNoDiffOnFailedTool(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit",
		Args: `{"path":"a.txt","old":"foo","new":"bar"}`,
	})
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit", Error: "未匹配到原文",
	})
	items, _ := client.last("tool_call_update")["content"].([]any)
	for _, it := range items {
		if m, _ := it.(map[string]any); m["type"] == "diff" {
			t.Fatalf("失败的工具结果不应带 diff: %v", items)
		}
	}
}

// 一轮结束(done)清掉没等到 tool_result 的参数暂存,后续同 callId 的结果不会误用旧参数。
func TestACPForgetToolCallsOnDone(t *testing.T) {
	dir := t.TempDir()
	s := &acpSession{id: "s1", ws: dir}
	client := &acpCaptureClient{}
	host := &acpHost{}
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_begin", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit",
		Args: `{"path":"a.txt","old":"foo","new":"bar"}`,
	})
	_, _ = host.handleEvent(s, client, StreamEvent{Kind: "done", ConvId: "s1", RequestId: "r1"})
	_, _ = host.handleEvent(s, client, StreamEvent{
		Kind: "tool_result", ConvId: "s1", RequestId: "r1", CallId: "c1", Tool: "edit", Result: "ok",
	})
	up := client.last("tool_call_update")
	if up == nil {
		t.Fatal("缺少 tool_call_update")
	}
	if _, ok := up["locations"]; ok {
		t.Errorf("参数已清理,不应再有 locations: %v", up["locations"])
	}
	items, _ := up["content"].([]any)
	if len(items) != 1 {
		t.Errorf("参数已清理,不应有 diff: %v", items)
	}
}
