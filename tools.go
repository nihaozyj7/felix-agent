package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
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
 *   - 内置工具:ls / read / write / grep / memory / use_skill 等(见 registerTool 调用)
 *   - MCP 工具:由 mcp.go 从已连接 server 的 tools/list 收集,命名 mcp__<server>__<tool>
 *
 * 工作区所有权:写入类工具(write / edit)默认只允许落在
 * 当前对话的工作区内;memory 除工作区 MEMORY.md 外可写全局记忆(白名单)。
 */

// ToolHandler / Tool 定义迁移至 felix/agent 包,此处保留别名便于现有代码兼容
type ToolHandler = agent.ToolHandler
type Tool = agent.Tool

/* ---------------- read 工具的单次读取上限 ---------------- */

// readMaxChars 是 read 工具单次返回的字符上限(远超早期的 2 万字符):
// 中等大小的源文件一次就能读完,不必来回翻页;超出的部分继续用
// start_line/end_line 翻页。整文件模式与行号模式共用这一口径。
const readMaxChars = 100000

// readMaxBytes 是整文件模式一次读入内存的字节兜底:
// 按最坏 4 字节/字符算也足以撑满 readMaxChars,同时避免把数百 MB 文件读进内存。
const readMaxBytes = 1 << 20

/* ---------------- 内置工具注册 ---------------- */

var builtinTools []*Tool

func registerTool(t *Tool) { builtinTools = append(builtinTools, t) }

func init() {
	registerTool(&Tool{
		Name:     "ls",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "目录路径;支持相对路径(相对当前对话工作区,如 \"docs\" 或 \"./docs\")或绝对路径;留空表示工作区根目录" },
				"depth": { "type": "integer", "description": "递归层级:默认 0 仅当前目录;正数含相应层数的子目录内容;负数无限递归" },
				"filter": { "type": "string", "description": "可选:只看名称匹配的条目。含通配符(* ? [)时按 glob 匹配文件名(如 \"*.go\"),否则按大小写不敏感子串匹配" },
				"offset": { "type": "integer", "minimum": 0, "description": "跳过过滤后的前 N 项;翻页时在上次 offset 上加上次列出的项数" },
				"size": { "type": "boolean", "description": "可选:每项附带字节数(默认不带,以留出更多条目名额)" },
				"time": { "type": "boolean", "description": "可选:每项附带最后修改时间(判断构建产物/缓存是否比源码新时用)" }
			},
			"required": []
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path   string `json:"path"`
				Depth  int    `json:"depth"`
				Filter string `json:"filter"`
				Offset int    `json:"offset"`
				Size   bool   `json:"size"`
				Time   bool   `json:"time"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if p.Offset < 0 {
				return "", fmt.Errorf("offset 不能为负数")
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
			/* 忽略规则匹配器(内置默认清单 + 用户级排除 + 工作区根 .gitignore,口径与版本管理一致):
			   仅当列出根位于工作区内时生效(模式相对工作区根) */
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
			// 条目数上限与字符预算双限:够列全绝大多数目录,又不至于一次回填海量行
			const maxEntries = 1000
			const charBudget = 32000
			// maxCount 触顶后仅计数(不再收集)时的计数上限:再大的目录总数报「N+」,
			// 避免为了一个精确总数把整块盘走一遍
			const maxCount = 20000
			names := make([]string, 0, 128)
			hidden := 0
			total := 0
			listedChars := 0
			overflow := false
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
				/* 忽略规则过滤(路径相对工作区根);被过滤条目计入「已隐藏」,不静默消失 */
				if matcher != nil {
					wsRel := relSlash
					if ws := ctxWorkspace(ctx); ws != "" {
						if wr, werr := filepath.Rel(ws, path); werr == nil {
							wsRel = filepath.ToSlash(wr)
						}
					}
					if matcher.Match(strings.Split(wsRel, "/"), d.IsDir()) {
						hidden++
						if d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
				}
				/* 名称过滤:不匹配的目录仍要下钻(否则 filter 成 *.go 时目录全被剪掉) */
				if p.Filter == "" || matchNameFilter(p.Filter, d.Name()) {
					/* 计数上限:万级目录不再继续遍历,总数报「N+」 */
					if total >= maxCount {
						overflow = true
						return filepath.SkipAll
					}
					total++
					/* offset 之前、或条数/字符预算已满:只计数不收集。真实总数比「已截断」
					   有用得多,模型据此才敢判断「够了」,不必改用 shell 再列一遍。 */
					if total > p.Offset && len(names) < maxEntries && listedChars < charBudget {
						info, _ := d.Info()
						name := relSlash
						if d.IsDir() {
							name += "/"
						}
						entry := name
						if info != nil && !d.IsDir() {
							if p.Size {
								entry += fmt.Sprintf("\t(%d bytes)", info.Size())
							}
							if p.Time {
								entry += "\t" + info.ModTime().Format("2006-01-02 15:04")
							}
						}
						names = append(names, entry)
						listedChars += len(entry) + 1
					}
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
			shown := len(names)
			totalText := fmt.Sprintf("%d", total)
			if overflow {
				totalText += "+"
			}
			note := ""
			if shown == 0 && total > 0 {
				note += fmt.Sprintf("…(共 %s 项,offset=%d 已越过末条,没有可列出的条目)", totalText, p.Offset)
			} else if shown < total || overflow {
				to := p.Offset + shown
				note += fmt.Sprintf("…(共 %s 项,本次列出第 %d~%d 项", totalText, p.Offset+1, to)
				if to < total {
					note += fmt.Sprintf(":继续翻页用 offset=%d,或用 filter/path/depth 收窄", to)
				}
				note += ")"
			}
			if hidden > 0 {
				if note != "" {
					note += "\n"
				}
				note += fmt.Sprintf("(已隐藏 %d 项:git 内部、对话数据与忽略规则过滤)", hidden)
			}
			if note != "" {
				note = "\n" + note
			}
			return "目录 " + dir + " 共 " + totalText + " 项:" + note + "\n" + strings.Join(names, "\n"), nil
		},
	})

	registerTool(&Tool{
		Name:     "read",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径(相对工作区或绝对路径)" },
				"start_line": { "type": "integer", "minimum": 1, "description": "起始行号(从 1 开始);与 end_line 任传一个即按行读取并显示行号" },
				"end_line": { "type": "integer", "minimum": 1, "description": "结束行号(含);省略读到文件末尾" }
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
				out, ferr := formatLines(data, p.StartLine, p.EndLine)
				if ferr != nil {
					return "", ferr
				}
				// 同一路径+同一区间且文件未变时只回一行提示(见 readcache.go)
				return dedupRead(ctx, full, p.StartLine, p.EndLine, out), nil
			}
			// 整文件模式:先预检类型,再用 LimitReader 兜住读入量(避免把数百 MB
			// 文件读进内存),最后按字符(readMaxChars)截断输出。
			if info, serr := os.Stat(full); serr != nil {
				return "", serr
			} else if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,请用 ls 查看", p.Path)
			}
			f, ferr := os.Open(full)
			if ferr != nil {
				return "", ferr
			}
			defer f.Close()
			raw, rerr := io.ReadAll(io.LimitReader(f, readMaxBytes))
			if rerr != nil {
				return "", rerr
			}
			// 按字节截断可能切在多字节字符中间,先修正为合法 UTF-8
			text := strings.ToValidUTF8(string(raw), "")
			out := text
			truncated := int64(len(raw)) >= readMaxBytes // 读入量被字节兜底截断
			if r := []rune(text); len(r) > readMaxChars {
				out = string(r[:readMaxChars])
				truncated = true
			}
			if truncated {
				out += fmt.Sprintf("\n…(单次最多返回 %d 字符,已截断;继续读请传 start_line/end_line 翻页)", readMaxChars)
			}
			return dedupRead(ctx, full, 0, 0, out), nil
		},
	})

	registerTool(&Tool{
		Name:     "write",
		ReadOnly: false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区,如 \"notes/plan.md\")或绝对路径(工作区外需用户确认一次)" },
				"content": { "type": "string", "description": "要写入的完整内容;显式传空字符串 \"\" 会写入空文件" }
			},
			"required": ["path", "content"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path    string  `json:"path"`
				Content *string `json:"content"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path 不能为空(write 需要目标文件路径;新建时相对工作区填写,如 \"notes/plan.md\")")
			}
			if p.Content == nil {
				return "", fmt.Errorf(`content 必须是字符串,不能省略或传 null;写空文件请显式传 "content":""`)
			}
			full, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return "", fmt.Errorf("建目录失败: %v", err)
			}
			if err := atomicWriteFile(full, []byte(*p.Content), 0o644); err != nil {
				return "", fmt.Errorf("写入失败: %v", err)
			}
			noteChangedFile(ctx, full)
			forgetReads(ctx) // 文件内容已变,之前的「读取未变化」记录作废(见 readcache.go)
			return fmt.Sprintf("已写入 %s(%d 字符)", p.Path, len([]rune(*p.Content))), nil
		},
	})

	registerTool(&Tool{
		Name:     "grep",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"pattern": { "type": "string", "description": "搜索的正则表达式" },
				"dir": { "type": "string", "description": "搜索目录;支持相对路径(相对当前对话工作区,如 \"src\" 或 \"./src\")或绝对路径;留空表示工作区根目录" },
				"mode": { "type": "string", "enum": ["content", "files", "count"], "description": "可选:content(默认)=返回匹配行;files=只列命中的文件名;count=只给命中条数与文件数" },
				"include": { "type": "string", "description": "可选:只搜文件名匹配该 glob 的文件(如 \"*.go\";含 / 时按相对 dir 的路径匹配,如 \"src/*/*.ts\")" },
				"exclude": { "type": "string", "description": "可选:跳过文件名匹配该 glob 的文件(如 \"*_test.go\"),规则同 include" }
			},
			"required": ["pattern"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Pattern string `json:"pattern"`
				Dir     string `json:"dir"`
				Mode    string `json:"mode"`
				Include string `json:"include"`
				Exclude string `json:"exclude"`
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
			mode := strings.TrimSpace(p.Mode)
			switch mode {
			case "", "content":
				mode = "content"
			case "files", "count":
			default:
				return "", fmt.Errorf("mode 只能是 content / files / count,收到 %q", p.Mode)
			}
			// grepHitLimit 单次「列出」条数上限(content = 行数,files = 文件数)。
			// 触顶后仍继续扫描计数,目的是给模型真实总命中数——否则它看到「已截断」
			// 只能改用 shell 再搜一遍。count 模式只累加计数,不受此限制。
			const grepHitLimit = 200
			var out []string
			var files []string
			matches := 0
			seenFile := map[string]bool{}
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
				/* include/exclude 文件过滤:收窄到某类文件不必再改走 shell(Select-String -Path) */
				if p.Include != "" || p.Exclude != "" {
					rel, rerr := filepath.Rel(dir, path)
					if rerr != nil {
						return nil
					}
					if p.Include != "" && !matchFileGlob(p.Include, rel) {
						return nil
					}
					if p.Exclude != "" && matchFileGlob(p.Exclude, rel) {
						return nil
					}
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
					matches++
					rel, _ := filepath.Rel(dir, path)
					rel = filepath.ToSlash(rel) // 与 ls/glob 一致:输出统一用 /
					firstInFile := !seenFile[rel]
					seenFile[rel] = true
					switch mode {
					case "files":
						if firstInFile && len(files) < grepHitLimit {
							files = append(files, rel)
						}
					case "count":
						// 只计数与文件数,不收集行文本
					default:
						if len(out) < grepHitLimit {
							out = append(out, fmt.Sprintf("%s:%d: %s", rel, lineNo, truncate(strings.TrimSpace(line), 120)))
						}
					}
				}
				if err := sc.Err(); err != nil {
					return fmt.Errorf("读取 %s 失败: %w", path, err)
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			notFound := func() string {
				if hitByteLimit {
					return fmt.Sprintf("未找到匹配(已扫描 %d MB 后中止,可缩小 dir 范围)", grepScanBytesLimit>>20)
				}
				return "未找到匹配"
			}
			truncNote := ""
			if hitByteLimit {
				truncNote = fmt.Sprintf("\n…(已扫描 %d MB 后中止,结果可能不完整)", grepScanBytesLimit>>20)
			}
			switch mode {
			case "files":
				if len(files) == 0 {
					return notFound(), nil
				}
				head := fmt.Sprintf("共 %d 个文件命中", len(seenFile))
				if len(files) < len(seenFile) {
					head += fmt.Sprintf(",本次列出前 %d 个", len(files))
				}
				result := head + ":\n" + strings.Join(files, "\n")
				if len(files) < len(seenFile) {
					result += fmt.Sprintf("\n…(其余 %d 个文件未列出:用 dir/include 收窄范围;要看命中行用 mode=content)", len(seenFile)-len(files))
				}
				return result + truncNote, nil
			case "count":
				if matches == 0 {
					return notFound(), nil
				}
				return fmt.Sprintf("共 %d 条匹配,分布在 %d 个文件", matches, len(seenFile)) + truncNote, nil
			}
			if len(out) == 0 {
				return notFound(), nil
			}
			head := fmt.Sprintf("共 %d 条匹配", matches)
			if len(out) < matches {
				head += fmt.Sprintf(",本次列出前 %d 条(分布在 %d 个文件)", len(out), len(seenFile))
			}
			result := head + ":\n" + strings.Join(out, "\n")
			if len(out) < matches {
				result += fmt.Sprintf("\n…(其余 %d 条未列出:用 dir/pattern/include 收窄,或改用 mode=files 只看文件、mode=count 只看数量)", matches-len(out))
			}
			if hitByteLimit {
				result += fmt.Sprintf("\n…(已扫描 %d MB 后中止,结果可能不完整)", grepScanBytesLimit>>20)
			}
			return result, nil
		},
	})

	// 工具名 = 本机 shell 名(pwsh / powershell / cmd / sh):模型看到工具名即知道
	// 该写哪种语法,描述里不必再交代一遍。
	registerTool(&Tool{
		Name:      shellToolName(),
		ReadOnly:  false,
		NoConfirm: true, // 永不询问:极危命令由 command_policy.go 的黑名单在工具内硬拦
		NoTimeout: true, // 自带超时(最长 30 分钟),引擎不再额外套 300s
		Schema: json.RawMessage(fmt.Sprintf(`{
			"type": "object",
			"properties": {
				"command": { "type": "string", "description": "要执行的命令(%s 语法)" },
				"workdir": { "type": "string", "description": "执行目录(相对工作区或绝对路径),默认工作区根目录" },
				"timeout": { "type": "number", "description": "仅前台命令生效:超时秒数,默认 30,限 0.2~1800" },
				"background": { "type": "boolean", "description": "可选:true = 后台启动长驻进程,立即返回任务 id" }
			},
			"required": ["command"]
		}`, shellToolName())),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Command string `json:"command"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Command) == "" {
				return "", fmt.Errorf("command 不能为空")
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

// loadGitignoreMatcher 构建忽略规则匹配器,口径与版本管理一致(内置默认清单 + 用户级
// 排除 + 工作区根 .gitignore);程序私有的记忆/粘贴排除不在此列 —— AGENTS.md/MEMORY.md
// 对模型保持可见。忽略空行与 # 注释行。
// shortcut: 子目录 .gitignore 不纳入(ls 的 WalkDir 里逐层压栈成本高、收益低),
// 与版本管理口径的差异仅此一项。
func loadGitignoreMatcher(dir string) (gitignore.Matcher, error) {
	patterns := builtinExcludePatterns()
	patterns = append(patterns, userExcludePatterns()...)
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return gitignore.NewMatcher(patterns), nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, gitignore.ParsePattern(line, nil))
	}
	return gitignore.NewMatcher(patterns), nil
}

// formatLines 把文件内容按行号区间格式化输出:每行带「行号: 内容」前缀(1-based,与 grep 一致)。
// 空行保留(行号精确对应);Windows \r\n 的 \r 去掉;输出超 readMaxChars 字符截断,提示可继续用 start_line 翻页。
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
	used := 0 // 已写入的字符数(按 rune 计,中文不会再被字节数提前截断)
	for i := from - 1; i < to; i++ {
		s := fmt.Sprintf("%d: %s\n", i+1, strings.TrimSuffix(lines[i], "\r"))
		n := len([]rune(s))
		if used+n > readMaxChars {
			sb.WriteString(fmt.Sprintf("…(输出超 %d 字符已截断,可传 start_line 继续翻页)", readMaxChars))
			break
		}
		used += n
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

// outsideWriteTarget 判断需要「工作区外授权」的工具调用目标(供引擎在执行前强制确认)。
// 返回越界目标的绝对路径;空串表示不涉及 / 未越界 / 无工作区。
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

// noteChangedFile 写工具成功修改文件后登记(存相对工作区路径,去重)。
// 只登记、不自动展示:交付由模型按需调用 show_files 完成。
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

// matchFileGlob 判断文件相对路径是否匹配 glob 模式(供 grep 的 include/exclude 用):
// 模式不含 / 时只匹配文件名(如 *.go 匹配任意层的 a.go),含 / 时匹配整条相对路径
// (支持 * ? [] 与 ** 递归通配)。
func matchFileGlob(pattern, rel string) bool {
	pat := normalizeGlobPattern(pattern)
	rel = filepath.ToSlash(rel)
	if !strings.Contains(pat, "/") {
		return globMatch(pat, path.Base(rel))
	}
	return globMatch(pat, rel)
}

// matchNameFilter 判断文件名是否匹配 ls 的 filter:含通配符(* ? [)时按 glob
// 匹配(大小写不敏感),否则按大小写不敏感子串匹配。
func matchNameFilter(filter, name string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	n := strings.ToLower(name)
	if strings.ContainsAny(f, "*?[") {
		ok, err := path.Match(f, n)
		return err == nil && ok
	}
	return strings.Contains(n, f)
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
// view 描述当前模型能力:动态工具据此渲染参数 schema(如 view_image 在支持读图的
// 模型下只要 path,不支持时还需要 prompt),描述文字则统一来自提示词文件。
func builtinToolSchemasFor(view agent.ToolView) []map[string]any {
	out := make([]map[string]any, 0, len(builtinTools))
	for _, t := range builtinTools {
		if t.Name == "view_image" && !view.VisionCapable && view.HelperModel == "" {
			continue
		}
		desc := toolDescription(t.Name, view)
		schemaRaw := t.Schema
		if t.DynamicSchema != nil {
			if dynSchema := t.DynamicSchema(view); len(dynSchema) > 0 {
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
