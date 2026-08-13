package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

/* ================= 内置工具:agent 可调用的能力 =================
 *
 * 工具分两类:
 *   - 内置工具:ls / read / write / grep / remember / forget / use_skill
 *   - MCP 工具:由 mcp.go 从已连接 server 的 tools/list 收集,命名 mcp__<server>__<tool>
 *
 * 工作区所有权:写入类工具(write / replace / multi_edit)默认只允许落在
 * 当前对话的工作区内;remember / forget 除工作区 MEMORY.md 外可写全局记忆(白名单)。
 */

// ToolHandler 工具执行函数。ctx 中带 agentCtxKey("workspace") 等工作区信息。
type ToolHandler func(ctx context.Context, args json.RawMessage) (string, error)

// Tool 一个工具的完整定义
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	ReadOnly    bool            `json:"readOnly"`  // 只读工具默认放行(参考 reasonix 权限模型)
	AlwaysAsk   bool            `json:"alwaysAsk"` // 危险工具(如 run_command):除 yolo 外必须用户确认
	Schema      json.RawMessage `json:"schema"`    // OpenAI function parameters JSON Schema
	Handler     ToolHandler     `json:"-"`
}

/* ---------------- 内置工具注册 ---------------- */

var builtinTools []*Tool

func registerTool(t *Tool) { builtinTools = append(builtinTools, t) }

func init() {
	registerTool(&Tool{
		Name:        "ls",
		Description: "列出目录内容(默认不递归,列当前目录的直接子项)。返回条目名称与大小;不显示 git 内部目录(.git)与对话数据(conversation.json);默认按工作区 .gitignore 过滤被排除的文件/路径。传 depth 递归:1=含一层子目录内容,N=含 N 层,负数=无限递归;大目录截断 200 项。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "目录路径;支持相对路径(相对当前对话工作区,如 \"docs\" 或 \"./docs\")或绝对路径;留空表示工作区根目录" },
				"depth": { "type": "number", "description": "可选:递归层级。0/缺省=仅当前目录;1=含一层子目录内容;N=含 N 层;负数=无限递归" }
			},
			"required": []
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path  string `json:"path"`
				Depth int    `json:"depth"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			dir := p.Path
			if strings.TrimSpace(dir) == "" {
				dir = ctxWorkspace(ctx)
				if dir == "" {
					return "", fmt.Errorf("缺少 path 且当前对话无工作区")
				}
			} else {
				/* 相对路径(裸文件名 / ./ 前缀)一律锚定当前对话工作区;绝对路径原样 */
				var rerr error
				dir, rerr = resolveInWorkspace(ctx, dir)
				if rerr != nil {
					return "", rerr
				}
			}
			/* git 内部目录(路径段含 .git)不允许列出,防止穿透读取对象库 */
			if pathHasGitSegment(dir) {
				return "", fmt.Errorf("%s 是 git 内部目录,不允许列出", dir)
			}
			/* .gitignore 匹配器:仅当列出根位于工作区内时生效(模式相对工作区根) */
			var matcher gitignore.Matcher
			if ws := ctxWorkspace(ctx); ws != "" && pathInWorkspace(ws, dir) {
				if m, merr := loadGitignoreMatcher(ws); merr == nil && m != nil {
					matcher = m
				}
			}
			/* 递归层级:直接子项=第1层;depth<0 无限 */
			depthLimit := p.Depth + 1
			if p.Depth < 0 {
				depthLimit = 1 << 30
			}
			// 大目录只回填前 200 项,避免一次回填海量行
			const maxEntries = 200
			names := make([]string, 0, maxEntries)
			omitted := 0
			hidden := 0
			err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil // 跳过无法访问的条目
				}
				if path == dir {
					return nil
				}
				rel, rerr := filepath.Rel(dir, path)
				if rerr != nil {
					return nil
				}
				relSlash := filepath.ToSlash(rel)
				segCount := len(strings.Split(relSlash, "/"))
				/* 超出递归层级:目录跳过整个子树,文件忽略 */
				if segCount > depthLimit {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				/* 隐藏 git 内部目录与对话数据(对话快照),避免泄露消息内容与版本库细节 */
				if d.IsDir() && d.Name() == ".git" {
					hidden++
					return filepath.SkipDir
				}
				if !d.IsDir() && d.Name() == convSnapshotFile {
					hidden++
					return nil
				}
				/* .gitignore 过滤(路径相对工作区根) */
				if matcher != nil {
					wsRel := relSlash
					if ws := ctxWorkspace(ctx); ws != "" {
						if wr, werr := filepath.Rel(ws, path); werr == nil {
							wsRel = filepath.ToSlash(wr)
						}
					}
					if matcher.Match(strings.Split(wsRel, "/"), d.IsDir()) {
						if d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
				}
				if len(names) >= maxEntries {
					omitted++
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				info, _ := d.Info()
				size := int64(-1)
				if info != nil && !d.IsDir() {
					size = info.Size()
				}
				name := relSlash
				if d.IsDir() {
					name += "/"
				}
				if size >= 0 {
					names = append(names, fmt.Sprintf("%s\t(%d bytes)", name, size))
				} else {
					names = append(names, name)
				}
				/* 已达最大深度:收下该目录但不进入其子树 */
				if d.IsDir() && segCount >= depthLimit {
					return filepath.SkipDir
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			sort.Strings(names)
			note := ""
			if omitted > 0 {
				note += fmt.Sprintf("…(其余 %d 项省略)", omitted)
			}
			if hidden > 0 {
				if note != "" {
					note += "\n"
				}
				note += fmt.Sprintf("(已隐藏 %d 项:git 内部与对话数据)", hidden)
			}
			if note != "" {
				note = "\n" + note
			}
			return "目录 " + dir + " 共 " + fmt.Sprintf("%d", len(names)) + " 项:" + note + "\n" + strings.Join(names, "\n"), nil
		},
	})

	registerTool(&Tool{
		Name:        "read",
		Description: "读取文件内容。路径可以相对工作区(如 \"notes.txt\")或绝对路径。默认返回全文(超过 200KB 截断);传 start_line/end_line 按行号区间读取,输出每行带「行号: 内容」前缀(与 grep 一致),适合精确定位代码段与翻页大文件/工具结果缓存。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径(相对工作区或绝对路径)" },
				"start_line": { "type": "number", "description": "可选:起始行号(从 1 开始)。与 end_line 任传一个即启用按行读取,输出每行带「行号: 内容」前缀(与 grep 一致)" },
				"end_line": { "type": "number", "description": "可选:结束行号(从 1 开始,含)。缺省读到文件末尾;输出超 20000 字符自动截断,可继续用 start_line 翻页" }
			},
			"required": ["path"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path      string `json:"path"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, err := resolveInWorkspace(ctx, p.Path)
			if err != nil {
				return "", err
			}
			// 行号模式(传了 start_line 或 end_line):按行号区间读取,输出带「行号: 内容」前缀
			if p.StartLine > 0 || p.EndLine > 0 {
				info, serr := os.Stat(full)
				if serr != nil {
					return "", serr
				}
				if info.IsDir() {
					return "", fmt.Errorf("%s 是目录,请用 ls 查看", p.Path)
				}
				if info.Size() > 2<<20 {
					return "", fmt.Errorf("文件过大(超过 2MB),无法按行读取")
				}
				data, rerr := os.ReadFile(full)
				if rerr != nil {
					return "", rerr
				}
				return formatLines(data, p.StartLine, p.EndLine)
			}
			const limit = 200 << 10
			// 先预检大小,避免一次性把数百 MB 文件读进内存
			if info, serr := os.Stat(full); serr != nil {
				return "", serr
			} else if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,请用 ls 查看", p.Path)
			} else if info.Size() > limit {
				f, ferr := os.Open(full)
				if ferr != nil {
					return "", ferr
				}
				defer f.Close()
				data, rerr := io.ReadAll(io.LimitReader(f, limit))
				if rerr != nil {
					return "", rerr
				}
				return string(data) + "\n…(文件过大,已截断前 200KB)", nil
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			return string(data), nil
		},
	})

	registerTool(&Tool{
		Name:        "write",
		Description: "整体写入文件(覆盖原内容,不是局部文本编辑,局部修改请用 replace / multi_edit)。参数传对象 {files: [...]},files 为要写入的文件列表,每项 {path, content};如 {\"files\":[{\"path\":\"notes/plan.md\",\"content\":\"...\"}]},可一次写多个文件。路径必须位于当前对话的工作区内(工作区所有权),父目录不存在时自动创建。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"files": {
					"type": "array",
					"description": "要写入的文件列表,每项 {path, content}",
					"items": {
						"type": "object",
						"properties": {
							"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区,如 \"notes/plan.md\")或工作区内绝对路径" },
							"content": { "type": "string", "description": "要写入的完整内容" }
						},
						"required": ["path", "content"]
					},
					"minItems": 1
				}
			},
			"required": ["files"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var body struct {
				Files []struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				} `json:"files"`
			}
			if err := json.Unmarshal(args, &body); err != nil {
				return "", err
			}
			files := body.Files
			if len(files) == 0 {
				return "", fmt.Errorf("files 数组至少需要 1 项(每项含 path 与 content)")
			}
			// 先解析并校验全部目标(工作区所有权),避免写了一半才发现路径非法
			type target struct {
				rel   string
				full  string
				chars int
			}
			targets := make([]target, 0, len(files))
			for i, f := range files {
				if strings.TrimSpace(f.Path) == "" {
					return "", fmt.Errorf("第 %d 项缺少 path", i+1)
				}
				full, err := resolveWritePath(ctx, f.Path)
				if err != nil {
					return "", fmt.Errorf("第 %d 项(%s): %v", i+1, f.Path, err)
				}
				targets = append(targets, target{rel: f.Path, full: full, chars: len([]rune(f.Content))})
			}
			// 逐个写入
			var sb strings.Builder
			for i, tg := range targets {
				if err := os.MkdirAll(filepath.Dir(tg.full), 0o755); err != nil {
					return "", fmt.Errorf("第 %d 项(%s)建目录失败: %v", i+1, tg.rel, err)
				}
				if err := os.WriteFile(tg.full, []byte(files[i].Content), 0o644); err != nil {
					return "", fmt.Errorf("第 %d 项(%s)写入失败: %v", i+1, tg.rel, err)
				}
				noteChangedFile(ctx, tg.full)
				if i > 0 {
					sb.WriteString("\n")
				}
				fmt.Fprintf(&sb, "已写入 %s(%d 字符)", tg.rel, tg.chars)
			}
			return sb.String(), nil
		},
	})

	registerTool(&Tool{
		Name:        "grep",
		Description: "在目录下按关键字递归搜索文本(支持简单正则)。返回匹配的文件:行号:内容,上限 60 条。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"pattern": { "type": "string", "description": "搜索的正则表达式" },
				"dir": { "type": "string", "description": "搜索目录;支持相对路径(相对当前对话工作区,如 \"src\" 或 \"./src\")或绝对路径;留空表示工作区根目录" }
			},
			"required": ["pattern"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Pattern string `json:"pattern"`
				Dir     string `json:"dir"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Pattern) == "" {
				return "", fmt.Errorf("pattern 不能为空")
			}
			dir := p.Dir
			if strings.TrimSpace(dir) == "" {
				dir = ctxWorkspace(ctx)
				if dir == "" {
					return "", fmt.Errorf("缺少 dir 且当前对话无工作区")
				}
			} else {
				/* 相对路径(裸文件名 / ./ 前缀)一律锚定当前对话工作区;绝对路径原样 */
				var rerr error
				dir, rerr = resolveInWorkspace(ctx, dir)
				if rerr != nil {
					return "", rerr
				}
			}
			re, err := compileRegex(p.Pattern)
			if err != nil {
				return "", err
			}
			var out []string
			err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					// 跳过 .git / node_modules 等目录,不进入遍历
					if isSkipDir(d.Name()) {
						return filepath.SkipDir
					}
					return nil
				}
				if len(out) >= 60 {
					return filepath.SkipAll
				}
				info, _ := d.Info()
				if info != nil && info.Size() > 2<<20 {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return nil
				}
				lines := strings.Split(string(data), "\n")
				for i, line := range lines {
					if re.MatchString(line) {
						rel, _ := filepath.Rel(dir, path)
						out = append(out, fmt.Sprintf("%s:%d: %s", rel, i+1, truncate(strings.TrimSpace(line), 120)))
						if len(out) >= 60 {
							break
						}
					}
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			if len(out) == 0 {
				return "未找到匹配", nil
			}
			return fmt.Sprintf("共 %d 条匹配:\n%s", len(out), strings.Join(out, "\n")), nil
		},
	})

	registerTool(&Tool{
		Name:        "replace",
		Description: "在文件中做精确文本替换(读取 → 替换指定片段 → 写回)。old 必须精确匹配文件中的原文;若 old 出现多次,默认只替换第一处(返回会提示共匹配 X 处);需要全部替换时传 replace_all:true。new 为空表示删除该片段(要删除大段内容时,把目标范围原文作为 old、new 留空即可)。仅限当前对话工作区内的文件。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区)或工作区内绝对路径" },
				"old": { "type": "string", "description": "要被替换的原文(必须精确匹配,含换行用 \n)" },
				"new": { "type": "string", "description": "替换成的新内容;留空表示删除该片段" },
				"replace_all": { "type": "boolean", "description": "可选:true = 替换所有匹配处;默认 false 时多处匹配只替换第一处" }
			},
			"required": ["path", "old"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path       string `json:"path"`
				Old        string `json:"old"`
				New        string `json:"new"`
				ReplaceAll bool   `json:"replace_all"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			if p.Old == "" {
				return "", fmt.Errorf("old(要替换的原文)不能为空")
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", fmt.Errorf("无法访问 %s: %v", p.Path, err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,replace 只支持文件", p.Path)
			}
			if info.Size() > 2<<20 {
				return "", fmt.Errorf("文件过大(超过 2MB),请改用 run_command 或分片处理")
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			content := string(data)
			replaced, matched, count, err := applyReplace(content, p.Old, p.New, p.ReplaceAll)
			if err != nil {
				return "", fmt.Errorf("%s: %v", p.Path, err)
			}
			if err := os.WriteFile(full, []byte(replaced), 0o644); err != nil {
				return "", err
			}
			noteChangedFile(ctx, full)
			// 多处匹配时提示实际替换范围:全部替换或只替换第一处
			note := "已替换 1 处"
			if matched > 1 {
				if count == matched {
					note = fmt.Sprintf("共匹配 %d 处,已全部替换", matched)
				} else {
					note = fmt.Sprintf("共匹配 %d 处,已替换第一处", matched)
				}
			}
			return fmt.Sprintf("%s:「%s」→「%s」(文件 %s)", note, truncate(p.Old, 40), truncate(p.New, 40), p.Path), nil
		},
	})

	registerTool(&Tool{
		Name:        "run_command",
		Description: "执行命令行命令(工作目录为当前对话工作区)。command、purpose(命令功能说明)、impact(可能造成的后果)三个参数都必填;timeout 超时秒数务必按命令耗时合理设置(不传默认 30 秒;编译/测试等长命令必须给足,上限 1800);属于危险操作,执行前需要用户确认。background=true 时后台启动:立即返回任务 id,进程与对话并行运行(适合启动游戏控制程序/服务器等长驻进程),后续用 read_background 读输出、kill_background 终止、wait_background 等待结束,后台任务不受 timeout 限制。执行结果只返回命令输出。",
		ReadOnly:    false,
		AlwaysAsk:   true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"command": { "type": "string", "description": "要执行的完整命令,如 \"dir\" 或 \"go test ./...\"" },
				"purpose": { "type": "string", "description": "执行这个命令的目的/功能说明" },
				"impact": { "type": "string", "description": "执行后可能造成的后果,如 \"会删除 build 目录下的产物\"" },
				"timeout": { "type": "number", "description": "可选:超时秒数。按命令耗时估计,如快速命令 5、编译 120、测试 300;不传默认 30 秒;上限 1800;background=true 时忽略" },
				"background": { "type": "boolean", "description": "可选:true = 后台启动长驻进程,立即返回任务 id,不等待执行结束" }
			},
			"required": ["command", "purpose", "impact"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Command string `json:"command"`
				Purpose string `json:"purpose"`
				Impact  string `json:"impact"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Command) == "" {
				return "", fmt.Errorf("command 不能为空")
			}
			if strings.TrimSpace(p.Purpose) == "" {
				return "", fmt.Errorf("purpose(命令功能说明)必填")
			}
			if strings.TrimSpace(p.Impact) == "" {
				return "", fmt.Errorf("impact(可能造成的后果)必填")
			}
			return runCommand(ctx, args)
		},
	})
}

/* ---------------- 工具辅助 ---------------- */

// pathHasGitSegment 判断路径是否位于 git 内部(任一路径段为 .git,
// 如 <工作区>/.git/objects)。用于 ls 等工具拦截穿透读取版本库内部。
func pathHasGitSegment(dir string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == ".git" {
			return true
		}
	}
	return false
}

// loadGitignoreMatcher 读目录下的 .gitignore,构建 gitignore 匹配器。
// 文件不存在或内容为空返回 (nil, nil);忽略空行与 # 注释行。
func loadGitignoreMatcher(dir string) (gitignore.Matcher, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return nil, nil
	}
	var patterns []gitignore.Pattern
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, gitignore.ParsePattern(line, nil))
	}
	if len(patterns) == 0 {
		return nil, nil
	}
	return gitignore.NewMatcher(patterns), nil
}

// toolAppFromCtx 从工具执行上下文取 App 实例(用于读设置/注册后台任务等;
// 取不到返回零值 App,保证工具层不崩溃)
func toolAppFromCtx(ctx context.Context) *App {
	if a, ok := ctx.Value(agentCtxKey("app")).(*App); ok && a != nil {
		return a
	}
	return &App{}
}

// formatLines 把文件内容按行号区间格式化输出:每行带「行号: 内容」前缀(1-based,与 grep 一致)。
// 空行保留(行号精确对应);Windows \r\n 的 \r 去掉;输出超 20K 字符截断,提示可继续用 start_line 翻页。
func formatLines(data []byte, from, to int) (string, error) {
	lines := strings.Split(string(data), "\n")
	// 文件以 \n 结尾时 split 会多出一个空串,不算行
	total := len(lines)
	if total > 0 && lines[total-1] == "" {
		total--
	}
	if from <= 0 {
		from = 1
	}
	if to <= 0 || to > total {
		to = total
	}
	if from > total {
		return fmt.Sprintf("(行号区间 %d-%d 超出范围;文件总行数 %d)", from, to, total), nil
	}
	if from > to {
		return "", fmt.Errorf("start_line(%d) 大于 end_line(%d)", from, to)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "(行号区间 %d-%d,共 %d 行;文件总行数 %d)\n", from, to, to-from+1, total)
	const maxChars = 20000
	for i := from - 1; i < to; i++ {
		s := fmt.Sprintf("%d: %s\n", i+1, strings.TrimSuffix(lines[i], "\r"))
		if sb.Len()+len(s) > maxChars {
			sb.WriteString("…(输出超 20000 字符已截断,可传 start_line 继续翻页)")
			break
		}
		sb.WriteString(s)
	}
	return sb.String(), nil
}

// resolveInWorkspace 把相对工作区/绝对路径解析为绝对路径。
// 相对路径一律锚定到当前对话工作区;绝对路径原样返回(只读工具允许)。
func resolveInWorkspace(ctx context.Context, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("相对路径需要当前对话工作区")
	}
	return filepath.Join(ws, filepath.Clean(p)), nil
}

// resolveWritePath 解析写工具的路径参数(工作区所有权约束):
// 相对路径锚定工作区;绝对路径原样保留(两者都经 secureWriteTarget 校验,
// 工作区外一律拒绝)。
func resolveWritePath(ctx context.Context, p string) (full string, err error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法写入")
	}
	if filepath.IsAbs(p) {
		/* 绝对路径:原样返回,由 secureWriteTarget 校验是否在工作区内 */
		full = filepath.Clean(p)
	} else {
		/* 相对路径(裸文件名 / ./ 前缀):锚定当前对话工作区 */
		full = filepath.Join(ws, filepath.Clean(p))
	}
	if err := secureWriteTarget(ws, full); err != nil {
		return "", err
	}
	return full, nil
}

// Attachment 附件(show_files 展示的文件;前端据此渲染文件卡片)
type Attachment struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Group string `json:"group,omitempty"`
	Intro string `json:"intro,omitempty"`
}

// ctxChangedFiles 取本次请求写工具成功修改过的文件列表(相对工作区路径)
func ctxChangedFiles(ctx context.Context) *[]string {
	if v, ok := ctx.Value(agentCtxKey("changedFiles")).(*[]string); ok {
		return v
	}
	return nil
}

// noteChangedFile 写工具成功修改文件后登记,供消息末尾以附件形式展示。
// 存相对工作区路径(去重)。
func noteChangedFile(ctx context.Context, full string) {
	lst := ctxChangedFiles(ctx)
	if lst == nil {
		return
	}
	rel := full
	if ws := ctxWorkspace(ctx); ws != "" {
		if r, err := filepath.Rel(ws, full); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
	}
	for _, f := range *lst {
		if f == rel {
			return
		}
	}
	*lst = append(*lst, rel)
}

// attachChangedFiles 把本次写操作变更的文件组装为 show_files 附件列表
// (已删除的文件跳过;按登记顺序展示)
func attachChangedFiles(ctx context.Context) []Attachment {
	lst := ctxChangedFiles(ctx)
	if lst == nil {
		return nil
	}
	out := make([]Attachment, 0, len(*lst))
	for _, rel := range *lst {
		full := rel
		if !filepath.IsAbs(full) {
			full = filepath.Join(ctxWorkspace(ctx), rel)
		}
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			out = append(out, Attachment{Path: full, Name: filepath.Base(full), Size: info.Size()})
		}
	}
	return out
}

// attsNames 提取附件文件名列表(供工具结果文案展示)
func attsNames(atts []Attachment) []string {
	names := make([]string, 0, len(atts))
	for _, a := range atts {
		names = append(names, a.Name)
	}
	return names
}

func isSkipDir(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range []string{".git", "node_modules", ".cache", "__pycache__"} {
		if lower == s {
			return true
		}
	}
	return false
}

// builtinToolSchemas 返回供模型使用的全部内置工具 schema(OpenAI tools 格式)
func builtinToolSchemas() []map[string]any {
	out := make([]map[string]any, 0, len(builtinTools))
	for _, t := range builtinTools {
		var schema map[string]any
		if err := json.Unmarshal(t.Schema, &schema); err != nil {
			schema = map[string]any{"type": "object"}
		}
		// 防御:parameters 缺顶层 type 时补 object。DeepSeek V4 等对请求体做
		// 强类型反序列化(serde),字段缺失直接 400(如 missing field type),
		// 历史版本曾因工具 schema 漏写 type 导致带 tools 的请求必 400。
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

// findBuiltinTool 按名称找内置工具
func findBuiltinTool(name string) *Tool {
	for _, t := range builtinTools {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// compileRegex 编译用户提供的正则;自动加 (?i) 不区分大小写更友好
func compileRegex(pattern string) (*regexp.Regexp, error) {
	if !strings.HasPrefix(pattern, "(?i)") {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		// 用户写的正则可能带 ^$ 等,原样重试一次
		re2, err2 := regexp.Compile(strings.TrimPrefix(pattern, "(?i)"))
		if err2 != nil {
			return nil, fmt.Errorf("正则无效: %v", err)
		}
		return re2, nil
	}
	return re, nil
}
