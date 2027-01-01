package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// 每次请求独占，清单与工具证据不随主上下文压缩。
type verification struct {
	cfg                      Config
	parent                   *Engine
	persist                  func([]byte) error
	workspace                string
	refs                     []fileRef
	lastChecks               []checkResult
	roundLimit               int
	delivering               bool
	released                 bool
	req                      StreamRequest
	fallback, visual         bool
	failures                 []string
	host                     Host
	system, base, key, model string
	guidance, criteria       []string
	evidence                 []string
	evidenceSeq, expired     int
	previous                 map[int]bool
	regressed                []int
	validReview              bool
	reviews, tokens          int
}

func validCriterion(item string) bool {
	kind, text, _ := strings.Cut(item, "：")
	return (kind == "答复" || kind == "实证" || kind == "视觉") && strings.TrimSpace(text) != ""
}

// reviewFormatError 表示验收模型的输出不合本阶段协议（JSON 结构、覆盖或编号不符）。
// 它只让本轮验收作废：交回主 Agent 继续或由轮次上限放行收尾，绝不终止用户的请求。
type reviewFormatError struct{ msg string }

func (e *reviewFormatError) Error() string { return e.msg }

func reviewFormat(msg string) error { return &reviewFormatError{msg: msg} }

// reviewInvalid 是验收输出无效时交回主 Agent 的反馈。
func reviewInvalid(detail string) string {
	return "本轮验收输出无效（" + detail + "），未取得验收结论。请按原要求自检是否全部完成，再给出完整答复。"
}

// 仅从本地历史恢复需求和回归基准，不导入任何通过凭据。
func (v *verification) resume(raw string) (string, error) {
	var cp struct {
		Request                     string
		Guidance, Criteria          []string
		Checks                      []checkResult
		Round, Tokens, Seq, Expired int
		Released                    bool
	}
	if raw != "" && json.Unmarshal([]byte(raw), &cp) != nil {
		return "", fmt.Errorf("无法恢复 Loop：检查点损坏")
	}
	v.req.Prompt = cp.Request
	if v.req.Prompt == "" {
		v.req.Prompt = v.req.LoopOriginal
	}
	v.guidance = cp.Guidance
	if len(v.req.LoopGuides) > len(cp.Guidance) {
		v.guidance = v.req.LoopGuides
		cp.Criteria = nil
	}
	note := "[Loop 中断恢复：交付项等待重新放行，先检查当前成果，重新收集证据，不重复已成功的发布等外部操作]\n" + v.req.Prompt + "\n" + strings.Join(v.guidance, "\n")
	v.reviews, v.tokens, v.evidenceSeq, v.expired = cp.Round, cp.Tokens, cp.Seq, cp.Expired
	v.released = cp.Released
	if len(cp.Criteria) == 0 {
		return note, nil
	}
	for i, c := range cp.Criteria {
		if !validCriterion(c) {
			return "", fmt.Errorf("无法恢复 Loop：清单格式错误")
		}
		note += fmt.Sprintf("\nR%d · %s", i+1, c)
	}
	v.lastChecks = cp.Checks
	v.criteria = cp.Criteria
	v.previous = map[int]bool{}

	for _, c := range cp.Checks {
		if c.Status == "PASS" {
			v.previous[c.ID] = true
		} else {
			note += fmt.Sprintf("\n上次未通过 R%d：%s", c.ID, c.Detail)
		}
	}
	return note, nil
}

type checkResult struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
	Source string `json:"source"`
	Detail string `json:"detail"`
}

func loopExcerpt(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n/2]) + "…[截断]…" + string(r[len(r)-n/2:])
}

func (v *verification) record(name, args, result string, err error) {
	if err != nil {
		v.failures = append(v.failures, name+" "+loopExcerpt(args, 500)+" → "+loopExcerpt(err.Error()+" "+result, 1000))
		if len(v.failures) > 4 {
			v.failures = v.failures[1:]
		}
		return
	}
	v.evidenceSeq++
	v.refs = append(v.refs, v.fileRef(name, []byte(args)))
	v.evidence = append(v.evidence, name+" "+loopExcerpt(args, 500)+" → "+loopExcerpt(result, 1500))
	if len(v.evidence) > 16 {
		v.evidence = v.evidence[1:]
		v.refs = v.refs[1:]
	}
}

func (v *verification) check(ctx context.Context, answer string, total *Usage) (feedback string, err error) {
	plan := len(v.criteria) == 0
	phase, title := "plan", "Loop · 整理验收清单"
	round := v.reviews
	if !plan {
		// 轮次用尽只放行主 Agent 收尾（见 loop_verify 提示词），不能把整个请求打成错误终态。
		if v.reviews >= v.maxRounds() {
			v.released = true
			_ = v.save()
			return "", nil
		}
		round++
		phase = "review"
		title = fmt.Sprintf("Loop · 第 %d 次验收", round)
	}
	title += " · " + v.model
	if v.fallback {
		title += "（图片输入，跟随对话模型）"
	}
	ev := StreamEvent{Kind: "tool_begin", ConvId: v.req.ConvId, RequestId: v.req.RequestId, CallId: fmt.Sprintf("loop-%d-%d-%s", len(v.guidance), round, phase), Tool: "loop_verify", ToolLabel: title, Args: "{}"}
	v.host.Emit(ev)
	var snapshot []checkResult
	before := v.tokens
	defer func() {
		ev.Kind = "tool_result"
		if snapshot != nil {
			v.lastChecks = snapshot
		}
		if saveErr := v.save(); saveErr != nil {
			ev.Result += "检查点保存失败：" + saveErr.Error() + "\n"
		}
		if len(v.criteria) > 0 && (plan || snapshot != nil) {
			payload, _ := json.Marshal(map[string]any{"limit": v.maxRounds(), "request": v.req.Prompt, "guidance": v.guidance, "tokens": v.tokens, "seq": v.evidenceSeq, "criteria": v.criteria, "checks": snapshot, "regressed": v.regressed, "expired": v.expired, "round": v.reviews, "released": v.released})
			ev.LoopReport = string(payload)
		}
		ev.Result += fmt.Sprintf("\n本阶段 %d tokens · Loop 合计 %d tokens", v.tokens-before, v.tokens)
		if err != nil {
			ev.Error = err.Error()
		}
		v.host.Emit(ev)
	}()
	if v.system == "" {
		return "", fmt.Errorf("缺少验收提示词")
	}
	sources := map[string]string{"answer": answer}
	for i, s := range v.evidence {
		sources[fmt.Sprintf("E%d", v.refs[i].id)] = s
	}
	history := v.req.History
	if len(history) > 6 {
		history = history[len(history)-6:]
	}
	var recent []string
	for _, h := range history {
		if h.Role == "user" || h.Role == "assistant" {
			recent = append(recent, h.Role+": "+loopExcerpt(h.Content, 1200))
		}
	}
	data, _ := json.Marshal(map[string]any{"deliveryReleased": v.delivering, "phase": phase, "request": v.req.Prompt, "recent": recent, "guidance": v.guidance, "criteria": v.criteria, "sources": sources, "failedAttempts": v.failures})
	raw, err := v.runSession(ctx, ev.CallId, string(data), sources, total)
	if err != nil {
		return "", err
	}
	// 收到完整回复才计入验收轮次。断流或取消时，阶段内保存的检查点也不能
	// 提前扣掉这一轮，否则快速档点「继续」会直接跳过未完成的复核。
	v.reviews = round
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```json"), "```"))
	if plan {
		var list []string
		bad := json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0
		for i := 0; !bad && i < len(list); i++ {
			bad = !validCriterion(list[i])
		}
		if bad {
			// 没有清单就无法验收：放行主 Agent 自行收尾，不把请求打成错误终态。
			v.released = true
			ev.Result += "验收清单输出无效，已放行主 Agent 收尾\n"
			return "", nil
		}
		for i, item := range list {
			ev.Result += fmt.Sprintf("R%d · %s\n", i+1, item)
		}
		v.criteria = list
		v.delivering = false
		v.released = false
		v.previous = nil
		v.regressed = nil
		return ev.Result, nil
	}
	var results []checkResult
	if json.Unmarshal([]byte(raw), &results) != nil {
		return reviewInvalid("验收结果格式无效"), nil
	}
	var report string
	feedback, report, err = v.decide(results, sources)
	ev.Result = report + ev.Result
	if v.validReview {
		snapshot = results
	}
	var formatErr *reviewFormatError
	if errors.As(err, &formatErr) {
		return reviewInvalid(formatErr.msg), nil
	}
	return feedback, err
}

func (v *verification) decide(results []checkResult, sources map[string]string) (string, string, error) {
	v.validReview = false
	if len(results) == 0 || len(results) != len(v.criteria) {
		return "", "", reviewFormat("验收清单覆盖不完整")
	}
	seen := map[int]bool{}
	passed := 0
	report, issues := "", ""
	blocked := false
	current := map[int]bool{}
	pending, ready := false, true
	var delivery, repairs string
	var regressed []int
	for i, r := range results {
		if r.ID < 1 || r.ID > len(v.criteria) || seen[r.ID] || strings.TrimSpace(r.Detail) == "" {
			return "", "", reviewFormat("验收项编号重复、越界或缺少依据")
		}
		seen[r.ID] = true
		final := strings.HasPrefix(v.criteria[r.ID-1], "实证：交付：")
		if r.Status == "PASS" && r.Source == "answer" && strings.HasPrefix(v.criteria[r.ID-1], "实证：") {
			r.Status = "UNVERIFIED"
			r.Detail = "需要实际文件或执行记录，不能仅凭答复通过。"
			results[i] = r
		}
		if r.Status == "PASS" && strings.HasPrefix(v.criteria[r.ID-1], "视觉：") && !strings.HasPrefix(r.Source, "I") {
			r.Status = "UNVERIFIED"
			r.Detail = "视觉项必须由验收模型直接查看成果图片并引用 I 编号。"
			results[i] = r
			if !v.visual {
				return "", "", fmt.Errorf("视觉验收需要配置支持图片输入的验收模型")
			}
		}
		// 引用不存在或已失效的来源（包括 F 编号）是验收模型的引用错误：只把该条改判
		// UNVERIFIED 交回主 Agent 重验，不能因此终止用户的整个请求。
		if r.Status == "PASS" && strings.TrimSpace(sources[r.Source]) == "" {
			r.Status = "UNVERIFIED"
			r.Detail = fmt.Sprintf("引用的来源 %q 无效或已失效，PASS 必须引用仍有效的 answer/E/V/I 编号。", r.Source)
			results[i] = r
		}
		prefix := ""
		if v.previous[r.ID] && r.Status != "PASS" {
			regressed = append(regressed, r.ID)
			prefix = "【回归】"
		}
		line := fmt.Sprintf("%sR%d %s · %s：%s [%s]\n", prefix, r.ID, r.Status, v.criteria[r.ID-1], r.Detail, r.Source)
		report += line
		switch r.Status {
		case "PASS":
			current[r.ID] = true
			passed++
		case "BLOCKED", "FAIL", "UNVERIFIED":
			if final {
				pending = true
				delivery += line
			} else {
				ready = false
				repairs += line
			}
			blocked = blocked || (r.Status == "BLOCKED" && (!final || v.delivering))
			issues += line
		default:
			return "", report, reviewFormat("未知验收状态")
		}
	}
	v.validReview = true
	v.previous = current
	v.regressed = regressed
	report = fmt.Sprintf("通过 %d/%d\n", passed, len(results)) + report
	if issues == "" {
		return "", report, nil
	}
	if blocked {
		return "", report, fmt.Errorf("需要用户介入：%s", issues)
	}
	if pending && ready && !v.delivering {
		v.delivering = true
		return "交付放行：仅执行原要求中尚未完成的交付项，先检查实际状态，勿重复操作。\n" + delivery, report + "\n进入交付阶段", nil
	}
	if !ready && pending {
		v.delivering = false
		issues = "暂缓交付，仅修复以下问题：\n" + repairs
	}
	// 轮次只决定还要不要再检查，不限制验收模型的 token 用量。
	return issues, report, nil
}

// 不猜测命令和外部工具的写入范围；失败也可能已部分写入。
func (v *verification) invalidate() {
	v.expired += len(v.evidence)
	v.evidence = nil
	v.refs = nil
	v.failures = nil
}

func (v *verification) maxRounds() int {
	if v.roundLimit <= 0 {
		return 1
	}
	return min(v.roundLimit, 5)
}
