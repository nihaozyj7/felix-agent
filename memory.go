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
 *   - MEMORY.md  持久事实:由 memory 工具(action=add/remove)维护,同样注入 system prompt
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

// memoryConventionText 记忆约定出厂默认:来自可编辑片段 prompts/memory_convention.md。
// 运行时注入的是 promptText("memory_convention", nil)(支持用户覆盖),本变量供长度/
// 措辞断言使用。
var memoryConventionText = builtinPromptDefault("memory_convention")

// exploreDisciplineText 探索纪律出厂默认:来自可编辑片段 prompts/explore_discipline.md。
//
// 为什么常驻而不是靠 explore 技能按需 use_skill 加载(promptlab 实测结论):
//   - 技能正文的成本 = 正文长度 × 轮数,且 use_skill 本身要多一次完整往返(约 4k token);
//   - 把同样的纪律直接放进 system prompt(130 字/轮,且属稳定前缀、首次后基本命中缓存),
//     实测 prompt tokens −8%、read 字节 −24%、引用数 +75%,召回不变。
//
// 措辞与 docs/promptlab 实测有效的版本一致;改动后需重跑 TestLabExploreInline 复核。
var exploreDisciplineText = builtinPromptDefault("explore_discipline")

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
	// 恒常追加:即使 AGENTS.md / MEMORY.md 都为空,也引导模型首次使用 memory(action=add)
	// (内容来自可编辑片段 prompts/memory_convention.md,用户可覆盖)
	sb.WriteString(promptText("memory_convention", nil))
	sb.WriteString("\n")
	// 探索纪律同样恒常:措辞固定,构成稳定前缀(改动会让所有对话缓存失效一次)
	if exploreDisciplineInline {
		sb.WriteString(promptText("explore_discipline", nil))
		sb.WriteString("\n")
	}
	return sb.String()
}

// 记忆体积预算:记忆全量注入 system prompt(每轮固定成本),必须有硬上限。
// 超限时拒绝写入并提示先 memory(action=remove) 精简,让模型自己收敛,而不是无限膨胀。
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
		return prev, fmt.Errorf("记忆已达体积上限(%d/%d 字节,当前已用 %d 字节),拒绝写入:记忆每轮全量注入 system prompt,体积必须有界。请用 memory(action=replace) 把同类条目合并改写短,或 memory(action=remove) 删掉过时条目,再重新写入。当前条目清单(字节数 | 正文):\n%s", len(out), limit, len(prev), memoryEntryList(prev))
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

// memoryEntryList 把记忆内容整理成条目清单(每条一行:字节数 + 正文前 60 字)。
//
// 体积超限或关键字没命中时回填这份清单,而不是只报一句「超限 / 没找到」:
// 模型看不到现有条目就只能盲猜该删哪条,往往删掉最该保留的那条。
func memoryEntryList(content string) string {
	var sb strings.Builder
	for _, ln := range strings.Split(content, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		fmt.Fprintf(&sb, "  - [%d 字节] %s\n", len(ln), truncate(t, 60))
	}
	if sb.Len() == 0 {
		return "  (空)\n"
	}
	return sb.String()
}

// memoryTarget 解析 scope 对应的记忆文件:project = 工作区 MEMORY.md,
// global = %AppData%\Felix\global_memory.md。label 用于回给模型的文案。
func memoryTarget(ctx context.Context, scope string) (dir, name, label string, err error) {
	switch scope {
	case "project":
		ws := ctxWorkspace(ctx)
		if ws == "" {
			return "", "", "", fmt.Errorf("当前对话无工作区")
		}
		return ws, memoryFile, "MEMORY.md", nil
	case "global":
		d, err := settingsDir()
		if err != nil {
			return "", "", "", err
		}
		return d, globalMemoryFile, "global_memory.md", nil
	default:
		return "", "", "", fmt.Errorf("scope 必填,只能是 project 或 global")
	}
}

// replaceMemoryLine 把唯一一条包含 keyword 的条目整行改成新正文,返回改写后的全文。
//
// 命中 0 条或多条都报错并回填条目清单:记忆是常驻 system prompt 的破坏性资产,
// 宁可让模型换一个更精确的关键字,也不要它一键改掉多条。
// 改写后仍受体积预算约束(合并同类条目反而可能把两条并成一条更长的正文)。
func replaceMemoryLine(dir, name, keyword, note string) (string, error) {
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("暂无记忆内容,没有可改写的条目;要新增请用 action=add")
	}
	content := string(data)
	lines := strings.Split(content, "\n")
	hits, idx := 0, -1
	for i, ln := range lines {
		if strings.Contains(ln, keyword) {
			hits++
			idx = i
		}
	}
	if hits == 0 {
		return "", fmt.Errorf("未找到包含 %q 的条目,未做任何改动。当前条目清单(字节数 | 正文):\n%s", keyword, memoryEntryList(content))
	}
	if hits > 1 {
		return "", fmt.Errorf("关键字 %q 命中 %d 条,为避免误改已中止:请换一个更精确的关键字。当前条目清单(字节数 | 正文):\n%s", keyword, hits, memoryEntryList(content))
	}
	lines[idx] = "- " + strings.TrimSpace(note)
	out := strings.Join(lines, "\n")
	if limit := memoryBudget(name); limit > 0 && len(out) > limit {
		return "", fmt.Errorf("改写后仍超体积上限(%d/%d 字节),拒绝写入:请先用 action=remove 删掉过时条目,或把新正文写短。当前条目清单(字节数 | 正文):\n%s", len(out), limit, memoryEntryList(out))
	}
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		return "", err
	}
	return out, nil
}

/* ---------------- memory 工具(action=add / replace / remove) ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "memory",
		Description: "读写长期记忆(每轮对话都会携带)。action=add 追加一条事实、action=replace 按关键字定位单条并改写正文(合并同类条目用)、action=remove 按关键字删除条目(整行);scope:project = 当前对话工作区的 MEMORY.md,global = 全局记忆(所有对话共享)。体积超限或关键字没命中时会回填现有条目清单。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["add", "replace", "remove"], "description": "操作:add 追加事实、replace 按关键字定位单条改写成 note、remove 按关键字删除" },
				"scope": { "type": "string", "enum": ["project", "global"], "description": "project = 当前工作区记忆;global = 全局记忆(所有对话共享)" },
				"note": { "type": "string", "description": "add/replace 用:要记住的事实,如 \"用户偏好简体中文回复\"(replace 时是整条新正文,会替换掉旧行)" },
				"keyword": { "type": "string", "description": "replace/remove 用:定位记忆条目的关键字,如 \"简体中文\";replace 要求恰好命中 1 条" }
			},
			"required": ["action", "scope"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action  string `json:"action"`
				Scope   string `json:"scope"`
				Note    string `json:"note"`
				Keyword string `json:"keyword"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			switch strings.TrimSpace(p.Action) {
			case "add":
				{
					if strings.TrimSpace(p.Note) == "" {
						return "", fmt.Errorf("note 不能为空")
					}
					dir, name, label, err := memoryTarget(ctx, p.Scope)
					if err != nil {
						return "", err
					}
					out, err := appendMemoryFile(dir, name, "- "+p.Note)
					if err != nil {
						return "", err
					}
					if name == globalMemoryFile {
						return "已记住(全局记忆,所有对话共享)。当前 " + label + ":\n" + out, nil
					}
					return "已记住。当前 " + label + ":\n" + out, nil
				}
			case "replace":
				{
					if strings.TrimSpace(p.Keyword) == "" {
						return "", fmt.Errorf("keyword 不能为空(replace 用它定位要改写的那个条目)")
					}
					if strings.TrimSpace(p.Note) == "" {
						return "", fmt.Errorf("note 不能为空(replace 需要整条新正文)")
					}
					dir, name, label, err := memoryTarget(ctx, p.Scope)
					if err != nil {
						return "", err
					}
					out, err := replaceMemoryLine(dir, name, p.Keyword, p.Note)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("已改写 1 条包含 %q 的记忆。当前 %s:\n%s", p.Keyword, label, out), nil
				}
			case "remove":
				{
					if strings.TrimSpace(p.Keyword) == "" {
						return "", fmt.Errorf("keyword 不能为空")
					}
					dir, name, label, err := memoryTarget(ctx, p.Scope)
					if err != nil {
						return "", err
					}
					removed, remaining, err := removeMemoryLines(dir, name, p.Keyword)
					if err != nil {
						return "", err
					}
					if removed == 0 {
						return fmt.Sprintf("未找到包含 %q 的记忆条目,未做任何改动。当前条目清单(字节数 | 正文):\n%s", p.Keyword, memoryEntryList(readWorkspaceFile(dir, name))), nil
					}
					return fmt.Sprintf("已删除 %d 条包含 %q 的记忆(%s)。剩余内容:\n%s", removed, p.Keyword, label, remaining), nil
				}
			default:
				return "", fmt.Errorf("action 必须是 add / replace / remove,收到 %q", p.Action)
			}
		},
	})
}
