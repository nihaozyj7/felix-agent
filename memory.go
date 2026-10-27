package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 记忆:工作区内指令与持久事实 =================
 *
 * 参考 reasonix 记忆分层,每个对话工作区内两个常驻文件:
 *   - AGENTS.md  常驻指令/规则:每个回合都会注入 system prompt(cache-stable 前缀)
 *   - MEMORY.md  持久事实:由 remember / forget 工具维护,同样注入 system prompt
 *
 * 提示词缓存(cache):AGENTS.md / MEMORY.md / skill 索引都拼在 system prompt
 * 的稳定前缀中,且工具 schema 顺序固定——只要前缀字节稳定,供应商侧
 * prompt-cache 命中率更高(参考 reasonix #cache 设计)。
 */

const (
	agentsFile = "AGENTS.md"
	memoryFile = "MEMORY.md"
	// globalMemoryFile 全局记忆文件名(位于 %AppData%\Felix\,所有对话共享)
	globalMemoryFile = "global_memory.md"
)

// readWorkspaceFile 读工作区内文本文件,不存在返回空串
func readWorkspaceFile(ws, name string) string {
	if ws == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(ws, name))
	if err != nil {
		return ""
	}
	return string(data)
}

// memoryConventionText 记忆约定提示:措辞恒定,构成 system prompt 稳定前缀的一部分
// (固定文本才能命中前缀缓存,改动它会让所有对话的缓存失效一次)。
const memoryConventionText = "## 记忆约定\n" +
	"- 探索或排查得到的长期结论(项目结构、模块职责、关键文件位置、踩过的坑)请用 remember 写进 MEMORY.md," +
	"不要指望靠上下文记住:上下文会被压缩,更早的回合会整体移出。\n" +
	"- 但记忆每轮全量注入,体积是固定成本:只记长期稳定的结论;同类内容合并为一条;" +
	"不记代码细节(代码现读文件即可)、不记一次性任务与过程;优先修订旧条目而不是不断追加。\n" +
	"- MEMORY.md 上限 8KB、全局记忆上限 4KB,超限写入会被拒绝:此时先用 forget 精简再 remember。\n"

// exploreDisciplineText 探索纪律:确定性常驻 system prompt。
//
// 为什么常驻而不是靠 explore 技能按需 use_skill 加载(promptlab 实测结论):
//   - 技能正文的成本 = 正文长度 × 轮数,且 use_skill 本身要多一次完整往返(约 4k token);
//   - 把同样的纪律直接放进 system prompt(130 字/轮,且属稳定前缀、首次后基本命中缓存),
//     实测 prompt tokens −8%、read 字节 −24%、引用数 +75%,召回不变。
//
// 措辞与 docs/promptlab 实测有效的版本一致;改动后需重跑 TestLabExploreInline 复核。
const exploreDisciplineText = "## 探索纪律\n" +
	"- 需要读多个文件才能回答的问题(如「这个功能在哪实现」「这个函数被谁调用」「这个报错可能来自哪里」)," +
	"先用 grep / glob 定位,再 read 传 start_line/end_line 只读命中区间;不要整读文件。\n" +
	"- 回复只写结论(尽量 ≤10 行),每条带「文件:行号」;不复述代码原文,不列举读过的文件。\n"

// exploreDisciplineInline 是否把探索纪律常驻 system prompt(生产恒为 true)。
// promptlab 实验会临时置 false,以便在同一个进程内复现「常驻前」基线做对照。
var exploreDisciplineInline = true

// workspaceMemory 汇总工作区记忆文本(AGENTS.md + MEMORY.md + 记忆约定 + 探索纪律)
func workspaceMemory(ws string) string {
	if ws == "" {
		return ""
	}
	var sb strings.Builder
	if a := strings.TrimSpace(readWorkspaceFile(ws, agentsFile)); a != "" {
		sb.WriteString("## 工作区指令(AGENTS.md)\n")
		sb.WriteString(a)
		sb.WriteString("\n\n")
	}
	if m := strings.TrimSpace(readWorkspaceFile(ws, memoryFile)); m != "" {
		sb.WriteString("## 工作区记忆(MEMORY.md)\n")
		sb.WriteString(m)
		sb.WriteString("\n\n")
	}
	// 恒常追加:即使 AGENTS.md / MEMORY.md 都为空,也引导模型首次使用 remember
	sb.WriteString(memoryConventionText)
	// 探索纪律同样恒常:措辞固定,构成稳定前缀(改动会让所有对话缓存失效一次)
	if exploreDisciplineInline {
		sb.WriteString(exploreDisciplineText)
	}
	return sb.String()
}

// 记忆体积预算:记忆全量注入 system prompt(每轮固定成本),必须有硬上限。
// 超限时拒绝写入并提示先 forget 精简,让模型自己收敛,而不是无限膨胀。
const (
	memoryBudgetProject = 8 * 1024 // MEMORY.md 上限 8KB
	memoryBudgetGlobal  = 4 * 1024 // global_memory.md 上限 4KB(所有对话共享,更严)
)

// memoryBudget 返回指定记忆文件的字节预算;非记忆文件(AGENTS.md 等)返回 0 表示不限制。
func memoryBudget(name string) int {
	switch name {
	case memoryFile:
		return memoryBudgetProject
	case globalMemoryFile:
		return memoryBudgetGlobal
	}
	return 0
}

// appendMemoryFile 向记忆/指令文件追加内容(自动补换行)
func appendMemoryFile(ws, name, content string) (string, error) {
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区")
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(ws, name)
	data, err := os.ReadFile(path)
	prev := string(data)
	if err != nil {
		prev = ""
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return prev, fmt.Errorf("内容为空")
	}
	var out string
	if strings.TrimSpace(prev) == "" {
		out = content + "\n"
	} else {
		out = strings.TrimRight(prev, "\n") + "\n" + content + "\n"
	}
	if limit := memoryBudget(name); limit > 0 && len(out) > limit {
		return prev, fmt.Errorf("记忆已达体积上限(%d/%d 字节,当前已用 %d 字节),拒绝写入:记忆每轮全量注入 system prompt,体积必须有界。请先用 forget 删除/合并过时、重复、非长期稳定的条目,再重新 remember", len(out), limit, len(prev))
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		return prev, err
	}
	return out, nil
}

// rewriteMemoryFile 整体重写记忆文件(去重/删除用)
func rewriteMemoryFile(ws, name, content string) error {
	if ws == "" {
		return fmt.Errorf("当前对话无工作区")
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ws, name), []byte(content), 0o644)
}

// globalMemoryText 读全局记忆文本(%AppData%\Felix\global_memory.md;所有对话共享)
func globalMemoryText() string {
	dir, err := settingsDir()
	if err != nil {
		return ""
	}
	return readWorkspaceFile(dir, globalMemoryFile)
}

// removeMemoryLines 从目录下记忆文件删除包含关键字的所有行,返回删除条数与剩余内容。
// 文件不存在返回「暂无记忆内容」错误;0 命中返回 (0, "", nil)。
func removeMemoryLines(dir, name, keyword string) (removed int, remaining string, err error) {
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, "", fmt.Errorf("暂无记忆内容")
	}
	lines := strings.Split(string(data), "\n")
	var kept []string
	for _, ln := range lines {
		if strings.Contains(ln, keyword) {
			removed++
			continue
		}
		kept = append(kept, ln)
	}
	if removed == 0 {
		return 0, "", nil
	}
	newContent := strings.Join(kept, "\n")
	if err := os.WriteFile(path, []byte(newContent), 0o644); err != nil {
		return 0, "", err
	}
	return removed, newContent, nil
}

/* ---------------- remember / forget 工具 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "remember",
		Description: "把一条持久事实追加到记忆,未来每轮对话都会携带。scope 必填:project = 写入当前对话工作区的 MEMORY.md(仅该工作区对话携带);global = 写入全局记忆(所有对话共享)。适合记录用户偏好、项目约束、已完成的工作等。注意记忆每轮全量注入、体积有硬上限(MEMORY.md 8KB/全局 4KB),只记长期稳定结论,同类合并,超限时先 forget 精简。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"note": { "type": "string", "description": "要记住的事实,如 \"用户偏好简体中文回复\"" },
				"scope": { "type": "string", "enum": ["project", "global"], "description": "必填:project = 当前工作区记忆;global = 全局记忆(所有对话共享)" }
			},
			"required": ["note", "scope"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Note  string `json:"note"`
				Scope string `json:"scope"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			switch p.Scope {
			case "global":
				dir, err := settingsDir()
				if err != nil {
					return "", err
				}
				out, err := appendMemoryFile(dir, globalMemoryFile, "- "+p.Note)
				if err != nil {
					return "", err
				}
				return "已记住(全局记忆,所有对话共享)。当前 global_memory.md:\n" + out, nil
			case "project":
				ws := ctxWorkspace(ctx)
				out, err := appendMemoryFile(ws, memoryFile, "- "+p.Note)
				if err != nil {
					return "", err
				}
				return "已记住。当前 MEMORY.md:\n" + out, nil
			default:
				return "", fmt.Errorf("scope 必填,只能是 project 或 global")
			}
		},
	})

	registerTool(&Tool{
		Name:        "forget",
		Description: "从记忆(project = 当前工作区 MEMORY.md,global = 全局记忆)中删除包含指定关键字的事实条目(整行删除)。scope 必填:project 或 global。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"keyword": { "type": "string", "description": "要删除的记忆条目中的关键字,如 \"简体中文\"" },
				"scope": { "type": "string", "enum": ["project", "global"], "description": "必填:project = 当前工作区记忆;global = 全局记忆" }
			},
			"required": ["keyword", "scope"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Keyword string `json:"keyword"`
				Scope   string `json:"scope"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Keyword) == "" {
				return "", fmt.Errorf("keyword 不能为空")
			}
			var dir, name, label string
			switch p.Scope {
			case "project":
				ws := ctxWorkspace(ctx)
				if ws == "" {
					return "", fmt.Errorf("当前对话无工作区")
				}
				dir, name, label = ws, memoryFile, "MEMORY.md"
			case "global":
				d, err := settingsDir()
				if err != nil {
					return "", err
				}
				dir, name, label = d, globalMemoryFile, "global_memory.md"
			default:
				return "", fmt.Errorf("scope 必填,只能是 project 或 global")
			}
			removed, remaining, err := removeMemoryLines(dir, name, p.Keyword)
			if err != nil {
				return "", err
			}
			if removed == 0 {
				return fmt.Sprintf("未找到包含 %q 的记忆条目", p.Keyword), nil
			}
			return fmt.Sprintf("已删除 %d 条包含 %q 的记忆(%s)。剩余内容:\n%s", removed, p.Keyword, label, remaining), nil
		},
	})
}
