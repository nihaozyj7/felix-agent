package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

/* ================= plan 工具:应用级任务清单 =================
 *
 * plan.md 是 Felix 的内置功能(状态栏「进度 done/total」+ 任务面板),
 * 不是可选技能里的口头约定。模型只能通过本工具维护清单,不能再用 write/edit
 * 直接改 plan.md;宿主负责序列化成固定格式、校验字段、原子落盘。
 *
 * 磁盘格式保持与 plan.go 的解析器/前端面板完全兼容:
 *   目标: ...
 *   假设: ...
 *   未验证项: ...
 *
 *   - [ ] R1: 行为变化 | 验证: ... | 依赖: -
 */

// planToolTask 模型通过 plan(action=set) 提交的一条任务。
type planToolTask struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Verify string `json:"verify"`
	Dep    string `json:"dep"`
	Done   bool   `json:"done"`
}

// planToolArgs plan 工具入参(按 action 使用对应字段)。
type planToolArgs struct {
	Action     string         `json:"action"`
	Goal       string         `json:"goal"`
	Assume     string         `json:"assume"`
	Unverified string         `json:"unverified"`
	Tasks      []planToolTask `json:"tasks"`
	ID         string         `json:"id"`
	Done       *bool          `json:"done"`
}

// planToolMu 串行化 plan.md 的读-改-写(模型可能在同轮并行发出多个 plan 调用;
// 文件本身用 atomicWriteFile 落盘,避免前端轮询读到半截文件)。
var planToolMu sync.Mutex

// planTaskIDCheck 校验模型给的条目编号格式(只允许字母 1~3 位 + 数字 1~3 位,如 R1/A12)。
var planTaskIDCheck = regexp.MustCompile(`^[A-Za-z]{1,3}\d{1,3}$`)

func init() {
	registerTool(&Tool{
		Name:     "plan",
		ReadOnly: false,
		ReadOnlyByArgs: func(args json.RawMessage) bool {
			var p struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return false
			}
			return strings.EqualFold(strings.TrimSpace(p.Action), "get")
		},
		// 目标固定是当前对话工作区的 plan.md,不接受路径参数,也不该在 ask 模式下
		// 让用户为每条勾选确认一次——它和应用自己的记忆文件同类。
		NoConfirm: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["set", "check", "get", "clear"], "description": "操作:set 整份写入/替换清单;check 勾选或取消某一条;get 读回当前清单;clear 清除清单" },
				"goal": { "type": "string", "description": "set 用:一句话任务目标(首次创建必填;后续 set 省略则沿用原值)" },
				"assume": { "type": "string", "description": "set 用:歧义处采用的理解/假设,无则写「无」(省略则沿用原值)" },
				"unverified": { "type": "string", "description": "set 用:自动化测不到、需人工确认的点,无则写「无」(省略则沿用原值)" },
				"tasks": {
					"type": "array",
					"description": "set 用:完整任务列表(整份替换)。一条 = 一个可观察的行为变化,按依赖顺序排列",
					"items": {
						"type": "object",
						"properties": {
							"id": { "type": "string", "description": "条目编号(如 R1);省略则自动按序号生成" },
							"text": { "type": "string", "description": "行为变化,压成一句话" },
							"verify": { "type": "string", "description": "怎么验证这一条(如 go test ./plan、页面实测);没有则写 -" },
							"dep": { "type": "string", "description": "依赖的条目编号(如 R1);没有则写 -" },
							"done": { "type": "boolean", "description": "是否已完成,默认 false" }
						},
						"required": ["text"]
					}
				},
				"id": { "type": "string", "description": "check 用:要勾选/取消的条目编号" },
				"done": { "type": "boolean", "description": "check 用:true(默认)标记完成,false 取消完成" }
			},
			"required": ["action"]
		}`),
		Handler: handlePlanTool,
	})
}

// handlePlanTool plan 工具入口:按 action 分发。
func handlePlanTool(ctx context.Context, args json.RawMessage) (string, error) {
	var p planToolArgs
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	ws := ctxWorkspace(ctx)
	if strings.TrimSpace(ws) == "" {
		return "", fmt.Errorf("当前对话无工作区,无法维护任务清单")
	}
	path := filepath.Join(ws, planFile)

	planToolMu.Lock()
	defer planToolMu.Unlock()

	switch action {
	case "set":
		return planActionSet(path, p)
	case "check":
		return planActionCheck(path, p)
	case "get":
		return planActionGet(path)
	case "clear":
		return planActionClear(path)
	default:
		return "", fmt.Errorf("action 必须是 set / check / get / clear,收到 %q", p.Action)
	}
}

// planActionSet 整份写入/替换清单:校验字段 → 序列化 → 原子落盘。
// goal/assume/unverified 省略时沿用已有文件头部,避免模型只想改任务列表却把目标清空。
func planActionSet(path string, p planToolArgs) (string, error) {
	if len(p.Tasks) == 0 {
		return "", fmt.Errorf("tasks 不能为空:要修改任务请传完整列表;没有任务时不要调用 set")
	}
	old, _ := readPlanSnapshot(path)

	goal := planFieldValue(p.Goal)
	if goal == "" {
		goal = old.Goal
	}
	if goal == "" {
		goal = "未填写"
	}
	assume := planFieldValue(p.Assume)
	if assume == "" {
		assume = old.Assume
	}
	if assume == "" {
		assume = "无"
	}
	unverified := planFieldValue(p.Unverified)
	if unverified == "" {
		unverified = old.Unverified
	}
	if unverified == "" {
		unverified = "无"
	}

	tasks := make([]PlanTask, 0, len(p.Tasks))
	seen := map[string]bool{}
	for i, in := range p.Tasks {
		text := planFieldValue(in.Text)
		if text == "" {
			return "", fmt.Errorf("tasks[%d].text 不能为空", i)
		}
		id := strings.ToUpper(strings.TrimSpace(in.ID))
		if id == "" {
			id = fmt.Sprintf("R%d", i+1)
		}
		if !planTaskIDCheck.MatchString(id) {
			return "", fmt.Errorf("tasks[%d].id=%q 格式不对:编号应为 1~3 位字母 + 1~3 位数字(如 R1、A12)", i, in.ID)
		}
		if seen[id] {
			return "", fmt.Errorf("任务编号 %s 重复,请改成唯一编号", id)
		}
		seen[id] = true
		verify := planFieldValue(in.Verify)
		if verify == "" {
			verify = "-"
		}
		dep := planFieldValue(in.Dep)
		if dep == "" {
			dep = "-"
		}
		tasks = append(tasks, PlanTask{
			Id: id, Text: text, Verify: verify, Dep: dep, Done: in.Done,
		})
	}

	content := renderPlanMarkdown(goal, assume, unverified, tasks)
	if err := atomicWriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("写入 plan.md 失败: %w", err)
	}
	snap, err := readPlanSnapshot(path)
	if err != nil {
		return "", err
	}
	return planResultText(snap, "任务清单已更新"), nil
}

// planActionCheck 勾选/取消某一条任务;只重写文件,不改变其余条目顺序。
func planActionCheck(path string, p planToolArgs) (string, error) {
	id := strings.ToUpper(strings.TrimSpace(p.ID))
	if id == "" {
		return "", fmt.Errorf("check 需要传 id(要勾选的条目编号,如 R1)")
	}
	snap, err := readPlanSnapshot(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("当前没有任务清单,请先用 action=set 创建")
		}
		return "", err
	}
	idx := -1
	ids := make([]string, 0, len(snap.Tasks))
	for i, t := range snap.Tasks {
		ids = append(ids, t.Id)
		if strings.EqualFold(strings.TrimSpace(t.Id), id) {
			idx = i
		}
	}
	if idx < 0 {
		return "", fmt.Errorf("找不到编号为 %s 的任务;当前编号: %s", id, strings.Join(ids, ", "))
	}
	done := true
	if p.Done != nil {
		done = *p.Done
	}
	snap.Tasks[idx].Done = done
	content := renderPlanMarkdown(snap.Goal, snap.Assume, snap.Unverified, snap.Tasks)
	if err := atomicWriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("写入 plan.md 失败: %w", err)
	}
	snap.Done = 0
	for _, t := range snap.Tasks {
		if t.Done {
			snap.Done++
		}
	}
	prefix := fmt.Sprintf("已标记 %s 完成", snap.Tasks[idx].Id)
	if !done {
		prefix = fmt.Sprintf("已取消 %s 的完成标记", snap.Tasks[idx].Id)
	}
	return planResultText(snap, prefix), nil
}

// planActionGet 读回当前清单(上下文被压缩或模型忘了进度时用,不必 read 文件再解析)。
func planActionGet(path string) (string, error) {
	snap, err := readPlanSnapshot(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "当前没有任务清单(plan.md 尚未创建)。", nil
		}
		return "", err
	}
	return planResultText(snap, "当前任务清单"), nil
}

// planActionClear 清除当前清单(删除 plan.md)。
func planActionClear(path string) (string, error) {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "当前没有任务清单,无需清除。", nil
		}
		return "", fmt.Errorf("清除 plan.md 失败: %w", err)
	}
	return "已清除任务清单。", nil
}

// readPlanSnapshot 读取并解析 plan.md;文件不存在时返回 os.ErrNotExist 包装错误。
func readPlanSnapshot(path string) (PlanSnapshot, error) {
	out := PlanSnapshot{Tasks: []PlanTask{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	parsePlan(string(data), &out)
	out.Exists = true
	return out, nil
}

// planFieldValue 清理单个字段:去首尾空白、换行压成空格、半角竖线换成全角
// (磁盘格式用 | 分隔字段,原样写入会把文本切错位)。
func planFieldValue(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "｜")
	return strings.TrimSpace(s)
}

// renderPlanMarkdown 把结构化任务序列化成 plan.go 解析器认识的 Markdown 格式。
func renderPlanMarkdown(goal, assume, unverified string, tasks []PlanTask) string {
	var sb strings.Builder
	sb.WriteString("目标: " + planFieldValue(goal) + "\n")
	sb.WriteString("假设: " + planFieldValue(assume) + "\n")
	sb.WriteString("未验证项: " + planFieldValue(unverified) + "\n\n")
	for _, t := range tasks {
		mark := " "
		if t.Done {
			mark = "x"
		}
		verify := planFieldValue(t.Verify)
		if verify == "" {
			verify = "-"
		}
		dep := planFieldValue(t.Dep)
		if dep == "" {
			dep = "-"
		}
		// 手工编辑的清单可能没有编号(parser 会退回序号):这种条目不能写出 "1: ..."
		// 前缀,否则下次解析会把 "1:" 当成正文的一部分,多次勾选后不断变长。
		if id := strings.ToUpper(strings.TrimSpace(t.Id)); planTaskIDCheck.MatchString(id) {
			sb.WriteString(fmt.Sprintf("- [%s] %s: %s | 验证: %s | 依赖: %s\n",
				mark, id, planFieldValue(t.Text), verify, dep))
		} else {
			sb.WriteString(fmt.Sprintf("- [%s] %s | 验证: %s | 依赖: %s\n",
				mark, planFieldValue(t.Text), verify, dep))
		}
	}
	return sb.String()
}

// planResultText 把当前清单渲染成给模型看的紧凑文本:含完成度、头部三行、
// 全部条目与剩余编号,模型据此推进下一步(每次 set/check 都返回最新状态)。
func planResultText(snap PlanSnapshot, prefix string) string {
	var sb strings.Builder
	sb.WriteString(prefix)
	sb.WriteString(fmt.Sprintf("(%d/%d 完成)\n", snap.Done, len(snap.Tasks)))
	if len(snap.Tasks) > 0 {
		sb.WriteString("目标: " + snap.Goal + "\n")
		sb.WriteString("假设: " + snap.Assume + "\n")
		sb.WriteString("未验证项: " + snap.Unverified + "\n")
		remaining := make([]string, 0, len(snap.Tasks))
		for _, t := range snap.Tasks {
			mark := " "
			if t.Done {
				mark = "x"
			}
			sb.WriteString(fmt.Sprintf("- [%s] %s: %s (验证: %s; 依赖: %s)\n",
				mark, t.Id, t.Text, t.Verify, t.Dep))
			if !t.Done {
				remaining = append(remaining, t.Id)
			}
		}
		if len(remaining) == 0 {
			sb.WriteString("全部条目已完成,可以收尾。")
		} else {
			sb.WriteString("未完成: " + strings.Join(remaining, ", "))
		}
	} else {
		sb.WriteString("(暂无任务条目)")
	}
	return strings.TrimRight(sb.String(), "\n")
}
