package main

import (
	"bufio"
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

	"felix/agent"
)

/* ================= 内置工具:agent 可调用的能力 =================
 *
 * 工具分两类:
 *   - 内置工具:ls / read / write / grep / remember / forget / use_skill
 *   - MCP 工具:由 mcp.go 从已连接 server 的 tools/list 收集,命名 mcp__<server>__<tool>
 *
 * 工作区所有权:写入类工具(write / edit)默认只允许落在
 * 当前对话的工作区内;remember / forget 除工作区 MEMORY.md 外可写全局记忆(白名单)。
 */

// ToolHandler / Tool 定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容
type ToolHandler = agent.ToolHandler
type Tool = agent.Tool

/* ---------------- 内置工具注册 ---------------- */

var builtinTools []*Tool

func registerTool(t *Tool) { builtinTools = append(builtinTools, t) }

func init() {
	registerTool(&Tool{
		Name:        "ls",
		Description: "列出目录内容(默认不递归,列当前目录的直接子项)。返回条目名称与大小;不显示 git 内部目录(.git)与对话数据(conversation.json);默认按工作区 .gitignore 过滤被排除的文件/路径。传 depth 递归:1=含一层子目录内容,N=含 N 层,负数=无限递归;依赖目录(node_modules/.cache/__pycache__ 等)只列自身不展开;大目录截断 200 项。探索代码库的第一步:先用本工具看清目录结构,再 glob 筛出候选文件、grep 定位符号,最后才 read 具体区间。",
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
			hidden := 0
			hitLimit := false
			err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil // 跳过无法访问的条目
				}
				// 用户已停止/请求已取消:立刻收工,不再遍历整棵树
				if walkCanceled(ctx) {
					return filepath.SkipAll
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
					// 已达上限:直接结束整次遍历(此前只跳过当前子树,
					// 大目录仍会把整棵树走完,既慢又让 omitted 严重低估)
					hitLimit = true
					return filepath.SkipAll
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
				/* 依赖目录(node_modules/.cache 等)本身仍列出,但不展开子树 */
				if d.IsDir() && isSkipDir(d.Name()) {
					return filepath.SkipDir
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
			if hitLimit {
				note += fmt.Sprintf("…(已达 %d 项上限,其余未列出,可缩小 path 或降低 depth)", maxEntries)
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
		Description: "读取文件内容。路径可以相对工作区(如 \"notes.txt\")或绝对路径。默认返回全文(超过 200KB 截断);传 start_line/end_line 按行号区间读取,输出每行带「行号: 内容」前缀(与 grep 一致),适合精确定位代码段与翻页大文件/工具结果缓存。**探索代码库时不要一上来就 read 整个文件**:先用 glob 看结构、用 grep 定位符号或关键字拿到「文件:行号」,再带 start_line/end_line 只读命中区间(上下各留 10~20 行上下文);确实需要通读时,也先用 ls 或 grep 估算文件规模,避免把大文件全文塞进上下文。图片文件(扩展名或文件头魔数命中)不返回内容,只返回「这是图片文件」的提示;要看图片内容请改用 view_image。",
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

			if notice := imageFileNotice(full); notice != "" {
				return notice, nil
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
		Description: "整体写入文件(覆盖原内容,不是局部文本编辑,局部修改请用 edit)。参数传 {path, content}。相对路径锚定当前对话工作区;也可传工作区外的绝对路径(会弹出确认条,用户允许后放行),父目录不存在时自动创建。需要一次写多个文件时,在一次回复里并行发起多个 write 调用即可。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区,如 \"notes/plan.md\")或绝对路径(工作区外需用户确认一次)" },
				"content": { "type": "string", "description": "要写入的完整内容" }
			},
			"required": ["path", "content"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path 不能为空")
			}
			full, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return "", fmt.Errorf("建目录失败: %v", err)
			}
			if err := atomicWriteFile(full, []byte(p.Content), 0o644); err != nil {
				return "", fmt.Errorf("写入失败: %v", err)
			}
			noteChangedFile(ctx, full)
			return fmt.Sprintf("已写入 %s(%d 字符)", p.Path, len([]rune(p.Content))), nil
		},
	})

	registerTool(&Tool{
		Name:        "grep",
		Description: "在目录下按关键字递归搜索文本(支持简单正则)。跳过 .git/node_modules 等目录与二进制文件,单次最多扫描 32MB;返回匹配的文件:行号:内容,上限 60 条。这是定位代码的首选工具:拿到「文件:行号」后用 read 的 start_line/end_line 精读命中处,不要为了找到一处定义而通读整个文件。",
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
			scannedBytes := int64(0)
			hitByteLimit := false
			err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				// 用户已停止/请求已取消:立刻收工
				if walkCanceled(ctx) {
					return filepath.SkipAll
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
				// 累计扫描量上限:工作区里混着构建产物时不至于把 CPU/IO 拉满
				if info != nil {
					scannedBytes += info.Size()
					if scannedBytes > grepScanBytesLimit {
						hitByteLimit = true
						return filepath.SkipAll
					}
				}
				f, ferr := os.Open(path)
				if ferr != nil {
					return nil
				}
				defer f.Close()
				// 二进制嗅探:图片/可执行文件/压缩包直接跳过,别当文本逐行匹配
				probe := make([]byte, 8192)
				n, _ := io.ReadFull(f, probe)
				if looksBinaryBytes(probe[:n]) {
					return nil
				}
				if _, serr := f.Seek(0, io.SeekStart); serr != nil {
					return nil
				}
				// 逐行流式扫描(不再整文件 ReadFile + Split,大文件省一份全量副本)
				sc := bufio.NewScanner(f)
				sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
				lineNo := 0
				for sc.Scan() {
					lineNo++
					line := sc.Text()
					if !re.MatchString(line) {
						continue
					}
					rel, _ := filepath.Rel(dir, path)
					out = append(out, fmt.Sprintf("%s:%d: %s", rel, lineNo, truncate(strings.TrimSpace(line), 120)))
					if len(out) >= 60 {
						break
					}
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			if len(out) == 0 {
				if hitByteLimit {
					return fmt.Sprintf("未找到匹配(已扫描 %d MB 后中止,可缩小 dir 范围)", grepScanBytesLimit>>20), nil
				}
				return "未找到匹配", nil
			}
			result := fmt.Sprintf("共 %d 条匹配:\n%s", len(out), strings.Join(out, "\n"))
			if hitByteLimit {
				result += fmt.Sprintf("\n…(已扫描 %d MB 后中止,结果可能不完整)", grepScanBytesLimit>>20)
			}
			return result, nil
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
// 相对路径锚定工作区;绝对路径原样保留。工作区外目标默认拒绝,
// 但本次调用已被用户确认放行(agent.OutsideWriteApproved)时允许写入。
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
		if !agent.OutsideWriteApproved(ctx) {
			if targetEscapesWorkspace(ws, full) {
				return "", fmt.Errorf("%v(如需写入工作区外,请在确认条中允许本次调用)", err)
			}
			// 非越界(如目标是符号链接):确认条也解决不了,不要引导用户去点
			return "", err
		}
		// 已获用户授权:跳过工作区归属校验,但仍拒绝把符号链接本身当作目标
		if info, lerr := os.Lstat(full); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("拒绝:目标文件是符号链接(%s)", full)
		}
	}
	return full, nil
}

// outsideWriteTarget 判断写类工具调用是否指向工作区外路径(供引擎在执行前强制确认)。
// 返回越界目标的绝对路径;空串表示不涉及写工具 / 未越界 / 无工作区。
func outsideWriteTarget(tool string, args json.RawMessage, ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	var p struct {
		Path string `json:"path"`
	}
	switch tool {
	case "write", "edit":
	default:
		return ""
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return ""
	}
	pth := strings.TrimSpace(p.Path)
	if pth == "" {
		return ""
	}
	full := filepath.Clean(pth)
	if !filepath.IsAbs(full) {
		full = filepath.Join(ws, full)
	}
	// 与 secureWriteTarget 同一套判定:词法越界或经 symlink 穿透到工作区外都算越界,
	// 否则会出现「词法在工作区内、实际写穿到外面」却弹出不了确认条的死角。
	if !targetEscapesWorkspace(ws, full) {
		return ""
	}
	return full
}

// Attachment 附件(定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容)
type Attachment = agent.Attachment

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

// attachChangedFiles 委托 agent.AttachChangedFiles(定义已迁移至 felix/agent 包)。
func attachChangedFiles(ctx context.Context) []Attachment {
	return agent.AttachChangedFiles(ctx)
}

// attsNames 委托 agent.AttsNames(定义已迁移至 felix/agent 包)。
func attsNames(atts []Attachment) []string {
	return agent.AttsNames(atts)
}

// grepScanBytesLimit 一次 grep 允许扫描的总字节数上限(32MB)。
// 工作区里混着构建产物/日志时,避免任何一次搜索都把磁盘读满。
const grepScanBytesLimit = 32 << 20

func isSkipDir(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range []string{".git", "node_modules", ".cache", "__pycache__"} {
		if lower == s {
			return true
		}
	}
	return false
}

// walkCanceled 判断遍历是否应中止(用户停止 / 请求超时)。
// 三个递归遍历工具(ls/grep/glob)在回调里定期检查,保证「停止」按钮真的能停下,
// 而不是遍历完整棵树才返回。
func walkCanceled(ctx context.Context) bool {
	return ctx != nil && ctx.Err() != nil
}

// looksBinaryBytes 判断内容是否为二进制:前 8KB 出现 NUL 字节即视为二进制
// (与 git 的启发式一致)。grep 依赖它跳过图片/可执行文件/压缩包,避免把
// 二进制当文本逐行匹配(既慢又产出乱码结果)。
func looksBinaryBytes(b []byte) bool {
	limit := len(b)
	if limit > 8192 {
		limit = 8192
	}
	for i := 0; i < limit; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}

// builtinToolSchemas 返回默认视图(无当前模型信息)下的全部内置工具 schema。
func builtinToolSchemas() []map[string]any {
	return builtinToolSchemasFor(agent.ToolView{})
}

// builtinToolSchemasFor 按当前对话视图渲染内置工具 schema。
// view 描述当前模型能力:带 Dynamic 的工具据此渲染「当前模型看到什么说明」与参数
// (如 view_image 在支持读图的模型下只要 path,不支持时还需要 prompt)。
func builtinToolSchemasFor(view agent.ToolView) []map[string]any {
	out := make([]map[string]any, 0, len(builtinTools))
	for _, t := range builtinTools {
		desc := toolDescription(t)
		schemaRaw := t.Schema
		if t.Dynamic != nil {
			dynDesc, dynSchema := t.Dynamic(view)
			// 用户用片段 tool.<工具名> 显式覆盖描述时,以用户的为准
			if _, overridden := readPromptOverride(toolDescKey(t.Name)); !overridden && dynDesc != "" {
				desc = dynDesc
			}
			if len(dynSchema) > 0 {
				schemaRaw = dynSchema
			}
		}
		var schema map[string]any
		if err := json.Unmarshal(schemaRaw, &schema); err != nil {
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
				"description": desc,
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
