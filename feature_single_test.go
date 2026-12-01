package main

// 单对单功能测试:每个功能点独立验证(设置/模型解析/工作区/内置工具/记忆/
// skill/权限/MCP 命名/标题与模型列表/附件展示/git 提交回退)。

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
	"sync"
	"testing"
	"time"
)

/* ---------------- 设置持久化 ---------------- */

// SaveConfig → loadSettings 往返:密钥 DPAPI 加解密、非法单工具权限清理、
// 默认模型不在列表中被清空
func TestSaveLoadSettingsRoundTrip(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	cfg := defaultSettings()
	cfg.APIServer = "https://example.com/v1"
	cfg.APIKey = "sk-test-123"
	cfg.DefaultModel = "m1"
	cfg.Models = []string{"m1", "m2"}
	cfg.PermissionMode = "ask"
	cfg.ToolPermissions = map[string]string{"write": "ask", "bad": "yolo"}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got := a.loadSettings()
	if got.APIKey != "sk-test-123" {
		t.Fatalf("key roundtrip = %q", got.APIKey)
	}
	if got.DefaultModel != "m1" || len(got.Models) != 2 {
		t.Fatalf("models = %v default=%q", got.Models, got.DefaultModel)
	}
	if got.PermissionMode != "ask" {
		t.Fatalf("mode = %q", got.PermissionMode)
	}
	if _, ok := got.ToolPermissions["bad"]; ok {
		t.Fatal("非法单工具权限应被清理")
	}
	// Windows:磁盘上不应出现明文密钥(DPAPI 加密)
	raw, err := os.ReadFile(filepath.Join(mustSettingsDir(t), settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && strings.Contains(string(raw), "sk-test-123") {
		t.Fatal("settings.json 中出现明文密钥")
	}
}

// 默认模型不在模型列表中 → 归一化清空
func TestSaveConfigDropsUnknownDefaultModel(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	cfg := defaultSettings()
	cfg.DefaultModel = "ghost"
	cfg.Models = []string{"a"}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := a.loadSettings(); got.DefaultModel != "" {
		t.Fatalf("default model should be cleared, got %q", got.DefaultModel)
	}
}

// 模型列表中的空字符串/纯空白项与重复项 → 保存与读取时统一过滤
func TestSaveLoadSettingsFiltersEmptyModels(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	cfg := defaultSettings()
	cfg.DefaultModel = "m1"
	cfg.Models = []string{"", "  ", "m1", "m2", "m1", " m3 "}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got := a.loadSettings()
	want := []string{"m1", "m2", "m3"}
	if len(got.Models) != len(want) {
		t.Fatalf("models = %v, want %v", got.Models, want)
	}
	for i, m := range want {
		if got.Models[i] != m {
			t.Fatalf("models[%d] = %q, want %q", i, got.Models[i], m)
		}
	}
	if got.DefaultModel != "m1" {
		t.Fatalf("default model = %q, want %q", got.DefaultModel, "m1")
	}
}

/* ---------------- 模型解析 ---------------- */

func TestResolveModel(t *testing.T) {
	cfg := defaultSettings()
	cfg.DefaultModel = "default-m"
	cfg.Models = []string{"a", "b"}
	if got := resolveModel("", cfg); got != "default-m" {
		t.Fatalf("default = %q", got)
	}
	cfg.DefaultModel = ""
	if got := resolveModel("", cfg); got != "a" {
		t.Fatalf("first in list = %q", got)
	}
	if got := resolveModel("explicit", cfg); got != "explicit" {
		t.Fatalf("explicit = %q", got)
	}
}

/* ---------------- 工作区 ---------------- */

// 并发创建多个对话工作区:索引读写已串行化(workspaceIdxMu 内基于磁盘最新
// 状态合并),并发下不应丢条目(回归:P1 缺陷——loadWorkspaceIndex 每次读盘
// + set 整体写回,并发互相覆盖丢失登记)
func TestWorkspaceIndexConcurrentWrites(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	const n = 40
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conv := fmt.Sprintf("conv-c%d", i)
			if a.CreateWorkspace(conv) == "" {
				t.Errorf("conv %s 创建失败", conv)
			}
		}(i)
	}
	wg.Wait()
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	missing := 0
	for i := 0; i < n; i++ {
		conv := fmt.Sprintf("conv-c%d", i)
		if p, _ := idx.get(conv); p == "" {
			missing++
		}
	}
	if missing > 0 {
		t.Errorf("并发创建后丢失 %d/%d 个工作区登记", missing, n)
	}
}

func TestWorkspaceCreateGetDelete(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	path := a.CreateWorkspace("conv-abc")
	if path == "" {
		t.Fatal("创建失败")
	}
	// 幂等
	if a.CreateWorkspace("conv-abc") != path {
		t.Fatal("重复创建返回不一致")
	}
	if testWorkspacePath("conv-abc") != path {
		t.Fatal("工作区登记路径不一致")
	}
	// 非法 id 拒绝(防路径逃逸)
	if a.CreateWorkspace("../evil") != "" {
		t.Fatal("非法 convId 被接受")
	}
	if a.CreateWorkspace("") != "" {
		t.Fatal("空 convId 被接受")
	}
	// 删除自动工作区:文件夹一并删除
	deleteWorkspaceNow("conv-abc")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("自动工作区文件夹未删除")
	}
	// 外部目录:只移除登记,绝不删除用户数据
	ext := t.TempDir()
	idx, err := loadWorkspaceIndex()
	if err != nil {
		t.Fatal(err)
	}
	if err := idx.set("conv-ext", ext); err != nil {
		t.Fatal(err)
	}
	deleteWorkspaceNow("conv-ext")
	if _, err := os.Stat(ext); err != nil {
		t.Fatal("外部文件夹被误删")
	}
}

// 复用工作区:新对话共享同一工作区,删除一方不误删共享文件夹
func TestReuseWorkspace(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	from := a.CreateWorkspace("conv-a")
	if from == "" {
		t.Fatal("创建失败")
	}
	// 复用:conv-b 指向 conv-a 的同一工作区
	if got := a.ReuseWorkspace("conv-b", "conv-a"); got != from {
		t.Fatalf("ReuseWorkspace = %q, want %q", got, from)
	}
	if testWorkspacePath("conv-b") != from {
		t.Fatal("复用后工作区登记路径不一致")
	}
	// 非法 toConvId 拒绝(防路径逃逸)
	if a.ReuseWorkspace("../evil", "conv-a") != "" {
		t.Fatal("非法 toConvId 被接受")
	}
	// 删除原对话 conv-a:文件夹仍被 conv-b 共享,不应删除
	deleteWorkspaceNow("conv-a")
	if _, err := os.Stat(from); err != nil {
		t.Fatal("共享工作区被误删")
	}
	// 删除最后一个复用者 conv-b:文件夹删除
	deleteWorkspaceNow("conv-b")
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatal("最后一个复用者删除后文件夹应被删除")
	}
}

/* ---------------- 内置工具直测 ---------------- */

func TestListDirReadWriteFileGrepTools(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	// write:创建嵌套目录写入(参数对象,单文件)
	tool := findBuiltinTool("write")
	if tool == nil {
		t.Fatal("write 缺失")
	}
	res, err := tool.Handler(ctx, json.RawMessage(`{"path":"sub/b.md","content":"# hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "sub/b.md") {
		t.Fatalf("write res = %q", res)
	}
	if _, err := os.Stat(filepath.Join(ws, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}
	// 连续两次 write 写两个文件(单文件写入,替代旧的一次批量)
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"m1.txt","content":"one"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"sub/m2.txt","content":"two"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, "m1.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, "sub", "m2.txt")); err != nil {
		t.Fatal(err)
	}
	// 缺 path 拒绝
	if _, err := tool.Handler(ctx, json.RawMessage(`{"content":"x"}`)); err == nil {
		t.Fatal("缺 path 被接受")
	}
	// 词法逃逸拒绝
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"../x.txt","content":"x"}`)); err == nil {
		t.Fatal("工作区逃逸写入被接受")
	}
	// 无工作区拒绝
	if _, err := tool.Handler(context.Background(), json.RawMessage(`{"path":"x.txt","content":"x"}`)); err == nil {
		t.Fatal("无工作区写入被接受")
	}
	// ls
	tool = findBuiltinTool("ls")
	res, err = tool.Handler(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "a.txt") || !strings.Contains(res, "sub/") {
		t.Fatalf("list = %q", res)
	}
	// read 相对路径
	tool = findBuiltinTool("read")
	res, err = tool.Handler(ctx, json.RawMessage(`{"path":"sub/b.md"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "# hi") {
		t.Fatalf("read = %q", res)
	}
	// 读目录报错
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"sub"}`)); err == nil {
		t.Fatal("读目录被接受")
	}
	// read 行号模式:输出带「行号: 内容」前缀(1-based)
	res, err = tool.Handler(ctx, json.RawMessage(`{"path":"a.txt","start_line":1,"end_line":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "1: hello world") {
		t.Fatalf("read lines = %q", res)
	}
	// 多行:空行保留、\r 去掉、总行数统计正确(末尾无换行也算一行)
	if err := os.WriteFile(filepath.Join(ws, "multi.txt"), []byte("L1\r\n\r\nL3\nL4"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = tool.Handler(ctx, json.RawMessage(`{"path":"multi.txt","start_line":1,"end_line":4}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := "(行号区间 1-4,共 4 行;文件总行数 4)\n1: L1\n2: \n3: L3\n4: L4"; !strings.Contains(res, want) {
		t.Fatalf("read multi lines = %q", res)
	}
	// 只传 start_line:读到末尾
	res, err = tool.Handler(ctx, json.RawMessage(`{"path":"multi.txt","start_line":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "3: L3\n4: L4") {
		t.Fatalf("read from 3 = %q", res)
	}
	// 起始行号超出文件范围:返回提示而非报错
	res, err = tool.Handler(ctx, json.RawMessage(`{"path":"multi.txt","start_line":99}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "超出范围") {
		t.Fatalf("read over range = %q", res)
	}
	// start_line > end_line:参数错误
	if _, err := tool.Handler(ctx, json.RawMessage(`{"path":"multi.txt","start_line":2,"end_line":1}`)); err == nil {
		t.Fatal("start_line > end_line 被接受")
	}
	// grep:递归匹配 + 行号
	tool = findBuiltinTool("grep")
	res, err = tool.Handler(ctx, json.RawMessage(`{"pattern":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "a.txt:1: hello world") {
		t.Fatalf("grep = %q", res)
	}
	// grep 空 pattern 拒绝
	if _, err := tool.Handler(ctx, json.RawMessage(`{"pattern":"  "}`)); err == nil {
		t.Fatal("空 pattern 被接受")
	}
}

/* ---------------- memory ---------------- */

func TestRememberForgetTools(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("memory")
	if tool == nil {
		t.Fatal("memory 缺失")
	}
	if _, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"用户偏好简体中文","scope":"project"}`)); err != nil {
		t.Fatal(err)
	}
	mem, err := os.ReadFile(filepath.Join(ws, memoryFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mem), "用户偏好简体中文") {
		t.Fatalf("MEMORY.md = %q", string(mem))
	}
	// 记忆注入 system prompt
	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "用户偏好简体中文") {
		t.Fatal("记忆未注入 system prompt")
	}
	// memory(action=remove) 删除
	tool = findBuiltinTool("memory")
	res, err := tool.Handler(ctx, json.RawMessage(`{"action":"remove","keyword":"简体中文","scope":"project"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "已删除 1 条") {
		t.Fatalf("forget res = %q", res)
	}
	mem, _ = os.ReadFile(filepath.Join(ws, memoryFile))
	if strings.Contains(string(mem), "用户偏好") {
		t.Fatal("记忆未删除干净")
	}
	// remove 未命中
	res, err = tool.Handler(ctx, json.RawMessage(`{"action":"remove","keyword":"不存在","scope":"project"}`))
	if err != nil || !strings.Contains(res, "未找到") {
		t.Fatalf("forget miss res = %q err=%v", res, err)
	}
}

// 全局记忆:memory(action=add) scope=global 写入 %AppData%\Felix\global_memory.md 并注入 system prompt
func TestRememberForgetGlobal(t *testing.T) {
	isolateAppData(t)
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), t.TempDir())
	tool := findBuiltinTool("memory")
	if tool == nil {
		t.Fatal("memory 缺失")
	}
	// 写入全局记忆(全局不需要工作区)
	res, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"用户喜欢蓝色主题","scope":"global"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "全局记忆") {
		t.Fatalf("返回应提示全局记忆,got %q", res)
	}
	dir, _ := settingsDir()
	data, err := os.ReadFile(filepath.Join(dir, globalMemoryFile))
	if err != nil || !strings.Contains(string(data), "蓝色主题") {
		t.Fatalf("global_memory.md = %q err=%v", string(data), err)
	}
	// 注入 system prompt(无工作区也注入)
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "全局记忆") || !strings.Contains(sys, "蓝色主题") {
		t.Fatalf("全局记忆未注入 system prompt: %q", sys)
	}
	// scope 缺失报错
	if _, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"x"}`)); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("缺 scope 应报错,got %v", err)
	}
	// remove 全局删除
	tool = findBuiltinTool("memory")
	res, err = tool.Handler(ctx, json.RawMessage(`{"action":"remove","keyword":"蓝色主题","scope":"global"}`))
	if err != nil || !strings.Contains(res, "已删除 1 条") {
		t.Fatalf("remove global res = %q err=%v", res, err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, globalMemoryFile))
	if strings.Contains(string(data), "蓝色主题") {
		t.Fatal("全局记忆未删除干净")
	}
}

/* ---------------- use_skill ---------------- */

func TestUseSkillTool(t *testing.T) {
	isolateAppData(t)
	dir := defaultSkillDir()
	p := filepath.Join(dir, "test-skill", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: test-skill\ndescription: 测试技能\n---\n步骤一:xxx"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	ctx = context.WithValue(ctx, agentCtxKey("app"), &App{})
	tool := findBuiltinTool("use_skill")
	if tool == nil {
		t.Fatal("use_skill 缺失")
	}
	res, err := tool.Handler(ctx, json.RawMessage(`{"skill":"test-skill"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "步骤一:xxx") {
		t.Fatalf("use_skill = %q", res)
	}
	// frontmatter 不应出现在正文里
	if strings.Contains(res, "description:") {
		t.Fatal("frontmatter 泄漏到正文")
	}
	// 不存在的技能
	if _, err := tool.Handler(ctx, json.RawMessage(`{"skill":"nope"}`)); err == nil {
		t.Fatal("未知技能被接受")
	}
}

/* ---------------- 权限决策 ---------------- */

func TestPermissionDecideModes(t *testing.T) {
	a := &App{toolAskMap: map[string]*toolAskEntry{}}
	ro := &Tool{Name: "read", ReadOnly: true}
	wr := &Tool{Name: "write"}
	// 只读工具任何模式下放行
	for _, mode := range []string{"auto", "ask", "yolo"} {
		if ok, _ := a.permissionDecide(ro, Settings{PermissionMode: mode}, "c"); !ok {
			t.Fatalf("只读工具在 %s 下被拦", mode)
		}
	}
	// auto / yolo 写工具放行
	if ok, _ := a.permissionDecide(wr, Settings{PermissionMode: "auto"}, "c"); !ok {
		t.Fatal("auto 写工具未放行")
	}
	if ok, _ := a.permissionDecide(wr, Settings{PermissionMode: "yolo"}, "c"); !ok {
		t.Fatal("yolo 写工具未放行")
	}
	// ask 写工具需确认
	if ok, why := a.permissionDecide(wr, Settings{PermissionMode: "ask"}, "c1"); ok || why != "ask" {
		t.Fatalf("ask 写工具应为 ask, ok=%v why=%q", ok, why)
	}
	// 已确认的 callId 放行
	a.toolAskMap["c2"] = &toolAskEntry{ch: make(chan bool, 1)}
	if ok, _ := a.permissionDecide(wr, Settings{PermissionMode: "ask"}, "c2"); !ok {
		t.Fatal("已确认的 ask 未放行")
	}
}

// ask 确认流:tool_ask 事件 → AnswerToolAsk(true/false) 对应放行/拒绝
func TestToolAskFlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &App{toolAskMap: map[string]*toolAskEntry{}}
	var gotAsk *StreamEvent
	var mu sync.Mutex
	a.emitHook = func(ev StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "tool_ask" {
			e := ev
			gotAsk = &e
		}
	}
	done := make(chan bool, 1)
	go func() {
		allowed := a.requestToolAsk(ctx, StreamEvent{ConvId: "c", RequestId: "r", CallId: "call-1"}, "write", `{"path":"x"}`)
		done <- allowed
	}()
	waitAsk := func(callId string) *StreamEvent {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			e := gotAsk
			mu.Unlock()
			if e != nil && e.CallId == callId {
				return e
			}
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	}
	if waitAsk("call-1") == nil {
		t.Fatal("未收到 tool_ask 事件")
	}
	// 允许
	a.AnswerToolAsk("call-1", true)
	if !<-done {
		t.Fatal("允许后应返回 true")
	}
	// 拒绝
	go func() {
		allowed := a.requestToolAsk(ctx, StreamEvent{ConvId: "c", RequestId: "r", CallId: "call-2"}, "write", "{}")
		done <- allowed
	}()
	if waitAsk("call-2") == nil {
		t.Fatal("未收到第二次 tool_ask 事件")
	}
	a.AnswerToolAsk("call-2", false)
	if <-done {
		t.Fatal("拒绝后应返回 false")
	}
}

/* ---------------- MCP 命名 ---------------- */
func TestMCPSanitizeAndLabel(t *testing.T) {
	full := mcpToolName("搜索", "web_search")
	if full != "mcp__b64_5pCc57Si__web_search" {
		t.Fatalf("mcpToolName = %q", full)
	}
	if mcpToolLabel(full) != "搜索 / web_search" {
		t.Fatalf("mcpToolLabel = %q", mcpToolLabel(full))
	}
	if !isMCPTool(full) || isMCPTool("ls") {
		t.Fatal("isMCPTool 判定错误")
	}
	if mcpToolLabel("ls") != "" {
		t.Fatal("非 MCP 工具 label 应为空")
	}
	// 合法名原样
	if mcpToolName("server-1", "tool_x") != "mcp__server-1__tool_x" {
		t.Fatalf("合法名 = %q", mcpToolName("server-1", "tool_x"))
	}
}

/* ---------------- 标题生成 / 模型列表 ---------------- */

func TestGenerateMetaAndFetchModels(t *testing.T) {
	isolateAppData(t)
	var mux http.ServeMux
	mux.HandleFunc("/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"title\":\"测试标题\",\"summary\":\"一句话摘要\"}"}}]}`)
	})
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"m1"},{"id":"m2"},{"id":"m1"}]}`)
	})
	srv := httptest.NewServer(&mux)
	defer srv.Close()

	a := &App{}
	cfg := defaultSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "k"
	cfg.TitleModel = "title-m"
	cfg.Models = []string{"m1", "m2"}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	meta := a.GenerateMeta("第一条消息")
	if meta.Error != "" || meta.Title != "测试标题" || meta.Summary != "一句话摘要" {
		t.Fatalf("meta = %+v", meta)
	}
	// 未配置标题模型 → 报错
	cfg.TitleModel = ""
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if m := a.GenerateMeta("x"); m.Error == "" {
		t.Fatal("未配置标题模型应报错")
	}
	// FetchModels:去重、过滤空
	res := a.FetchModels(ModelListRequest{BaseURL: srv.URL, APIKey: "k"})
	if res.Error != "" || len(res.Models) != 2 || res.Models[0] != "m1" {
		t.Fatalf("models=%v err=%s", res.Models, res.Error)
	}
	// 缺 API 地址/密钥
	if r := a.FetchModels(ModelListRequest{}); r.Error == "" {
		t.Fatal("缺地址应报错")
	}
}

/* ---------------- git 提交 / 状态 / 回退 ---------------- */

func TestCommitAndRevertCode(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-git"
	ws := a.CreateWorkspace(conv)
	if ws == "" {
		t.Fatal("无工作区")
	}
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	msgs := json.RawMessage(`[{"role":"user","content":"hi"}]`)
	r := a.CommitWorkspace(conv, "第一次", "摘要", msgs)
	if !r.Committed || r.Hash == "" {
		t.Fatalf("首次提交失败: %+v", r)
	}
	// 无改动 → 不产生空提交(相同快照参数,快照内容不变)
	r2 := a.CommitWorkspace(conv, "第一次", "摘要", msgs)
	if r2.Committed {
		t.Fatal("无改动仍产生提交")
	}
	// 修改文件 → 第二次提交
	if err := os.WriteFile(filepath.Join(ws, "plan.md"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	r3 := a.CommitWorkspace(conv, "第二次", "", msgs)
	if !r3.Committed {
		t.Fatalf("第二次提交失败: %+v", r3)
	}
	// 回退到第一次:文件恢复
	rv := a.RevertWorkspaceCode(conv, r.Hash)
	if !rv.Ok {
		t.Fatalf("回退失败: %+v", rv)
	}
	data, err := os.ReadFile(filepath.Join(ws, "plan.md"))
	if err != nil || string(data) != "v1" {
		t.Fatalf("回退后 plan = %q err=%v", string(data), err)
	}
	// 非法 hash 回退报错
	if rv := a.RevertWorkspaceCode(conv, "deadbeef"); rv.Ok {
		t.Fatal("非法 hash 回退应失败")
	}
}

/* ---------------- ReadAttachment / ReadInlineHtml 边界 ---------------- */

func TestReadAttachmentWorkspaceBoundary(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-att"
	ws := a.CreateWorkspace(conv)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := a.ReadAttachment(conv, filepath.Join(ws, "a.txt"))
	if r.Error != "" || r.Content != "内容" {
		t.Fatalf("read = %+v", r)
	}
	// 工作区外拒绝
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "secret.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := a.ReadAttachment(conv, filepath.Join(out, "secret.txt")); r.Error == "" {
		t.Fatal("工作区外文件被读取")
	}
	// 目录拒绝
	if r := a.ReadAttachment(conv, ws); r.Error == "" {
		t.Fatal("目录被当作附件读取")
	}
	// HTML 内联读取
	if err := os.WriteFile(filepath.Join(ws, "page.html"), []byte("<html><script src=\"a.js\"></script></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	hr := a.ReadInlineHtml(conv, filepath.Join(ws, "page.html"))
	if hr.Error != "" || !strings.Contains(hr.Content, "console.log(1)") {
		t.Fatalf("inline html = %+v", hr)
	}
	// 工作区外 HTML:允许只读预览(交付卡片上用户自己磁盘的成果物),
	// 但相对资源只在文件所在目录内解析,不得越界
	if err := os.WriteFile(filepath.Join(out, "page.html"), []byte("<html><script src=\"x.js\"></script><script src=\"../leak.js\"></script></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "x.js"), []byte("console.log('outer')"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(out), "leak.js"), []byte("LEAKED"), 0o644); err != nil {
		t.Fatal(err)
	}
	hr2 := a.ReadInlineHtml(conv, filepath.Join(out, "page.html"))
	if hr2.Error != "" || !strings.Contains(hr2.Content, "console.log('outer')") {
		t.Fatalf("工作区外 HTML 应可预览并内联同目录资源: %+v", hr2)
	}
	if strings.Contains(hr2.Content, "LEAKED") {
		t.Fatal("工作区外 HTML 的 ../ 相对资源不应被内联")
	}
	// 目录仍拒绝
	if hr := a.ReadInlineHtml(conv, out); hr.Error == "" {
		t.Fatal("目录被当作 HTML 读取")
	}
}

/* ---------------- skill 目录设置持久化 ---------------- */

func TestSettingsSkillDirPersistence(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	dir := t.TempDir()
	cfg := a.loadSettings()
	cfg.SkillDirs = []string{dir}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if got := a.loadSettings().SkillDirs; len(got) != 1 || got[0] != dir {
		t.Fatalf("skillDirs = %v", got)
	}
	if a.DefaultSkillDir() == "" {
		t.Fatal("默认技能目录为空")
	}
}

/* ---------------- MCP 管理(连接/状态/禁用) ---------------- */

// stdio server 命令不存在时:RefreshMCP 不应崩溃,返回 status=error
// (回归:P0 缺陷——失败 client 是 nil 指针包进接口,直接 Close 会 panic 崩掉整个应用)
func TestMCPFailedConnectStatus(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.MCPServers = []MCPServerConfig{{Name: "ghost", Type: "stdio", Command: "definitely-not-exist-cmd-xyz", Enabled: true}}
	cfg.DisableBuiltinSearch = true // 本用例只验证用户配置的 server,排除内置 server
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	sts := a.RefreshMCP()
	if len(sts) != 1 || sts[0].Name != "ghost" || sts[0].Status != "error" || sts[0].Error == "" {
		t.Fatalf("RefreshMCP 失败连接 = %+v", sts)
	}
	// MCPStatusList 同样安全
	if st := a.MCPStatusList(); len(st) != 1 || st[0].Status != "error" {
		t.Fatalf("MCPStatusList 失败连接 = %+v", st)
	}
}

// MCP 空配置 / 禁用配置:状态查询与刷新不崩溃,状态标记正确
func TestMCPDisabledAndEmptyStatus(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	// 空配置:无 server(关闭内置搜索,只验证用户配置)
	if err := a.SaveConfig(Settings{DisableBuiltinSearch: true}); err != nil {
		t.Fatal(err)
	}
	if st := a.MCPStatusList(); len(st) != 0 {
		t.Fatalf("空配置状态 = %+v", st)
	}
	// 禁用的 stdio server:RefreshMCP 不连接,状态 disabled
	cfg := defaultSettings()
	cfg.DisableBuiltinSearch = true
	cfg.MCPServers = []MCPServerConfig{{Name: "ghost", Type: "stdio", Command: "definitely-not-exist-cmd-xyz", Enabled: false}}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	sts := a.RefreshMCP()
	if len(sts) != 1 || sts[0].Status != "disabled" || sts[0].Name != "ghost" {
		t.Fatalf("禁用后状态 = %+v", sts)
	}
	if st := a.MCPStatusList(); len(st) != 1 || st[0].Status != "disabled" {
		t.Fatalf("MCPStatusList 禁用 = %+v", st)
	}
}

/* ---------------- 回归:agent 引擎防御性兜底 ---------------- */

// a.ctx 为 nil(理论上 Wails startup 前不应有消息,防御兜底)时 runAgent 不 panic
func TestRunAgentNilAppCtx(t *testing.T) {
	isolateAppData(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	// 不设置 ctx(保持 nil)
	a := &App{toolAskMap: map[string]*toolAskEntry{}, loopAskMap: map[string]chan bool{}, mcp: newMCPManager()}
	conv := "conv-nil-ctx"
	a.CreateWorkspace(conv)
	writeAppConfig(t, a, srv.URL, nil)
	collector := newEvCollector()
	a.emitHook = collector.hook()
	a.StartStream(StreamRequest{Prompt: "hi", ConvId: conv, RequestId: "req-nil", Model: "mock-model"})
	if !collector.waitEnded(5 * time.Second) {
		t.Fatal("流未结束")
	}
	var done bool
	for _, ev := range collector.events() {
		if ev.Kind == "done" {
			done = true
		}
	}
	if !done {
		t.Fatal("nil ctx 下未正常完成")
	}
}

// DPAPI 密文损坏时 loadSettings 置空密钥,而不是拿密文当密钥(Windows)
func TestSettingsCorruptCipherKeyCleared(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI 仅 Windows")
	}
	isolateAppData(t)
	a := &App{}
	dir := mustSettingsDir(t)
	// 手工写损坏密文(非法 base64)
	bad := `{"apiServer":"https://api.deepseek.com/v1","apiKey":"enc:v1:!!!not-base64!!!","defaultModel":"m"}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg := a.loadSettings(); cfg.APIKey != "" {
		t.Fatalf("损坏密文应置空密钥, got %q", cfg.APIKey)
	}
}

/* ---------------- 回复语言设置 ---------------- */

// 回复语言注入 system prompt:默认中文;自定义语言跟随;空值回退中文
func TestSystemPromptLanguage(t *testing.T) {
	// 默认设置:注入「中文」
	def := defaultSettings()
	sys := buildAgentSystem(def, "")
	if !strings.Contains(sys, "必须使用「中文」进行回复和思考") {
		t.Fatalf("默认语言未注入中文:\n%s", sys)
	}
	// 自定义语言:跟随设置
	cfg := def
	cfg.Language = "简体中文"
	sys = buildAgentSystem(cfg, "")
	if !strings.Contains(sys, "必须使用「简体中文」进行回复和思考") {
		t.Fatalf("自定义语言未注入:\n%s", sys)
	}
	if strings.Contains(sys, "「中文」") {
		t.Fatalf("自定义语言被默认值覆盖:\n%s", sys)
	}
	// 空值/空白:回退默认中文
	cfg.Language = "  "
	sys = buildAgentSystem(cfg, "")
	if !strings.Contains(sys, "必须使用「中文」进行回复和思考") {
		t.Fatalf("空语言未回退中文:\n%s", sys)
	}
}

// 旧配置无 language 字段:loadSettings 兜底为中文
func TestSettingsLanguageDefaultFallback(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	dir := mustSettingsDir(t)
	old := `{"apiServer":"https://api.deepseek.com/v1","apiKey":"","defaultModel":"m","models":["m"]}`
	if err := os.WriteFile(filepath.Join(dir, settingsFile), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg := a.loadSettings(); cfg.Language != "中文" {
		t.Fatalf("旧配置 language 应回退中文, got %q", cfg.Language)
	}
}
