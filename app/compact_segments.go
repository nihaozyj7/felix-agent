package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/agent"
	"felix/compact"
)

/* ================= 压缩素材落盘(段切分 + archive) =================
 *
 * 压缩子 agent 面对的不是一段长 prompt,而是一组文件:被压缩内容按「用户回合」
 * 切成段,每段落成 archive/<哈希>.md,原文完整不截断。子 agent 用 ls/grep/read
 * 自己翻,于是「历史塞不进窗口」变成了「导航问题」。
 *
 * 段 ID 用内容哈希而不是序号:同一段内容在多次压缩之间 ID 不变,notes/<哈希>.md
 * 才能被复用——下次压缩时这段不必重读。
 *
 * 尾部活跃区不进段:当前回合最近的消息(刚读的文件、刚跑的命令)必须留在上下文里
 * 保持精确,它们不是「该被整理的历史」。
 */

// compactSegment 一个待压缩段:一个用户回合,或旧的摘要块。
type compactSegment struct {
	ID     string // 内容哈希前 8 位(同内容多次压缩时不变,笔记据此复用)
	Kind   string // "turn" | "prior-summary"
	From   int    // 消息下标(含)
	To     int    // 消息下标(含)
	Tokens int    // 估算 token
	Lines  int    // 落盘行数
	Head   string // 首行摘要(展示用)
	// body 段渲染后的 Markdown 原文(落盘内容;未导出,不进 JSON manifest)
	body string
}

// Rel 返回沙箱内的相对路径。
func (s compactSegment) Rel() string { return compact.AreaInput + "/" + s.ID + ".md" }

// compactSegmentInfo 写进 archive/segments.json 的段元信息。
type compactSegmentInfo struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Rel    string `json:"rel"`
	From   int    `json:"fromMsg"`
	To     int    `json:"toMsg"`
	Tokens int    `json:"tokens"`
	Lines  int    `json:"lines"`
	Head   string `json:"head"`
}

// buildCompactSegments 把消息序列切成待压缩段,并返回「从哪条下标开始原样保留」。
//
// 切分顺序:
//  1. 序列开头的摘要块(连同其固定确认)单独成段,类型 prior-summary:
//     子 agent 的任务是「吸收并改写」它,而不是把它当不可变前缀留着;
//  2. 其余按用户回合切段,最近 compactKeepTurns 个回合整体保留;
//  3. 没有可整块压缩的回合时(整个对话就是一个超长单回合),把当前回合
//     前 len-compactIntraTurnKeepMsgs 条切出来——长工具循环正是这种形态。
func buildCompactSegments(msgs []map[string]any) ([]compactSegment, int) {
	if len(msgs) == 0 {
		return nil, 0
	}
	var segs []compactSegment
	start := 0
	if isSummaryMessage(msgs[0]) {
		end := 0
		if len(msgs) > 1 && agent.IsSummaryAck(msgs[1]) {
			end = 1
		}
		segs = append(segs, newCompactSegment("prior-summary", msgs, 0, end))
		start = end + 1
	}
	rest := msgs[start:]
	turns := splitMessageTurns(rest)
	offsets := make([]int, len(turns))
	idx := start
	for i, turn := range turns {
		offsets[i] = idx
		idx += len(turn)
	}
	keepTurns := len(turns) - compactKeepTurns
	if keepTurns < 0 {
		keepTurns = 0
	}
	for i := 0; i < keepTurns; i++ {
		// 段下标一律用「相对整段 msgs」的绝对下标:产物写回(applyCompactSummary)按它删消息,
		// 用子切片下标会在存在旧摘要块时整体错位。
		segs = append(segs, newCompactSegment("turn", msgs, offsets[i], offsets[i]+len(turns[i])-1))
	}
	keepFrom := len(msgs)
	if keepTurns < len(turns) {
		keepFrom = offsets[keepTurns]
	}
	// 单回合长循环:把当前回合的前半段切出来(尾部 compactIntraTurnKeepMsgs 条保留原文)
	if len(segs) == 0 && len(turns) > 0 {
		cur := turns[len(turns)-1]
		if len(cur) > compactIntraTurnKeepMsgs+1 {
			cut := len(cur) - compactIntraTurnKeepMsgs
			from := offsets[len(turns)-1]
			segs = append(segs, newCompactSegment("turn", msgs, from, from+cut-1))
			keepFrom = from + cut
		}
	}
	return segs, keepFrom
}

// newCompactSegment 由消息区间构造一段(内容哈希即 ID)。
func newCompactSegment(kind string, msgs []map[string]any, from, to int) compactSegment {
	body := renderCompactSegment(msgs, from, to)
	sum := sha256.Sum256([]byte(body))
	seg := compactSegment{
		ID:     hex.EncodeToString(sum[:])[:8],
		Kind:   kind,
		From:   from,
		To:     to,
		Tokens: agent.EstimateMessagesTokens(msgs[minInt(from, len(msgs)):minInt(to+1, len(msgs))]),
		Lines:  countLines(body),
	}
	seg.Head = firstMeaningfulLine(msgs, from, to)
	seg.body = body
	return seg
}

// renderCompactSegment 把区间内的消息渲染成 Markdown。
// **不截断任何内容**:旧摘要路径按「每条头 300 + 尾 800」裁剪,正是压缩"看不见
// 中段"的根源;落盘素材必须是原文。
func renderCompactSegment(msgs []map[string]any, from, to int) string {
	var b strings.Builder
	for i := from; i <= to && i < len(msgs); i++ {
		m := msgs[i]
		role, _ := m["role"].(string)
		content := messageContentText(m)
		switch role {
		case "tool":
			fmt.Fprintf(&b, "### 工具结果(call %v)\n%s\n\n", m["tool_call_id"], content)
		case "assistant":
			if _, ok := m["tool_calls"]; ok {
				fmt.Fprintf(&b, "### 助手 · 发起工具调用\n%s\n\n", renderToolCallsForSegment(m["tool_calls"]))
			} else {
				fmt.Fprintf(&b, "### 助手\n%s\n\n", content)
			}
		case "user":
			fmt.Fprintf(&b, "### 用户\n%s\n\n", content)
		default:
			fmt.Fprintf(&b, "### %s\n%s\n\n", role, content)
		}
	}
	return strings.TrimSpace(b.String())
}

// renderToolCallsForSegment 把 tool_calls 渲染成可读文本(保留完整参数)。
func renderToolCallsForSegment(v any) string {
	var b strings.Builder
	switch arr := v.(type) {
	case []agent.ToolCall:
		for _, tc := range arr {
			fmt.Fprintf(&b, "- %s(%s)\n", tc.Function.Name, tc.Function.Arguments)
		}
	case []map[string]any:
		for _, tc := range arr {
			fn, _ := tc["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			fmt.Fprintf(&b, "- %s(%s)\n", name, args)
		}
	case []any:
		for _, item := range arr {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := mm["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			fmt.Fprintf(&b, "- %s(%s)\n", name, args)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// firstMeaningfulLine 取区间内第一条有实质内容的正文首行(摘要展示用)。
func firstMeaningfulLine(msgs []map[string]any, from, to int) string {
	for i := from; i <= to && i < len(msgs); i++ {
		content := messageContentText(msgs[i])
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			r := []rune(line)
			if len(r) > 80 {
				return string(r[:80]) + "…"
			}
			return line
		}
	}
	return ""
}

// compactRootDir 返回对话的压缩工作区根目录(不存在则创建):
// `%AppData%\Felix\compact\<convId>\`。放在数据目录而不是项目工作区,
// 是因为它是压缩机制的中间产物,不该进版本库、也不该让用户在自己的项目里看到。
func compactRootDir(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "compact", safeConvID(convId))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// writeCompactArchive 把段原文写入 archive/(按内容哈希命名,天然去重),
// 并返回 archive 目录路径。已存在且内容一致的段不再重写。
//
// 段正文与 manifest 都走 atomicWriteFile:压缩存档是「被删原消息」的唯一副本,
// 半截文件等于永久丢原文(段名按内容哈希,半截内容还会让下次比较不相等而重写)。
func writeCompactArchive(root string, segs []compactSegment) (string, error) {
	dir := filepath.Join(root, "archive")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	infos := make([]compactSegmentInfo, 0, len(segs))
	for _, s := range segs {
		path := filepath.Join(dir, s.ID+".md")
		if old, rerr := os.ReadFile(path); rerr != nil || string(old) != s.body {
			if err := atomicWriteFile(path, []byte(s.body), 0o600); err != nil {
				return "", fmt.Errorf("写入压缩素材失败: %w", err)
			}
		}
		infos = append(infos, compactSegmentInfo{
			ID: s.ID, Kind: s.Kind, Rel: s.Rel(),
			From: s.From, To: s.To, Tokens: s.Tokens, Lines: s.Lines, Head: s.Head,
		})
	}
	manifest := map[string]any{
		"generatedAt": time.Now().Format(time.RFC3339),
		"segments":    infos,
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(filepath.Join(dir, "segments.json"), data, 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// compactArchiveIndexMax 摘要尾部索引最多列几段。
// 索引的用途是「回查入口」而不是段清单:段多时只列最近若干段,其余靠目录与
// manifest(segments.json)找。取 20:足够覆盖大多数一次压缩的段数,又不让
// 摘要被路径行撑长。
const compactArchiveIndexMax = 20

// withArchiveIndex 把本次被压缩的段原文落 archive,并在摘要尾部附回查索引。
//
// 摘要正文承载不了全部细节(被省略的工具结果、长文件正文),而压缩会把原消息
// 从 messages 里删掉。索引给出绝对路径后,模型可以直接 read 取回原文
// (read 是只读工具,允许工作区外路径),压缩因此从「有损不可逆」变成「可回查」。
// 落盘失败不影响压缩本身,只是少一个回查入口。
func withArchiveIndex(convId, summary string, segs []compactSegment) string {
	if len(segs) == 0 || strings.TrimSpace(convId) == "" {
		return summary
	}
	root, err := compactRootDir(convId)
	if err != nil {
		return summary
	}
	dir, err := writeCompactArchive(root, segs)
	if err != nil {
		return summary
	}
	var b strings.Builder
	b.WriteString("[被压缩的原文存档]\n摘要省略的细节完整保存在下列文件里,需要精确原文时直接 read 这些路径:\n")
	limit := len(segs)
	if limit > compactArchiveIndexMax {
		limit = compactArchiveIndexMax
	}
	for _, s := range segs[:limit] {
		line := "- " + filepath.Join(dir, s.ID+".md")
		if s.Head != "" {
			line += " · " + s.Head
		}
		b.WriteString(line + "\n")
	}
	if len(segs) > limit {
		fmt.Fprintf(&b, "- …另有 %d 段,目录:%s\n", len(segs)-limit, dir)
	}
	return strings.TrimSpace(summary) + "\n\n" + strings.TrimRight(b.String(), "\n")
}

// newCompactSandbox 为一次压缩运行创建沙箱与运行目录,返回清理函数。
// 运行目录 runs/<runId>/{scratch,out} 用完即删;notes/ 与 archive/ 跨次保留。
func newCompactSandbox(root string) (*compact.Sandbox, func(), error) {
	runId := fmt.Sprintf("%d", time.Now().UnixNano())
	runDir := filepath.Join(root, "runs", runId)
	sb, err := compact.NewSandbox(
		filepath.Join(root, "archive"),
		filepath.Join(root, "notes"),
		runDir,
	)
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(runDir) }
	return sb, cleanup, nil
}

// clearCompactDir 删除对话的整个压缩工作区(archive / notes / runs)。
// 压缩素材是机制中间产物,随对话删除即可(用户确认不做额外保留策略)。
func clearCompactDir(convId string) {
	base, err := appDataDir()
	if err != nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(base, "compact", safeConvID(convId)))
}

// pruneCompactNotes 清理不再被任何当前段引用的笔记:
// 「能复用的中间内容才保留,不能复用则在压缩结束后移除」。
func pruneCompactNotes(root string, segs []compactSegment) {
	dir := filepath.Join(root, "notes")
	keep := make(map[string]bool, len(segs))
	for _, s := range segs {
		keep[s.ID+".md"] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || keep[e.Name()] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}
