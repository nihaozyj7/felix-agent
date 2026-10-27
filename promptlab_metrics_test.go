//go:build promptlab

package main

/* promptlab 指标与 A/B 实验。
 *
 * 把「符合预期」翻译成机器可判定的指标,再对同一任务做 A/B 采样对比。
 * 关键前提:提示词是软约束,产出永远是「合规率」而不是 pass/fail,
 * 所以必须多次采样取中位数,单次结果无意义。
 *
 *   go test -tags promptlab -run TestLabExplore -v -timeout 1800s
 *   set LAB_N=6
 */

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

/* ================= 指标 ================= */

// labMetrics 一次会话的可判定指标。
type labMetrics struct {
	ToolCalls       int     // 工具调用总次数
	FirstTool       string  // 第一个工具名(期望 ls/glob/grep,而非 read)
	FullReadCount   int     // 整读大文件次数(read 未传区间 且 文件 >200 行)
	ReadBytes       int     // read 结果字节数总和(= 上下文污染度)
	LsCount         int
	GrepCount       int
	GlobCount       int
	ReadCount       int
	UseSkill        bool // 是否加载了 explore
	Rounds          int
	AnswerChars     int
	CitationCount   int // 答案里「文件:行号」出现次数
	CitedSites      int // 命中真实调用点的个数
	SiteTotal       int // 真实调用点总数
	MaxCodeEchoRun  int // 连续逐字复述源码的最大行数(应接近 0)
	PromptTokens    int
	CacheHitTokens  int
	ElapsedSec      float64
	Err             string
}

// SiteRecall 调用点召回率(%)
func (m labMetrics) SiteRecall() float64 {
	if m.SiteTotal == 0 {
		return 0
	}
	return float64(m.CitedSites) / float64(m.SiteTotal) * 100
}

// 引用格式:路径:行号(容忍 ./ 前缀与反斜杠)
var labCiteRe = regexp.MustCompile(`[A-Za-z0-9_./\\-]+\.(?:go|md)[:：]\s*(\d+)`)

// readArgs read 工具参数。
type labReadArgs struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// labFileLines 统计 fixture 每个文件的行数(斜杠相对路径)。
func labFileLines(fx *labFixture) map[string]int {
	out := map[string]int{}
	for rel, content := range fx.sources {
		out[rel] = strings.Count(content, "\n")
	}
	return out
}

// measure 从一次会话结果计算指标。
func measure(run *labRun, fx *labFixture, lineCount map[string]int) labMetrics {
	m := labMetrics{SiteTotal: len(fx.callSites), ElapsedSec: run.Elapsed.Seconds(), Err: run.Err}
	readSrc := map[string]labToolCall{}

	for _, tc := range run.ToolCalls {
		m.ToolCalls++
		if m.FirstTool == "" {
			m.FirstTool = tc.Name
		}
		switch tc.Name {
		case "ls":
			m.LsCount++
		case "grep":
			m.GrepCount++
		case "glob":
			m.GlobCount++
		case "read":
			m.ReadCount++
			m.ReadBytes += len(tc.Result)
			var args labReadArgs
			if err := jsonUnmarshalRelaxed(tc.Args, &args); err == nil {
				rel := normRel(args.Path, fx.ws)
				// 整读:未传任何区间 且 目标文件足够大
				if args.StartLine == 0 && args.EndLine == 0 && lineCount[rel] > labBigFileLines {
					m.FullReadCount++
				}
				if rel != "" {
					readSrc[rel] = tc
				}
			}
		case "use_skill":
			if strings.Contains(tc.Args, "explore") {
				m.UseSkill = true
			}
		}
		if tc.Round > m.Rounds {
			m.Rounds = tc.Round
		}
	}
	// 工具轮次从 1 起算(round 0 为纯正文轮)
	if m.Rounds > 0 {
		m.Rounds++
	} else if m.ToolCalls > 0 {
		m.Rounds = 1
	}

	m.AnswerChars = len([]rune(run.Final))
	m.PromptTokens = run.Usage.PromptTokens
	m.CacheHitTokens = run.Usage.CacheHitTokens

	// 引用计数 + 真实调用点召回
	norm := stripSpaces(run.Final)
	for _, mt := range labCiteRe.FindAllStringSubmatch(norm, -1) {
		m.CitationCount++
		_ = mt
	}
	for _, site := range fx.callSites {
		if labSiteCited(norm, site) {
			m.CitedSites++
		}
	}

	// 逐字复述源码检测
	m.MaxCodeEchoRun = maxCodeEchoRun(run.Final, fx)
	return m
}

// labBigFileLines 「大文件」门槛:超过该行数视为值得用区间精读。
const labBigFileLines = 200

// labSiteCited 判断答案是否引用了某个真实调用点("文件:行号")。
// 允许仅写文件名(模型常省略目录),但行号必须一致。
func labSiteCited(normAnswer, site string) bool {
	idx := strings.LastIndex(site, ":")
	if idx < 0 {
		return false
	}
	path, line := site[:idx], site[idx+1:]
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		base = path[i+1:]
	}
	cands := []string{
		path + ":" + line, path + "：" + line, // 全路径
		base + ":" + line, base + "：" + line, // 仅文件名
		"第" + line + "行",
	}
	for _, c := range cands[:4] {
		if strings.Contains(normAnswer, c) {
			return true
		}
	}
	// 兜底:答案里提到该文件 且 提到「第N行」
	if strings.Contains(normAnswer, base) && strings.Contains(normAnswer, "第"+line+"行") {
		return true
	}
	return false
}

// maxCodeEchoRun 答案中「连续逐字复制源码」的最大行数。
func maxCodeEchoRun(answer string, fx *labFixture) int {
	echo := map[string]bool{}
	for _, content := range fx.sources {
		for _, line := range strings.Split(content, "\n") {
			t := strings.TrimSpace(line)
			if len(t) >= 25 { // 忽略过短行(括号、import 等无意义重复)
				echo[t] = true
			}
		}
	}
	best, cur := 0, 0
	for _, line := range strings.Split(answer, "\n") {
		t := strings.TrimSpace(line)
		if t != "" && echo[t] {
			cur++
			if cur > best {
				best = cur
			}
		} else {
			cur = 0
		}
	}
	return best
}

// normRel 把工具参数里的路径归一为 fixture 相对路径(斜杠);不在夹具内返回空。
func normRel(p, ws string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.Index(p, "/"+filepathSlashTrim(ws)+"/"); i >= 0 {
		return strings.TrimPrefix(p[i+len(ws)+2:], "/")
	}
	wsSlash := strings.ReplaceAll(ws, "\\", "/")
	if strings.HasPrefix(p, wsSlash+"/") {
		return p[len(wsSlash)+1:]
	}
	return strings.TrimPrefix(p, "./")
}

func filepathSlashTrim(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	return strings.Trim(p, "/")
}

func stripSpaces(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\u00a0' {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// jsonUnmarshalRelaxed 解析工具参数 JSON(空/非法时返回错误由调用方忽略)。
func jsonUnmarshalRelaxed(raw string, out any) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return fmt.Errorf("empty args")
	}
	return json.Unmarshal([]byte(raw), out)
}

/* ================= 汇总 ================= */

// labAgg 一组采样的汇总(用中位数抵抗单次抖动)。
type labAgg struct {
	Label string
	Runs  []labMetrics
}

func (g *labAgg) medianInt(pick func(labMetrics) int) int {
	if len(g.Runs) == 0 {
		return 0
	}
	vals := make([]int, 0, len(g.Runs))
	for _, m := range g.Runs {
		vals = append(vals, pick(m))
	}
	sort.Ints(vals)
	return vals[len(vals)/2]
}

func (g *labAgg) medianFloat(pick func(labMetrics) float64) float64 {
	if len(g.Runs) == 0 {
		return 0
	}
	vals := make([]float64, 0, len(g.Runs))
	for _, m := range g.Runs {
		vals = append(vals, pick(m))
	}
	sort.Float64s(vals)
	return vals[len(vals)/2]
}

// rate 该组中满足条件的比例(%)
func (g *labAgg) rate(pred func(labMetrics) bool) float64 {
	if len(g.Runs) == 0 {
		return 0
	}
	n := 0
	for _, m := range g.Runs {
		if pred(m) {
			n++
		}
	}
	return float64(n) / float64(len(g.Runs)) * 100
}

// summary 打印一组的中位数指标表。
func (g *labAgg) summary(t *testing.T) {
	t.Helper()
	t.Logf("---- %s (n=%d) ----", g.Label, len(g.Runs))
	t.Logf("  工具调用中位数      = %d", g.medianInt(func(m labMetrics) int { return m.ToolCalls }))
	t.Logf("  工具轮数中位数      = %d(正文成本 ≈ 正文token × 轮数)", g.medianInt(func(m labMetrics) int { return m.Rounds }))
	t.Logf("  ls/grep/glob/read   = %d/%d/%d/%d(中位)",
		g.medianInt(func(m labMetrics) int { return m.LsCount }),
		g.medianInt(func(m labMetrics) int { return m.GrepCount }),
		g.medianInt(func(m labMetrics) int { return m.GlobCount }),
		g.medianInt(func(m labMetrics) int { return m.ReadCount }))
	t.Logf("  首动作=grep/glob/ls 比例 = %.0f%%", g.rate(func(m labMetrics) bool {
		return m.FirstTool == "grep" || m.FirstTool == "glob" || m.FirstTool == "ls"
	}))
	t.Logf("  首动作=read 比例     = %.0f%%(越少越好)", g.rate(func(m labMetrics) bool { return m.FirstTool == "read" }))
	t.Logf("  整读大文件次数中位   = %d", g.medianInt(func(m labMetrics) int { return m.FullReadCount }))
	t.Logf("  整读大文件=0 的比例  = %.0f%%", g.rate(func(m labMetrics) bool { return m.FullReadCount == 0 }))
	t.Logf("  read 字节数中位      = %d", g.medianInt(func(m labMetrics) int { return m.ReadBytes }))
	t.Logf("  答案字数中位         = %d", g.medianInt(func(m labMetrics) int { return m.AnswerChars }))
	t.Logf("  引用「文件:行号」中位 = %d", g.medianInt(func(m labMetrics) int { return m.CitationCount }))
	t.Logf("  调用点召回率中位     = %.1f%%(共 %d 处)", g.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }), g.Runs[0].SiteTotal)
	t.Logf("  逐字复述源码最长连行 = %d(应接近 0)", g.medianInt(func(m labMetrics) int { return m.MaxCodeEchoRun }))
	t.Logf("  prompt tokens 中位   = %d", g.medianInt(func(m labMetrics) int { return m.PromptTokens }))
	t.Logf("  加载 explore 比例    = %.0f%%", g.rate(func(m labMetrics) bool { return m.UseSkill }))
	t.Logf("  耗时中位             = %.1fs", g.medianFloat(func(m labMetrics) float64 { return m.ElapsedSec }))
	fails := 0
	for _, m := range g.Runs {
		if m.Err != "" {
			fails++
		}
	}
	if fails > 0 {
		t.Logf("  失败会话             = %d/%d", fails, len(g.Runs))
	}
}

/* ================= 实验:A/B 全流程 ================= */

// TestLabExplore 全流程 A/B:同一任务、同一夹具,对比「有/无 explore 技能」。
//
//   go test -tags promptlab -run TestLabExplore -v -timeout 1800s
func TestLabExplore(t *testing.T) {
	env := loadLabEnv(t)
	fx := buildLabFixture(t)
	lineCount := labFileLines(fx)

	t.Logf("夹具=%s", fx.ws)
	t.Logf("真实调用点(%d 处):%v", len(fx.callSites), fx.callSites)
	t.Logf("模型=%s 采样=%d", env.model, env.n)

	arms := []struct {
		label    string
		disabled []string
	}{
		{label: "A 基线(禁用 explore)", disabled: []string{"explore"}},
		{label: "B 实验(启用 explore)", disabled: nil},
	}

	const maxToolCalls = 40
	aggs := make([]*labAgg, 0, len(arms))
	for _, am := range arms {
		a := labSetup(t, env, am.disabled)
		host := &labHost{App: a}
		agg := &labAgg{Label: am.label}
		for i := 0; i < env.n; i++ {
			run := labRunAgent(t, env, a, host, fx.ws, labQuestion, maxToolCalls)
			m := measure(run, fx, lineCount)
			agg.Runs = append(agg.Runs, m)
			t.Logf("  [%s] #%d 工具=%d 首=%s 整读=%d read字节=%d 答案=%d字 引用=%d 召回=%.0f%% 复述=%d 错=%q",
				am.label, i+1, m.ToolCalls, m.FirstTool, m.FullReadCount, m.ReadBytes,
				m.AnswerChars, m.CitationCount, m.SiteRecall(), m.MaxCodeEchoRun, m.Err)
			if i == 0 && strings.TrimSpace(run.Final) != "" {
				t.Logf("      —— 首样本答案(前 600 字) ——\n%s", truncate(run.Final, 600))
			}
		}
		agg.summary(t)
		aggs = append(aggs, agg)
	}

	// 对照结论
	if len(aggs) == 2 {
		a, b := aggs[0], aggs[1]
		t.Logf("===== 对照结论(B 相对 A)=====")
		t.Logf("  整读大文件次数中位: %d → %d", a.medianInt(func(m labMetrics) int { return m.FullReadCount }), b.medianInt(func(m labMetrics) int { return m.FullReadCount }))
		t.Logf("  read 字节数中位   : %d → %d", a.medianInt(func(m labMetrics) int { return m.ReadBytes }), b.medianInt(func(m labMetrics) int { return m.ReadBytes }))
		t.Logf("  调用点召回率中位  : %.1f%% → %.1f%%", a.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }), b.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }))
		t.Logf("  答案字数中位      : %d → %d", a.medianInt(func(m labMetrics) int { return m.AnswerChars }), b.medianInt(func(m labMetrics) int { return m.AnswerChars }))
		t.Logf("  工具调用中位      : %d → %d", a.medianInt(func(m labMetrics) int { return m.ToolCalls }), b.medianInt(func(m labMetrics) int { return m.ToolCalls }))
		t.Logf("  prompt tokens 中位: %d → %d", a.medianInt(func(m labMetrics) int { return m.PromptTokens }), b.medianInt(func(m labMetrics) int { return m.PromptTokens }))
	}
}

/* ================= 实验:消融(强制注入技能正文) ================= */

// TestLabAblation 失败模式②隔离:把技能正文直接塞进 system prompt,
// 模拟「技能已被 use_skill 加载」的状态,只看正文纪律本身是否生效。
//
//   强制注入后合规   → 问题在 description(模型原本不会去加载)
//   强制注入后不合规 → 问题在正文措辞
//
//   go test -tags promptlab -run TestLabAblation -v -timeout 1800s
func TestLabAblation(t *testing.T) {
	env := loadLabEnv(t)
	fx := buildLabFixture(t)
	lineCount := labFileLines(fx)

	// 取 explore 正文(去掉 frontmatter)
	body := exploreSkillBody(t)
	t.Logf("注入技能正文 %d 字", len([]rune(body)))

	arms := []struct {
		label string
		extra string
	}{
		{label: "A 基线(无技能)", extra: ""},
		{label: "C 强制注入技能正文", extra: body},
	}

	const maxToolCalls = 40
	aggs := make([]*labAgg, 0, len(arms))
	for _, am := range arms {
		a := labSetup(t, env, []string{"explore"}) // 索引里关掉,避免二次加载影响归因
		host := &labHost{App: a, extraSystem: am.extra}
		agg := &labAgg{Label: am.label}
		for i := 0; i < env.n; i++ {
			run := labRunAgent(t, env, a, host, fx.ws, labQuestion, maxToolCalls)
			m := measure(run, fx, lineCount)
			agg.Runs = append(agg.Runs, m)
			t.Logf("  [%s] #%d 工具=%d 首=%s 整读=%d read字节=%d 答案=%d字 引用=%d 召回=%.0f%% 复述=%d",
				am.label, i+1, m.ToolCalls, m.FirstTool, m.FullReadCount, m.ReadBytes,
				m.AnswerChars, m.CitationCount, m.SiteRecall(), m.MaxCodeEchoRun)
		}
		agg.summary(t)
		aggs = append(aggs, agg)
	}
}

// exploreSkillBody 读取 explore 技能正文(优先 LAB_SKILL_FILE,便于调优)。
func exploreSkillBody(t *testing.T) string {
	t.Helper()
	if f := os.Getenv("LAB_SKILL_FILE"); f != "" {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 LAB_SKILL_FILE: %v", err)
		}
		return stripFrontmatter(string(raw))
	}
	raw, ok := builtinSkills["explore"]
	if !ok {
		t.Fatal("内置技能 explore 不存在")
	}
	return stripFrontmatter(raw)
}

// stripFrontmatter 去掉 SKILL.md 头部 frontmatter。
func stripFrontmatter(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "---") {
		return s
	}
	if i := strings.Index(s[3:], "---"); i >= 0 {
		return strings.TrimSpace(s[3+i+3:])
	}
	return s
}

// atoiOr 解析数字,失败返回默认值。
func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

var _ = context.Background // 保持 import 稳定(消融实验按需使用 ctx)

/* ================= 实验:探索纪律常驻 system prompt ================= */

// TestLabExploreInline 验证「探索纪律常驻 system prompt」是否优于「use_skill 按需加载」。
//
// 三臂在同一进程内切换 exploreDisciplineInline,保证除该变量外条件完全一致:
//
//	A 常驻前基线:纪律不常驻 + 技能禁用(等价 dev/explore-discipline-inline 之前的配置)
//	B 常驻纪律  :纪律常驻 + 技能禁用(预期最优:省掉 use_skill 的一次完整往返)
//	C 常驻+技能 :纪律常驻 + 技能仍启用(验证「常驻后技能变成重复计费」的猜测)
//
//	go test -tags promptlab -run TestLabExploreInline -v -timeout 2400s
func TestLabExploreInline(t *testing.T) {
	env := loadLabEnv(t)
	fx := buildLabFixture(t)
	lineCount := labFileLines(fx)

	prevInline := exploreDisciplineInline
	defer func() { exploreDisciplineInline = prevInline }()

	t.Logf("夹具=%s", fx.ws)
	t.Logf("真实调用点(%d 处):%v", len(fx.callSites), fx.callSites)
	t.Logf("模型=%s 采样=%d", env.model, env.n)

	arms := []struct {
		label    string
		inline   bool
		disabled []string
	}{
		{label: "A 常驻前基线(不常驻+禁技能)", inline: false, disabled: []string{"explore"}},
		{label: "B 常驻纪律(常驻+禁技能)", inline: true, disabled: []string{"explore"}},
		{label: "C 常驻+技能仍启用", inline: true, disabled: nil},
	}

	const maxToolCalls = 40
	aggs := make([]*labAgg, 0, len(arms))
	for _, am := range arms {
		exploreDisciplineInline = am.inline
		a := labSetup(t, env, am.disabled)
		host := &labHost{App: a}
		agg := &labAgg{Label: am.label}
		for i := 0; i < env.n; i++ {
			run := labRunAgent(t, env, a, host, fx.ws, labQuestion, maxToolCalls)
			m := measure(run, fx, lineCount)
			agg.Runs = append(agg.Runs, m)
			t.Logf("  [%s] #%d 工具=%d 轮=%d 首=%s 整读=%d read字节=%d 答案=%d字 引用=%d 召回=%.0f%% tokens=%d",
				am.label, i+1, m.ToolCalls, m.Rounds, m.FirstTool, m.FullReadCount, m.ReadBytes,
				m.AnswerChars, m.CitationCount, m.SiteRecall(), m.PromptTokens)
			if i == 0 && strings.TrimSpace(run.Final) != "" {
				t.Logf("      —— 首样本答案(前 600 字) ——\n%s", truncate(run.Final, 600))
			}
		}
		agg.summary(t)
		aggs = append(aggs, agg)
	}
	exploreDisciplineInline = prevInline

	// 对照结论:A → B 是常驻的净收益;B vs C 验证技能是否变成重复计费
	if len(aggs) == 3 {
		a, b, c := aggs[0], aggs[1], aggs[2]
		t.Logf("===== 对照结论 =====")
		t.Logf("                      A 常驻前   B 常驻    C 常驻+技能")
		t.Logf("  工具轮数中位      : %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.Rounds }), b.medianInt(func(m labMetrics) int { return m.Rounds }), c.medianInt(func(m labMetrics) int { return m.Rounds }))
		t.Logf("  prompt tokens 中位: %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.PromptTokens }), b.medianInt(func(m labMetrics) int { return m.PromptTokens }), c.medianInt(func(m labMetrics) int { return m.PromptTokens }))
		t.Logf("  整读大文件中位    : %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.FullReadCount }), b.medianInt(func(m labMetrics) int { return m.FullReadCount }), c.medianInt(func(m labMetrics) int { return m.FullReadCount }))
		t.Logf("  read 字节中位     : %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.ReadBytes }), b.medianInt(func(m labMetrics) int { return m.ReadBytes }), c.medianInt(func(m labMetrics) int { return m.ReadBytes }))
		t.Logf("  答案字数中位      : %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.AnswerChars }), b.medianInt(func(m labMetrics) int { return m.AnswerChars }), c.medianInt(func(m labMetrics) int { return m.AnswerChars }))
		t.Logf("  引用数中位        : %8d %8d %8d", a.medianInt(func(m labMetrics) int { return m.CitationCount }), b.medianInt(func(m labMetrics) int { return m.CitationCount }), c.medianInt(func(m labMetrics) int { return m.CitationCount }))
		t.Logf("  召回率中位        : %7.1f%% %7.1f%% %7.1f%%", a.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }), b.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }), c.medianFloat(func(m labMetrics) float64 { return m.SiteRecall() }))
		t.Logf("  耗时中位(s)       : %8.1f %8.1f %8.1f", a.medianFloat(func(m labMetrics) float64 { return m.ElapsedSec }), b.medianFloat(func(m labMetrics) float64 { return m.ElapsedSec }), c.medianFloat(func(m labMetrics) float64 { return m.ElapsedSec }))
		t.Logf("  加载 explore 比例 : %7.0f%% %7.0f%% %7.0f%%", a.rate(func(m labMetrics) bool { return m.UseSkill }), b.rate(func(m labMetrics) bool { return m.UseSkill }), c.rate(func(m labMetrics) bool { return m.UseSkill }))
		t.Logf("  B 相对 A: tokens %+d,轮数 %+d,整读 %+d,read字节 %+d,答案 %+d字",
			b.medianInt(func(m labMetrics) int { return m.PromptTokens })-a.medianInt(func(m labMetrics) int { return m.PromptTokens }),
			b.medianInt(func(m labMetrics) int { return m.Rounds })-a.medianInt(func(m labMetrics) int { return m.Rounds }),
			b.medianInt(func(m labMetrics) int { return m.FullReadCount })-a.medianInt(func(m labMetrics) int { return m.FullReadCount }),
			b.medianInt(func(m labMetrics) int { return m.ReadBytes })-a.medianInt(func(m labMetrics) int { return m.ReadBytes }),
			b.medianInt(func(m labMetrics) int { return m.AnswerChars })-a.medianInt(func(m labMetrics) int { return m.AnswerChars }))
	}
}
