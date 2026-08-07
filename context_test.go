package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

/* ================= 上下文管理测试:价值分级回填 + 摘要压缩 ================= */

func TestIsNoiseCommand(t *testing.T) {
	cases := []struct {
		name string
		args string
		want bool
	}{
		{"npm install", `{"command":"npm install lodash"}`, true},
		{"npm i 简写", `{"command":"npm i -g typescript"}`, true},
		{"pnpm add", `{"command":"pnpm add vue"}`, true},
		{"pip install", `{"command":"pip install requests"}`, true},
		{"cargo build", `{"command":"cargo build --release"}`, true},
		{"go get", `{"command":"go get github.com/foo/bar"}`, true},
		{"brew install", `{"command":"brew install git"}`, true},
		{"go build 成功噪音", `{"command":"go build ./..."}`, true},
		{"go test 不在白名单", `{"command":"go test ./..."}`, false},
		{"npm test 不在白名单", `{"command":"npm test"}`, false},
		{"npm run 不在白名单", `{"command":"npm run dev"}`, false},
		{"普通命令", `{"command":"dir"}`, false},
		{"dir 前缀接近", `{"command":"npm ls"}`, false},
		{"非法 JSON", `{bad`, false},
		{"空命令", `{}`, false},
	}
	for _, c := range cases {
		if got := isNoiseCommand(json.RawMessage(c.args)); got != c.want {
			t.Errorf("%s: isNoiseCommand(%s) = %v, want %v", c.name, c.args, got, c.want)
		}
	}
}

func TestIsRepeatLineNoise(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"300 行几乎相同", strings.Repeat("Downloading... 45%\n", 300), true},
		{"连续相同 5 行", "a\n" + strings.Repeat("b\n", 5), true},
		{"10 行普通", "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n", false},
		{"250 行全不同", func() string {
			var sb strings.Builder
			for i := 0; i < 250; i++ {
				sb.WriteString("line-" + strconv.Itoa(i) + "\n")
			}
			return sb.String()
		}(), false},
		{"空", "", false},
	}
	for _, c := range cases {
		if got := isRepeatLineNoise(c.in); got != c.want {
			t.Errorf("%s: isRepeatLineNoise = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPreviewHelpers(t *testing.T) {
	// 中文按 rune 截断,不切断字符
	s := strings.Repeat("中文内容", 1000) // 4000 rune
	if got := headPreview(s, 100); !strings.HasPrefix(got, "中文内容") || !strings.Contains(got, "已截断") {
		t.Errorf("headPreview 截断标记缺失")
	}
	if got := tailPreview(s, 100); !strings.HasPrefix(got, "…(前文已省略)") || !strings.HasSuffix(got, "内容") {
		t.Errorf("tailPreview 结构错误: %q", got[:20])
	}
	if got := headTailPreview(s, 50, 50); !strings.Contains(got, "中段已省略") {
		t.Errorf("headTailPreview 缺中段省略标记")
	}
	// 短于预算 → 原样返回
	if got := headPreview("short", 100); got != "short" {
		t.Errorf("短文本应原样返回")
	}
}

func TestEstimateMessagesTokens(t *testing.T) {
	// ASCII 按 ÷4 估算:3000 字符 ≈ 750 token
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 3000)},
		{"role": "assistant", "content": "ok"}, // 3 字符 ÷4 = 0
	}
	got := estimateMessagesTokens(messages)
	if got < 740 || got > 760 {
		t.Errorf("ASCII 估算 = %d, want ≈750", got)
	}
	// 中文按 1 字 ≈ 1 token 估算(方向估高,不低估)
	zh := []map[string]any{
		{"role": "user", "content": strings.Repeat("中", 2000)},
	}
	if got := estimateMessagesTokens(zh); got != 2000 {
		t.Errorf("中文估算 = %d, want 2000", got)
	}
	if estimateMessagesTokens(nil) != 0 {
		t.Errorf("空消息应返回 0")
	}
	// tool_calls 参数必须计入(类型断言回归:此前局部 []tcForMsg 断言 []any 永远失败被低估)
	withCalls := []map[string]any{
		{"role": "assistant", "content": "ok", "tool_calls": []llmToolCall{{ID: "c1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read_file", Arguments: strings.Repeat("a", 900)}}}}, // 900 ÷4 = 225
	}
	got = estimateMessagesTokens(withCalls)
	if got < 220 || got > 240 {
		t.Errorf("带 tool_calls 的估算 = %d, want ≈225(工具参数被计入)", got)
	}
	// 防御:[]any 来源的 tool_calls 也应计入(回退解析)
	anyCalls := []map[string]any{
		{"role": "assistant", "content": "ok", "tool_calls": []any{
			map[string]any{"id": "c2", "type": "function", "function": map[string]any{
				"name": "grep", "arguments": strings.Repeat("a", 800), // 800 ÷4 = 200
			}},
		}},
	}
	if got := estimateMessagesTokens(anyCalls); got < 195 || got > 215 {
		t.Errorf("[]any 来源 tool_calls 估算 = %d, want ≈200", got)
	}
}

func TestSplitMessageTurns(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "q1"},
		{"role": "assistant", "content": "", "tool_calls": []any{}},
		{"role": "tool", "tool_call_id": "c1", "content": "r1"},
		{"role": "assistant", "content": "a1"},
		{"role": "user", "content": "q2"},
		{"role": "assistant", "content": "a2"},
	}
	turns := splitMessageTurns(messages)
	if len(turns) != 2 {
		t.Fatalf("splitMessageTurns = %d 回合, want 2", len(turns))
	}
	if len(turns[0]) != 4 || len(turns[1]) != 2 {
		t.Errorf("回合划分错误: %d / %d", len(turns[0]), len(turns[1]))
	}
	// tool 消息必须与发起它的 assistant 同回合(成对保留)
	hasTool := false
	for _, m := range turns[0] {
		if m["role"] == "tool" {
			hasTool = true
		}
	}
	if !hasTool {
		t.Errorf("tool 消息应归属其 assistant 所在的回合")
	}
}

func TestSameToolNames(t *testing.T) {
	if !sameToolNames([]string{"a", "b"}, []string{"a", "b"}) {
		t.Errorf("相同列表应相等")
	}
	if sameToolNames([]string{"a", "b"}, []string{"b", "a"}) {
		t.Errorf("顺序不同应不等")
	}
	if sameToolNames([]string{"a"}, []string{"a", "b"}) {
		t.Errorf("长度不同应不等")
	}
}

func TestToolNamesOf(t *testing.T) {
	calls := []llmToolCall{{Function: struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}{Name: "a", Arguments: "{}"}}}
	names := toolNamesOf(calls)
	if len(names) != 1 || names[0] != "a" {
		t.Errorf("toolNamesOf = %v", names)
	}
}

func TestIsCompletionTokensModel(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"deepseek-chat", false},
		{"deepseek-reasoner", false},
		{"gpt-4o", false},
		{"o1", true},
		{"o3-mini", true},
		{"o4-mini", true},
		{"gpt-5", true},
	}
	for _, c := range cases {
		if got := isCompletionTokensModel(c.model); got != c.want {
			t.Errorf("isCompletionTokensModel(%q) = %v, want %v", c.model, got, c.want)
		}
	}
}

/* feedResult 落盘依赖 APPDATA,测试隔离到临时目录并清理 */
func TestFeedResult(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	app := &App{}
	convId := "ct-feed-test"
	defer clearToolCache(convId)

	big := strings.Repeat("这是一段很长的工具输出内容用于测试。", 300) // ≈3900+ rune

	cases := []struct {
		name     string
		tool     string
		args     string
		result   string
		err      bool
		wantPath bool
		wantSub  string
	}{
		{"小结果直接回填", "read_file", `{"path":"a.txt"}`, "hello", false, false, "hello"},
		{"大 read_file 落盘+预览", "read_file", `{"path":"big.txt"}`, big, false, true, "[结果已保存]"},
		{"npm install 大输出判噪音", "run_command", `{"command":"npm install lodash"}`, strings.Repeat("added 1 package\n", 300), false, true, "已省略"},
		{"失败大输出头尾预览", "read_file", `{"path":"x"}`, big, true, true, "中段已省略"},
		{"grep 直接回填不落盘", "grep", `{"pattern":"foo"}`, strings.Repeat("a.txt:1: foo\n", 50), false, false, "a.txt:1: foo"},
		{"run_command 常规大输出头尾预览", "run_command", `{"command":"go test ./..."}`, big, false, true, "中段已省略"},
	}
	for _, c := range cases {
		result := c.result
		var err error
		if c.err {
			err = errors.New("命令执行失败")
		}
		feed, path := app.feedResult(convId, c.tool, json.RawMessage(c.args), result, err)
		if (path != "") != c.wantPath {
			t.Errorf("%s: 落盘 path=%q, wantPath=%v", c.name, path, c.wantPath)
		}
		if !strings.Contains(feed, c.wantSub) {
			t.Errorf("%s: 回填内容缺 %q, got %q", c.name, c.wantSub, truncate(feed, 120))
		}
	}
}

func TestCompactMessages(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	app := &App{}
	cfg := Settings{} // TitleModel 空 → 摘要生成失败,降级为直接丢弃
	convId := "ct-compact"
	defer clearArchive(convId)

	bigTurn := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)}, // ≈6666 token
		{"role": "assistant", "content": "r1"},
	}
	recent := []map[string]any{
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	messages := append(append([]map[string]any{}, bigTurn...), recent...)

	removed, covered, summary := app.compactMessages(context.Background(), convId, "", "", cfg, &messages, 1000)
	if removed != 2 {
		t.Errorf("compactMessages removed = %d, want 2", removed)
	}
	if covered != 2 {
		t.Errorf("compactMessages coveredFront = %d, want 2(user + 纯文本 assistant)", covered)
	}
	if summary != "" {
		t.Errorf("TitleModel 空时应无摘要, got %q", summary)
	}
	if len(messages) != 3 {
		t.Fatalf("压缩后消息数 = %d, want 3(保底保留最近 2 回合)", len(messages))
	}
	if messages[0]["content"] != "第二问" {
		t.Errorf("压缩后应以最近的完整回合开头, got %v", messages[0])
	}
	// 归档:被压缩的原始消息已落盘,不永久丢失
	if files := archiveFiles(convId); len(files) == 0 {
		t.Errorf("压缩后应生成归档文件")
	}

	// 消息太少不触发
	messages2 := []map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "content": "a"},
	}
	if removed, _, _ := app.compactMessages(context.Background(), convId, "", "", cfg, &messages2, 1000); removed != 0 {
		t.Errorf("短会话不应触发压缩, removed = %d", removed)
	}
}

// 免费裁剪层:大 tool 往返在无 titleModel 时被直接裁剪(不调模型、不产摘要),
// coveredFront 不增加(裁剪的是前端历史中不存在的 tool 消息)
func TestCompactFreeCropFirst(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	app := &App{}
	cfg := Settings{}
	convId := "ct-crop"
	defer clearArchive(convId)

	turn1 := []map[string]any{
		{"role": "user", "content": "q1"},
		{"role": "assistant", "content": "", "tool_calls": []llmToolCall{{ID: "c1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "read_file", Arguments: "{\"path\":\"a\"}"}}}},
		{"role": "tool", "tool_call_id": "c1", "content": strings.Repeat("b", 30000)}, // ≈7500 token
	}
	recent := []map[string]any{
		{"role": "user", "content": "q2"},
		{"role": "assistant", "content": "a2"},
		{"role": "user", "content": "q3"},
	}
	messages := append(append([]map[string]any{}, turn1...), recent...)

	removed, covered, summary := app.compactMessages(context.Background(), convId, "", "", cfg, &messages, 1000)
	// 阶段①裁剪 assistant(tool_calls) + tool 两条(免费),q1 的 user 保留并被并入 q2
	if removed != 2 {
		t.Errorf("免费裁剪 removed = %d, want 2(assistant tc + tool)", removed)
	}
	if covered != 0 {
		t.Errorf("免费裁剪 coveredFront = %d, want 0(不覆盖前端历史)", covered)
	}
	if summary != "" {
		t.Errorf("免费裁剪不应产摘要, got %q", summary)
	}
	if len(messages) != 3 {
		t.Fatalf("裁剪后消息数 = %d, want 3(q1 并入 q2 + a2 + q3)", len(messages))
	}
	// 序列合法:无 tool 消息残留
	for _, m := range messages {
		if m["role"] == "tool" {
			t.Errorf("裁剪后不应残留 tool 消息")
		}
	}
}

// 摘要块(首条以 summaryMsgPrefix 开头)永不被再次压缩
func TestCompactSkipsSummaryBlock(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	app := &App{}
	cfg := Settings{}
	convId := "ct-summary-block"
	defer clearArchive(convId)

	summaryBlock := []map[string]any{
		{"role": "user", "content": summaryMsgPrefix + "\n早期决策摘要"},
	}
	bigTurn := []map[string]any{
		{"role": "user", "content": strings.Repeat("a", 20000)},
		{"role": "assistant", "content": "r1"},
	}
	recent := []map[string]any{
		{"role": "user", "content": "第二问"},
		{"role": "assistant", "content": "r2"},
		{"role": "user", "content": "第三问"},
	}
	messages := append(append(append([]map[string]any{}, summaryBlock...), bigTurn...), recent...)

	removed, covered, _ := app.compactMessages(context.Background(), convId, "", "", cfg, &messages, 1000)
	if removed != 2 || covered != 2 {
		t.Errorf("应压缩 bigTurn(removed=2, covered=2), got removed=%d covered=%d", removed, covered)
	}
	if !strings.HasPrefix(messages[0]["content"].(string), summaryMsgPrefix) {
		t.Errorf("摘要块应保留在首位, got %v", messages[0]["content"])
	}
}

func TestCountFrontMessages(t *testing.T) {
	msgs := []map[string]any{
		{"role": "user", "content": "q1"},
		{"role": "assistant", "content": "", "tool_calls": []any{}},
		{"role": "tool", "tool_call_id": "c1", "content": "r"},
		{"role": "assistant", "content": "a1"},
	}
	if got := countFrontMessages(msgs); got != 2 {
		t.Errorf("countFrontMessages = %d, want 2(user + 纯文本 assistant)", got)
	}
	if countFrontMessages(nil) != 0 {
		t.Errorf("空消息应返回 0")
	}
}

// A1 复用路径:buildAgentMessages 组装「摘要块 + 未覆盖历史 + prompt」,
// 截断只在此处发生(前端全量传 history + compactedCount,不得双重 slice);
// 相邻 user 消息(含摘要块)整体合并,保证发给模型的序列交替。
func TestBuildAgentMessages(t *testing.T) {
	// 序列交替断言:任意连续两条不得同为 user
	assertAlternating := func(msgs []map[string]any) {
		for i := 1; i < len(msgs); i++ {
			a, _ := msgs[i-1]["role"].(string)
			b, _ := msgs[i]["role"].(string)
			if a == "user" && b == "user" {
				t.Errorf("消息序列出现连续 user 于 %d/%d: %v", i-1, i, msgs)
			}
		}
	}
	history := []ChatMsg{
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "q2"},
		{Role: "assistant", Content: "a2"},
	}
	// 无摘要:全量历史 + prompt(交替序列,5 条)
	msgs := buildAgentMessages(history, "", 0, "q3")
	if len(msgs) != 5 {
		t.Fatalf("无摘要时消息数 = %d, want 5(4 历史 + prompt)", len(msgs))
	}
	if msgs[len(msgs)-1]["content"] != "q3" {
		t.Errorf("prompt 应追加在末尾")
	}
	assertAlternating(msgs)
	// 摘要复用:前 2 条被覆盖,摘要块与 q2 合并(前缀保护不失效),再 + a2 + prompt
	msgs2 := buildAgentMessages(history, "早期摘要", 2, "q3")
	if len(msgs2) != 3 {
		t.Fatalf("摘要复用时消息数 = %d, want 3(摘要+q2 合并块 + a2 + prompt)", len(msgs2))
	}
	if !isSummaryMessage(msgs2[0]) {
		t.Errorf("首条应为摘要块(合并后前缀仍在)")
	}
	if !strings.Contains(msgs2[0]["content"].(string), "q2") {
		t.Errorf("合并块应含 q2")
	}
	if msgs2[1]["content"] != "a2" {
		t.Errorf("第 2 条应为 a2")
	}
	if msgs2[2]["content"] != "q3" {
		t.Errorf("末尾应为 prompt q3")
	}
	assertAlternating(msgs2)
	// count ≥ 历史长度:摘要块与 prompt 合并为单条(前缀仍在)
	msgs3 := buildAgentMessages(history, "早期摘要", 10, "q3")
	if len(msgs3) != 1 {
		t.Fatalf("count 超长时消息数 = %d, want 1(摘要+prompt 合并)", len(msgs3))
	}
	if !isSummaryMessage(msgs3[0]) {
		t.Errorf("合并后首条仍应为摘要块(前缀保护)")
	}
	if !strings.Contains(msgs3[0]["content"].(string), "q3") {
		t.Errorf("合并块应含 prompt 文本")
	}
	// 空消息跳过 + 连续 user(含摘要块)全部合并为单条
	msgs4 := buildAgentMessages([]ChatMsg{
		{Role: "assistant", Content: ""}, // 空消息跳过
		{Role: "user", Content: "q1"},
		{Role: "user", Content: "q2"},
	}, "摘要", 0, "q3")
	if len(msgs4) != 1 {
		t.Fatalf("空消息/合并场景消息数 = %d, want 1(全部 user 合并)", len(msgs4))
	}
	merged := msgs4[0]["content"].(string)
	if !strings.Contains(merged, "q1") || !strings.Contains(merged, "q2") || !strings.Contains(merged, "q3") {
		t.Errorf("合并块应包含 q1/q2/q3, got %q", merged)
	}
	assertAlternating(msgs4)
}

func TestDropToolRoundTrips(t *testing.T) {
	turn := []map[string]any{
		{"role": "user", "content": "q1"},
		{"role": "assistant", "content": "边想边说", "tool_calls": []any{}},
		{"role": "tool", "tool_call_id": "c1", "content": "r1"},
		{"role": "tool", "tool_call_id": "c2", "content": "r2"},
		{"role": "assistant", "content": "最终回复"},
	}
	kept, dropped := dropToolRoundTrips(turn)
	if len(kept) != 2 || len(dropped) != 3 {
		t.Fatalf("kept=%d dropped=%d, want 2/3(成对删除 assistant tc + 其 tool 结果)", len(kept), len(dropped))
	}
	if kept[0]["role"] != "user" || kept[1]["role"] != "assistant" {
		t.Errorf("kept 应保留 user 与最终回复, got %v", kept)
	}
	if kept[1]["content"] != "最终回复" {
		t.Errorf("纯文本 assistant 应保留")
	}
	// 无工具往返:原样返回
	turn2 := []map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "content": "a"},
	}
	kept2, dropped2 := dropToolRoundTrips(turn2)
	if len(dropped2) != 0 || len(kept2) != 2 {
		t.Errorf("无往返时不应移除任何消息, kept=%d dropped=%d", len(kept2), len(dropped2))
	}
}

func TestArchive(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)
	convId := "ct-archive"

	writeArchive(convId, []map[string]any{
		{"role": "user", "content": "q"},
		{"role": "assistant", "content": "a"},
	})
	writeArchive(convId, []map[string]any{{"role": "tool", "tool_call_id": "c1", "content": "r"}})
	if files := archiveFiles(convId); len(files) != 2 {
		t.Fatalf("归档文件数 = %d, want 2", len(files))
	}
	clearArchive(convId)
	if files := archiveFiles(convId); len(files) != 0 {
		t.Errorf("清理后归档文件数 = %d, want 0", len(files))
	}
	// 非法 convId(路径穿越)必须被 hash 替代,不得逃逸到路径
	writeArchive("../../evil", []map[string]any{{"role": "user", "content": "x"}})
	if files := archiveFiles("../../evil"); len(files) != 1 {
		t.Errorf("非法 convId 归档失败")
	}
	clearArchive("../../evil")
}

/* ---------- 工具缓存路径安全 ---------- */

func TestToolCacheDirSanitizesConvID(t *testing.T) {
	old := os.Getenv("APPDATA")
	os.Setenv("APPDATA", t.TempDir())
	defer os.Setenv("APPDATA", old)

	// 合法 id 原样使用
	ok, err := toolCacheDir("conv-123")
	if err != nil || !strings.HasSuffix(ok, "toolcache"+string(os.PathSeparator)+"conv-123") {
		t.Errorf("合法 convId 路径错误: %q, %v", ok, err)
	}
	// 非法 id(含路径穿越)必须被 hash 替代,不得出现在路径中
	bad, err := toolCacheDir("../../evil")
	if err != nil {
		t.Fatalf("非法 convId 不应报错(应 hash 替代): %v", err)
	}
	if strings.Contains(bad, "evil") || strings.Contains(bad, "..") {
		t.Errorf("非法 convId 逃逸到路径: %q", bad)
	}
	clearToolCache("../../evil")
}
