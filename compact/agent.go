package compact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 压缩子 agent 的最小循环 =================
 *
 * 这是一个独立的 agent 循环,不复用 agent 包的 Engine:
 *   - Engine 的 Host 接口耦合了权限询问、表单、循环检测、用量埋点,压缩一次都用不上;
 *   - Engine 里 ContextPressure 等状态是包级全局的,并发压缩会互相覆盖;
 *   - 独立循环可以注入假 LLM 做表驱动测试。
 *
 * 吞吐靠两条替代「窗口」的机制:
 *   ① 读完即占位:一段原文被读到结尾后,下轮把这条 tool 结果换成一行占位,
 *     子 agent 的常驻占用于是只与「当前正在读的一段」有关,与历史总长无关;
 *   ② 阈值 checkpoint:沿用主 agent 的压缩阈值百分比,越过线就把更早的
 *     工具结果也占位化(兜底,正常流程靠 ① 就不会到这一步)。
 *
 * 没有轮数/token/墙钟硬上限(用户明确要求:压缩质量优先,不省 token);
 * 唯一的刹车是停滞检测与用户取消。
 */

const (
	// placeholderMinRunes 小于该字符数的工具结果不值得占位(占位本身也要占地方)。
	placeholderMinRunes = 800
	// defaultStallRounds 连续多少轮既没有新读完的段、也没有合格产物就判定停滞。
	defaultStallRounds = 5
	// chapterFileName 最终产物的文件名(相对 out/)。
	chapterFileName = "chapter.json"
)

// ToolCall 模型返回的一次工具调用。
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Response 一次模型调用的结果。
type Response struct {
	// Message 可直接追加进 messages 的 assistant 消息(含 tool_calls 数组),
	// 由适配层按上游返回原样构造,避免本包重复实现协议细节。
	Message map[string]any
	// ToolCalls 解析后的工具调用(执行用)。
	ToolCalls []ToolCall
	// PromptTokens/CompletionTokens 上游回报的实际用量(0 = 上游没报)。
	// 只用于过程日志里的「消耗了多少 token」,不影响任何编排逻辑。
	PromptTokens     int
	CompletionTokens int
}

// LLM 压缩子 agent 的模型调用接口(宿主注入:接哪个模型、带不带工具都在适配层)。
type LLM interface {
	Chat(ctx context.Context, system string, messages []map[string]any, tools []map[string]any, maxTokens int) (Response, error)
}

// Event 压缩过程中的进度事件(宿主据此渲染过程卡片与状态栏)。
//
// Kind 是事件类别,done/total 只对 "read" 有意义(已读段数 / 总段数),其余为 0。
// 宿主不必解析 Text——它是给人看的文案,结构化进度走 Done/Total。
type Event struct {
	Kind  string // "round" | "read" | "chapter" | "done" | "log"
	Text  string
	Done  int // 已完成的段数(仅 "read")
	Total int // 需要读的段总数(仅 "read";0 表示未知)
}

// Config 一次压缩运行的参数。
type Config struct {
	LLM      LLM
	Sandbox  *Sandbox
	Coverage *Coverage
	Tools    []*Tool
	// System 子 agent 的 system prompt(压缩任务说明,由宿主按档位渲染)。
	System string
	// Task 首条 user 消息(压缩目标:待压段清单、质量档位、产物格式)。
	Task string
	// MaxTokens 单次调用输出上限。
	MaxTokens int
	// CtxLimit 子 agent 调用模型的实际上下文窗口;ThresholdPct 是与主 agent
	// 同一个百分比设置(复用主 agent 的阈值口径)。
	CtxLimit     int
	ThresholdPct float64
	// ReadFiles 需要被读到结尾的 input 段(相对路径);用于停滞判定与覆盖校验。
	ReadFiles []string
	// Validate 产物校验(宿主实现:段覆盖、verbatim 引用抽查);返回 error 时会作为
	// 工具结果回填给子 agent 让它接着改。
	Validate func(chapterJSON string) error
	// OnEvent 进度回调(可选)。
	OnEvent func(Event)
	// StallRounds 停滞判定轮数(0 = 默认 5;**负数 = 关闭停滞判定**)。
	// 关闭后本循环只剩「用户取消」一个刹车,跑多久完全由模型与产物校验决定。
	StallRounds int
	// ModelName 仅用于过程日志展示(实际调哪个模型由 LLM 实现决定)。
	ModelName string
}

// Result 一次压缩运行的结果。
type Result struct {
	Chapter  string          // 通过校验的产物 JSON 原文
	Rounds   int             // 实际轮数
	Reads    []string        // 读到结尾的段(相对路径)
	Coverage map[string]bool // 全部覆盖标记
}

// ErrStalled 子 agent 长时间没有进展(既没有新读完的段,也没有合格产物)。
var ErrStalled = errors.New("压缩 agent 连续多轮没有进展")

// ErrAbort 产物校验发现「再怎么改也不可能通过」的原因(例如压缩素材已被清理)。
// 子 agent 拿到它必须立刻终止,而不是把错误回填、催促模型继续:那种情况下每一轮
// 都是白发请求,直到撞上上游窗口上限才结束。
var ErrAbort = errors.New("压缩无法继续")

// ErrNoChapter 子 agent 结束了但没有产出合格的 chapter.json。
var ErrNoChapter = errors.New("压缩 agent 未产出合格的 chapter.json")

// Run 执行压缩子 agent 循环,直到产出合格产物、停滞或取消。
func Run(ctx context.Context, cfg Config) (Result, error) {
	if cfg.LLM == nil || cfg.Sandbox == nil {
		return Result{}, errors.New("压缩运行缺少 LLM 或沙箱")
	}
	if cfg.Coverage == nil {
		cfg.Coverage = NewCoverage()
	}
	if cfg.Tools == nil {
		cfg.Tools = NewTools(cfg.Sandbox, cfg.Coverage)
	}
	stallLimit := cfg.StallRounds
	if stallLimit == 0 {
		stallLimit = defaultStallRounds
	}
	// 负数 = 关闭停滞判定(用户明确要求先把阈值拉到无穷大,看真实过程再决定是否保留)
	stallOff := stallLimit < 0
	schemas := Schemas(cfg.Tools)
	msgs := []map[string]any{{"role": "user", "content": cfg.Task}}
	res := Result{}
	var pendingPlaceholder []int // 上一轮读完、本轮要占位化的 tool 消息下标
	stall := 0
	prevCovered := 0
	threshold := 0
	if cfg.CtxLimit > 0 && cfg.ThresholdPct > 0 {
		threshold = int(float64(cfg.CtxLimit) * cfg.ThresholdPct / 100)
	}

	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		res.Rounds++
		// 每轮开始推一条进度:子 agent 一轮可能要几十秒(大段读取 + 长输出),
		// 宿主界面若只在「读完一段」时更新,用户会以为卡死了。
		emit(cfg, Event{Kind: "round", Text: fmt.Sprintf("第 %d 轮:正在分析并整理", res.Rounds),
			Done: prevCovered, Total: len(cfg.ReadFiles)})
		// 过程日志(给人看的一行一条):请求什么、模型回了什么、工具做了什么。
		// 这不是调试日志,是界面下半部分那份滚动列表的正文 —— 没有它用户只能看到
		// 「第 N 轮:正在分析并整理」这一句永远不动的文案(用户明确报过的黑箱)。
		emitLog(cfg, fmt.Sprintf("▸ 请求 #%d · %d 条消息 ≈ %s tokens · 模型 %s",
			res.Rounds, len(msgs)+1, humanTokens(EstimateMessagesTokens(msgs)), cfg.ModelName))
		// ① 读完即占位:上一轮读到结尾的原文移出上下文(模型已处理过,结论应写进 notes/)
		for _, i := range pendingPlaceholder {
			if i >= 0 && i < len(msgs) {
				msgs[i]["content"] = "[该段原文已移出上下文(你已读完);结论请写在 notes/ 里,后续按笔记工作]"
			}
		}
		pendingPlaceholder = nil
		// ② 阈值兜底:自己的占用越过与主 agent 同一个阈值线时,把更早的长结果也占位化
		if threshold > 0 {
			used := EstimateMessagesTokens(msgs) + estimateTextTokens(cfg.System) + EstimateMessagesTokens(schemas)
			if used > threshold {
				for i := range msgs {
					if used <= threshold {
						break
					}
					if r, _ := msgs[i]["role"].(string); r != "tool" {
						continue
					}
					c := contentString(msgs[i])
					if CountRunes(c) <= placeholderMinRunes || strings.HasPrefix(c, "[") {
						continue
					}
					used -= CountRunes(c) - 20
					msgs[i]["content"] = "[旧工具结果已清理(超出子 agent 阈值);需要时按原参数重新调用]"
				}
			}
		}

		resp, err := cfg.LLM.Chat(ctx, cfg.System, msgs, schemas, cfg.MaxTokens)
		if err != nil {
			emitLog(cfg, "✗ 模型调用失败:"+shortText(err.Error(), 200))
			return res, err
		}
		emitResponseLog(cfg, resp)
		if len(resp.ToolCalls) == 0 {
			// 模型不再调工具:它可能已经写好了产物
			chapter, cerr := tryFinish(cfg)
			if cerr == nil {
				res.Chapter = chapter
				res.Reads = coveredOf(cfg)
				res.Coverage = cfg.Coverage.Snapshot()
				emit(cfg, Event{Kind: "done", Text: fmt.Sprintf("压缩完成(%d 轮)", res.Rounds)})
				emitLog(cfg, fmt.Sprintf("✓ 产物校验通过,压缩完成(%d 轮)", res.Rounds))
				return res, nil
			}
			emitLog(cfg, "产物不合格,已催促继续:"+shortText(cerr.Error(), 160))
			/* 「无论如何都不可能通过」的失败(原文已被清理等)不能催:再催也只是
			 * 一轮又一轮白发请求,最后撞上上游窗口才结束。立刻把原因交回去。 */
			if errors.Is(cerr, ErrAbort) {
				emitLog(cfg, "✗ 压缩无法继续:"+shortText(cerr.Error(), 200))
				return res, cerr
			}
			// 没有产物:催一次,连续催到停滞上限就放弃
			if resp.Message != nil {
				msgs = append(msgs, resp.Message)
			} else if c := lastContent(resp); !isBlank(c) {
				msgs = append(msgs, map[string]any{"role": "assistant", "content": c})
			}
			msgs = append(msgs, map[string]any{"role": "user",
				"content": "还没有合格的 " + AreaOut + "/" + chapterFileName + "(" + cerr.Error() +
					")。请继续:先把还没读完的段读完并写 notes/,然后按要求的 JSON 结构写出产物文件。"})
			stall++
			if !stallOff && stall >= stallLimit {
				emitLog(cfg, fmt.Sprintf("✗ 连续 %d 轮没有新进展,按停滞判定结束", stall))
				return res, ErrStalled
			}
			continue
		}

		if resp.Message != nil {
			msgs = append(msgs, resp.Message)
		} else {
			msgs = append(msgs, map[string]any{"role": "assistant", "content": lastContent(resp)})
		}
		progress := false
		for _, tc := range resp.ToolCalls {
			// 每次工具调用都推一条「正在做什么」:一轮里可能连着读好几段,
			// 只在「读完一段」时更新的话中间十几秒界面毫无动静(=黑箱)
			if tc.Name == "read" {
				if p := readArgPath(tc.Arguments); p != "" {
					emit(cfg, Event{Kind: "read", Text: "正在读取 " + p,
						Done: prevCovered, Total: len(cfg.ReadFiles)})
				}
			}
			out, terr := executeTool(ctx, cfg, tc)
			if terr != nil {
				out = "错误: " + terr.Error()
			}
			// 工具结果也成一条日志:用户要能看见「它到底读到了什么、写成功了没有」
			emitLog(cfg, "→ "+tc.Name+" "+shortText(out, 180))
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": out})
			idx := len(msgs) - 1
			/* read 把某段读到结尾 → 该结果下一轮占位化(读完即占位)。
			 * 没读到结尾的结果绝不能占位:它尾部那句「…(还有 N 行;继续读请传 start_line=X)」
			 * 是模型唯一的分页线索,占位掉就等于骗它「这段已读完」——
			 * 大段从此永远读不完,而产物校验要求每个段都真的读到结尾。 */
			if tc.Name == "read" {
				// 读到一页就算进展(没读完也是推进;否则「读完即占位」关掉后
				// 大段的每一次翻页都会被停滞检测算作无进展)
				progress = true
				if !strings.Contains(out, readMoreHint) && CountRunes(out) > placeholderMinRunes {
					pendingPlaceholder = append(pendingPlaceholder, idx)
				}
			}
			// write 写出的就是产物 → 立即校验,不合格把错误回填让它改
			if tc.Name == "write" && isChapterWrite(tc.Arguments) {
				chapter, cerr := tryFinish(cfg)
				if cerr == nil {
					res.Chapter = chapter
					res.Reads = coveredOf(cfg)
					res.Coverage = cfg.Coverage.Snapshot()
					emit(cfg, Event{Kind: "done", Text: fmt.Sprintf("压缩完成(%d 轮)", res.Rounds)})
					emitLog(cfg, fmt.Sprintf("✓ 产物校验通过,压缩完成(%d 轮)", res.Rounds))
					return res, nil
				}
				// 「不可能通过」的失败(原文已被清理)立刻收口,别再让它改下去
				if errors.Is(cerr, ErrAbort) {
					emitLog(cfg, "✗ 压缩无法继续:"+shortText(cerr.Error(), 200))
					return res, cerr
				}
				emit(cfg, Event{Kind: "chapter", Text: "产物校验未通过,继续修订"})
			}
		}
		covered := len(coveredOf(cfg))
		if covered > prevCovered {
			progress = true
			prevCovered = covered
			emit(cfg, Event{Kind: "read", Text: fmt.Sprintf("已读完 %d/%d 段", covered, len(cfg.ReadFiles)),
				Done: covered, Total: len(cfg.ReadFiles)})
		}
		if progress {
			stall = 0
		} else {
			stall++
		}
		if !stallOff && stall >= stallLimit {
			emitLog(cfg, fmt.Sprintf("✗ 连续 %d 轮没有新进展,按停滞判定结束", stall))
			return res, ErrStalled
		}
	}
}

// emitLog 推一条过程日志(界面下半部分的滚动列表)。
func emitLog(cfg Config, text string) {
	emit(cfg, Event{Kind: "log", Text: text})
}

// emitResponseLog 把一次模型返回摘成日志:有正文写正文摘要,有工具调用写调用清单。
// 明细只留「看起来在干什么」的粒度(路径/命令/参数),不贴整段原文。
func emitResponseLog(cfg Config, resp Response) {
	var calls []string
	for _, tc := range resp.ToolCalls {
		calls = append(calls, tc.Name+"("+shortText(tc.Arguments, 120)+")")
	}
	content := shortText(lastContent(resp), 200)
	var line string
	switch {
	case len(calls) > 0 && content != "":
		line = "◂ 输出:" + content + " | 调用:" + strings.Join(calls, " ")
	case len(calls) > 0:
		line = "◂ 调用:" + strings.Join(calls, " ")
	case content != "":
		line = "◂ 输出:" + content
	default:
		line = "◂ 空返回(没有正文也没有工具调用)"
	}
	// 实际用量拼在末尾(正文已按字数截断,不会把它挤掉):
	// 用户明确要求过程日志里能看到「这次请求消耗了多少 token」
	if resp.PromptTokens > 0 || resp.CompletionTokens > 0 {
		line += fmt.Sprintf(" · 用量 in %s / out %s tokens",
			humanTokens(resp.PromptTokens), humanTokens(resp.CompletionTokens))
	}
	emitLog(cfg, line)
}

// shortText 压缩空白并把过长文本截断(日志一行一句,不能带换行)。
func shortText(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// humanTokens 把 token 数写成 12.3k 这种形式(日志用)。
func humanTokens(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	if n < 1000000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%.2fM", float64(n)/1000000)
}

// executeTool 执行一个工具调用;write out/chapter.json 在校验失败时把错误并入结果,
// 让子 agent 在同一轮就看到问题(而不是等它自己再读一遍产物)。
func executeTool(ctx context.Context, cfg Config, tc ToolCall) (string, error) {
	t := Find(cfg.Tools, tc.Name)
	if t == nil {
		return "", fmt.Errorf("未知工具 %q(可用: ls/read/grep/write/edit)", tc.Name)
	}
	args := json.RawMessage(tc.Arguments)
	if isBlank(tc.Arguments) {
		args = json.RawMessage("{}")
	}
	out, err := t.Handler(ctx, args)
	if err != nil {
		return "", err
	}
	if tc.Name == "write" && isChapterWrite(tc.Arguments) && cfg.Validate != nil {
		chapter, cerr := readChapter(cfg.Sandbox)
		if cerr == nil {
			if verr := cfg.Validate(chapter); verr != nil {
				return out + "\n产物校验未通过: " + verr.Error() +
					"\n请按提示修改后重新写入 out/" + chapterFileName, nil
			}
		}
	}
	return out, nil
}

// readArgPath 取 read 调用的目标路径(进度文案用;解析不出来返回空串)。
func readArgPath(argJSON string) string {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argJSON), &p); err != nil {
		return ""
	}
	return strings.TrimSpace(p.Path)
}

// isChapterWrite 判断这次 write 是否在写产物文件。
func isChapterWrite(argJSON string) bool {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(argJSON), &p); err != nil {
		return false
	}
	norm := strings.ReplaceAll(strings.TrimSpace(p.Path), "\\", "/")
	return strings.HasSuffix(norm, AreaOut+"/"+chapterFileName)
}

// tryFinish 尝试收官:产物存在且通过校验才算完成。
func tryFinish(cfg Config) (string, error) {
	chapter, err := readChapter(cfg.Sandbox)
	if err != nil {
		return "", err
	}
	if cfg.Validate != nil {
		if verr := cfg.Validate(chapter); verr != nil {
			return "", verr
		}
	}
	return chapter, nil
}

// readChapter 读取并校验产物文件;返回产物 JSON 原文。
func readChapter(sb *Sandbox) (string, error) {
	full, err := sb.Resolve(AreaOut+"/"+chapterFileName, false)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("尚未写出产物(需要 write 到 out/%s)", chapterFileName)
	}
	if isBlank(string(data)) {
		return "", errors.New("产物文件是空的")
	}
	return string(data), nil
}

// coveredOf 返回已读到结尾的段(保持 ReadFiles 顺序)。
func coveredOf(cfg Config) []string {
	if cfg.Coverage == nil {
		return nil
	}
	done := cfg.Coverage.Snapshot()
	var out []string
	for _, p := range cfg.ReadFiles {
		if done[p] {
			out = append(out, p)
		}
	}
	return out
}

// lastContent 取响应正文(适配层没给 Message 时的兜底)。
func lastContent(resp Response) string {
	if resp.Message != nil {
		return contentString(resp.Message)
	}
	return ""
}

// emit 推送进度事件(未配置回调时为空操作)。
func emit(cfg Config, ev Event) {
	if cfg.OnEvent != nil {
		cfg.OnEvent(ev)
	}
}

// OutPath 返回产物文件的绝对路径(宿主写提示词时用)。
func (s *Sandbox) OutPath() string {
	return filepath.Join(s.Root(AreaOut), chapterFileName)
}
