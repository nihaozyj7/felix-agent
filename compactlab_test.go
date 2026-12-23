//go:build compactlab

package main

/* compactlab —— 压缩提示词对照实验(打真实模型)。
 *
 * 只测「提示词 / 编排」这一个变量:输入是同一批模拟对话,跑四套方案,
 * 记录调用次数 / 墙钟耗时 / token / 摘要字数,并按「关键事实命中率」评分摘要。
 *
 * 运行:
 *   $env:LAB_REAL_APPDATA = $env:APPDATA   # 测试进程会改 APPDATA,这里把真实路径传进来
 *   go test -tags compactlab -run TestCompactLab -v -timeout 1800s
 *
 * 报告写到 tmp/compactlab-report.md(已 gitignore)。
 */

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/compact"
)

/* ---------------- 实验环境 ---------------- */

type labCfg struct {
	base, key, model string
	client           *http.Client
}

func labConfig(t *testing.T) labCfg {
	t.Helper()
	real := os.Getenv("LAB_REAL_APPDATA")
	if real == "" {
		t.Fatal("需要环境变量 LAB_REAL_APPDATA 指向真实 APPDATA(测试进程会改写它)")
	}
	raw, err := os.ReadFile(filepath.Join(real, "Felix", "settings.json"))
	if err != nil {
		t.Fatalf("读真实设置失败: %v", err)
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("解析设置失败: %v", err)
	}
	key, err := dpapiDecrypt(strings.TrimPrefix(cfg.APIKey, secretPrefix))
	if err != nil || key == "" {
		t.Fatalf("解密 API Key 失败: %v", err)
	}
	return labCfg{base: strings.TrimRight(cfg.APIServer, "/"), key: key, model: cfg.DefaultModel,
		client: &http.Client{Timeout: 3 * time.Minute}}
}

/* ---------------- 记录型 LLM:实现 compact.LLM,统计每次调用 ---------------- */

type callRec struct {
	n          int
	elapsed    time.Duration
	prompt     int
	completion int
	tools      []string
	content    string
}

type recordingLLM struct {
	cfg   labCfg
	think bool // true=保留 reasoning(复现用户实测),false=reasoning_effort=none
	mu    sync.Mutex
	calls []callRec
}

func (r *recordingLLM) Chat(ctx context.Context, system string, messages []map[string]any, tools []map[string]any, maxTokens int) (compact.Response, error) {
	msgs := make([]map[string]any, 0, len(messages)+1)
	if strings.TrimSpace(system) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": system})
	}
	msgs = append(msgs, messages...)
	body := map[string]any{"model": r.cfg.model, "messages": msgs, "stream": false}
	if !r.think {
		body["reasoning_effort"] = "none"
	}
	if maxTokens > 0 {
		body["max_tokens"] = maxTokens
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return compact.Response{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.cfg.base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return compact.Response{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.cfg.key)
	t0 := time.Now()
	resp, err := r.cfg.client.Do(req)
	if err != nil {
		return compact.Response{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return compact.Response{}, err
	}
	elapsed := time.Since(t0)
	if resp.StatusCode != http.StatusOK {
		return compact.Response{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, shortLog(string(data), 300))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return compact.Response{}, fmt.Errorf("解析响应失败: %v", err)
	}
	if len(parsed.Choices) == 0 {
		return compact.Response{}, fmt.Errorf("空 choices")
	}
	msg := parsed.Choices[0].Message
	assistant := map[string]any{"role": "assistant", "content": msg.Content}
	out := compact.Response{Message: assistant, PromptTokens: parsed.Usage.PromptTokens, CompletionTokens: parsed.Usage.CompletionTokens}
	if len(msg.ToolCalls) > 0 {
		raw := make([]map[string]any, 0, len(msg.ToolCalls))
		calls := make([]compact.ToolCall, 0, len(msg.ToolCalls))
		var names []string
		for i, tc := range msg.ToolCalls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", i)
			}
			typ := tc.Type
			if typ == "" {
				typ = "function"
			}
			raw = append(raw, map[string]any{
				"id": id, "type": typ,
				"function": map[string]any{"name": tc.Function.Name, "arguments": tc.Function.Arguments},
			})
			calls = append(calls, compact.ToolCall{ID: id, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
			names = append(names, tc.Function.Name)
		}
		assistant["tool_calls"] = raw
		out.ToolCalls = calls
		r.record(callRec{elapsed: elapsed, prompt: parsed.Usage.PromptTokens,
			completion: parsed.Usage.CompletionTokens, tools: names, content: msg.Content})
	} else {
		r.record(callRec{elapsed: elapsed, prompt: parsed.Usage.PromptTokens,
			completion: parsed.Usage.CompletionTokens, content: msg.Content})
	}
	return out, nil
}

func (r *recordingLLM) record(c callRec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.n = len(r.calls) + 1
	r.calls = append(r.calls, c)
}

func (r *recordingLLM) stats() (int, time.Duration, int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var tokIn, tokOut int
	var elapsed time.Duration
	for _, c := range r.calls {
		tokIn += c.prompt
		tokOut += c.completion
		elapsed += c.elapsed
	}
	return len(r.calls), elapsed, tokIn, tokOut
}

func (r *recordingLLM) toolTrace() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var parts []string
	for _, c := range r.calls {
		if len(c.tools) > 0 {
			parts = append(parts, fmt.Sprintf("#%d:%s", c.n, strings.Join(c.tools, "+")))
		} else {
			parts = append(parts, fmt.Sprintf("#%d:text", c.n))
		}
	}
	return strings.Join(parts, " ")
}

func shortLog(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > limit {
		return s[:limit]
	}
	return s
}

// labContent 取 assistant 消息正文。
func labContent(m map[string]any) string {
	s, _ := m["content"].(string)
	return s
}

/* ---------------- 模拟对话 fixtures ---------------- */

type labFixture struct {
	name  string
	msgs  []map[string]any
	facts []string // 原文里的关键事实:摘要应当保住
	noise []string // 过程噪音:摘要应当丢掉
}

func turn(user, assistant string) []map[string]any {
	return []map[string]any{
		{"role": "user", "content": user},
		{"role": "assistant", "content": assistant},
	}
}

func buildFixtures() []labFixture {
	// F1: 两段短对话(复现用户实测场景)——4 回合,phase 切出前 2 段
	f1msgs := []map[string]any{}
	f1msgs = append(f1msgs, turn(
		"帮我改 Felix 的压缩子 agent。硬性约束:不要动 prompts/base 段;项目规范在 AGENTS.md,只能写在 workspace 根。",
		"先把压缩流程梳理成独立子包,产物写 out/chapter.json。决定用内容哈希做段 ID。",
	)...)
	f1msgs = append(f1msgs, turn(
		"压缩摘要别写成固定七段 JSON,我想看更自然的交接纪要。待办:补 e2e 脚本 scripts/e2e-compact-panel.mjs。",
		"收到。把摘要改成自由 markdown 小标题:目标/约束/决定/状态/待办。先在你给的文件里验证。",
	)...)
	f1msgs = append(f1msgs, turn(
		"刚才实测两段对话压了两分钟十几次调用,太慢了。要重点测压缩速度。",
		"慢的主因是逐段 read+写笔记串行、还开着 reasoning。下一步统计每次调用的耗时与 token。",
	)...)
	f1msgs = append(f1msgs, turn(
		"另外 verbatim 原话必须逐字保留,比如「不要动 prompts/base 段」这句以后不会再出现。",
		"明白,原话逐字进 constraints,用内容哈希保证段 ID 跨次复用。",
	)...)

	// F2: 带工具往返 + 噪音输出的编码对话
	f2msgs := []map[string]any{}
	f2msgs = append(f2msgs, map[string]any{"role": "user", "content": "auth/service.go 的 ValidateToken 报 undefined,修一下。不要新增第三方依赖,也不要改 go.mod。"})
	f2msgs = append(f2msgs, map[string]any{"role": "assistant", "content": "", "tool_calls": []map[string]any{{
		"id": "c1", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"auth/service.go"}`},
	}}})
	f2msgs = append(f2msgs, map[string]any{"role": "tool", "tool_call_id": "c1", "content": "func ValidateToken(raw string)(*Claims,error){ return nil, errors.New(\"undefined: signer.mu\") }\n" + strings.Repeat("PASS  pkg/auth  0.12s\n", 120)})
	f2msgs = append(f2msgs, map[string]any{"role": "assistant", "content": "找到原因:并发下 signer.mu 未加锁。决定改用 signer.mu.RLock() 包住 secret 读取,不引入新依赖。"})
	f2msgs = append(f2msgs, turn(
		"验证一下,顺便把 go vet ./... 跑通。文件路径记清楚。",
		"go vet ./... 已通过;待办:补 TestValidateTokenConcurrent 到 auth/service_test.go,再跑一次 go test ./auth。",
	)...)
	f2msgs = append(f2msgs, turn(
		"还有个问题:压缩大小 gate 用 25%,但 ratio p50 1.35 只是裸估算偏差,别照着调阈值。",
		"收到,gate 保持 25%,不动阈值。",
	)...)
	f2msgs = append(f2msgs, turn(
		"最后确认:edit 工具在 Windows 上行尾 CRLF 与 BOM 要容错。",
		"确认,edit 已支持 CRLF/BOM 容错;遗留问题:暂无。",
	)...)

	// F3: 旧摘要 + 新回合(吸收并改写的场景)
	f3msgs := []map[string]any{
		{"role": "user", "content": "(上下文摘要,由旧对话压缩而来)\n## 目标\n把 MCP 客户端接进 Felix,沙箱只读。\n## 硬性约束(用户原话)\n> 不访问项目工作区,子 agent 只走 Sandbox.Resolve\n## 已确认的决定\n- 段 ID 用内容哈希\n## 关键文件与标识符\n- mcp.go / builtinmcp/\n## 待办\n- 跑通 e2e-mcp.mjs"},
		{"role": "assistant", "content": "已恢复上下文,继续。"},
	}
	f3msgs = append(f3msgs, turn(
		"MCP 心跳断线重连已经加上了,现在换到新的问题:前端弹窗拖到遮罩松开会被误关。",
		"根因是 click 的 target 是按下与抬起的公共祖先。决定改用全局指令 v-dismiss,按下与抬起都落在遮罩自身才算单击。",
	)...)
	f3msgs = append(f3msgs, turn(
		"记得把这条写进 AGENTS.md。还有:圆角只有四档令牌,别再写 rounded-[7px]。",
		"收到,已记进 AGENTS.md 的圆角约定。",
	)...)
	f3msgs = append(f3msgs, turn(
		"状态栏面板位置一律用 useViewportPanel,不要 absolute right-0。",
		"确认,已切到 fixed + 视口钳制。",
	)...)
	f3msgs = append(f3msgs, turn(
		"e2e 脚本要补一条:窄窗口 920x640 下面板不能跑出视口。",
		"已加 e2e-overlay-dismiss.mjs 与最小窗口断言。",
	)...)

	return []labFixture{
		{
			name:  "F1 两段短对话",
			msgs:  f1msgs,
			facts: []string{"不要动 prompts/base 段", "AGENTS.md", "scripts/e2e-compact-panel.mjs", "内容哈希", "自由 markdown", "压缩速度", "reasoning"},
			noise: []string{},
		},
		{
			name:  "F2 带工具往返与噪音",
			msgs:  f2msgs,
			facts: []string{"signer.mu.RLock()", "不新增第三方依赖", "go.mod", "auth/service_test.go", "go vet ./...", "25%", "CRLF/BOM"},
			noise: []string{"PASS  pkg/auth"},
		},
		{
			name:  "F3 旧摘要+新回合",
			msgs:  f3msgs,
			facts: []string{"Sandbox.Resolve", "内容哈希", "useViewportPanel", "absolute right-0", "v-dismiss", "rounded-[7px]", "920x640"},
			noise: []string{},
		},
	}
}

/* ---------------- 提示词方案 ---------------- */

type scheme struct {
	name      string
	mode      string // "agent" | "oneshot"
	system    string
	task      string
	buildTask func(segs []compactSegment, vars map[string]any) string
}

// 当前线上提示词(agent baseline):直接读 prompts/default.md 的片段。
func currentScheme() scheme {
	vars := map[string]any{"SegmentNum": 2, "Segments": "(见 task)", "Quality": qualityDesc(compactQualityHigh), "MaxChars": 3000}
	return scheme{
		name: "A 当前 agent(逐段+笔记+JSON)", mode: "agent",
		system: promptText("compact", vars),
		task:   promptText("compact_task", vars),
	}
}

// B 快速 agent:一轮并行读完所有段、不写笔记、直接写产物。
const fastAgentSystem = `你在做上下文压缩,目标是让之后的对话只靠你写的纪要继续工作。

## 工作区(只用相对路径)
- input/ 待压缩原文,只读,共 {{SEGNUM}} 段
- out/chapter.json 最终产物

## 做法(尽量少的请求)
1. task 里已经列全了段清单和每段首行,不需要再 ls。
2. 在同一轮里并行 read 所有段(read 之间无依赖,必须放同一个请求);段落很长时按返回提示翻页,必须读完整段。
3. 不要写 notes/,不要逐段确认,读完直接在下一轮 write out/chapter.json。
4. 除非产物校验报错,否则不要再读第二次。

## 产物结构(JSON)
{"segments":["全部段 ID,缺段会被拒收"],"goal":"任务目标与进度","constraints":[{"text":"用户硬性约束（逐字引用）","sources":["段ID"],"confidence":"confirmed"}],"decisions":[{"text":"决定及理由","sources":["段ID"],"confidence":"confirmed"}],"completed":[{"text":"已完成事实与验证结果","sources":["段ID"],"confidence":"confirmed"}],"currentState":[{"text":"当前状态或未确认事实","sources":["段ID"],"confidence":"uncertain"}],"artifacts":[{"path":"路径或标识符","description":"用途与状态","sources":["段ID"]}],"openItems":[{"text":"具体待办","sources":["段ID"],"confidence":"confirmed"}]}

## 硬要求
- 约束只记录用户明确要求；每条标注来源段，不要求逐字摘录。
- 只写结论,不复述过程;不确定的标「未确认」,不要编造。
- 摘要长度上限不设机械字符上限;优先保证关键约束、结论、状态和待办完整。
- 压缩档位:保留质量——结论、待办、约束与关键路径都要留住。`

// C oneshot:单次调用,全部原文拼进 prompt,自由 markdown 交接纪要。
const oneShotMDSystem = `把下面的对话历史压缩成一份「交接纪要」,给接手的 agent 看。要求:

- 开头一句话说明任务目标和当前进度。
- 用户明确说过的硬性约束,用原话逐字保留(这些话之后不会再出现,改写或省略会让它做错)。
- 已确认的决定 + 理由;完成的关键事实(文件路径、命令名、报错、验证结论)。
- 待办与下一步。
- 用 markdown 小标题(## 目标 / ## 硬性约束 / ## 已确认的决定 / ## 当前状态与结论 / ## 关键文件与标识符 / ## 待办 / ## 原话摘录),但不要死板堆字段:没有内容的段落直接省略,相关的小事可以合并成一句自然语言。
- 只写结论,不复述过程,不编造;不确定的标「未确认」。
- 控制在 {{MAXCHARS}} 字符以内。
- 不要输出 JSON,只输出纪要正文。`

// D oneshot:单次调用,全部原文拼进 prompt,沿用当前 JSON 结构做对照。
const oneShotJSONSystem = `把下面的对话历史压缩成结构化摘要,只输出 JSON(不要任何其他文字):
{"segments":[],"goal":"任务目标与当前进度","constraints":[{"text":"用户硬性约束","sources":[]}],"decisions":[{"text":"决定及理由","sources":[]}],"completed":[{"text":"完成的事实与验证结论","sources":[]}],"currentState":[],"artifacts":[{"path":"关键路径","description":"用途","sources":[]}],"openItems":[{"text":"待办","sources":[]}]}
只写结论不复述过程;不确定标「未确认」;控制在 {{MAXCHARS}} 字符内;sources 在 oneshot 无段输入时留空；区分完成、当前状态和待办，不能把计划写成完成。`

/* ---------------- 执行 ---------------- */

type result struct {
	scheme, fixture string
	nCalls          int
	elapsed         time.Duration
	tokIn, tokOut   int
	summary         string
	hits, total     int
	noiseKept       int
	trace           string
	err             string
}

func renderTemplate(s string, segNum, maxChars int) string {
	s = strings.ReplaceAll(s, "{{SEGNUM}}", fmt.Sprint(segNum))
	s = strings.ReplaceAll(s, "{{MAXCHARS}}", fmt.Sprint(maxChars))
	return s
}

func score(summary string, f labFixture) (hits, total, noiseKept int) {
	norm := strings.Join(strings.Fields(summary), "")
	for _, fact := range f.facts {
		total++
		if strings.Contains(norm, strings.Join(strings.Fields(fact), "")) {
			hits++
		}
	}
	for _, n := range f.noise {
		if strings.Contains(norm, n) {
			noiseKept++
		}
	}
	return
}

// 用 agent 循环跑一个方案:复刻 runCompactAgent 的沙箱/校验,只替换 system+task。
func runAgentScheme(ctx context.Context, t *testing.T, cfg labCfg, f labFixture, sc scheme, think bool) result {
	r := result{scheme: sc.name, fixture: f.name}
	segs, _ := buildCompactSegments(f.msgs)
	if len(segs) == 0 {
		r.err = "切段为空"
		return r
	}
	root, err := os.MkdirTemp("", "compactlab-")
	if err != nil {
		r.err = err.Error()
		return r
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	archiveDir, err := writeCompactArchive(root, segs)
	if err != nil {
		r.err = err.Error()
		return r
	}
	sb, cleanup, err := newCompactSandbox(root)
	if err != nil {
		r.err = err.Error()
		return r
	}
	defer cleanup()
	system := sc.system
	task := sc.task
	if strings.Contains(system, "{{SEGNUM}}") || strings.Contains(system, "{{MAXCHARS}}") {
		system = renderTemplate(system, len(segs), 4000)
	}
	if strings.Contains(task, "{{SEGNUM}}") || strings.Contains(task, "{{MAXCHARS}}") {
		task = renderTemplate(task, len(segs), 4000)
	}
	// 快速 agent 的 task 要显式带段清单(它不打算 ls)
	if sc.name != "A 当前 agent(逐段+笔记+JSON)" {
		task = "待压缩段清单(共 " + fmt.Sprint(len(segs)) + " 段):\n" + renderSegmentList(segs) +
			"\n\n所有段都在 input/ 下,文件名即段 ID。按 system 里的最少请求做法完成。"
	}
	llm := &recordingLLM{cfg: cfg, think: think}
	cov := compact.NewCoverage()
	runCtx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	res, err := compact.Run(runCtx, compact.Config{
		LLM: llm, Sandbox: sb, Coverage: cov, Tools: compact.NewTools(sb, cov),
		System: system, Task: task, MaxTokens: 0,
		ReadFiles: segmentRels(segs),
		Validate: func(raw string) error {
			return validateCompactChapter(raw, segs, archiveDir, 4000)
		},
		StallRounds: -1, ModelName: cfg.model,
	})
	r.nCalls, r.elapsed, r.tokIn, r.tokOut = llm.stats()
	r.trace = llm.toolTrace()
	if err != nil {
		r.err = err.Error()
		return r
	}
	summary, err := parseAndRenderChapter(res.Chapter)
	if err != nil {
		r.err = err.Error()
		return r
	}
	r.summary = summary
	r.hits, r.total, r.noiseKept = score(summary, f)
	return r
}

// oneshot 方案:全部段原文拼进一条 user 消息,单次调用。
func runOneShotScheme(ctx context.Context, t *testing.T, cfg labCfg, f labFixture, sc scheme) result {
	r := result{scheme: sc.name, fixture: f.name}
	segs, _ := buildCompactSegments(f.msgs)
	if len(segs) == 0 {
		r.err = "切段为空"
		return r
	}
	var body strings.Builder
	for _, s := range segs {
		fmt.Fprintf(&body, "===== 段 %s =====\n%s\n\n", s.ID, s.body)
	}
	system := sc.system
	if strings.Contains(system, "{{MAXCHARS}}") {
		system = renderTemplate(system, len(segs), 4000)
	}
	llm := &recordingLLM{cfg: cfg, think: false}
	callCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	resp, err := llm.Chat(callCtx, system,
		[]map[string]any{{"role": "user", "content": "下面是待压缩的对话历史:\n\n" + body.String()}},
		nil, 4000)
	r.nCalls, r.elapsed, r.tokIn, r.tokOut = llm.stats()
	if err != nil {
		r.err = err.Error()
		return r
	}
	summary := strings.TrimSpace(labContent(resp.Message))
	if sc.name == "D oneshot-JSON 结构" {
		if rendered, rerr := parseAndRenderChapter(summary); rerr == nil {
			summary = rendered
		}
	}
	r.summary = summary
	r.hits, r.total, r.noiseKept = score(summary, f)
	return r
}

/* ---------------- 报告 ---------------- */

func writeReport(t *testing.T, cfg labCfg, results []result) {
	var b strings.Builder
	fmt.Fprintf(&b, "# 压缩提示词对照实验报告\n\n")
	fmt.Fprintf(&b, "- 时间: %s\n- 模型: %s (网关 %s)\n- 说明: A/B 走子 agent 循环,C/D 单次直接摘要;除 A0 复现外均关闭 reasoning\n\n",
		time.Now().Format("2006-01-02 15:04:05"), cfg.model, cfg.base)

	order := []string{"A 当前 agent(逐段+笔记+JSON)", "B 快速 agent(并行读+不写笔记)", "C oneshot-markdown(自由纪要)", "D oneshot-JSON 结构"}
	sort.SliceStable(results, func(i, j int) bool {
		a, bb := indexOf(order, results[i].scheme), indexOf(order, results[j].scheme)
		if a != bb {
			return a < bb
		}
		return results[i].fixture < results[j].fixture
	})

	b.WriteString("## 总览\n\n")
	b.WriteString("| 方案 | 对话 | 调用数 | 耗时 | token(in/out) | 摘要字数 | 事实命中 | 噪音残留 | 工具轨迹 |\n")
	b.WriteString("|---|---|---:|---:|---:|---:|---:|---:|---|\n")
	for _, r := range results {
		hit := "-"
		if r.total > 0 {
			hit = fmt.Sprintf("%d/%d", r.hits, r.total)
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %d/%d | %d | %s | %d | %s |\n",
			r.scheme, r.fixture, r.nCalls, r.elapsed.Round(time.Millisecond),
			r.tokIn, r.tokOut, len([]rune(r.summary)), hit, r.noiseKept, shortLog(r.trace, 120))
		if r.err != "" {
			fmt.Fprintf(&b, "|  | ⚠ %s | | | | | | | |\n", shortLog(r.err, 100))
		}
	}

	b.WriteString("\n## 摘要样例(F1 两段短对话)\n\n")
	for _, r := range results {
		if r.fixture != "F1 两段短对话" {
			continue
		}
		fmt.Fprintf(&b, "### %s\n\n%s\n\n", r.scheme, shortLog(r.summary, 1600))
	}

	b.WriteString("\n## 原文关键事实清单(用于命中率评分)\n\n")
	for _, f := range buildFixtures() {
		fmt.Fprintf(&b, "### %s\n- 应保留: %s\n- 应丢弃: %s\n\n", f.name,
			strings.Join(f.facts, " / "), strings.Join(f.noise, " / "))
	}

	path := filepath.Join("tmp", "compactlab-report.md")
	_ = os.MkdirAll("tmp", 0o755)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("写报告失败: %v", err)
	}
	t.Logf("报告已写: %s (%d 字节)", path, b.Len())
	t.Log("\n" + b.String())
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return 999
}

/* ---------------- 测试入口 ---------------- */

func TestCompactLab(t *testing.T) {
	cfg := labConfig(t)
	t.Logf("模型=%s 网关=%s", cfg.model, cfg.base)

	fixtures := buildFixtures()
	// 先确认切段数符合预期(2 段),否则后面的对比前提不成立
	for _, f := range fixtures {
		segs, _ := buildCompactSegments(f.msgs)
		t.Logf("fixture %q 切段数=%d", f.name, len(segs))
		if len(segs) < 2 {
			t.Fatalf("%s 只切出 %d 段,fixture 构造有误", f.name, len(segs))
		}
	}

	schemes := []scheme{
		currentScheme(),
		{name: "B 快速 agent(并行读+不写笔记)", mode: "agent", system: fastAgentSystem},
		{name: "C oneshot-markdown(自由纪要)", mode: "oneshot", system: oneShotMDSystem},
		{name: "D oneshot-JSON 结构", mode: "oneshot", system: oneShotJSONSystem},
	}

	var results []result
	for _, sc := range schemes {
		for _, f := range fixtures {
			t.Logf(">>> %s × %s", sc.name, f.name)
			var r result
			if sc.mode == "agent" {
				r = runAgentScheme(context.Background(), t, cfg, f, sc, false)
			} else {
				r = runOneShotScheme(context.Background(), t, cfg, f, sc)
			}
			t.Logf("    calls=%d elapsed=%s tok=%d/%d hits=%d/%d err=%q",
				r.nCalls, r.elapsed.Round(time.Millisecond), r.tokIn, r.tokOut, r.hits, r.total, r.err)
			results = append(results, r)
		}
	}

	// A0:用 F1 + 当前 agent + 开 reasoning,复现用户实测的慢(只跑一次)
	a0 := runAgentScheme(context.Background(), t, cfg, fixtures[0], currentScheme(), true)
	a0.scheme = "A0 当前 agent + reasoning(复现)"
	results = append(results, a0)

	writeReport(t, cfg, results)
}
