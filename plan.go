package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

/* ================= 任务面板:工作区 plan.md =================
 *
 * plan.md 是 Felix 的应用级功能:模型通过内置 plan 工具(plan_tool.go)维护
 * 当前对话的任务清单(头部三行 + 逐条 `- [ ] R1: …`),宿主负责序列化与原子落盘。
 * 这个文件就是「当前任务做到哪一步」的自然载体,所以对话界面直接拿它当任务面板的数据源:
 * 文件在 → 状态栏出现「任务 done/total」指示器,点开是完整清单;文件不存在(还没拆 / 已清理)→ 面板消失。
 * 清理由宿主自己做:用户发下一条消息前若发现每条都已勾选,就删掉这个文件(cleanupFinishedPlan)。
 *
 * 只读:面板不回写文件(勾选状态通过 plan 工具改),这里不做任何写入;
 * plan.md 也**不**当记忆注入 system prompt——它描述的是本轮进度,不是长期事实。
 *
 * 解析必须宽容:该文件可能被用户手工编辑,字段顺序、全角/半角冒号、粗体星号、多余空格都可能出现。
 * 认不出的行一律跳过,绝不因此报错——面板只是辅助视图,不该比对话本身更容易坏。
 */

// planFile 任务清单文件名(由 plan 工具固定在工作区根目录)
const planFile = "plan.md"

// PlanTask 任务清单里的一条
type PlanTask struct {
	// Id 任务编号(如 R1);模型没写编号时退化为序号
	Id string `json:"id"`
	// Text 行为变化(一句话)
	Text string `json:"text"`
	// Verify 验证方式(可为空)
	Verify string `json:"verify"`
	// Dep 依赖(可为空;`-` 表示无依赖)
	Dep string `json:"dep"`
	// Done 该条是否已勾选完成
	Done bool `json:"done"`
}

// PlanSnapshot 任务面板的一次快照(文件不存在时 Exists=false,前端据此不显示面板)
type PlanSnapshot struct {
	Exists     bool       `json:"exists"`
	Path       string     `json:"path"`
	Goal       string     `json:"goal"`
	Assume     string     `json:"assume"`
	Unverified string     `json:"unverified"`
	Tasks      []PlanTask `json:"tasks"`
	// Done 已完成条数(前端显示 done/total)
	Done  int    `json:"done"`
	Error string `json:"error"`
}

// planTaskLineRe 任务行:`- [ ] R1: …` / `* [x] …`(方括号内空格或 x/X)
var planTaskLineRe = regexp.MustCompile(`^[-*+]\s*\[([ xX])\]\s*(.+)$`)

// planTaskIDRe 行首编号:`R1:` / `A12:`(编号 + 半角或全角冒号)
var planTaskIDRe = regexp.MustCompile(`^([A-Za-z]{1,3}\d{1,3})\s*[:：]\s*(.*)$`)

// ReadPlanTasks 读当前对话工作区的 plan.md 并解析成任务面板快照。
// 只读、无副作用;新对话尚未创建工作区时安静地返回 Exists=false
// (所以必须用 workspaceIfRegistered:这条路径每次切换对话都会调用,若走
//
//	workspaceFor 的懒创建,会和 ReuseWorkspace 竞争把项目工作区改成临时目录)。
func (a *App) ReadPlanTasks(convId string) PlanSnapshot {
	out := PlanSnapshot{Tasks: []PlanTask{}}
	if strings.TrimSpace(convId) == "" {
		return out
	}
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return out
	}
	out.Path = filepath.Join(ws, planFile)
	data, rerr := os.ReadFile(out.Path)
	if rerr != nil {
		// 文件不存在是正常状态(没有计划 / 收尾已删除),其余错误照实回报
		if !os.IsNotExist(rerr) {
			out.Error = "读取 plan.md 失败:" + rerr.Error()
		}
		return out
	}
	parsePlan(string(data), &out)
	out.Exists = true
	return out
}

// cleanupFinishedPlan 用户发来新消息时清理上一轮的清单:工作区 plan.md 存在、
// 且任务行全部已勾选完成 → 删掉它,返回是否删除。
//
// 为什么不由模型删:旧版 coding 技能收尾那一步要求模型自己删 plan.md,但模型经常忘,
// 残留的清单会让下一轮技能在第 0 步读到「全部 [x]」而跳过拆分直接进收尾,新需求
// 于是没有清单。现在改由宿主在这一轮真正开始前判定,与模型是否记得无关。
//
// 保留条件(宁可留着,误删会让「做到哪一步」突然消失):没有任务行(才写下头部)、
// 还有未勾选项。跟 ReadPlanTasks 一样走 workspaceIfRegistered,不做懒创建。
func (a *App) cleanupFinishedPlan(convId string) bool {
	if strings.TrimSpace(convId) == "" {
		return false
	}
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return false
	}
	path := filepath.Join(ws, planFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var snap PlanSnapshot
	parsePlan(string(data), &snap)
	if len(snap.Tasks) == 0 || snap.Done != len(snap.Tasks) {
		return false
	}
	return os.Remove(path) == nil
}

// parsePlan 把 plan.md 正文解析进快照(头部三行 + 任务行,其余行忽略)。
func parsePlan(content string, out *PlanSnapshot) {
	fields := []struct {
		name string
		dst  *string
	}{
		{"目标", &out.Goal},
		{"假设", &out.Assume},
		{"未验证项", &out.Unverified},
	}
	for _, raw := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := planTaskLineRe.FindStringSubmatch(line); m != nil {
			out.Tasks = append(out.Tasks, parsePlanTask(m[1], m[2], len(out.Tasks)+1))
			if out.Tasks[len(out.Tasks)-1].Done {
				out.Done++
			}
			continue
		}
		// 头部字段只认「名字 + 冒号」开头;同名句子里出现的词不当字段
		for _, f := range fields {
			if *f.dst != "" {
				continue
			}
			if v, ok := planField(line, f.name); ok {
				*f.dst = v
				break
			}
		}
	}
}

// parsePlanTask 解析一条任务行:正文按 | 切成「行为 | 验证: … | 依赖: …」。
func parsePlanTask(mark, body string, seq int) PlanTask {
	t := PlanTask{Done: strings.EqualFold(strings.TrimSpace(mark), "x")}
	parts := strings.Split(body, "|")
	head := strings.TrimSpace(parts[0])
	if idm := planTaskIDRe.FindStringSubmatch(head); idm != nil {
		t.Id, t.Text = idm[1], strings.TrimSpace(idm[2])
	} else {
		t.Text = head
	}
	for _, p := range parts[1:] {
		seg := strings.TrimSpace(p)
		if seg == "" {
			continue
		}
		if v, ok := planField(seg, "验证"); ok {
			t.Verify = v
			continue
		}
		if v, ok := planField(seg, "依赖"); ok {
			t.Dep = v
			continue
		}
		// 认不出的字段并入行为描述,不丢信息
		if t.Text == "" {
			t.Text = seg
		} else {
			t.Text += " · " + seg
		}
	}
	if t.Id == "" {
		t.Id = strconv.Itoa(seq)
	}
	return t
}

// planField 解析「名字: 值」形式的一段文本;名字后必须紧跟冒号(半角或全角)才认,
// 前导的列表符/粗体星号会被剥掉(模型手写时常见 `- 目标: …`、`**目标**: …`)。
func planField(text, name string) (string, bool) {
	s := strings.TrimLeft(text, "*#-• \t")
	if !strings.HasPrefix(s, name) {
		return "", false
	}
	rest := strings.TrimLeft(strings.TrimPrefix(s, name), "* \t") // `**目标**: …` 的闭合星号
	if !strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "：") {
		return "", false
	}
	rest = strings.TrimPrefix(rest, ":")
	rest = strings.TrimPrefix(rest, "：")
	return strings.TrimSpace(rest), true
}
