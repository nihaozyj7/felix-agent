package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 每次请求独占，清单与工具证据不随主上下文压缩。
type verification struct {
	capture                           func(string) (VisionImage, error)
	persist                           func([]byte) error
	window, workspace                 string
	refs                              []fileRef
	lastChecks                        []checkResult
	roundLimit, stallLimit, budget    int
	delivering                        bool
	metrics                           map[int]failureMetric
	req                               StreamRequest
	fallback, visual                  bool
	failures                          []string
	host                              Host
	system, base, key, model, project string
	guidance, criteria                []string
	evidence                          []string
	evidenceSeq, expired              int
	previous                          map[int]bool
	regressed                         []int
	validReview                       bool
	reviews, best, stale, tokens      int
}

func validCriterion(item string) bool {
	kind, text, _ := strings.Cut(item, "：")
	return (kind == "答复" || kind == "实证" || kind == "视觉") && strings.TrimSpace(text) != ""
}

// 仅从本地历史恢复需求和回归基准，不导入任何通过凭据。
func (v *verification) resume(raw string) (string, error) {
	var cp struct {
		Request                     string
		Guidance, Criteria          []string
		Checks                      []checkResult
		Round, Tokens, Seq, Expired int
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
	v.best = -1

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

func (v *verification) check(ctx context.Context, answer string, tools []map[string]any, total *Usage) (feedback string, err error) {
	plan := len(v.criteria) == 0
	phase, title := "plan", "Loop · 整理验收清单"
	if !plan {
		if v.reviews >= v.maxRounds() {
			return "", fmt.Errorf("已达 %d 次验收上限，请调整设置后继续", v.maxRounds())
		}
		v.reviews++
		phase = "review"
		title = fmt.Sprintf("Loop · 第 %d 次验收", v.reviews)
	}
	title += " · " + v.model
	if v.fallback {
		title += "（图片输入，跟随对话模型）"
	}
	ev := StreamEvent{Kind: "tool_begin", ConvId: v.req.ConvId, RequestId: v.req.RequestId, CallId: fmt.Sprintf("loop-%d-%d-%s", len(v.guidance), v.reviews, phase), Tool: "loop_verify", ToolLabel: title, Args: "{}"}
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
			payload, _ := json.Marshal(map[string]any{"limit": v.maxRounds(), "budget": v.budget, "request": v.req.Prompt, "guidance": v.guidance, "tokens": v.tokens, "seq": v.evidenceSeq, "criteria": v.criteria, "checks": snapshot, "regressed": v.regressed, "expired": v.expired, "round": v.reviews})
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
	data, _ := json.Marshal(map[string]any{"deliveryReleased": v.delivering, "phase": phase, "request": v.req.Prompt, "recent": recent, "guidance": v.guidance, "criteria": v.criteria, "sources": sources, "failedAttempts": v.failures, "project": v.project})
	messages := BuildAgentMessagesWithImages(nil, "", 0, string(data), v.req.VisionImages)
	var schemas []map[string]any
	allowed := map[string]bool{}
	if !plan {
		for _, schema := range tools {
			fn, _ := schema["function"].(map[string]any)
			name, _ := fn["name"].(string)
			if (v.visual && name == "view_image") || name == "ls" || name == "read" || name == "grep" {
				schemas = append(schemas, schema)
				allowed[name] = true
			}
		}
	}
	// 每次复核都使用独立消息序列，绝不递归启动主工具循环。
	reads := 0
	imageCount := 0
	if !plan && v.visual && v.window != "" && allowed["view_image"] {
		for _, item := range v.criteria {
			if strings.HasPrefix(item, "视觉：") {
				if v.capture != nil {
					img, e := v.capture(v.window)
					if e != nil {
						ev.Result += "自动截图失败：" + e.Error() + "\n"
					} else {
						img.Name = "I1 · 已授权窗口自动截图 · " + img.Name
						next := append(messages, mediaAttachMessage([]VisionImage{img}))
						if PayloadBytes(next) <= maxRequestPayloadBytes {
							messages = next
							imageCount = 1
							sources["I1"] = img.Name
							ev.Result += img.Name + "\n"
						}
					}
				}
				break
			}
		}
	}
	ctx = context.WithValue(ctx, VisionCapableKey, v.visual)
	for step := 0; step < 9; step++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if v.budget > 0 && v.tokens >= v.budget {
			return "", fmt.Errorf("已达验收预算 %d tokens，请调整设置后继续", v.budget)
		}
		resp, e := StreamLLM(ctx, v.host.HTTPClient(), v.base, v.key, v.model, v.system, messages, schemas, v.req.Thinking, v.req.MaxOutputTokens, step, 0, StreamIdleTime, nil, nil, nil, nil, nil)
		if e != nil {
			return "", e
		}
		u := resp.Usage
		v.host.Emit(StreamEvent{Kind: "usage", Tool: "loop_verify", ConvId: v.req.ConvId, RequestId: v.req.RequestId, Usage: &u})
		if !resp.StreamDone && resp.FinishReason == "" {
			return "", fmt.Errorf("验收响应中断")
		}
		v.tokens += u.PromptTokens + u.CompletionTokens
		_ = v.save()
		total.PromptTokens += u.PromptTokens
		total.CompletionTokens += u.CompletionTokens
		total.CacheHitTokens += u.CacheHitTokens
		total.CacheMissTokens += u.CacheMissTokens
		total.ReasoningTokens += u.ReasoningTokens
		if resp.FinishReason == "length" {
			return "", fmt.Errorf("验收输出被截断")
		}
		if len(resp.ToolCalls) > 0 {
			msg := map[string]any{"role": "assistant", "content": resp.Content, "tool_calls": resp.ToolCalls}
			if resp.Reasoning != "" {
				msg["reasoning_content"] = resp.Reasoning
			}
			messages = append(messages, msg)
			var images []VisionImage
			for _, tc := range resp.ToolCalls {
				name := tc.Function.Name
				args := json.RawMessage(tc.Function.Arguments)
				if !allowed[name] || reads >= 24 {
					return "", fmt.Errorf("验收工具不允许或超过读取上限: %s", name)
				}
				tool, ok := v.host.FindTool(name)
				if !ok || !tool.IsReadOnly(args) {
					return "", fmt.Errorf("验收仅允许只读工具")
				}
				reads++
				start := len(images)
				if name == "view_image" && imageCount >= MaxAttachedImages {
					return "", fmt.Errorf("本次视觉验收最多检查 %d 张图", MaxAttachedImages)
				}
				result, readErr := v.host.ExecuteTool(context.WithValue(ctx, AttachImagesKey, &images), name, args)
				if name == "view_image" && readErr == nil && (len(images) != start+1 || images[start].DataURI == "") {
					readErr = fmt.Errorf("未获得单张有效图片")
				}
				if readErr != nil {
					images = images[:start]
				}
				result = loopExcerpt(result, 5000)
				if readErr != nil {
					result = "读取失败: " + readErr.Error()
				} else {
					id := fmt.Sprintf("V%d", reads)
					if name == "view_image" {
						imageCount++
						id = fmt.Sprintf("I%d", imageCount)
						images[start].Name = id + " · " + images[start].Name
						ev.Result += loopExcerpt(images[start].Name, 240) + "\n"
					}
					sources[id] = result
					result = id + ": " + result
				}
				messages = append(messages, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": result})
			}
			if len(images) > 0 {
				messages = append(messages, mediaAttachMessage(images))
				if PayloadBytes(messages) > maxRequestPayloadBytes {
					return "", fmt.Errorf("验收图片超出请求预算，请缩小截图")
				}
			}
			continue
		}
		raw := strings.TrimSpace(resp.Content)
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```json"), "```"))
		if plan {
			var list []string
			if json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0 {
				return "", fmt.Errorf("验收清单格式无效")
			}
			for i, item := range list {
				if !validCriterion(item) {
					return "", fmt.Errorf("验收项缺少验证类型或内容")
				}
				ev.Result += fmt.Sprintf("R%d · %s\n", i+1, item)
			}
			v.criteria = list
			v.metrics = nil
			v.delivering = false
			v.previous = nil
			v.regressed = nil
			v.stale = 0
			v.best = -1
			if v.budget > 0 && v.tokens >= v.budget {
				return "", fmt.Errorf("已达验收预算 %d tokens，请调整设置后继续", v.budget)
			}
			return ev.Result, nil
		}
		var results []checkResult
		if json.Unmarshal([]byte(raw), &results) != nil {
			return "", fmt.Errorf("验收结果格式无效")
		}
		var report string
		feedback, report, err = v.decide(results, sources)
		ev.Result = report + ev.Result
		if v.validReview {
			snapshot = results
		}
		return feedback, err
	}
	return "", fmt.Errorf("验收超过只读检查轮数")
}

func (v *verification) decide(results []checkResult, sources map[string]string) (string, string, error) {
	v.validReview = false
	if len(results) == 0 || len(results) != len(v.criteria) {
		return "", "", fmt.Errorf("验收清单覆盖不完整")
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
			return "", "", fmt.Errorf("验收项编号重复、越界或缺少依据")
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
			if strings.HasPrefix(r.Source, "F") || strings.TrimSpace(sources[r.Source]) == "" {
				return "", report, fmt.Errorf("验收项 R%d 缺少有效证据来源", r.ID)
			}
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
			return "", report, fmt.Errorf("未知验收状态")
		}
	}
	v.validReview = true
	v.previous = current
	v.regressed = regressed
	report = fmt.Sprintf("通过 %d/%d\n", passed, len(results)) + report
	if issues == "" {
		return "", report, nil
	}
	progress := v.measure(results, sources)
	if passed > v.best || (progress && passed == v.best && len(regressed) == 0) {
		v.best = passed
		v.stale = 0
	} else {
		v.stale++
	}
	if blocked {
		return "", report, fmt.Errorf("需要用户介入：%s", issues)
	}
	if v.budget > 0 && v.tokens >= v.budget {
		return "", report, fmt.Errorf("已达验收预算 %d tokens：%s", v.budget, issues)
	}
	if v.reviews >= v.maxRounds() {
		return "", report, fmt.Errorf("达到 %d 次验收上限：%s", v.maxRounds(), issues)
	}
	if pending && ready && !v.delivering {
		v.delivering = true
		v.stale = 0
		return "交付放行：仅执行原要求中尚未完成的交付项，先检查实际状态，勿重复操作。\n" + delivery, report + "\n进入交付阶段", nil
	}
	if !ready {
		v.delivering = false
		if pending {
			issues = "暂缓交付，仅修复以下问题：\n" + repairs
		}
	}
	limit := v.stallLimit
	if limit <= 0 {
		limit = 3
	}
	limit = min(limit, 30)
	if v.stale >= limit {
		return "", report, fmt.Errorf("连续 %d 次无可核实进展：%s", limit, issues)
	}
	if v.stale >= limit-1 && v.stale > 0 {
		issues += "请更换解决方案。"
	}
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
		return 12
	}
	return min(v.roundLimit, 100)
}

type failureMetric struct {
	command, unit string
	count         int
}

var failureCount = regexp.MustCompile(`(?i)\b([0-9]+)\s+(errors?|failed)\b`)

// 只比较同一项、同一命令、同类计数的历史最低值，往复波动不算进展。
func (v *verification) measure(results []checkResult, sources map[string]string) bool {
	if v.metrics == nil {
		v.metrics = map[int]failureMetric{}
	}
	improved := false
	for _, r := range results {
		if r.Status != "FAIL" || !(strings.HasPrefix(r.Source, "E") || strings.HasPrefix(r.Source, "F")) {
			continue
		}
		record := sources[r.Source]
		if strings.HasPrefix(r.Source, "F") {
			idx, err := strconv.Atoi(r.Source[1:])
			if err != nil || idx < 1 || idx > len(v.failures) {
				continue
			}
			record = v.failures[idx-1]
		}
		command, out, ok := strings.Cut(record, " → ")
		if !ok || strings.Contains(command, "…[截断]") {
			continue
		}
		matches := failureCount.FindAllStringSubmatch(out, 2)
		if len(matches) != 1 {
			continue
		}
		n, err := strconv.Atoi(matches[0][1])
		if err != nil || n <= 0 {
			continue
		}
		unit := strings.TrimSuffix(strings.ToLower(matches[0][2]), "s")
		old, known := v.metrics[r.ID]
		if known && (command != old.command || unit != old.unit || n >= old.count) {
			continue
		}
		improved = improved || known
		v.metrics[r.ID] = failureMetric{command, unit, n}
	}
	return improved
}
