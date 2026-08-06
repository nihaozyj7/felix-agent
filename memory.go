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

// workspaceMemory 汇总工作区记忆文本(AGENTS.md + MEMORY.md)
func workspaceMemory(ws string) string {
	var sb strings.Builder
	if a := strings.TrimSpace(readWorkspaceFile(ws, agentsFile)); a != "" {
		sb.WriteString("## 工作区指令(AGENTS.md)\n")
		sb.WriteString(a)
		sb.WriteString("\n\n")
	}
	if m := strings.TrimSpace(readWorkspaceFile(ws, memoryFile)); m != "" {
		sb.WriteString("## 工作区记忆(MEMORY.md)\n")
		sb.WriteString(m)
		sb.WriteString("\n")
	}
	return sb.String()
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

/* ---------------- remember / forget 工具 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "remember",
		Description: "把一条持久事实追加到工作区记忆(MEMORY.md),未来每轮对话都会携带。适合记录用户偏好、项目约束、已完成的工作等。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"note": { "type": "string", "description": "要记住的事实,如 \"用户偏好简体中文回复\"" }
			},
			"required": ["note"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Note string `json:"note"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			ws := ctxWorkspace(ctx)
			out, err := appendMemoryFile(ws, memoryFile, "- "+p.Note)
			if err != nil {
				return "", err
			}
			return "已记住。当前 MEMORY.md:\n" + out, nil
		},
	})

	registerTool(&Tool{
		Name:        "forget",
		Description: "从工作区记忆(MEMORY.md)中删除包含指定关键字的事实条目(整行删除)。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"keyword": { "type": "string", "description": "要删除的记忆条目中的关键字,如 \"简体中文\"" }
			},
			"required": ["keyword"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Keyword string `json:"keyword"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Keyword) == "" {
				return "", fmt.Errorf("keyword 不能为空")
			}
			ws := ctxWorkspace(ctx)
			if ws == "" {
				return "", fmt.Errorf("当前对话无工作区")
			}
			path := filepath.Join(ws, memoryFile)
			data, err := os.ReadFile(path)
			if err != nil {
				return "", fmt.Errorf("暂无记忆内容")
			}
			lines := strings.Split(string(data), "\n")
			var kept []string
			removed := 0
			for _, ln := range lines {
				if strings.Contains(ln, p.Keyword) {
					removed++
					continue
				}
				kept = append(kept, ln)
			}
			if removed == 0 {
				return fmt.Sprintf("未找到包含 %q 的记忆条目", p.Keyword), nil
			}
			newContent := strings.Join(kept, "\n")
			if err := rewriteMemoryFile(ws, memoryFile, newContent); err != nil {
				return "", err
			}
			return fmt.Sprintf("已删除 %d 条包含 %q 的记忆。剩余内容:\n%s", removed, p.Keyword, newContent), nil
		},
	})
}
