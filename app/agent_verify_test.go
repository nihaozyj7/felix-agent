package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"felix/agent"
)

// 验证工作区路径安全:write 拒绝逃逸
func TestPathInWorkspace(t *testing.T) {
	ws := `C:\ws\conv1`
	cases := []struct {
		target string
		want   bool
	}{
		{`C:\ws\conv1`, true},
		{`C:\ws\conv1\a.txt`, true},
		{`C:\ws\conv1\sub\b.md`, true},
		{`C:\ws\conv1\..\evil.txt`, false},
		{`C:\ws\other\c.txt`, false},
		{`C:\..\..\etc\passwd`, false},
	}
	for _, c := range cases {
		if got := pathInWorkspace(ws, c.target); got != c.want {
			t.Errorf("pathInWorkspace(%q, %q) = %v, want %v", ws, c.target, got, c.want)
		}
	}
}

// 验证工具路径解析:相对路径(裸文件名 / ./ 前缀)锚定工作区,绝对路径原样
func TestResolveInWorkspace(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	noWs := context.Background()

	cases := []struct {
		name string
		ctx  context.Context
		in   string
		want string
		err  bool
	}{
		{"空路径报错", ctx, "  ", "", true},
		{"无工作区时相对路径报错", noWs, "a.txt", "", true},
		{"裸文件名锚定工作区", ctx, "a.txt", filepath.Join(ws, "a.txt"), false},
		{"./ 前缀锚定工作区", ctx, "./sub/b.md", filepath.Join(ws, "sub", "b.md"), false},
		{"子目录相对路径", ctx, "docs/readme.md", filepath.Join(ws, "docs", "readme.md"), false},
		{"绝对路径原样返回", ctx, `C:\ws\other\c.txt`, filepath.Clean(`C:\ws\other\c.txt`), false},
		{"含 .. 的相对路径被 Clean", ctx, "a/../b.txt", filepath.Join(ws, "b.txt"), false},
	}
	for _, c := range cases {
		got, err := resolveInWorkspace(c.ctx, c.in)
		if c.err {
			if err == nil {
				t.Errorf("%s: 期望报错,得到 %q", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: 意外错误 %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// 验证写工具路径解析:相对路径锚定工作区;工作区内绝对路径可用;工作区外绝对路径被拒
func TestResolveWritePath(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)

	inside := filepath.Join(ws, "a.txt")
	outside := filepath.Join(t.TempDir(), "evil.txt")

	cases := []struct {
		name string
		in   string
		want string
		err  bool
	}{
		{"相对路径锚定工作区", "a.txt", filepath.Join(ws, "a.txt"), false},
		{"./ 前缀锚定工作区", "./sub/b.md", filepath.Join(ws, "sub", "b.md"), false},
		{"工作区内绝对路径可用", inside, inside, false},
		{"工作区外绝对路径被拒", outside, "", true},
		{"含 .. 逃逸被拒", "a/../../evil.txt", "", true},
	}
	for _, c := range cases {
		got, err := resolveWritePath(ctx, c.in)
		if c.err {
			if err == nil {
				t.Errorf("%s: 期望报错,得到 %q", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: 意外错误 %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// 验证工作区外写入:默认拒绝;带用户授权标记时放行;越界判定供引擎强制确认
func TestOutsideWorkspaceWrite(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "evil.txt")
	base := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	approved := context.WithValue(base, agent.OutsideWriteKey, true)

	/* 1) 未授权:工作区外绝对路径仍被拒 */
	if _, err := resolveWritePath(base, outside); err == nil {
		t.Fatalf("未授权时工作区外写入应被拒绝")
	}
	/* 2) 已授权:放行 */
	got, err := resolveWritePath(approved, outside)
	if err != nil {
		t.Fatalf("已授权时工作区外写入应放行,got err %v", err)
	}
	if got != outside {
		t.Fatalf("got %q, want %q", got, outside)
	}
	/* 3) 含 .. 逃逸同时已授权也应放行(目标解析为绝对路径) */
	if _, err := resolveWritePath(approved, filepath.Join(ws, "..", "x.txt")); err != nil {
		t.Fatalf("已授权逃逸路径应放行: %v", err)
	}

	/* 4) outsideWriteTarget:工作区内 → 空串,写工具外 → 空串,越界 → 绝对路径 */
	mk := func(m map[string]string) json.RawMessage {
		b, _ := json.Marshal(m)
		return b
	}
	if v := outsideWriteTarget("write", mk(map[string]string{"path": "a.txt"}), ws); v != "" {
		t.Errorf("工作区内不应判越界,got %q", v)
	}
	if v := outsideWriteTarget("write", mk(map[string]string{"path": outside}), ws); v != outside {
		t.Errorf("工作区外应判越界,got %q", v)
	}
	if v := outsideWriteTarget("edit", mk(map[string]string{"path": outside}), ws); v != outside {
		t.Errorf("edit 工作区外应判越界,got %q", v)
	}
	if v := outsideWriteTarget("read", mk(map[string]string{"path": outside}), ws); v != "" {
		t.Errorf("只读工具不应判越界,got %q", v)
	}
	if v := outsideWriteTarget("write", mk(map[string]string{"path": outside}), ""); v != "" {
		t.Errorf("无工作区时不应判越界,got %q", v)
	}
}

// 验证变更文件登记:去重、存相对工作区路径(登记本身不再触发自动展示,
// 交付由模型按需调用 show_files 完成)
func TestChangedFiles(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	ctx = context.WithValue(ctx, agentCtxKey("changedFiles"), &[]string{})

	f1 := filepath.Join(ws, "a.txt")
	f2 := filepath.Join(ws, "sub", "b.md")
	if err := os.MkdirAll(filepath.Dir(f2), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f1, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}

	noteChangedFile(ctx, f1)
	noteChangedFile(ctx, f1) // 重复登记应去重
	noteChangedFile(ctx, f2)
	noteChangedFile(ctx, filepath.Join(ws, "gone.txt"))

	lst := *ctxChangedFiles(ctx)
	if len(lst) != 3 {
		t.Fatalf("登记数量 = %d, want 3(%v)", len(lst), lst)
	}
	if lst[0] != "a.txt" {
		t.Errorf("首个登记应为相对路径 a.txt,got %q", lst[0])
	}
}

// 验证 go-git 提交 + 回退流程(临时工作区)
func TestGitCommitRevert(t *testing.T) {
	tmp := t.TempDir()
	file := filepath.Join(tmp, "plan.md")
	if err := os.WriteFile(file, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	gitCommitAll := func(msg string) string {
		repo, err := git.PlainInit(tmp, false)
		if err == git.ErrRepositoryAlreadyExists {
			repo, err = git.PlainOpen(tmp)
		}
		if err != nil {
			t.Fatal(err)
		}
		wt, err := repo.Worktree()
		if err != nil {
			t.Fatal(err)
		}
		if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
			t.Fatal(err)
		}
		h, err := wt.Commit(msg, &git.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@t", When: time.Now()}})
		if err != nil {
			t.Fatal(err)
		}
		return h.String()
	}
	gitFirstHash := func() string {
		repo, err := git.PlainOpen(tmp)
		if err != nil {
			t.Fatal(err)
		}
		iter, err := repo.Log(&git.LogOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer iter.Close()
		iter.ForEach(func(c *object.Commit) error {
			t.Logf("commit %s %s", c.Hash.String()[:7], c.Message)
			return nil
		})
		head, _ := repo.Head()
		return head.Hash().String()
	}
	gitReset := func(hash string) {
		repo, err := git.PlainOpen(tmp)
		if err != nil {
			t.Fatal(err)
		}
		wt, err := repo.Worktree()
		if err != nil {
			t.Fatal(err)
		}
		if err := wt.Reset(&git.ResetOptions{Commit: plumbing.NewHash(hash), Mode: git.HardReset}); err != nil {
			t.Fatal(err)
		}
	}

	// 首次提交
	gitCommitAll("first")
	first := gitFirstHash()
	if len(first) == 0 {
		t.Fatal("no first commit")
	}

	// 修改 + 第二次提交
	if err := os.WriteFile(file, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCommitAll("second")
	if got, _ := os.ReadFile(file); string(got) != "v2" {
		t.Fatal("expected v2 before revert")
	}

	// 回退到第一次提交
	gitReset(first)
	if got, _ := os.ReadFile(file); string(got) != "v1" {
		t.Fatalf("after revert want v1, got %q", got)
	}
}

// 验证 skill frontmatter 解析
func TestParseSkillFrontmatter(t *testing.T) {
	content := "---\nname: web-research\ndescription: 联网调研\n---\n# 正文\n步骤…"
	name, desc := parseSkillFrontmatter(content, "fallback")
	if name != "web-research" || desc != "联网调研" {
		t.Fatalf("got name=%q desc=%q", name, desc)
	}
	// 无 frontmatter → 回退目录名
	n2, _ := parseSkillFrontmatter("# 无 frontmatter", "mydir")
	if n2 != "mydir" {
		t.Fatalf("fallback name = %q", n2)
	}
}

// 验证 memory(action=remove) 空关键字被拒绝
func TestForgetEmptyKeywordRejected(t *testing.T) {
	ws := t.TempDir()
	if err := rewriteMemoryFile(ws, memoryFile, "- a\n- b\n"); err != nil {
		t.Fatal(err)
	}
	tool := findBuiltinTool("memory")
	if tool == nil {
		t.Fatal("memory tool missing")
	}
	_, err := tool.Handler(context.Background(), json.RawMessage(`{"action":"remove","keyword":"","scope":"project"}`))
	if err == nil || !strings.Contains(err.Error(), "keyword") {
		t.Fatalf("expected empty keyword error, got %v", err)
	}
}

// 验证命令执行工具的必选参数与权限标记(工具名随本机 shell 变化)
func TestRunCommandRequiredArgs(t *testing.T) {
	tool := findBuiltinTool(shellToolName())
	if tool == nil {
		t.Fatal("命令执行工具未注册")
	}
	// 缺 command → 拒绝;purpose/impact 已移除,不再要求
	_, err := tool.Handler(context.Background(), json.RawMessage(`{"command":"  "}`))
	if err == nil || !strings.Contains(err.Error(), "command") {
		t.Fatalf("expected command error, got %v", err)
	}
	// 权限标记:不再逐次询问(危险命令交给工具内部的极危黑名单),
	// 且自带超时(引擎不再额外套 300s)
	if !tool.NoConfirm || tool.AlwaysAsk || !tool.NoTimeout {
		t.Fatal("命令工具应标记 NoConfirm/NoTimeout,且不再是 AlwaysAsk")
	}
}

// 验证 run_command 超时:超时后强制终止并返回超时错误(阻塞期间被中断)
func TestRunCommandTimeout(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	command := "sleep 10"
	if runtime.GOOS == "windows" {
		command = "powershell -NoProfile -Command Start-Sleep 10"
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 1})
	start := time.Now()
	_, err := runCommand(ctx, args)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	// 超时 kill 应在几秒内返回,而不是等命令自然结束(10s)
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("timeout kill too slow: %v", elapsed)
	}
}

// 验证含双引号的命令正确执行(Windows cmd /c 引号转义回归测试)
func TestRunCommandQuotes(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	command := `echo "hello world"`
	if runtime.GOOS != "windows" {
		command = `echo "hello world"`
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 5})
	result, err := runCommand(ctx, args)
	if err != nil {
		t.Fatalf("runCommand error: %v", err)
	}
	if !strings.Contains(result, "hello world") {
		t.Fatalf("expected output 'hello world', got %q", result)
	}
}

// 验证输出编码归一化:GBK 字节(中文 Windows 子进程输出)转 UTF-8,合法 UTF-8 原样
func TestDecodeOutput(t *testing.T) {
	// GBK 编码的 "中文输出"
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4, 0xCA, 0xE4, 0xB3, 0xF6}
	if got := decodeOutput(gbk); got != "中文输出" {
		t.Fatalf("GBK decode = %q", got)
	}
	if got := decodeOutput([]byte("hello 世界")); got != "hello 世界" {
		t.Fatalf("UTF-8 passthrough = %q", got)
	}
}

// 验证中文输出不乱码(Windows:无 BOM UTF-8 批处理 + chcp 65001)
func TestRunCommandChineseOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	args, _ := json.Marshal(map[string]any{"command": "echo 中文输出测试", "timeout": 5})
	result, err := runCommand(ctx, args)
	if err != nil {
		t.Fatalf("runCommand error: %v", err)
	}
	if !strings.Contains(result, "中文输出测试") {
		t.Fatalf("expected Chinese output, got %q", result)
	}
}

// 命令工具不再逐次询问:任何权限模式下都直接放行(危险命令由工具内部的
// 极危黑名单拒绝),不再出现确认条。
func TestRunCommandNoConfirmAlwaysAllowed(t *testing.T) {
	tool := findBuiltinTool(shellToolName())
	if tool == nil || !tool.NoConfirm {
		t.Fatal("命令执行工具应为 NoConfirm")
	}
	a := &App{toolAskMap: map[string]*toolAskEntry{}}
	for _, mode := range []string{"ask", "auto", "yolo"} {
		allowed, why := a.permissionDecide(tool, Settings{PermissionMode: mode}, "call-"+mode)
		if !allowed {
			t.Fatalf("%s 模式应直接放行,got allowed=%v why=%q", mode, allowed, why)
		}
	}
}

// 验证流式解析:文本/思考增量实时回调,tool_calls 增量跨 chunk 正确拼接
func TestStreamLLMWithTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		lines := []string{
			`{"choices":[{"delta":{"content":"你好"}}]}`,
			`{"choices":[{"delta":{"content":"世界"}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"想一下"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"grep","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"a.txt\"}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"pattern\":\"foo\"}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"reasoning_tokens":3}}`,
		}
		for _, l := range lines {
			fmt.Fprint(w, "data: "+l+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var gotContent, gotThink strings.Builder
	var toolStarts []string
	resp, err := (&App{}).streamLLMWithTools(context.Background(), srv.URL, "k", "m", "", nil, nil, thinkingHigh, 0,
		func(segId, d string) { gotThink.WriteString(d) },
		func(segId string) {},
		func(segId, d string) { gotContent.WriteString(d) },
		func(index int, name string) { toolStarts = append(toolStarts, name) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if gotContent.String() != "你好世界" {
		t.Fatalf("content = %q", gotContent.String())
	}
	if gotThink.String() != "想一下" {
		t.Fatalf("think = %q", gotThink.String())
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("want 2 tool calls, got %d", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[0].Function.Name != "read" {
		t.Fatalf("tc0 = %+v", resp.ToolCalls[0])
	}
	if resp.ToolCalls[0].Function.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("tc0 args = %q", resp.ToolCalls[0].Function.Arguments)
	}
	if resp.ToolCalls[1].Function.Name != "grep" || resp.ToolCalls[1].Function.Arguments != `{"pattern":"foo"}` {
		t.Fatalf("tc1 = %+v args=%q", resp.ToolCalls[1], resp.ToolCalls[1].Function.Arguments)
	}
	if resp.Usage.PromptTokens != 10 || resp.Usage.CompletionTokens != 5 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if resp.Usage.ReasoningTokens != 3 {
		t.Fatalf("reasoning tokens = %d, want 3", resp.Usage.ReasoningTokens)
	}
	// 工具名应在流中(拼完 arguments 前)即上报
	if len(toolStarts) != 2 || toolStarts[0] != "read" || toolStarts[1] != "grep" {
		t.Fatalf("toolStarts = %v", toolStarts)
	}
}

// 验证单工具权限覆盖(ToolPermissions):全局 auto/yolo 下写工具设 ask 均需确认,
// 设 auto 放行;只读工具忽略覆盖直接放行
func TestToolPermissionOverride(t *testing.T) {
	a := &App{toolAskMap: map[string]*toolAskEntry{}}
	tool := &Tool{Name: "write"}

	// 全局 auto + 单工具 ask → 未确认拒绝(why=ask)
	allowed, why := a.permissionDecide(tool, Settings{PermissionMode: "auto", ToolPermissions: map[string]string{"write": "ask"}}, "c1")
	if allowed || why != "ask" {
		t.Fatalf("auto+override ask should ask, got allowed=%v why=%q", allowed, why)
	}
	// 全局 yolo + 单工具 ask → 单工具覆盖优先,仍按询问
	allowed, why = a.permissionDecide(tool, Settings{PermissionMode: "yolo", ToolPermissions: map[string]string{"write": "ask"}}, "c2")
	if allowed || why != "ask" {
		t.Fatalf("yolo+override ask should ask, got allowed=%v why=%q", allowed, why)
	}
	// 全局 auto + 单工具 auto → 放行
	allowed, why = a.permissionDecide(tool, Settings{PermissionMode: "auto", ToolPermissions: map[string]string{"write": "auto"}}, "c3")
	if !allowed || why != "" {
		t.Fatalf("auto+override auto should allow, got allowed=%v why=%q", allowed, why)
	}
	// 只读工具忽略覆盖,直接放行
	ro := &Tool{Name: "read", ReadOnly: true}
	allowed, why = a.permissionDecide(ro, Settings{PermissionMode: "auto", ToolPermissions: map[string]string{"read": "ask"}}, "c4")
	if !allowed || why != "" {
		t.Fatalf("readonly should allow, got allowed=%v why=%q", allowed, why)
	}
}

// 验证思考强度按模型名注入:各档位对应不同请求体参数;纯推理/未知/Claude 不注入
func TestThinkingParamFor(t *testing.T) {
	// qwen3.8:始终开启思考,reasoning_effort 只接受 low/medium/xhigh → off 不注入
	if tp := thinkingParamFor("qwen3.8-max", thinkingMedium); tp["reasoning_effort"] != "medium" {
		t.Fatalf("qwen3.8 medium = %v", tp)
	}
	if tp := thinkingParamFor("qwen3.8-max", thinkingOff); tp != nil {
		t.Fatalf("qwen3.8 off should be nil, got %v", tp)
	}
	// qwen4:enable_thinking 开关 + reasoning_effort(low/high/xhigh)
	if tp := thinkingParamFor("qwen4-max", thinkingXHigh); tp["reasoning_effort"] != "xhigh" {
		t.Fatalf("qwen4 xhigh = %v", tp)
	}
	// qwen3.7 及更早:enable_thinking 开关 + thinking_budget(预算随档位递增)
	lowB := thinkingParamFor("qwen3.7-plus", thinkingLow)["thinking_budget"].(int)
	highB := thinkingParamFor("qwen3.7-plus", thinkingHigh)["thinking_budget"].(int)
	if highB <= lowB {
		t.Fatalf("qwen budget low=%d high=%d should increase", lowB, highB)
	}
	if tp := thinkingParamFor("qwen3.7-plus", thinkingOff); tp["enable_thinking"] != false {
		t.Fatalf("qwen3.7 off = %v", tp)
	}
	// deepseek v4:off → thinking.type disabled;medium → enabled + reasoning_effort high
	if tp := thinkingParamFor("deepseek-flash", thinkingOff); tp == nil {
		t.Fatal("deepseek should inject thinking")
	} else if v, ok := tp["thinking"].(map[string]any); !ok || v["type"] != "disabled" {
		t.Fatalf("deepseek off = %v", tp)
	}
	if tp := thinkingParamFor("deepseek-v4-pro", thinkingMedium); tp["reasoning_effort"] != "high" {
		t.Fatalf("deepseek medium effort = %v", tp)
	}
	if tp := thinkingParamFor("deepseek-v4-pro", thinkingLow); tp["reasoning_effort"] != "low" {
		t.Fatalf("deepseek low effort = %v", tp)
	}
	// GPT-6 Astra / 6.1 Sol 无 none 档:关闭思考只能不注入
	if tp := thinkingParamFor("gpt-6-astra", thinkingOff); tp != nil {
		t.Fatalf("gpt-6-astra off should be nil, got %v", tp)
	}
	if tp := thinkingParamFor("gpt-6-astra", thinkingMedium); tp["reasoning_effort"] != "medium" {
		t.Fatalf("gpt-6-astra medium = %v", tp)
	}
	if tp := thinkingParamFor("gpt-6.1-sol", thinkingHigh); tp["reasoning_effort"] != "high" {
		t.Fatalf("gpt-6.1-sol high = %v", tp)
	}
	// GPT-6 Luna / 6.1 Terra 支持 none 关闭思考
	if tp := thinkingParamFor("gpt-6-luna", thinkingOff); tp["reasoning_effort"] != "none" {
		t.Fatalf("gpt-6-luna off = %v", tp)
	}
	if tp := thinkingParamFor("gpt-6.1-terra", thinkingLow); tp["reasoning_effort"] != "low" {
		t.Fatalf("gpt-6.1-terra low = %v", tp)
	}
	// 初代 GPT-5 不支持 none → off 不注入;GPT-5.1 起可用 none 关闭
	if tp := thinkingParamFor("gpt-5", thinkingOff); tp != nil {
		t.Fatalf("gpt-5 off should be nil, got %v", tp)
	}
	if tp := thinkingParamFor("gpt-5.1", thinkingOff); tp["reasoning_effort"] != "none" {
		t.Fatalf("gpt-5.1 off = %v", tp)
	}
	// GPT-6 五档:max 在 Chat Completions 被拒,按 xhigh 下发
	if tp := thinkingParamFor("gpt-6.1-sol", thinkingXHigh); tp["reasoning_effort"] != "xhigh" {
		t.Fatalf("gpt-6.1-sol xhigh = %v", tp)
	}
	if tp := thinkingParamFor("gpt-6.1-sol", thinkingMax); tp["reasoning_effort"] != "xhigh" {
		t.Fatalf("gpt-6.1-sol max = %v", tp)
	}
	// Kimi K3.1 始终开启思考:off 不注入,三档映射到 low/high/max
	if tp := thinkingParamFor("kimi-k3.1-pro", thinkingOff); tp != nil {
		t.Fatalf("kimi-k3.1 off should be nil, got %v", tp)
	}
	if tp := thinkingParamFor("kimi-k3.1-pro", thinkingMedium); tp["reasoning_effort"] != "high" {
		t.Fatalf("kimi-k3.1 medium = %v", tp)
	}
	if tp := thinkingParamFor("kimi-k3.1-pro", thinkingHigh); tp["reasoning_effort"] != "high" {
		t.Fatalf("kimi-k3.1 high = %v", tp)
	}
	if tp := thinkingParamFor("kimi-k3.1-pro", thinkingMax); tp["reasoning_effort"] != "max" {
		t.Fatalf("kimi-k3.1 max = %v", tp)
	}
	// Kimi K3:顶层 reasoning_effort(low/medium/high)
	if tp := thinkingParamFor("kimi-k3", thinkingHigh); tp["reasoning_effort"] != "high" {
		t.Fatalf("kimi-k3 high = %v", tp)
	}
	// 纯推理型号(名含 thinking)→ 不注入
	if tp := thinkingParamFor("kimi-k2-thinking-turbo", thinkingOff); tp != nil {
		t.Fatalf("kimi-k2-thinking should be nil, got %v", tp)
	}
	// 普通 kimi-k2 走 thinking 开关
	if tp := thinkingParamFor("kimi-k2", thinkingOff); tp["thinking"] != false {
		t.Fatalf("kimi-k2 off = %v", tp)
	}
	// GLM:5.3 及以上强制思考(传 disabled 会报错)→ off 不注入;旧版走 thinking.type 开关
	if tp := thinkingParamFor("glm-5.3", thinkingOff); tp != nil {
		t.Fatalf("glm-5.3 off should be nil(强制思考), got %v", tp)
	}
	if tp := thinkingParamFor("glm-5.3", thinkingHigh); tp["reasoning_effort"] != "high" {
		t.Fatalf("glm-5.3 high = %v", tp)
	}
	if tp := thinkingParamFor("glm-4.6", thinkingOff); tp["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("glm-4.6 off = %v", tp)
	}
	// 小米 MiMo:thinking.type 开关,关闭档必须真下发 disabled
	if tp := thinkingParamFor("mimo-v2.6-pro-ultraspeed", thinkingOff); tp["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("mimo off = %v", tp)
	}
	if tp := thinkingParamFor("mimo-v2.6-flash", thinkingHigh); tp["thinking"].(map[string]any)["type"] != "enabled" {
		t.Fatalf("mimo high = %v", tp)
	}
	if tp := thinkingParamFor("doubao-seed-2-1-pro-260915", thinkingHigh); tp["thinking"].(map[string]any)["type"] != "enabled" {
		t.Fatalf("doubao high = %v", tp)
	}
	// Gemini / Grok:reasoning_effort,off 不注入
	if tp := thinkingParamFor("gemini-4-argon", thinkingHigh); tp["reasoning_effort"] != "high" {
		t.Fatalf("gemini high = %v", tp)
	}
	if tp := thinkingParamFor("gemini-3.8-flash", thinkingOff); tp != nil {
		t.Fatalf("gemini off should be nil, got %v", tp)
	}
	if tp := thinkingParamFor("grok-4.7", thinkingMedium); tp["reasoning_effort"] != "medium" {
		t.Fatalf("grok medium = %v", tp)
	}
	if tp := thinkingParamFor("grok-4.7", thinkingOff); tp != nil {
		t.Fatalf("grok off should be nil, got %v", tp)
	}
	// Claude:官方无 OpenAI 兼容端点 → 不注入
	if tp := thinkingParamFor("claude-opus-5-5", thinkingHigh); tp != nil {
		t.Fatalf("claude should be nil, got %v", tp)
	}
	// 纯推理模型(reasoner 关键词)不支持参数关闭 → 不注入
	if tp := thinkingParamFor("deepseek-reasoner", thinkingOff); tp != nil {
		t.Fatalf("reasoner should be nil, got %v", tp)
	}
	// 未知模型不注入
	if tp := thinkingParamFor("custom-model-x", thinkingHigh); tp != nil {
		t.Fatalf("unknown should be nil, got %v", tp)
	}
}

// 验证思考 token 提取:顶层 reasoning_tokens 优先,
// 缺省时回退 completion_tokens_details.reasoning_tokens,都没有则为 0
func TestUsageReasoningExtraction(t *testing.T) {
	cases := []struct {
		name string
		body string // usage 对象 JSON(不含外层)
		want int
	}{
		{"top-level", `"reasoning_tokens":7`, 7},
		{"details", `"completion_tokens_details":{"reasoning_tokens":9}`, 9},
		{"both-top-wins", `"reasoning_tokens":4,"completion_tokens_details":{"reasoning_tokens":9}`, 4},
		{"none", ``, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usageField := "{}"
			if tc.body != "" {
				usageField = "{" + tc.body + "}"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":%s}\n\n", usageField)
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			resp, err := (&App{}).streamLLMWithTools(context.Background(), srv.URL, "k", "m", "", nil, nil, thinkingOff, 0,
				func(string, string) {}, func(string) {}, func(string, string) {}, func(int, string) {},
			)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Usage.ReasoningTokens != tc.want {
				t.Fatalf("reasoning = %d, want %d", resp.Usage.ReasoningTokens, tc.want)
			}
		})
	}
}
