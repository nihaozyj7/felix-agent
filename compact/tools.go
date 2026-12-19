package compact

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

/* ================= 压缩子 agent 的工具集 =================
 *
 * 只有五个工具,全部限制在沙箱内:ls(看有什么)、read(读内容)、grep(定位)、
 * write/edit(写笔记与产物)。没有命令、网络、项目工作区访问,也不走宿主的
 * 权限询问——子 agent 永远不需要用户确认。
 */

// readPageChars read 单次返回的字符预算(约 32KB):一页足够看清结构,
// 又不会让子 agent 自己的窗口被一次读取吃满。
const readPageChars = 32000

// readMoreHint 未读完时的续读提示。它同时是「这一页没读到底」的判据:
// 压缩子 agent 的「读完即占位」必须靠它区分「读完了」与「只读了一页」,
// 改文案要同步 agent.go 的占位条件。
const readMoreHint = "继续读请传 start_line="

// grepMaxHits 单次 grep 最多返回的命中行数。
const grepMaxHits = 200

// Tool 一个压缩子 agent 可用的工具。
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	Handler     func(ctx context.Context, args json.RawMessage) (string, error)
}

// Coverage 记录「哪些输入段的原文被读到过结尾」。
//
// 它是产物校验的依据:区间内有回合从未被读到结尾,就说明子 agent 跳着看完了
// 整段历史、只凭首尾编摘要——那正是这套机制要避免的老毛病。
type Coverage struct {
	mu   sync.Mutex
	done map[string]bool
}

// NewCoverage 创建覆盖记录器。
func NewCoverage() *Coverage {
	return &Coverage{done: make(map[string]bool)}
}

// Mark 记下某个沙箱相对路径已被读到结尾。
func (c *Coverage) Mark(rel string) {
	if c == nil || rel == "" {
		return
	}
	c.mu.Lock()
	c.done[rel] = true
	c.mu.Unlock()
}

// Snapshot 返回已读标记的副本。
func (c *Coverage) Snapshot() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]bool, len(c.done))
	for k, v := range c.done {
		out[k] = v
	}
	return out
}

// Missing 返回 from 中仍未读到结尾的条目(保持传入顺序)。
func (c *Coverage) Missing(from []string) []string {
	done := c.Snapshot()
	var out []string
	for _, p := range from {
		if !done[p] {
			out = append(out, p)
		}
	}
	return out
}

// NewTools 构造压缩子 agent 的全部工具,全部绑定到沙箱 sb 与覆盖记录器 cov。
func NewTools(sb *Sandbox, cov *Coverage) []*Tool {
	return []*Tool{
		lsTool(sb),
		readTool(sb, cov),
		grepTool(sb),
		writeTool(sb),
		editTool(sb),
	}
}

// Schemas 把工具列表渲染成 OpenAI function-calling 的 tools 参数。
func Schemas(tools []*Tool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := t.Schema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		if _, ok := schema["type"]; !ok {
			schema["type"] = "object"
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  schema,
			},
		})
	}
	return out
}

// Find 按名查找工具。
func Find(tools []*Tool, name string) *Tool {
	for _, t := range tools {
		if t.Name == name {
			return t
		}
	}
	return nil
}

/* ---------------- ls ---------------- */

func lsTool(sb *Sandbox) *Tool {
	return &Tool{
		Name:        "ls",
		Description: "列出压缩工作区目录内容。path 形如 input/、scratch/、out/、notes/ 或以它们开头;depth 控制递归层级(0=仅本层)。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":  map[string]any{"type": "string", "description": "目录路径,如 input/ 或 input/(留空=input/)"},
				"depth": map[string]any{"type": "integer", "description": "可选:递归层级,0=仅当前层"},
			},
			"required": []string{},
		},
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path  string `json:"path"`
				Depth int    `json:"depth"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			rel := strings.TrimSpace(p.Path)
			if rel == "" {
				rel = AreaInput + "/"
			}
			if AreaOf(rel) == "" {
				return "", fmt.Errorf("path 必须以 input/、scratch/、out/ 或 notes/ 开头(收到 %q)", rel)
			}
			full, err := sb.Resolve(rel, false)
			if err != nil {
				return "", err
			}
			if p.Depth < 0 {
				p.Depth = 0
			}
			var sb2 strings.Builder
			n := 0
			walkErr := walkLimited(full, p.Depth, func(path string, info os.FileInfo) bool {
				if n >= 500 {
					return false
				}
				name := sb.Rel(path)
				if name == "" {
					name = path
				}
				if info.IsDir() {
					name += "/"
				} else {
					name = fmt.Sprintf("%s(%d 字节)", name, info.Size())
				}
				sb2.WriteString(name)
				sb2.WriteString("\n")
				n++
				return true
			})
			if walkErr != nil {
				return "", walkErr
			}
			if n == 0 {
				return "(空目录)", nil
			}
			if n >= 500 {
				sb2.WriteString("…(已达 500 条上限,用 filter/更具体的路径收窄)")
			}
			return strings.TrimRight(sb2.String(), "\n"), nil
		},
	}
}

// walkLimited 以 depth 层递归遍历目录;visit 返回 false 时提前结束。
func walkLimited(root string, depth int, visit func(path string, info os.FileInfo) bool) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("读取目录失败: %w", err)
	}
	if depth == 0 {
		for _, e := range entries {
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			if !visit(filepath.Join(root, e.Name()), info) {
				return nil
			}
		}
		return nil
	}
	for _, e := range entries {
		full := filepath.Join(root, e.Name())
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if !visit(full, info) {
			return nil
		}
		if e.IsDir() {
			next := depth - 1
			if next < 0 {
				next = 0
			}
			if err := walkLimited(full, next, visit); err != nil {
				continue
			}
		}
	}
	return nil
}

/* ---------------- read ---------------- */

func readTool(sb *Sandbox, cov *Coverage) *Tool {
	return &Tool{
		Name:        "read",
		Description: "读取压缩工作区内的文件,按行号区间返回(输出带行号与总行数)。读完一个 input/ 段的最后一行才算「这段已读」,未读完时按返回末尾的提示继续翻页。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "文件路径,如 input/0001.md"},
				"start_line": map[string]any{"type": "integer", "description": "可选:起始行号(从 1 开始,默认 1)"},
				"end_line":   map[string]any{"type": "integer", "description": "可选:结束行号(含);缺省读到预算上限或文件末尾"},
			},
			"required": []string{"path"},
		},
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path      string `json:"path"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, err := sb.Resolve(p.Path, false)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", fmt.Errorf("读取失败: %w", err)
			}
			if !utf8.Valid(data) || slices.Contains(data, 0) {
				return fmt.Sprintf("(%s 是二进制文件,%d 字节,不返回内容)", p.Path, len(data)), nil
			}
			lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			// 末尾换行会产生一个空元素,不算一行
			if n := len(lines); n > 0 && lines[n-1] == "" {
				lines = lines[:n-1]
			}
			total := len(lines)
			if total == 0 {
				cov.Mark(sb.Rel(full))
				return fmt.Sprintf("(%s 是空文件)", p.Path), nil
			}
			start := p.StartLine
			if start < 1 {
				start = 1
			}
			if start > total {
				return "", fmt.Errorf("start_line=%d 超出文件总行数 %d", start, total)
			}
			end := p.EndLine
			if end <= 0 || end > total {
				end = total
			}
			if end < start {
				return "", fmt.Errorf("end_line=%d 小于 start_line=%d", end, start)
			}
			// 按字符预算截断(宽度按行号前缀估算),保证单页不会吃满子 agent 的窗口
			var b strings.Builder
			used := 0
			last := start
			for i := start; i <= end; i++ {
				row := fmt.Sprintf("%5d: %s\n", i, lines[i-1])
				if used+len([]rune(row)) > readPageChars && i > start {
					break
				}
				b.WriteString(row)
				used += len([]rune(row))
				last = i
			}
			head := fmt.Sprintf("%s(共 %d 行,以下为行 %d-%d)\n", p.Path, total, start, last)
			if last >= total {
				cov.Mark(sb.Rel(full))
				return head + b.String(), nil
			}
			return head + b.String() + fmt.Sprintf("…(还有 %d 行;%s%d)", total-last, readMoreHint, last+1), nil
		},
	}
}

/* ---------------- grep ---------------- */

func grepTool(sb *Sandbox) *Tool {
	return &Tool{
		Name:        "grep",
		Description: "在压缩工作区里按正则搜索文本(不区分大小写),返回「文件:行号:内容」。用来定位「哪一段提到过某个文件/报错/决定」,避免逐段通读。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{"type": "string", "description": "正则表达式(简单关键字也可以)"},
				"path":    map[string]any{"type": "string", "description": "可选:搜索起点,默认 input/"},
			},
			"required": []string{"pattern"},
		},
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Pattern string `json:"pattern"`
				Path    string `json:"path"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Pattern) == "" {
				return "", fmt.Errorf("pattern 不能为空")
			}
			re, err := regexp.Compile("(?i)" + p.Pattern)
			if err != nil {
				return "", fmt.Errorf("正则无效: %v", err)
			}
			rel := strings.TrimSpace(p.Path)
			if rel == "" {
				rel = AreaInput + "/"
			}
			if AreaOf(rel) == "" {
				return "", fmt.Errorf("path 必须以 input/、scratch/、out/ 或 notes/ 开头(收到 %q)", rel)
			}
			root, err := sb.Resolve(rel, false)
			if err != nil {
				return "", err
			}
			var hits []string
			var scan func(dir string)
			scan = func(dir string) {
				entries, rerr := os.ReadDir(dir)
				if rerr != nil {
					return
				}
				for _, e := range entries {
					if len(hits) >= grepMaxHits {
						return
					}
					full := filepath.Join(dir, e.Name())
					if e.IsDir() {
						scan(full)
						continue
					}
					if info, ierr := e.Info(); ierr != nil || info.Size() > 4<<20 {
						continue
					}
					data, rerr2 := os.ReadFile(full)
					if rerr2 != nil || !utf8.Valid(data) || slices.Contains(data, 0) {
						continue
					}
					name := sb.Rel(full)
					for i, line := range strings.Split(string(data), "\n") {
						if len(hits) >= grepMaxHits {
							return
						}
						if re.MatchString(line) {
							trimmed := strings.TrimSpace(line)
							if len([]rune(trimmed)) > 300 {
								trimmed = string([]rune(trimmed)[:300]) + "…"
							}
							hits = append(hits, fmt.Sprintf("%s:%d: %s", name, i+1, trimmed))
						}
					}
				}
			}
			if info, serr := os.Stat(root); serr == nil && !info.IsDir() {
				data, rerr := os.ReadFile(root)
				if rerr != nil {
					return "", fmt.Errorf("读取失败: %w", rerr)
				}
				for i, line := range strings.Split(string(data), "\n") {
					if re.MatchString(line) {
						hits = append(hits, fmt.Sprintf("%s:%d: %s", sb.Rel(root), i+1, strings.TrimSpace(line)))
					}
				}
			} else {
				scan(root)
			}
			if len(hits) == 0 {
				return "(无命中)", nil
			}
			sort.Strings(hits)
			out := strings.Join(hits, "\n")
			if len(hits) >= grepMaxHits {
				out += fmt.Sprintf("\n…(已达 %d 条上限,请收窄 pattern 或 path)", grepMaxHits)
			}
			return out, nil
		},
	}
}

/* ---------------- write ---------------- */

func writeTool(sb *Sandbox) *Tool {
	return &Tool{
		Name:        "write",
		Description: "写入压缩工作区内的文件(覆盖原内容,父目录自动创建)。笔记写 notes/,最终产物写 out/chapter.json。input/ 只读不可写。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "目标文件路径,如 notes/0001.md 或 out/chapter.json"},
				"content": map[string]any{"type": "string", "description": "要写入的完整内容"},
			},
			"required": []string{"path", "content"},
		},
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path    string  `json:"path"`
				Content *string `json:"content"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if p.Content == nil {
				return "", fmt.Errorf("缺少字符串参数 content")
			}
			full, err := sb.Resolve(p.Path, true)
			if err != nil {
				return "", err
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return "", fmt.Errorf("创建目录失败: %w", err)
			}
			if err := os.WriteFile(full, []byte(*p.Content), 0o644); err != nil {
				return "", fmt.Errorf("写入失败: %w", err)
			}
			return fmt.Sprintf("已写入 %s(%d 字符)", p.Path, len([]rune(*p.Content))), nil
		},
	}
}

/* ---------------- edit ---------------- */

func editTool(sb *Sandbox) *Tool {
	return &Tool{
		Name:        "edit",
		Description: "对压缩工作区内的文件做精确文本替换(old → new)。old 必须与原文精确匹配;默认只替换第一处,replace_all=true 替换全部;new 传空字符串表示删除。",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        map[string]any{"type": "string", "description": "要修改的文件路径"},
				"old":         map[string]any{"type": "string", "description": "要被替换的原文(需精确匹配)"},
				"new":         map[string]any{"type": "string", "description": "替换成的内容;传空字符串表示删除"},
				"replace_all": map[string]any{"type": "boolean", "description": "可选:true 替换全部匹配"},
			},
			"required": []string{"path", "old", "new"},
		},
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path       string  `json:"path"`
				Old        string  `json:"old"`
				New        *string `json:"new"`
				ReplaceAll bool    `json:"replace_all"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if p.New == nil {
				return "", fmt.Errorf("缺少字符串参数 new")
			}
			if p.Old == "" {
				return "", fmt.Errorf("old 不能为空")
			}
			full, err := sb.Resolve(p.Path, true)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", fmt.Errorf("读取失败: %w", err)
			}
			text := string(data)
			n := strings.Count(text, p.Old)
			if n == 0 {
				return "", fmt.Errorf("old 未在文件中出现(需精确匹配,含换行与缩进)")
			}
			var next string
			if p.ReplaceAll {
				next = strings.ReplaceAll(text, p.Old, *p.New)
			} else {
				next = strings.Replace(text, p.Old, *p.New, 1)
			}
			if err := os.WriteFile(full, []byte(next), 0o644); err != nil {
				return "", fmt.Errorf("写入失败: %w", err)
			}
			if p.ReplaceAll {
				return fmt.Sprintf("已替换 %d 处", n), nil
			}
			return fmt.Sprintf("已替换 1 处(共 %d 处匹配;需要全部替换请传 replace_all=true)", n), nil
		},
	}
}
