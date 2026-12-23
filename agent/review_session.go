package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// 每次整理清单/复核借用完整引擎，但不共用主请求的取消表、引导队列或消息序列。
// 工具仍在原对话中执行，权限询问、后台任务和停止按钮都沿用原请求。
type reviewSession struct {
	Host
	gate           *verification
	total          *Usage
	prefix, output string
	err            error
	allowed        map[string]bool
	sources        map[string]string
	calls, images  int
}

// 清单可能刚刚生成，复核前再按实际视觉需求选模型，不能沿用清单阶段的判断。
func (v *verification) selectModel(model string, ctxLimit, maxOutput int) {
	v.model, v.req.MaxOutputTokens, v.req.MaxContextTokens = model, maxOutput, ctxLimit
	v.fallback = false
	cfg := v.cfg
	if cfg.LoopModel != "" && cfg.LoopModel != model {
		visualCheck := slices.ContainsFunc(v.criteria, func(c string) bool { return strings.HasPrefix(c, "视觉：") })
		needsVision := len(v.req.VisionImages) > 0 || (visualCheck && slices.Contains(cfg.VisionModels, model))
		if needsVision && !slices.Contains(cfg.VisionModels, cfg.LoopModel) {
			v.fallback = true
		} else {
			v.model, v.req.MaxOutputTokens, v.req.MaxContextTokens = cfg.LoopModel, cfg.LoopOutput, 0
		}
	}
	v.visual = slices.Contains(cfg.VisionModels, v.model)
}

func (v *verification) runSession(ctx context.Context, phase, prompt string, sources map[string]string, total *Usage) (string, error) {
	r := &reviewSession{Host: v.host, gate: v, total: total, sources: sources, prefix: "loop-tool-" + v.req.RequestId + "-" + phase}
	thinking := v.req.Thinking
	if v.model == v.cfg.LoopModel && v.cfg.LoopThinking != "" {
		thinking = v.cfg.LoopThinking
	}
	child := NewEngine(r)
	child.SetBaseContext(ctx)
	// 不继承 LoopMode，避免验收再启动验收。模型固定为本阶段解析出的模型。
	req := StreamRequest{ConvId: v.req.ConvId, RequestId: v.req.RequestId, Model: v.model, Prompt: prompt,
		VisionImages: v.req.VisionImages, Thinking: thinking, MaxContextTokens: v.req.MaxContextTokens, MaxOutputTokens: v.req.MaxOutputTokens}
	child.runWith(r, req, v.cfg, v.workspace, v.base, v.key, v.model, r)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return r.output, r.err
}

func (r *reviewSession) CurrentModel(string) string { return r.gate.model }

// 宿主注册表还可能包含未公开给这个模型的工具，不能仅凭模型猜中的名字执行。
func (r *reviewSession) setTools(schemas []map[string]any) {
	r.allowed = make(map[string]bool, len(schemas))
	for _, schema := range schemas {
		fn, _ := schema["function"].(map[string]any)
		name, _ := fn["name"].(string)
		r.allowed[name] = true
	}
}

func (r *reviewSession) FindTool(name string) (*Tool, bool) {
	if !r.allowed[name] {
		return nil, false
	}
	return r.Host.FindTool(name)
}

func (r *reviewSession) shouldStop() bool {
	v := r.gate
	switch {
	case v.parent != nil && v.parent.hasGuidance(v.req.RequestId):
		r.err = fmt.Errorf("收到新引导，重新整理验收清单")
	case v.budget > 0 && v.tokens >= v.budget:
		r.err = fmt.Errorf("已达验收预算 %d tokens，请调整设置后继续", v.budget)
	}
	return r.err != nil
}

// 只把工具过程和用量转发到主气泡，绝不把验收 JSON、压缩摘要或终态当作主回复。
func (r *reviewSession) Emit(ev StreamEvent) {
	switch ev.Kind {
	case "usage":
		u := ev.Usage
		r.gate.tokens += u.PromptTokens + u.CompletionTokens
		r.total.PromptTokens += u.PromptTokens
		r.total.CompletionTokens += u.CompletionTokens
		r.total.CacheHitTokens += u.CacheHitTokens
		r.total.CacheMissTokens += u.CacheMissTokens
		r.total.ReasoningTokens += u.ReasoningTokens
		_ = r.gate.save()
		ev.Tool = "loop_verify"
	case "tool_begin", "tool_result":
		if ev.ToolLabel == "" {
			ev.ToolLabel = ev.Tool
		}
		ev.ToolLabel = "验收 · " + ev.ToolLabel
	case "model_retry":
		ev.Content = "验收 · " + ev.Content
	case "error":
		r.err = fmt.Errorf("%s", ev.Error)
		return
	default:
		return
	}
	r.Host.Emit(ev)
}

// V 是本次检查的执行记录，I 只分配给实际附入验收模型的图片。
// 失败返回给模型继续排查，但不发放可通过的凭据。不要给循环检测用的结果加递增编号。
func (r *reviewSession) collect(tool *Tool, name string, args json.RawMessage, ev *StreamEvent, images []VisionImage, start int) ([]VisionImage, string) {
	v := r.gate
	prefix := ""
	if affectsEvidence(tool, name, args) {
		v.invalidateWrite(name, args)
		for id := range r.sources {
			if strings.HasPrefix(id, "E") {
				delete(r.sources, id)
			}
		}
		if len(v.refs) > 0 {
			ids := make([]string, len(v.refs))
			for i, ref := range v.refs {
				ids[i] = fmt.Sprintf("E%d", ref.id)
				r.sources[ids[i]] = v.evidence[i]
			}
			prefix = "仍有效的主任务记录：" + strings.Join(ids, "、") + "。\n"
		} else {
			prefix = "请按最新状态核实，不再引用此前的 E 记录。\n"
		}
		_ = v.save()
	}
	r.calls++
	if ev.Error != "" {
		return images[:start], prefix
	}
	record := name + " " + loopExcerpt(string(args), 500) + " → " + loopExcerpt(ev.Result, 1500)
	id := fmt.Sprintf("V%d", r.calls)
	r.sources[id] = record
	ids := []string{id}
	if !v.visual {
		images = images[:start]
	}
	for i := start; i < len(images); i++ {
		if images[i].DataURI == "" {
			continue
		}
		r.images++
		id = fmt.Sprintf("I%d", r.images)
		images[i].Name = id + " · " + images[i].Name
		r.sources[id] = record
		ids = append(ids, id)
	}
	label := strings.Join(ids, " / ")
	ev.ToolLabel += " · " + label
	return images, prefix + label + ": "
}

func affectsEvidence(tool *Tool, name string, args json.RawMessage) bool {
	return !tool.IsReadOnly(args) && name != "plan" && name != "ask_user" && name != "memory"
}
