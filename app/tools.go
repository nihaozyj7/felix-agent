package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
				"depth": { "type": "integer", "description": "递归层级:默认仅当前目录,路径模式自动推导(** 递归);显式 0 仅当前目录;正数含相应层数的子目录内容;负数无限递归" },
				"filter": {"type":"string","description":"普通文本按文件名忽略大小写包含匹配,含 * ? [ 按文件名通配匹配;含 / 按相对路径匹配,如 src/*.ts、**/*.go"},
                "type": {"type":"string","enum":["all","file","dir"],"description":"限定文件或目录,默认全部"},
				"limit": {"type":"integer","minimum":1,"maximum":1000,"description":"每页条数上限"},
				"offset": { "type": "integer", "minimum": 0, "description": "跳过过滤后的前 N 项;翻页时在上次 offset 上加上次列出的项数" },
				"size": { "type": "boolean", "description": "可选:每项附带字节数(默认不带,以留出更多条目名额)" },
				"time": { "type": "boolean", "description": "可选:每项附带最后修改时间(判断构建产物/缓存是否比源码新时用)" }
			},
			"required": []
		}`),
		Handler: listFiles,
	})
	registerReadTool()
	registerWriteTool()
	registerGrepTool()

	// 工具名 = 本机 shell 名(pwsh / powershell / cmd / sh):模型看到工具名即知道
	// 该写哪种语法,描述里不必再交代一遍。
	registerTool(&Tool{
		Name:      shellToolName(),
		ReadOnly:  false,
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
		// 参数解析与 command 非空校验都在 runCommand 里,避免两处解析口径不一。
		Handler: runCommand,
	})
}

/* ---------------- 工具辅助 ---------------- */

// pathHasGitSegment 判断路径是否位于 git 内部(任一路径段为 .git,
// 如 <工作区>/.git/objects)。用于 ls 等工具拦截穿透读取版本库内部。
func pathHasGitSegment(dir string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if strings.EqualFold(seg, ".git") {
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
	if err != nil && !os.IsNotExist(err) {
		return nil, err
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
// 覆盖写工具(write/edit)与全部内置读文件工具(ls/read/grep/show_files/view_image/ocr);
// 路径参数按各工具实际使用的解析口径(resolveInWorkspace)解析,相对路径锚定工作区。
// 返回越界目标的绝对路径;空串表示不涉及 / 未越界 / 无工作区。
func outsideWriteTarget(tool string, args json.RawMessage, ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	writeTool := tool == "write" || tool == "edit"
	// ls / grep 的路径参数留空表示工作区根目录(与各自实现一致),不能当成「没有目标」跳过:
	// 根目录里的链接同样会被递归读穿。
	dirTool := tool == "ls" || tool == "grep"
	for _, raw := range outsideTargetPaths(tool, args) {
		if strings.TrimSpace(raw) == "" {
			if !dirTool {
				continue
			}
			raw = "."
		}
		full := cleanToolPath(ws, raw)
		if writeTool {
			// 与 secureWriteTarget 同一套判定:词法越界或经 symlink 穿透到工作区外都算越界,
			// 否则会出现「词法在工作区内、实际写穿到外面」却弹出不了确认条的死角。
			if targetEscapesWorkspace(ws, full) {
				return full
			}
			continue
		}
		if hit := readTargetOutside(ws, full); hit != "" {
			return hit
		}
	}
	return ""
}

// outsideTargetPaths 从工具参数里取出所有路径类参数(与各工具的 schema 字段名一致):
// write/edit/read/ocr/ls 用 path,grep 用 dir,show_files 用 files(多路径),
// view_image 用 path + 兼容旧版的 paths(多路径)。写工具只取 path,口径不变。
func outsideTargetPaths(tool string, args json.RawMessage) []string {
	switch tool {
	case "write", "edit", "read", "ocr", "ls":
		var p struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(args, &p) != nil {
			return nil
		}
		return []string{p.Path}
	case "grep":
		var p struct {
			Dir string `json:"dir"`
		}
		if json.Unmarshal(args, &p) != nil {
			return nil
		}
		return []string{p.Dir}
	case "show_files":
		var p struct {
			Files []string `json:"files"`
		}
		if json.Unmarshal(args, &p) != nil {
			return nil
		}
		return p.Files
	case "view_image":
		var p struct {
			Path  string   `json:"path"`
			Paths []string `json:"paths"`
		}
		if json.Unmarshal(args, &p) != nil {
			return nil
		}
		return append([]string{p.Path}, p.Paths...)
	}
	return nil
}

// cleanToolPath 按 resolveInWorkspace 的口径把路径参数解析成绝对路径:
// 去掉首尾空白,相对路径锚定工作区,绝对路径原样规范化。空路径返回空串。
func cleanToolPath(ws, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(ws, filepath.Clean(p))
}

// readTargetOutside 判断读文件工具的目标是否实际逃逸工作区,返回越界目标(空串表示未越界)。
// 与写工具不同,读工具没有「目标本身是符号链接就拒绝」的兜底,所以目标存在时必须展开
// 目标自身(symlink / junction)按真实路径判断——只看父级祖先会把指向工作区外的链接漏掉。
func readTargetOutside(ws, full string) string {
	ws = filepath.Clean(ws)
	if !pathInWorkspace(ws, full) {
		return full
	}
	if _, err := os.Lstat(full); err == nil {
		real, rerr := resolveRealPath(full)
		if rerr != nil {
			return full // fail-closed:解析不出来就交给用户确认,不静默放行
		}
		if !realPathInWorkspace(ws, real) {
			return full
		}
		return ""
	}
	// 目标不存在:按最近已存在祖先解析,与 targetEscapesWorkspace 同口径
	if targetEscapesWorkspace(ws, full) {
		return full
	}
	return ""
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
// 递归遍历工具(ls/grep)在回调里定期检查,保证「停止」按钮真的能停下,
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

// 文件版本覆盖原始字节,换行和 BOM 变化也算版本变化。
func fileVersion(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
