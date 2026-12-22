package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"felix/agent"
)

/* ================= 可编辑提示词(单文件 + 模板替换) =================
 *
 * 全部可编辑提示词集中在一个 markdown 文件里,按「# [片段名]」分段:
 *   - 出厂默认:本包 prompts/default.md,嵌入二进制(//go:embed),随版本更新
 *   - 用户自定义:%AppData%\Felix\prompts\default.md,格式相同;只写要改的片段,
 *     没写的片段自动沿用出厂默认(所以升级新增的片段不会被用户文件挡住)
 *
 * 为什么是单文件:片段散成二十多个文件时,「哪几段被改过、整体长什么样」只能
 * 一个个点开看;单文件可以直接用编辑器整份读改,缺段回落又把「只覆盖部分」的
 * 自由度留了下来。
 *
 * 模板语法:标准库 text/template,变量见 default.md 文件头的「可注入变量总表」。
 * 安全性:覆盖文件解析/渲染失败一律回落出厂默认并记日志——用户写坏一段模板
 * 不应该让整个对话不可用。
 *
 * 缓存提醒:片段内容参与 system prompt 稳定前缀,改动会让供应商侧
 * prompt-cache 对已有多话失效一次(见 memory.go 的缓存说明)。
 */

//go:embed prompts/default.md
var promptAssets embed.FS

const (
	// promptDirName 用户提示词文件所在目录名(位于 %AppData%\Felix\ 下)
	promptDirName = "prompts"
	// promptDocName 提示词文件名:出厂默认与用户自定义共用同一格式与文件名
	promptDocName = "default.md"
	// promptShellKey 命令工具描述的片段名。工具名随本机 shell 变化(pwsh/cmd/sh),
	// 片段名固定,同一份提示词文件换机器后仍然有效。
	promptShellKey = "tool.shell"
)

// promptSectionPattern 段落标记行:「# [片段名]」独占一行(一级标题 + 方括号)。
// 级别和方括号一起构成「程序用的片段 key」与「给模型看的普通标题」的区分:
// 给模型看的标题写「##」二级标题(如「## 记忆约定」),一律算正文。
var promptSectionPattern = regexp.MustCompile(`^#[ \t]+\[([A-Za-z][A-Za-z0-9_.]*)\][ \t]*$`)

// promptMisMarkerPattern 写错级别的旧分段标记「###[片段名]」(2~6 个 # 带方括号)。
var promptMisMarkerPattern = regexp.MustCompile(`^#{2,6}[ \t]+\[([A-Za-z][A-Za-z0-9_.]*)\][ \t]*$`)

// promptMisTitlePattern 漏写方括号的旧分段标记「## 片段名」(任意级别、不带方括号)。
// 以上两种都不再作为分段标记(否则正文里的小标题会被误当成片段),只在解析时认出
// 已知片段名并给出明确的迁移提示——静默当正文会让用户的整段自定义内容凭空失效。
var promptMisTitlePattern = regexp.MustCompile(`^#{1,6}[ \t]+([A-Za-z][A-Za-z0-9_.]*)[ \t]*$`)

// promptSpec 一个可编辑提示词片段的元信息(设置面板列表项与文档用)。
type promptSpec struct {
	Key   string   // 片段名:文件里的「# [片段名]」
	Title string   // 面板显示名
	Desc  string   // 用途说明
	Vars  []string // 模板可用变量(源自提示词文件的变量注释行,不在这里写死)
}

// promptSpecs 全部系统提示词片段;顺序即面板显示顺序。
// 工具描述(tool.<工具名>)是动态片段,不在此表,见 PromptInfo 的 Kind=tool。
// 变量表不写在这里:每个片段能用哪些变量由提示词文件里该片段上方的
// 「<!-- 变量: … -->」注释行声明(见 builtinPromptVars),避免文件与代码两份漂移。
var promptSpecs = []promptSpec{
	{
		Key:   agent.PromptBase,
		Title: "常驻系统提示词",
		Desc:  "每轮无条件注入的身份、工作区与工具调用约定;想加一条长期纪律、或删掉不想要的纪律,直接改这一段",
	},
	{
		Key:   "meta",
		Title: "会话标题与摘要",
		Desc:  "首条消息生成会话标题/一句话摘要的指令",
	},
	{
		Key:   "compaction",
		Title: "上下文压缩",
		Desc:  "上下文逼近上限时把旧回合压成摘要的指令",
	},
	{
		Key:   "compact",
		Title: "压缩子 agent(任务说明)",
		Desc:  "压缩子 agent 的 system 提示词:工作区约定、逐段读+写笔记的流程、产物 JSON 结构与硬要求",
	},
	{
		Key:   "compact_task",
		Title: "压缩子 agent(开场指令)",
		Desc:  "压缩子 agent 的首条指令:让它按 system 提示的流程读完段后写出产物",
	},
	{
		Key: "loop_verify", Title: "Loop 独立验收", Desc: "提取验收清单并逐项检查实际成果",
	}, {
		Key:   "compact_oneshot",
		Title: "压缩(单次直接摘要)",
		Desc:  "短历史的压缩主路径:把原文一次塞给模型,直接产出自由 markdown 交接纪要(关思考、单次调用)",
	},
	{
		Key:   "attach_note",
		Title: "附件清单",
		Desc:  "随消息附带文件/文件夹/图片/视频时,追加在用户原话之后的本地路径清单(不含任何使用指导)",
	},
	{
		Key:   "collab",
		Title: "协同 agent(身份与交流纪律)",
		Desc:  "协同 agent 的 system 提示词附加段:它看不到用户与主对话的完整对话、与他人共享工作区,用 agent_ask / agent_report / agent_transcript 交流;只注入协同 agent,不影响主对话",
	},
}

// promptSpecByKey 按片段名查元信息;动态片段(tool.*)返回 (零值, false)。
func promptSpecByKey(key string) (promptSpec, bool) {
	for _, s := range promptSpecs {
		if s.Key == key {
			return s, true
		}
	}
	return promptSpec{}, false
}

// promptKeyPattern 合法片段名:小写字母/数字/下划线,工具描述为 tool.<工具名>。
var promptKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)?$`)

// isValidPromptKey 校验片段名,防止路径穿越并挡住明显写错的分段标题。
func isValidPromptKey(key string) bool {
	if len(key) > 64 || !promptKeyPattern.MatchString(key) {
		return false
	}
	return !strings.Contains(key, "..")
}

/* ---------------- 文档解析 ---------------- */

// promptCommentPattern 正文里的 HTML 注释块(可跨行):给人看的说明,解析时整块剥除,
// 不会进入提示词。片段开头的「变量注释行」就是这种注释。
var promptCommentPattern = regexp.MustCompile(`(?s)<!--.*?-->`)

// promptVarCommentPattern 变量注释行「<!-- 变量: .A 说明; .B 说明 -->」。
// 位置固定:片段正文的第一行。它是片段可用变量的**唯一来源**——校验、面板、
// 报错文案都读它,不再有「代码里一份、文件里一份」的漂移风险。
var promptVarCommentPattern = regexp.MustCompile(`(?s)^<!--\s*变量\s*:(.*?)-->`)

// stripPromptComments 去掉正文里的 HTML 注释块并整理首尾空白。
func stripPromptComments(body string) string {
	return strings.TrimSpace(promptCommentPattern.ReplaceAllString(body, ""))
}

// parsePromptVarComment 从片段正文开头解析变量注释行,返回形如
// 「Workspace 当前工作区路径」的声明列表(与 promptSpec.Vars 同格式);
// 没有注释行返回 nil。
func parsePromptVarComment(body string) []string {
	m := promptVarCommentPattern.FindStringSubmatch(strings.TrimLeft(body, " \t\r\n"))
	if m == nil {
		return nil
	}
	// 中英文分号都当分隔符:手写文件时很容易打成全角
	raw := strings.NewReplacer("；", ";", "，", ";").Replace(m[1])
	var out []string
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(part), "。"))
		if part == "" {
			continue
		}
		name, rest, _ := strings.Cut(part, " ")
		name = strings.TrimPrefix(name, ".")
		if name == "" {
			continue
		}
		out = append(out, strings.TrimSpace(name+" "+rest))
	}
	return out
}

// parsePromptDoc 把一份提示词文档拆成「片段名 → 正文模板」。
func parsePromptDoc(text string) (map[string]string, error) {
	docs, _, err := parsePromptDocWithVars(text)
	return docs, err
}

// parsePromptDocWithVars 解析文档,同时取出每个片段声明的变量(见 promptVarCommentPattern)。
// 规则见 prompts/default.md 文件头:行首「# [片段名]」分段,其余内容归入当前段,
// 不在任何段之前的内容(文件头注释)与段名之前/之后的空行都会被忽略;
// 段内 HTML 注释(含变量注释行)在正文里剥掉,但变量声明会被单独取出。
func parsePromptDocWithVars(text string) (map[string]string, map[string][]string, error) {
	docs := make(map[string]string)
	vars := make(map[string][]string)
	key := ""
	var lines []string

	flush := func() error {
		if key == "" {
			return nil
		}
		raw := strings.Join(lines, "\n")
		body := stripPromptComments(raw)
		if body == "" {
			return fmt.Errorf("片段 %s 没有正文", key)
		}
		docs[key] = body
		if v := parsePromptVarComment(raw); len(v) > 0 {
			vars[key] = v
		}
		return nil
	}

	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, raw := range strings.Split(text, "\n") {
		if m := promptSectionPattern.FindStringSubmatch(raw); m != nil {
			if err := flush(); err != nil {
				return nil, nil, err
			}
			k := m[1]
			if !isValidPromptKey(k) {
				return nil, nil, fmt.Errorf("片段名不合法: %q", k)
			}
			if _, dup := docs[k]; dup {
				return nil, nil, fmt.Errorf("片段 %s 重复出现", k)
			}
			key, lines = k, nil
			continue
		}
		// 写错的分段标记(漏方括号 / 级别不对):只对已知片段名报错(那是真正的
		// 迁移或笔误场景),正文里恰好写成「## Prerequisites」这类小标题不受影响。
		if name, ok := miswrittenPromptMarker(raw); ok {
			return nil, nil, fmt.Errorf("分段标记写法不对:片段 %s 必须独占一行并写成「# [%s]」(一级标题 + 方括号),而不是 %q", name, name, strings.TrimSpace(raw))
		}
		if key != "" {
			lines = append(lines, raw)
		}
	}
	if err := flush(); err != nil {
		return nil, nil, err
	}
	return docs, vars, nil
}

// serializePromptDoc 把片段集合写回文档格式。
// 顺序按内置定义来(系统提示词 → 内置工具),未登记的片段按字母序排在最后,
// 让用户手写的文件与程序写回的格式保持一致。
func serializePromptDoc(docs map[string]string) string {
	var sb strings.Builder
	sb.WriteString(promptOverrideHeader)
	sb.WriteString("\n")
	for _, key := range promptDocOrder(docs) {
		sb.WriteString("\n# [")
		sb.WriteString(key)
		sb.WriteString("]\n\n")
		sb.WriteString(strings.TrimSpace(docs[key]))
		sb.WriteString("\n")
	}
	return sb.String()
}

// promptOverrideHeader 用户自定义文件的文件头说明(程序写回时带上)。
const promptOverrideHeader = `<!--
Felix 提示词自定义文件:只写需要修改的片段即可,没写的片段自动沿用内置默认。
格式:每段以「# [片段名]」一级标题独占一行开始,方括号是「这一行是程序用的
     片段 key」的标记(不是给模型看的标题),正文到下一个「# [片段名]」行为止;
     给模型看的标题写「##」二级标题;正文按 Go text/template 渲染(变量见内置 default.md 文件头)。
片段名与内置文件一致,不要改名。删除某段即恢复该段的默认内容。
-->`

// promptDocOrder 片段在文件里的排列顺序:系统提示词 → 内置工具 → 其余(字母序)。
func promptDocOrder(docs map[string]string) []string {
	order := make([]string, 0, len(docs))
	seen := make(map[string]bool, len(docs))
	add := func(key string) {
		if _, ok := docs[key]; ok && !seen[key] {
			seen[key] = true
			order = append(order, key)
		}
	}
	for _, spec := range promptSpecs {
		add(spec.Key)
	}
	// 命令工具的片段名固定为 tool.shell,不随本机 shell 变
	add(promptShellKey)
	for _, t := range builtinTools {
		if isShellTool(t.Name) {
			continue
		}
		add(toolDescKey(t.Name))
	}
	rest := make([]string, 0, len(docs))
	for key := range docs {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(order, rest...)
}

/* ---------------- 旧格式文件迁移 ---------------- */

// promptLegacyBackupSuffix 旧格式用户文件的备份后缀(内容不丢,只是不再被读取)。
const promptLegacyBackupSuffix = ".legacy-bak"

// promptRetiredKeys 已合并/废弃的片段名 → 它的内容现在在哪个片段里。
// 用户文件里还写着这些段时,解析依然合法(片段名格式没问题)但不会被任何地方读取,
// 用户的自定义会凭空失效——所以与旧分段语法同样处理:整份备份并提示。
var promptRetiredKeys = map[string]string{
	"identity":           "base",
	"memory_convention":  "base",
	"tool_guide":         "base",
	"explore_discipline": "base",
}

// retiredPromptKeyIn 找出文档里第一个已废弃的片段名。
func retiredPromptKeyIn(text string) (string, bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		if m := promptSectionPattern.FindStringSubmatch(line); m != nil {
			if _, retired := promptRetiredKeys[m[1]]; retired {
				return m[1], true
			}
		}
	}
	return "", false
}

// migrateLegacyPromptOverride 检查用户自定义文件是否已经失效:还在用已废弃的分段
// 语法(「## 片段名」漏方括号、「### [片段名]」级别不对),或还写着已合并进 base
// 的旧片段名(identity / tool_guide / …)。
// 命中则整份改名备份(内容不丢)并返回给用户看的提示,否则返回空串。
// 解析层遇到旧格式本来就会报错并回落默认,这里多一步是为了让用户知道
// 「我改的内容为什么没生效、文件去哪了」——静默失效比报错更难排查。
func migrateLegacyPromptOverride() string {
	path, err := promptOverridePath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var reason string
	if hasMiswrittenMarker(string(data)) {
		reason = "提示词文件还在用已废弃的旧语法(「## 片段名」或「### [片段名]」),本次启动已停用(全部提示词暂时回落内置默认)"
	} else if key, ok := retiredPromptKeyIn(string(data)); ok {
		reason = fmt.Sprintf("提示词文件里的「# [%s]」片段已并入「# [%s]」而废弃,本次启动已停用整份自定义(全部提示词暂时回落内置默认)", key, promptRetiredKeys[key])
	}
	if reason == "" {
		return ""
	}
	backup := path + promptLegacyBackupSuffix
	_ = os.Remove(backup)
	if err := os.Rename(path, backup); err != nil {
		log.Printf("备份旧版提示词文件失败: %v", err)
		return ""
	}
	log.Printf("%s;已备份为 %s", reason, backup)
	return fmt.Sprintf("%s,原文件备份在 %s。新语法:每段以「# [片段名]」一级标题独占一行开始,详见内置 default.md 文件头。", reason, backup)
}

// miswrittenPromptMarker 认出「写错的分段标记」:已知片段名的旧写法或笔误
// (「## 片段名」漏方括号、「###[片段名]」级别不对)。只认已知片段名,正文里
// 恰好写成「## Prerequisites」这类小标题不受影响。
func miswrittenPromptMarker(line string) (string, bool) {
	if m := promptMisMarkerPattern.FindStringSubmatch(line); m != nil && promptExists(m[1]) {
		return m[1], true
	}
	if m := promptMisTitlePattern.FindStringSubmatch(line); m != nil && promptExists(m[1]) {
		return m[1], true
	}
	return "", false
}

// hasMiswrittenMarker 原文里是否出现写错的分段标记(旧格式/笔误)。
func hasMiswrittenMarker(text string) bool {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		if _, ok := miswrittenPromptMarker(line); ok {
			return true
		}
	}
	return false
}

/* ---------------- 内置默认 / 用户自定义 ---------------- */

// builtinPromptDocs 解析后的出厂默认片段(惰性,进程内只解析一次)。
var builtinPromptDocs = sync.OnceValue(func() map[string]string {
	data, err := promptAssets.ReadFile(promptDirName + "/" + promptDocName)
	if err != nil {
		log.Printf("读取内置提示词文件失败: %v", err)
		return map[string]string{}
	}
	docs, err := parsePromptDoc(string(data))
	if err != nil {
		log.Printf("解析内置提示词文件失败: %v", err)
		return map[string]string{}
	}
	return docs
})

// builtinPromptDefault 返回片段的出厂默认模板;不存在返回空串。
func builtinPromptDefault(key string) string {
	return builtinPromptDocs()[key]
}

// builtinPromptVarDecls 出厂默认文件里各片段声明的变量(惰性解析一次)。
var builtinPromptVarDecls = sync.OnceValue(func() map[string][]string {
	data, err := promptAssets.ReadFile(promptDirName + "/" + promptDocName)
	if err != nil {
		return map[string][]string{}
	}
	_, vars, err := parsePromptDocWithVars(string(data))
	if err != nil {
		log.Printf("解析内置提示词变量声明失败: %v", err)
		return map[string][]string{}
	}
	return vars
})

// builtinPromptVars 返回片段在提示词文件里声明的变量(形如「Workspace 说明」)。
// 变量声明只认内置文件:用户的自定义片段沿用同一套变量,不必抄注释行。
func builtinPromptVars(key string) []string {
	return builtinPromptVarDecls()[key]
}

// init 把出厂默认接给引擎包:全应用只有 prompts/default.md 一份提示词来源,
// 引擎包不再自带 prompts/ 目录(避免同一段文字维护两处)。
func init() {
	agent.PromptDefaultSource = func(key string) (string, bool) {
		tpl, ok := builtinPromptDocs()[key]
		return tpl, ok
	}
}

// promptOverrideDir 用户自定义文件所在目录 %AppData%\Felix\prompts(不存在则创建)。
func promptOverrideDir() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, promptDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// promptOverridePath 用户自定义文件的完整路径。
func promptOverridePath() (string, error) {
	dir, err := promptOverrideDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, promptDocName), nil
}

// readPromptOverrideDocs 读并解析用户自定义文件;文件不存在返回空集合。
// 解析失败返回错误(调用方回落默认,面板上则提示用户文件写坏了)。
type promptOverrideCacheEntry struct {
	path   string
	exists bool
	mod    time.Time
	size   int64
	docs   map[string]string
}

var (
	promptVersion          atomic.Int64
	promptOverrideCacheMu  sync.Mutex
	promptOverrideCacheVal bool
	promptOverrideCache    promptOverrideCacheEntry
)

// promptCacheVersion 提示词内容版本号:覆盖文件重载/写入时递增,供按 schema/模板的缓存失效。
func promptCacheVersion() int64 { return promptVersion.Load() }

func invalidatePromptOverrideCache() {
	promptOverrideCacheMu.Lock()
	promptOverrideCacheVal = false
	promptOverrideCacheMu.Unlock()
	promptVersion.Add(1)
}

func clonePromptDocs(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// readPromptOverrideDocs 读取用户自定义文件;文件不存在返回空集合。
// 读取/解析失败返回错误(调用方回退默认,并提示用户文件写坏了)。
// 结果按 path + mtime + size 缓存:之前每次 promptText 都重新读盘并解析整份文档,
// 每轮为几十个工具渲染描述会重复几十次。
func readPromptOverrideDocs() (map[string]string, error) {
	path, err := promptOverridePath()
	if err != nil {
		return map[string]string{}, err
	}
	sig := settingsSigOf(path)
	promptOverrideCacheMu.Lock()
	if promptOverrideCacheVal && promptOverrideCache.path == path && promptOverrideCache.exists == sig.exists &&
		(!sig.exists || (promptOverrideCache.size == sig.size && promptOverrideCache.mod.Equal(sig.mod))) {
		docs := clonePromptDocs(promptOverrideCache.docs)
		promptOverrideCacheMu.Unlock()
		return docs, nil
	}
	promptOverrideCacheMu.Unlock()

	data, rerr := os.ReadFile(path)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			empty := map[string]string{}
			promptOverrideCacheMu.Lock()
			promptOverrideCache = promptOverrideCacheEntry{path: path, exists: false, docs: empty}
			promptOverrideCacheVal = true
			promptOverrideCacheMu.Unlock()
			promptVersion.Add(1)
			return map[string]string{}, nil
		}
		return map[string]string{}, rerr
	}
	docs, perr := parsePromptDoc(string(data))
	if perr != nil {
		return map[string]string{}, fmt.Errorf("自定义提示词文件格式有误: %v", perr)
	}
	promptOverrideCacheMu.Lock()
	promptOverrideCache = promptOverrideCacheEntry{path: path, exists: true, mod: sig.mod, size: sig.size, docs: docs}
	promptOverrideCacheVal = true
	promptOverrideCacheMu.Unlock()
	promptVersion.Add(1)
	return clonePromptDocs(docs), nil
}

// promptOverrideBakSuffix 用户自定义提示词的上一版留存后缀:主文件 + 该后缀即备份文件
// (与 settings.json / 工作区索引的「主文件 + .bak」同一口径)。用户手写的片段没有
// 第二份副本,覆写前留一份上一版有效内容,写坏了还能人工恢复。
const promptOverrideBakSuffix = ".bak"

// promptDocUsable 判断一份用户自定义文件是不是「可用的上一版」(值得留成 .bak):
// 解析不出任何片段、或有片段的模板语法错误,都算坏文件 —— 坏文件不去覆盖好备份
// (与 SaveConfig 存 settings.json.bak 同口径:只留有效内容)。
func promptDocUsable(text string) bool {
	docs, err := parsePromptDoc(text)
	if err != nil || len(docs) == 0 {
		return false
	}
	for _, body := range docs {
		if _, ok := renderPrompt(body, nil); !ok {
			return false
		}
	}
	return true
}

// writePromptOverrideDocs 把片段集合写回用户自定义文件(空集合视为删除文件)。
//
// 写盘走 atomicWriteFile(tmp + fsync + rename),不再裸 os.WriteFile:后者先截断再写,
// 进程被杀/磁盘满会留下半截文件,而用户的自定义片段是唯一副本(丢了只能回落内置默认)。
func writePromptOverrideDocs(docs map[string]string) error {
	path, err := promptOverridePath()
	if err != nil {
		return err
	}
	backup := path + promptOverrideBakSuffix
	if len(docs) == 0 {
		// 整份自定义被清空:主文件与备份一并删掉,不留孤儿的旧提示词
		for _, p := range []string{path, backup} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		invalidatePromptOverrideCache()
		return nil
	}
	// 覆写前留存上一版有效内容;旧文件本身已损坏(解析不过/模板语法错)时不备份,
	// 避免把唯一的好备份覆盖成坏数据
	if old, rerr := os.ReadFile(path); rerr == nil && len(old) > 0 && promptDocUsable(string(old)) {
		_ = atomicWriteFile(backup, old, 0o644)
	}
	if err := atomicWriteFile(path, []byte(serializePromptDoc(docs)), 0o644); err != nil {
		return fmt.Errorf("写入自定义提示词文件失败: %v", err)
	}
	invalidatePromptOverrideCache()
	return nil
}

/* ---------------- 渲染 ---------------- */

// renderPrompt 渲染提示词模板;失败返回 ("", false)。
func renderPrompt(tpl string, vars map[string]any) (string, bool) {
	return agent.RenderPromptTemplate(tpl, vars)
}

// promptText 取片段的最终文本:用户自定义优先,渲染失败逐级回落出厂默认。
func promptText(key string, vars map[string]any) string {
	if override, err := readPromptOverrideDocs(); err != nil {
		log.Printf("读取自定义提示词失败(本次使用内置默认): %v", err)
	} else if tpl, ok := override[key]; ok && strings.TrimSpace(tpl) != "" {
		if text, ok := renderPrompt(tpl, vars); ok && text != "" {
			return text
		}
		log.Printf("提示词片段 %s 的自定义内容渲染失败,已回落内置默认", key)
	}
	def := builtinPromptDefault(key)
	if text, ok := renderPrompt(def, vars); ok && text != "" {
		return text
	}
	if def == "" {
		return ""
	}
	log.Printf("提示词片段 %s 内置默认渲染失败,按原文注入", key)
	return strings.TrimSpace(def)
}

// agentPromptFunc 提供给引擎的渲染入口(注入 agent.Config.PromptFunc):
// 覆盖优先级与回落策略完全由宿主决定,引擎只拿最终文本。def 是引擎侧给的
// 内置默认(宿主会把它接到同一个提示词文件,正常路径下与内置段落一致)。
func agentPromptFunc(key, def string, vars map[string]any) string {
	if text := promptText(key, vars); text != "" {
		return text
	}
	if text, ok := renderPrompt(def, vars); ok && text != "" {
		return text
	}
	return strings.TrimSpace(def)
}

/* ---------------- 工具描述片段(tool.<工具名>) ---------------- */

// toolDescKey 内置工具描述对应的片段名:命令工具固定为 tool.shell,其余 tool.<工具名>。
func toolDescKey(toolName string) string {
	if isShellTool(toolName) {
		return promptShellKey
	}
	return "tool." + toolName
}

// toolPromptVars 工具描述模板可用的变量(与 default.md 文件头的总表对应)。
// 动态工具靠这些变量条件渲染「当前模型看到什么」(能读图 / 交给读图模型代看 / 都不行)。
func toolPromptVars(view agent.ToolView) map[string]any {
	return map[string]any{
		"shell":         shellToolName(),
		"VisionCapable": view.VisionCapable,
		"HelperModel":   view.HelperModel,
		"MaxImages":     agent.MaxAttachedImages,
	}
}

// toolDescription 返回内置工具当前生效的描述文本(来自提示词文件,可被用户覆盖)。
func toolDescription(toolName string, view agent.ToolView) string {
	return promptText(toolDescKey(toolName), toolPromptVars(view))
}

/* ---------------- 启动提示 ---------------- */

var (
	startupNoticeOnce sync.Once
	startupNotice     string
)

// ConsumeStartupNotice 返回本次启动需要口头告知用户的提示(无则空串)。
// 前端在 onMounted 里拉一次并用 toast 展示:后端不在 startup 里推事件,
// 避免与前端注册监听的时机赛跑。探测逻辑用 sync.Once 保证进程内只跑一次
// (旧格式文件被备份后自然也不会再命中)。
func (a *App) ConsumeStartupNotice() string {
	startupNoticeOnce.Do(func() {
		startupNotice = migrateLegacyPromptOverride()
	})
	return startupNotice
}
