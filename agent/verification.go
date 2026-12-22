package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// 每次请求独占，清单与工具证据不随主上下文压缩。
type verification struct {
	req                               StreamRequest
	fallback                          bool
	failures                          []string
	host                              Host
	system, base, key, model, project string
	guidance, criteria                []string
	evidence                          []string
	reviews, best, stale, tokens      int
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
	v.evidence = append(v.evidence, name+" "+loopExcerpt(args, 500)+" → "+loopExcerpt(result, 1500))
	if len(v.evidence) > 16 {
		v.evidence = v.evidence[1:]
	}
}

func (v *verification) check(ctx context.Context, answer string, tools []map[string]any, total *Usage) (feedback string, err error) {
	plan := len(v.criteria) == 0
	phase, title := "plan", "Loop · 整理验收清单"
	if !plan {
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
	before := v.tokens
	defer func() {
		ev.Kind = "tool_result"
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
		sources[fmt.Sprintf("E%d", i+1)] = s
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
	data, _ := json.Marshal(map[string]any{"phase": phase, "request": v.req.Prompt, "recent": recent, "guidance": v.guidance, "criteria": v.criteria, "sources": sources, "failedAttempts": v.failures, "project": v.project})
	messages := BuildAgentMessagesWithImages(nil, "", 0, string(data), v.req.VisionImages)
	var schemas []map[string]any
	allowed := map[string]bool{}
	if !plan {
		for _, schema := range tools {
			fn, _ := schema["function"].(map[string]any)
			name, _ := fn["name"].(string)
			if name == "ls" || name == "read" || name == "grep" {
				schemas = append(schemas, schema)
				allowed[name] = true
			}
		}
	}
	// 每次复核都使用独立消息序列，绝不递归启动主工具循环。
	reads := 0
	for step := 0; step < 9; step++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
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
				result, readErr := v.host.ExecuteTool(ctx, name, args)
				result = loopExcerpt(result, 5000)
				if readErr != nil {
					result = "读取失败: " + readErr.Error()
				} else {
					id := fmt.Sprintf("V%d", reads)
					sources[id] = result
					result = id + ": " + result
				}
				messages = append(messages, map[string]any{"role": "tool", "tool_call_id": tc.ID, "content": result})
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
				if (!strings.HasPrefix(item, "实证：") && !strings.HasPrefix(item, "答复：")) || strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(item, "实证："), "答复：")) == "" {
					return "", fmt.Errorf("验收项缺少验证类型或内容")
				}
				ev.Result += fmt.Sprintf("R%d · %s\n", i+1, item)
			}
			v.criteria = list
			v.stale = 0
			v.best = -1
			return ev.Result, nil
		}
		var results []checkResult
		if json.Unmarshal([]byte(raw), &results) != nil {
			return "", fmt.Errorf("验收结果格式无效")
		}
		feedback, ev.Result, err = v.decide(results, sources)
		return feedback, err
	}
	return "", fmt.Errorf("验收超过只读检查轮数")
}

func (v *verification) decide(results []checkResult, sources map[string]string) (string, string, error) {
	if len(results) == 0 || len(results) != len(v.criteria) {
		return "", "", fmt.Errorf("验收清单覆盖不完整")
	}
	seen := map[int]bool{}
	passed := 0
	report, issues := "", ""
	blocked := false
	for _, r := range results {
		if r.ID < 1 || r.ID > len(v.criteria) || seen[r.ID] || strings.TrimSpace(r.Detail) == "" {
			return "", "", fmt.Errorf("验收项编号重复、越界或缺少依据")
		}
		seen[r.ID] = true
		line := fmt.Sprintf("R%d %s · %s：%s [%s]\n", r.ID, r.Status, v.criteria[r.ID-1], r.Detail, r.Source)
		report += line
		switch r.Status {
		case "PASS":
			if r.Source == "answer" && strings.HasPrefix(v.criteria[r.ID-1], "实证：") {
				issues += fmt.Sprintf("R%d %s 需要实际文件或执行记录，不能仅凭答复通过。\n", r.ID, v.criteria[r.ID-1])
				report = strings.TrimSuffix(report, line) + strings.Replace(line, " PASS ", " UNVERIFIED ", 1)
				continue
			}
			if strings.TrimSpace(sources[r.Source]) == "" {
				return "", report, fmt.Errorf("验收项 R%d 缺少有效证据来源", r.ID)
			}
			passed++
		case "BLOCKED", "FAIL", "UNVERIFIED":
			blocked = blocked || r.Status == "BLOCKED"
			issues += line
		default:
			return "", report, fmt.Errorf("未知验收状态")
		}
	}
	report = fmt.Sprintf("通过 %d/%d\n", passed, len(results)) + report
	if issues == "" {
		return "", report, nil
	}
	if passed > v.best {
		v.best = passed
		v.stale = 0
	} else {
		v.stale++
	}
	if blocked {
		return "", report, fmt.Errorf("需要用户介入：%s", issues)
	}
	if v.stale >= 3 || v.reviews >= 12 {
		return "", report, fmt.Errorf("通过项数连续未增加或达到 12 次验收上限：%s", issues)
	}
	if v.stale >= 2 {
		issues += "请更换解决方案。"
	}
	return issues, report, nil
}
