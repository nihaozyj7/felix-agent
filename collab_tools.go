package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"felix/agent"
)

/* ================= 协同 agent 的工具 =================
 *
 * 两套工具,按对话身份可见(见 collab_run.go 的 collabMainOnlyTools /
 * collabAgentOnlyTools):
 *   主对话:agent_spawn(派单)/ agent_send(引导·回答·递话)/ agent_inbox(收信+状态)
 *           / agent_transcript(读对方最近消息)/ agent_stop(销毁)
 *   协同侧:agent_ask(向主对话或兄弟提问·发言)/ agent_report(上报结论)
 *           / agent_transcript(读主对话或兄弟的最近消息)
 *
 * 共同约束:所有工具的 handler 都只经 agent.HostFrom(ctx) 取宿主,再断言出
 * 协同管理器与「启动器」——工具是包级注册函数,拿不到 *App。
 */

// collabRunner 能启动/唤醒协同 agent 的宿主能力(*App 与 *collabHost 都实现)。
type collabRunner interface {
	CollabStart(mainConv, agentId string) (bool, error)
}

// collabMgr 从工具上下文取协同管理器;未就绪时报错(而不是静默成功)。
func collabMgr(ctx context.Context) (*collabManager, error) {
	h := agent.HostFrom(ctx)
	if h == nil {
		return nil, fmt.Errorf("缺少宿主上下文")
	}
	m := collabManagerFrom(h)
	if m == nil {
		return nil, fmt.Errorf("协同功能未初始化")
	}
	return m, nil
}

// collabCallSite 解析工具调用位置:属于哪个主对话、调用者是谁(main 或 cl-*)。
func collabCallSite(ctx context.Context) (mainConv, self string, err error) {
	conv := strings.TrimSpace(agent.ConvId(ctx))
	if conv == "" {
		return "", "", fmt.Errorf("缺少对话上下文")
	}
	if main, ok := collabOwnerConv(conv); ok {
		return main, conv, nil
	}
	return conv, collabMain, nil
}

// collabStatusText 把状态译成一行可读文案(工具结果与面板共用同一套词)。
func collabStatusText(status string) string {
	switch status {
	case collabStatusRunning:
		return "运行中"
	case collabStatusIdle:
		return "待命"
	case collabStatusDone:
		return "已完成"
	case collabStatusStopped:
		return "已销毁"
	case collabStatusError:
		return "出错"
	}
	return status
}

func init() {
	registerTool(&Tool{
		Name:     "agent_spawn",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": { "type": "string", "description": "协同 agent 的名字(便于之后按名字指派人;重名会自动加序号)" },
				"task": { "type": "string", "description": "交给它独立完成的任务。写清目标、边界、产出要求;它看不到你与用户的对话,需要背景就写进来" }
			},
			"required": ["task"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Name string `json:"name"`
				Task string `json:"task"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("只有主对话能派单")
			}
			v, err := m.spawn(mainConv, p.Name, p.Task)
			if err != nil {
				return "", err
			}
			if r, ok := agent.HostFrom(ctx).(collabRunner); ok {
				if _, serr := r.CollabStart(mainConv, v.ID); serr != nil {
					return fmt.Sprintf("已派出协同 agent「%s」(%s),但启动失败:%v。修好后可用 agent_send 再唤起它。",
						v.Name, v.ID, serr), nil
				}
			}
			return fmt.Sprintf("已派出协同 agent「%s」(id %s),它正在独立推进。\n"+
				"它可能用 agent_ask 向你提问、结束时用 agent_report 上报;用 agent_inbox 收它的消息,"+
				"agent_send 补充指令,agent_transcript 看它在做什么,agent_stop 销毁。", v.Name, v.ID), nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_send",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "协同 agent 的名字或 id" },
				"text": { "type": "string", "description": "要说的话:回答它的提问、纠正方向、追加要求都可以" },
				"kind": { "type": "string", "description": "可选:answer(回答提问)/ guide(引导,默认)", "enum": ["answer", "guide"] }
			},
			"required": ["agent", "text"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent string `json:"agent"`
				Text  string `json:"text"`
				Kind  string `json:"kind"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("只有主对话能给协同 agent 发消息(用 agent_ask 发言)")
			}
			kind := collabKindGuide
			if strings.TrimSpace(p.Kind) == collabKindAnswer {
				kind = collabKindAnswer
			}
			if _, err := m.send(mainConv, collabMain, p.Agent, kind, p.Text); err != nil {
				return "", err
			}
			// 它没在跑就顺手唤醒:否则这条消息要等到用户下次发消息才被看到
			started := false
			if r, ok := agent.HostFrom(ctx).(collabRunner); ok {
				started, _ = r.CollabStart(mainConv, p.Agent)
			}
			if started {
				return fmt.Sprintf("已送达「%s」,并已唤起它继续处理。", p.Agent), nil
			}
			v, _ := m.get(mainConv, p.Agent)
			return fmt.Sprintf("已投进「%s」的信箱(当前状态:%s),它下次运行时就会看到。",
				v.Name, collabStatusText(v.Status)), nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_retry",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "协同 agent 的名字或 id" }
			},
			"required": ["agent"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent string `json:"agent"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("只有主对话能让协同 agent 重试")
			}
			v, ok := m.get(mainConv, p.Agent)
			if !ok {
				return "", fmt.Errorf("没有名为 %s 的协同 agent", p.Agent)
			}
			if _, err := m.retry(mainConv, v.ID); err != nil {
				return "", err
			}
			started := false
			var startErr error
			if r, ok := agent.HostFrom(ctx).(collabRunner); ok {
				started, startErr = r.CollabStart(mainConv, v.ID)
			}
			if !started {
				msg := fmt.Sprintf("已把「%s」的任务接着排进它的信箱(当前状态:%s),但没能立刻唤起它",
					v.Name, collabStatusText(v.Status))
				if startErr != nil {
					msg += ":" + startErr.Error()
				}
				return msg + "。修好后用 agent_retry 或 agent_send 再唤起。", nil
			}
			return fmt.Sprintf("已让「%s」从中断处继续。它的上下文与已完成的产出都保留着,"+
				"后续用 agent_wait / agent_inbox 看进展 —— 不要 agent_stop 后重新派单。", v.Name), nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_inbox",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "可选:只看某个协同 agent 的状态与该 agent 相关的往来" },
				"limit": { "type": "number", "description": "可选:最多返回多少条来信(默认 20)" }
			},
			"required": []
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent string `json:"agent"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("协同 agent 没有收件箱(主对话的消息会作为引导直接进入你的下一轮)")
			}
			limit := p.Limit
			if limit <= 0 {
				limit = collabTranscriptDefault
			}
			list := m.list(mainConv)
			var b strings.Builder
			if len(list) > 0 {
				b.WriteString("## 协同 agent\n")
				for _, v := range list {
					if p.Agent != "" && v.Name != p.Agent && v.ID != p.Agent {
						continue
					}
					fmt.Fprintf(&b, "- %s (%s) · %s · 第 %d 轮 · %s\n",
						v.Name, v.ID, collabStatusText(v.Status), v.Rounds, collabClip(v.LastLine, 80))
				}
				b.WriteString("\n")
			}
			// 取走未读来信(收件箱语义:读过就不再重复返回;全文仍留在协同面板里)
			msgs := m.unreadFor(mainConv, collabMain)
			if p.Agent != "" {
				kept := make([]collabMsg, 0, len(msgs))
				v, _ := m.get(mainConv, p.Agent)
				for _, msg := range msgs {
					if msg.From == v.ID {
						kept = append(kept, msg)
					}
				}
				msgs = kept
			}
			if len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
			}
			if len(msgs) > 0 {
				b.WriteString("## 未读来信\n")
				for i, msg := range msgs {
					fmt.Fprintf(&b, "%d. [%s] %s:%s\n", i+1, msg.Kind, m.nameOf(mainConv, msg.From), msg.Text)
				}
			}
			out := strings.TrimSpace(b.String())
			if out == "" {
				return "当前没有协同 agent,也没有来信。", nil
			}
			return out, nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_transcript",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "要读谁:协同 agent 的名字或 id;留空或写 main 表示读主对话(协同 agent 读主对话时用 main)" },
				"limit": { "type": "number", "description": "可选:最近多少条消息(默认 20)" }
			},
			"required": []
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent string `json:"agent"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			target := strings.TrimSpace(p.Agent)
			if target == "" {
				// 主对话自己不写 agent 时,默认读「所有协同 agent」里最近有活动的那个?
				// 不猜:留空在主对话侧等于读自己,在协同侧等于读主对话。
				target = collabMain
			}
			if self != collabMain && target == self {
				return "", fmt.Errorf("要读自己?你的历史已在上下文里")
			}
			lines, err := m.transcript(mainConv, target, p.Limit)
			if err != nil {
				return "", err
			}
			if len(lines) == 0 {
				return "（对方还没有可读的消息）", nil
			}
			title := m.nameOf(mainConv, target)
			var b strings.Builder
			fmt.Fprintf(&b, "## %s 最近 %d 条消息\n", title, len(lines))
			for _, line := range lines {
				b.WriteString(line + "\n")
			}
			return strings.TrimSpace(b.String()), nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_stop",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"agent": { "type": "string", "description": "协同 agent 的名字或 id" },
				"reason": { "type": "string", "description": "可选:销毁原因(会显示在面板上)" }
			},
			"required": ["agent"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Agent  string `json:"agent"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self != collabMain {
				return "", fmt.Errorf("只有主对话能销毁协同 agent")
			}
			v, ok := m.get(mainConv, p.Agent)
			if !ok {
				return "", fmt.Errorf("没有名为 %s 的协同 agent", p.Agent)
			}
			reason := strings.TrimSpace(p.Reason)
			if reason == "" {
				reason = "已被主对话销毁"
			}
			m.stop(mainConv, v.ID, reason)
			return fmt.Sprintf("已销毁协同 agent「%s」(%s)。", v.Name, v.ID), nil
		},
	})

	/* ---------------- 协同侧工具(R4) ---------------- */

	registerTool(&Tool{
		Name:     "agent_ask",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"to": { "type": "string", "description": "可选:要问谁。留空 = 问主对话;填兄弟协同 agent 的名字/ id = 给它递话" },
				"text": { "type": "string", "description": "要说的话:需要主对话拍板的问题、需要它补充的信息,或给兄弟的同步说明" }
			},
			"required": ["text"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				To   string `json:"to"`
				Text string `json:"text"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self == collabMain {
				return "", fmt.Errorf("主对话没有上级;直接给协同 agent 发消息请用 agent_send")
			}
			to := strings.TrimSpace(p.To)
			kind := collabKindAsk
			if to == "" {
				to = collabMain
			} else {
				if to == self {
					return "", fmt.Errorf("不能给自己发消息")
				}
				v, ok := m.get(mainConv, to)
				if !ok {
					return "", fmt.Errorf("没有名为 %s 的协同 agent", to)
				}
				to = v.ID
				kind = collabKindNote
			}
			if _, err := m.send(mainConv, self, to, kind, p.Text); err != nil {
				return "", err
			}
			who := "主对话"
			if to != collabMain {
				who = "「" + m.nameOf(mainConv, to) + "」"
			}
			return fmt.Sprintf("已发给%s。\n"+
				"信箱是异步的:对方读到时才会回复,你不必空等 —— 继续做手上能做的事;"+
				"回复会作为新的引导出现在你下一次模型请求前。", who), nil
		},
	})

	registerTool(&Tool{
		Name:     "agent_report",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"text": { "type": "string", "description": "给主对话的结论:做完了什么、产出在哪、有什么遗留问题与风险" },
				"done": { "type": "boolean", "description": "任务是否已经结束(默认 false = 只是同步进展,还会继续干)" }
			},
			"required": ["text"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Text string `json:"text"`
				Done bool   `json:"done"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			m, err := collabMgr(ctx)
			if err != nil {
				return "", err
			}
			mainConv, self, err := collabCallSite(ctx)
			if err != nil {
				return "", err
			}
			if self == collabMain {
				return "", fmt.Errorf("主对话没有上级可上报;要结束某件事直接给用户回话即可")
			}
			if _, err := m.send(mainConv, self, collabMain, collabKindReport, p.Text); err != nil {
				return "", err
			}
			if p.Done {
				m.setStatus(mainConv, self, collabStatusDone, "已上报完成")
				return "已上报主对话并把任务标记为完成。\n接下来不要再调用工具;用一两句话收尾即可。", nil
			}
			return "已把进展上报给主对话。继续推进,完成时再用 done=true 上报一次。", nil
		},
	})
}
