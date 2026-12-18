package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

/* ================= 命令工具极危命令黑名单 =================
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
// dangerousTargets 危险删除目标(小写、已归一化为 / 分隔、去尾斜杠);盘符根
// (任意 X:\)由 isDriveRoot 另外判定,不在这里逐个枚举。
var dangerousTargets = []string{
	`c:/windows`, `c:/program files`, `c:/program files (x86)`,
	`c:/programdata`, `c:/users`, `c:`,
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

// pathTokenRe 匹配命令文本里的绝对路径 token(Windows 盘符路径、UNC、Unix 风格)。
// 只用于「管道/子表达式里的删除目标」这一种兜底判定,不参与其他策略。
var pathTokenRe = regexp.MustCompile(`(?i)[a-z]:\\[^\s"'|;()<>]*|\\\\[^\s"'|;()<>]+|/[^\s"'|;()<>]*`)

// pathsInCommand 提取整条命令里出现的绝对路径(跨管道段共用)。
func pathsInCommand(command string) []string {
	return pathTokenRe.FindAllString(command, -1)
}

// dangerousDeleteHit 判断一条删除命令是否命中危险目标。
//
// 先看本段参数;本段一个目标都没有时(典型写法
// `Get-ChildItem C:\Windows | Remove-Item -Recurse -Force`)再看整条命令里
// 其他段出现的绝对路径 —— 否则「管道目标」永远不在被判定之列。
func dangerousDeleteHit(args []string, outerPaths []string) bool {
	for _, a := range args {
		if dangerousDeleteTarget(a) {
			return true
		}
	}
	hasOwnTarget := false
	for _, a := range args {
		if a != "" && !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "/") {
			hasOwnTarget = true
			break
		}
	}
	if hasOwnTarget {
		return false
	}
	for _, p := range outerPaths {
		if dangerousDeleteTarget(p) {
			return true
		}
	}
	return false
}

// normalizeDangerTarget 把删除目标归一化成可比较的形式(小写、正斜杠、无尾斜杠):
//   - 反斜杠统一成 /,按 path.Clean 消掉 . 与 ..(C:\foo\.. 与 C:\ 视为同一目标)
//   - Windows 每段尾部会被系统忽略的点/空格先去掉(C:\Windows. 等同 C:\Windows)
//   - 展开常见的环境变量简写(SystemDrive/USERPROFILE/HOME)
func normalizeDangerTarget(raw string) string {
	t := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`))
	home, _ := os.UserHomeDir()
	sysDrive := strings.TrimRight(os.Getenv("SystemDrive"), `\/`)
	if sysDrive == "" {
		sysDrive = "c:"
	}
	homeDrive := ""
	if home != "" {
		homeDrive = filepath.VolumeName(home)
	}
	t = strings.ReplaceAll(t, `${env:systemdrive}`, strings.ToLower(sysDrive))
	t = strings.ReplaceAll(t, `$env:systemdrive`, strings.ToLower(sysDrive))
	t = strings.ReplaceAll(t, `%systemdrive%`, strings.ToLower(sysDrive))
	if home != "" {
		lh := strings.ToLower(home)
		t = strings.ReplaceAll(t, `${env:userprofile}`, lh)
		t = strings.ReplaceAll(t, `$env:userprofile`, lh)
		t = strings.ReplaceAll(t, `%userprofile%`, lh)
		t = strings.ReplaceAll(t, `${home}`, lh)
		t = strings.ReplaceAll(t, `$home`, lh)
	}
	if homeDrive != "" {
		t = strings.ReplaceAll(t, `${env:homedrive}`, strings.ToLower(homeDrive))
		t = strings.ReplaceAll(t, `$env:homedrive`, strings.ToLower(homeDrive))
		t = strings.ReplaceAll(t, `%homedrive%`, strings.ToLower(homeDrive))
	}
	if t == "" {
		return ""
	}
	t = strings.ReplaceAll(t, `\`, `/`)
	segs := strings.Split(t, "/")
	for i, s := range segs {
		if s == "." || s == ".." {
			continue
		}
		segs[i] = strings.TrimRight(s, " .")
	}
	t = path.Clean(strings.Join(segs, "/"))
	return t
}

// isDriveRoot 判断归一化后的目标是否是任意盘符根(如 d:、e:)。
func isDriveRoot(t string) bool {
	if len(t) != 2 || t[1] != ':' {
		return false
	}
	return t[0] >= 'a' && t[0] <= 'z'
}

// dangerousDeleteTarget 判断一个删除目标是否是「不可挽回」的位置:
// 盘根、系统目录、用户主目录(及其上级)、当前目录/上级目录、裸通配符。
// 先归一化(消 ..、尾部点/空格/通配符、展开常见环境变量)再比较,避免
// C:\foo\.. 或 C:\Windows\System32\..\.. 这类写法绕过黑名单。
func dangerousDeleteTarget(tok string) bool {
	t := strings.ToLower(strings.Trim(strings.TrimSpace(tok), `"'`))
	if t == "" {
		return false
	}
	// 原本就是 / 、*、. 之类(纯通配/点/分隔符)
	if strings.Trim(t, "*?. \t/\\") == "" {
		return true
	}
	switch t {
	case "..", "~", "$home", "${home}", "$env:userprofile", "%userprofile%",
		"$env:systemdrive", "%systemdrive%", "$env:homedrive", "%homedrive%":
		return true
	}
	// 尾部通配符不影响目标(rm -rf C:\Windows\* 仍是删系统目录)
	t = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(t), "*?"))
	n := normalizeDangerTarget(t)
	if n == "" {
		return false
	}
	if n == "." || n == ".." || n == "/" || isDriveRoot(n) {
		return true
	}
	for _, d := range dangerousTargets {
		if n == d {
			return true
		}
	}
	// 用户主目录本身、以及它上一级(C:\Users):删掉即丢光个人数据
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		h := normalizeDangerTarget(home)
		if n == h || n == path.Dir(h) {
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
		/* fail-closed:命令被套了这么多层包装,我们已经无法看清它实际执行什么。
		 * 从前这里返回空串(= 放行),而爆出它的正是 `cmd /c cmd /c …` 五层嵌套 ——
		 * 最外层看起来合法,真正要执行的 format C: 从未被校验过。 */
		return fmt.Sprintf("命令嵌套超过 %d 层,无法校验其真实内容(请把要执行的命令直接写出,不要层层包 cmd /c / pwsh -Command)", maxUnwrapDepth)
	}
	// 管道/子表达式里的删除目标不在本段参数里(见下方 destructiveCommands 分支)
	outerPaths := pathsInCommand(command)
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
			if dangerousDeleteHit(args, outerPaths) {
				return "删除盘根/系统目录/用户目录"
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
