package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

/* ================= run_command 极危命令黑名单 =================
 *
 * 本机是单人自用环境,命令权限**不再逐次询问**(用户明确「审核条给我也不会看」),
 * 只保留一道硬闸:命中黑名单的**极度危险**命令直接拒绝执行,并把原因回给模型。
 *
 * 口径(宁窄不宽):
 *   - 只拦「一次误操作就不可挽回」的动作:抹盘/分区/改引导/关机重启、
 *     删盘根/系统目录/用户主目录、删库(DROP DATABASE/SCHEMA);
 *   - 其余一律放行:`rm -rf node_modules`、`git reset --hard`、`taskkill /f`
 *     这类有风险但影响局部/可恢复的操作不拦——拦了只会让模型反复换写法;
 *   - 静态分析挡不住刻意混淆(变量拼接、下载脚本再执行),目标只是拦「意外」;
 *   - 被拦时回一句可读原因,模型可以换个写法,或请用户自己手动执行。
 *
 * 想调松/调紧只改下面几张表即可(bannedCommands / bannedPrefixes /
 * bannedPatterns / destructiveCommands / dangerousTargets)。
 */

/* ---------------- 解析层:命令切分与 tokenize ---------------- */

// splitCmdSegments 按 shell 连接符(| & ; 换行)把整条命令切成多段——
// 管道里、&& 后面藏着的危险命令同样要被抓到。引号内也切(宁可多切几段,
// 不可漏切:cmd 的引号并不保护 & ,PowerShell 里也可能写字面命令串)。
func splitCmdSegments(command string) []string {
	var segs []string
	var sb strings.Builder
	escaped := false
	for _, r := range command {
		if escaped {
			sb.WriteRune(r)
			escaped = false
			continue
		}
		if r == '^' || r == '`' {
			sb.WriteRune(r)
			escaped = true
			continue
		}
		if r == '|' || r == '&' || r == ';' || r == '\n' {
			segs = append(segs, strings.TrimSpace(sb.String()))
			sb.Reset()
			continue
		}
		sb.WriteRune(r)
	}
	segs = append(segs, strings.TrimSpace(sb.String()))
	out := segs[:0]
	for _, s := range segs {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// tokenizeSegment 把一个命令段切成 (命令名, 参数 token 序列):按空白切分,
// 引号内空白算一个 token;跳过重定向 token(> >> < 2> 等)。
func tokenizeSegment(seg string) (cmdName string, args []string) {
	var tokens []string
	var sb strings.Builder
	inQuote := false
	escaped := false
	flush := func() {
		if sb.Len() > 0 {
			tokens = append(tokens, sb.String())
			sb.Reset()
		}
	}
	for _, r := range seg {
		if escaped {
			sb.WriteRune(r)
			escaped = false
			continue
		}
		if r == '^' || r == '`' {
			escaped = true
			continue
		}
		if r == '"' || r == '\'' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (r == ' ' || r == '\t') {
			flush()
			continue
		}
		sb.WriteRune(r)
	}
	flush()

	var kept []string
	skipNext := false
	for _, t := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		if t == ">" || t == ">>" || t == "<" || t == "<<" {
			skipNext = true
			continue
		}
		if isRedirectToken(t) {
			continue
		}
		kept = append(kept, t)
	}
	if len(kept) == 0 {
		return "", nil
	}
	return kept[0], kept[1:]
}

// isRedirectToken 判断是否为重定向 token(如 >、>>、2>、1>> 等)
func isRedirectToken(t string) bool {
	if t == ">" || t == "<" || t == ">>" || t == "<<" {
		return true
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c >= '0' && c <= '9' {
			continue
		}
		if c == '>' || c == '<' {
			return true
		}
		break
	}
	return false
}

// normalizeCmdName 规范化命令名:去前导 @ / &(PowerShell 的调用运算符)、
// 去路径、去扩展名、小写。
func normalizeCmdName(name string) string {
	n := strings.TrimSpace(name)
	n = strings.TrimLeft(n, "@&") // 批处理的 @echo / PowerShell 的 & 调用运算符
	n = strings.TrimSpace(n)
	base := n
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	lower := strings.ToLower(base)
	for _, ext := range []string{".exe", ".com", ".bat", ".cmd", ".ps1", ".sh"} {
		if strings.HasSuffix(lower, ext) {
			lower = strings.TrimSuffix(lower, ext)
			break
		}
	}
	return lower
}

/* ---------------- 规则表 ---------------- */

// bannedCommands 一票否决:不管参数是什么都不允许(抹盘/分区/引导/关机等)。
var bannedCommands = map[string]string{
	"format":           "格式化磁盘",
	"diskpart":         "分区表操作",
	"clear-disk":       "清空磁盘",
	"initialize-disk":  "初始化磁盘",
	"format-volume":    "格式化分区",
	"remove-partition": "删除分区",
	"fdisk":            "分区表操作",
	"sfdisk":           "分区表操作",
	"parted":           "分区表操作",
	"dd":               "按块覆写磁盘",
	"bcdedit":          "修改启动配置",
	"bootrec":          "改写引导记录",
	"vssadmin":         "卷影副本(可删除备份/还原点)",
	"wbadmin":          "系统备份/还原(可删除备份)",
	"stop-computer":    "关机",
	"restart-computer": "重启",
	"clear-recyclebin": "清空回收站",
}

// bannedPrefixes 前缀命中的禁止命令(如 mkfs.ext4 / mkntfs)
var bannedPrefixes = []struct {
	prefix string
	reason string
}{
	{"mkfs", "格式化文件系统"},
	{"mkntfs", "格式化文件系统"},
}

// destructiveCommands 删除类命令:命令本身允许,但**目标**命中危险路径时拦。
var destructiveCommands = map[string]bool{
	"rm": true, "remove-item": true, "ri": true, "del": true, "erase": true,
	"rd": true, "rmdir": true, "unlink": true, "shred": true, "sdelete": true,
}

// dangerousTargets 危险删除目标(小写、比较前会去掉尾部通配与分隔符)。
var dangerousTargets = []string{
	`c:`, `c:\windows`, `c:\program files`, `c:\program files (x86)`,
	`c:\programdata`, `c:\users`, `c:\`,
	`/`, `/etc`, `/usr`, `/bin`, `/sbin`, `/var`, `/boot`, `/home`, `/root`, `/opt`,
}

// bannedPatterns 正则兜底:覆盖藏在参数/字符串里、解析层看不出命令名的写法
// (关机重启由 bannedCommands 的 shutdown 分支处理,这里不重复,否则
// `shutdown /a` 这种取消关机的无害写法会被误拦)。
var bannedPatterns = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`(?i)--no-preserve-root`), "强制递归删除根目录"},
	{regexp.MustCompile(`(?i)\bdrop\s+(database|schema)\b`), "删除数据库/模式"},
	{regexp.MustCompile(`(?i)\bformat\s+[a-z]:`), "格式化磁盘"},
}

/* ---------------- 判定 ---------------- */

// dangerousDeleteTarget 判断一个删除目标是否是「不可挽回」的位置:
// 盘根、系统目录、用户主目录(及其上级)、当前目录/上级目录、裸通配符。
func dangerousDeleteTarget(tok string) bool {
	t := strings.ToLower(strings.Trim(strings.TrimSpace(tok), `"'`))
	if t == "" {
		return false
	}
	t = strings.TrimRight(t, `*?.`)
	t = strings.TrimRight(t, `\/`)
	if t == "" {
		return true // 原本就是 / 、*、. 之类
	}
	switch t {
	case "..", "~", "$home", "${home}", "$env:userprofile", "%userprofile%", "%homedrive%":
		return true
	}
	for _, d := range dangerousTargets {
		if t == d || t == strings.TrimRight(d, `\/`) {
			return true
		}
	}
	// 用户主目录本身、以及它上一级(C:\Users):删掉即丢光个人数据
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		h := strings.ToLower(filepath.Clean(home))
		if t == h || t == strings.ToLower(filepath.Dir(h)) {
			return true
		}
	}
	return false
}

// unwrapScript 若一段是「shell 包装器 + 内联脚本」,返回其内联脚本,供递归检查
// (否则 `cmd /c del /s /q C:\` 里的 del 会绕过黑名单)。无内联脚本时返回空。
func unwrapScript(name string, args []string) string {
	switch name {
	case "cmd":
		for i, a := range args {
			if la := strings.ToLower(a); la == "/c" || la == "/k" {
				return strings.Join(args[i+1:], " ")
			}
		}
	case "powershell", "pwsh":
		for i, a := range args {
			switch strings.ToLower(a) {
			case "-c", "-command", "--command":
				return strings.Join(args[i+1:], " ")
			}
		}
	case "bash", "sh", "zsh", "dash", "ksh":
		for i, a := range args {
			if a == "-c" {
				return strings.Join(args[i+1:], " ")
			}
		}
	}
	return ""
}

// maxUnwrapDepth 包装器递归检查的最大层数(cmd /c pwsh -Command ...)
const maxUnwrapDepth = 4

// blockedCommand 判断命令是否命中极危黑名单,命中返回给模型看的原因;
// 空串表示放行。
func blockedCommand(command string) string {
	return blockedCommandDepth(command, 0)
}

func blockedCommandDepth(command string, depth int) string {
	if depth > maxUnwrapDepth {
		return ""
	}
	for _, seg := range splitCmdSegments(command) {
		cmdName, args := tokenizeSegment(seg)
		if cmdName == "" {
			continue
		}
		name := normalizeCmdName(cmdName)
		if reason, ok := bannedCommands[name]; ok {
			return reason
		}
		for _, p := range bannedPrefixes {
			if strings.HasPrefix(name, p.prefix) {
				return p.reason
			}
		}
		// shutdown 的取消动作(/a、-a)无害,放行;其余关机/重启一律拦
		if name == "shutdown" {
			abort := false
			for _, a := range args {
				if strings.EqualFold(a, "/a") || strings.EqualFold(a, "-a") {
					abort = true
					break
				}
			}
			if !abort {
				return "关机/重启(会中断当前工作)"
			}
		}
		if destructiveCommands[name] {
			for _, a := range args {
				if dangerousDeleteTarget(a) {
					return "删除盘根/系统目录/用户目录"
				}
			}
		}
		if inner := unwrapScript(name, args); inner != "" {
			if reason := blockedCommandDepth(inner, depth+1); reason != "" {
				return reason
			}
		}
	}
	for _, p := range bannedPatterns {
		if p.re.MatchString(command) {
			return p.reason
		}
	}
	return ""
}

// blockedCommandText 组装拒绝执行的错误文本(原样回给模型)。
func blockedCommandText(command, reason string) string {
	first := strings.TrimSpace(command)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	if r := []rune(first); len(r) > 160 {
		first = string(r[:160]) + "…"
	}
	return "命令已被本地黑名单拒绝执行(极度危险):" + reason +
		"\n命令: " + first +
		"\n这是宿主侧的硬拦截,重试同一条命令不会成功。请改写成只影响工作区内文件的安全做法;" +
		"若确实需要执行,请让用户自己在终端里手动运行。"
}

// blockedCommandArgs 从工具参数 JSON 中取出 command 并做黑名单检查;
// 参数解析失败时返回空(交给 runCommand 自己报参数错误)。
func blockedCommandArgs(args json.RawMessage) string {
	var p struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return ""
	}
	return blockedCommand(p.Command)
}

// runCommandYoloSkipConfirm 判断工具在 yolo 模式下是否可直接放行(动作级风险):
// 仅当全局模式为 yolo,且该动作被判定为低危。
//
// run_command 已不再逐次询问(见 tools.go 的 NoConfirm),这里只剩 desktop:
// 写类动作(click/type/key/launch/close…)只影响用户眼前的桌面,不删文件不改代码;
// yolo 模式本就是「别问我」的语义,再逐次打断会把一串 GUI 冒烟测试变成不停点确认。
func runCommandYoloSkipConfirm(cfg Settings, tool *Tool, args json.RawMessage, ws string) bool {
	if cfg.PermissionMode != "yolo" {
		return false
	}
	return tool.Name == "desktop"
}
