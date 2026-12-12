package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"felix/compact"
)

/* ================= 压缩产物:chapter.json 的校验与渲染 =================
 *
 * 子 agent 写出的产物必须是结构化 JSON,由宿主校验后渲染成摘要块。两件必须校验的事:
 *   - 覆盖:每个输入段都要被某个条目覆盖。区间内有段从未被提及,说明它跳着看完了
 *     整段历史、只凭首尾编摘要——那正是这套机制要避免的老毛病;
 *   - 引用:verbatim 里逐字保留的原话必须在对应段文件里真的出现过,防止编造。
 *
 * 不校验摘要长度:曾有「渲染后不超过压缩目标 25%」的硬门,会把几万 token 的历史
 * 强行压成几百字符,用户明确要求移除——压缩的详略只由提示词决定。
 *
 * 渲染必须是确定性的:同一份产物渲染两次字节相等。摘要块是请求的稳定前缀,
 * 措辞漂移一次就等于整段历史 cache miss。
 */

// compactChapter 压缩产物(子 agent 写入 out/chapter.json 的结构)。
type compactChapter struct {
	// Segments 本产物覆盖的段 ID 列表(必须是本次全部输入段)
	Segments []string `json:"segments"`
	// Goal 当前任务目标(用户最初要什么,以及现在做到哪一步)
	Goal string `json:"goal"`
	// Constraints 硬性约束(用户原话里的「不要动 X」「必须用 Y」)
	Constraints []string `json:"constraints"`
	// Decisions 已确认的决定及其理由
	Decisions []string `json:"decisions"`
	// State 当前状态:已完成的工作、关键文件路径、执行过的命令与结论
	State []string `json:"state"`
	// Artifacts 关键文件/标识符/命令等需要精确保留的实体
	Artifacts []string `json:"artifacts"`
	// OpenItems 待办与下一步
	OpenItems []string `json:"openItems"`
	// Verbatim 必须逐字保留的原话(宿主会回查原文)
	Verbatim []compactQuote `json:"verbatim"`
}

// compactQuote 一条逐字保留的原话。
type compactQuote struct {
	Seg   string `json:"seg"`   // 出现在哪个段(ID)
	Quote string `json:"quote"` // 原话
}

// lineNumberPrefix 去掉 read 输出左侧的行号前缀("   12: ")。
// read 的每一行都带行号(见 compact/tools.go),而 archive 里的原文不带 ——
// 模型照抄时很容易把行号一起写进 verbatim,回查就必失败,催促多少轮都过不了。
var lineNumberPrefix = regexp.MustCompile(`(?m)^\s*\d+:\s?`)

// validateCompactChapter 校验产物;segDir 为 archive 目录(用于回查 verbatim 原话)。
// 只校验覆盖与 verbatim 引用;摘要长度不设上限——压缩的详略由提示词决定,
// 硬门会把几万 token 的历史强行压成几百字符(用户明确要求移除)。
func validateCompactChapter(raw string, segs []compactSegment, segDir string) error {
	var ch compactChapter
	if err := json.Unmarshal([]byte(raw), &ch); err != nil {
		return fmt.Errorf("产物不是合法 JSON:%v(需要 {\"segments\":[...],\"goal\":\"...\",...})", err)
	}
	if len(segs) == 0 {
		return nil
	}
	// ① 覆盖:每个输入段都必须出现在 segments 里
	have := make(map[string]bool, len(ch.Segments))
	for _, id := range ch.Segments {
		have[strings.TrimSpace(id)] = true
	}
	var missing []string
	for _, s := range segs {
		if !have[s.ID] {
			missing = append(missing, s.ID+"("+s.Rel()+")")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("还有段没有被覆盖:%s。请先读完这些段,再把它们的 ID 写进 segments",
			strings.Join(missing, "、"))
	}
	// ② 引用抽查:verbatim 里的原话必须真的出现在对应段文件里
	for _, q := range ch.Verbatim {
		quote := strings.TrimSpace(q.Quote)
		if quote == "" {
			continue
		}
		seg := findSegment(segs, q.Seg)
		if seg == nil {
			return fmt.Errorf("verbatim 引用了不存在的段 %q", q.Seg)
		}
		body, err := os.ReadFile(filepath.Join(segDir, seg.ID+".md"))
		if err != nil {
			// 原文已不可读 → 回查永远不可能通过,交给调用方立刻收口(见 compact.ErrAbort)
			return fmt.Errorf("%w:段 %s 的原文已不可读(%v)", compact.ErrAbort, seg.ID, err)
		}
		normBody := strings.ReplaceAll(string(body), "\r\n", "\n")
		normQuote := strings.ReplaceAll(quote, "\r\n", "\n")
		// 先按原样比对;不中再把 quote 左侧的「行号:」剥掉重试 —— 模型看到的是带行号的
		// read 输出,照抄时连行号写上是很自然的事,而原文里没有行号。
		if !strings.Contains(normBody, normQuote) && !strings.Contains(normBody, lineNumberPrefix.ReplaceAllString(normQuote, "")) {
			return fmt.Errorf("verbatim 里的原话在段 %s 中找不到:%q(必须与原文逐字一致,不要改写,也不要带行号)",
				seg.ID, quote)
		}
	}
	return nil
}

// findSegment 按 ID 找段。
func findSegment(segs []compactSegment, id string) *compactSegment {
	id = strings.TrimSpace(id)
	for i := range segs {
		if segs[i].ID == id {
			return &segs[i]
		}
	}
	return nil
}

// renderCompactChapter 把产物渲染成摘要块正文(确定性:字段顺序与措辞固定,
// 空段落整段省略)。任何措辞改动都会让所有历史摘要块的缓存前缀失效,改前先想清楚。
func renderCompactChapter(ch compactChapter) string {
	var b strings.Builder
	writeSection := func(title string, lines []string) {
		var kept []string
		for _, l := range lines {
			if s := strings.TrimSpace(l); s != "" {
				kept = append(kept, "- "+s)
			}
		}
		if len(kept) == 0 {
			return
		}
		b.WriteString("## " + title + "\n")
		b.WriteString(strings.Join(kept, "\n"))
		b.WriteString("\n\n")
	}
	if g := strings.TrimSpace(ch.Goal); g != "" {
		b.WriteString("## 目标\n")
		b.WriteString(g)
		b.WriteString("\n\n")
	}
	writeSection("硬性约束(用户原话)", ch.Constraints)
	writeSection("已确认的决定", ch.Decisions)
	writeSection("当前状态与结论", ch.State)
	writeSection("关键文件与标识符", ch.Artifacts)
	writeSection("待办", ch.OpenItems)
	var quotes []string
	for _, q := range ch.Verbatim {
		if s := strings.TrimSpace(q.Quote); s != "" {
			quotes = append(quotes, "> "+s)
		}
	}
	if len(quotes) > 0 {
		b.WriteString("## 原话摘录\n")
		b.WriteString(strings.Join(quotes, "\n"))
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// parseAndRenderChapter 校验通过后渲染;校验失败返回错误(调用方降级或回填)。
func parseAndRenderChapter(raw string) (string, error) {
	var ch compactChapter
	if err := json.Unmarshal([]byte(raw), &ch); err != nil {
		return "", err
	}
	out := renderCompactChapter(ch)
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("产物渲染后为空(goal/sections 至少要有一项有内容)")
	}
	return out, nil
}
