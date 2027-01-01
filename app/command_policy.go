package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

/* ================= 命令工具极危命令闸门 =================
 *
 * 这里只做极危识别，不授予执行权限。普通命令由引擎按全局模式审批。
 * 命中极危规则时，非 YOLO 直接拒绝；只有 YOLO 单次授权才可能放行。
 *
 * 口径(宁窄不宽,**按命令语义判定,不做全文关键词扫**):
 *   - 只拦「一次误操作就不可挽回」的动作:抹盘/分区/改引导/关机重启、
 *     删盘根/系统目录/用户主目录、删库(DROP DATABASE/SCHEMA);
 *   - 其余不标极危:`rm -rf node_modules`、`git reset --hard`、`taskkill /f`
 *     这类有风险但影响局部/可恢复的操作不拦——拦了只会让模型反复换写法;
 *   - 判定分两步:先把整条命令切成**真正的语句段**(引号内的连接符不算分隔符,
 *     # 注释 / <# #> 块注释 / here-string / here-doc 正文根本不是命令),
 *     再看该段**命令名**(是不是抹盘、分区、删库客户端)与**目标**(删的是哪儿)。
 *     因此搜索文字(grep/Select-String/rg 的模式)、输出(echo/Write-Output/printf)、
 *     提交信息、文档正文、`Get-Help` 的查文档、以及**别的语句里出现的路径**
 *     全都不参与判定(从前用正则扫全文,`grep "format C:"`、
 *     `git commit -m "别再 rm -rf /"`、注释里写 `C:\Windows` 都会被误拦);
 *   - 静态分析挡不住刻意混淆(变量拼接、下载脚本再执行),目标只是拦「意外」;
 *   - 被拦时回一句可读原因,模型可以换个写法,或请用户自己手动执行。
 *
 * 想调松/调紧只改下面几张表即可(bannedCommands / bannedPrefixes /
 * destructiveCommands / dangerousTargets / sqlClients)。
 */

/* ---------------- 解析层:切语句段与 tokenize ---------------- */

// cmdLink 描述一个语句段与前面内容的关系。
type cmdLink int

const (
	linkBreak cmdLink = iota // `;` `&&` `&` 换行:语句边界,与前面的管道链无关
	linkPipe                 // 上一段用 `|` 接到本段:本段的输入来自上游(目标可能在上游)
	linkGroup                // 括号/花括号等分组边界:仍属于同一条管道链
)

// cmdSegment 一条语句段:text 是已剥离注释与 here-string / here-doc 正文的原文。
type cmdSegment struct {
	text string
	link cmdLink
}

// parseCmdSegments 把整条命令切成语句段。
//
// 与「见 & | ; 换行就切」的朴素做法相比,这里认三类不是命令的东西(都是误报来源):
//   - 引号内的连接符与换行:cmd 与 PowerShell 的双引号、bash 的单引号都保护 & | ;
//     (PowerShell 的反引号是转义、bash 的反引号是命令替换,都不当分隔符);
//   - 注释:PowerShell/bash 的 `#`(只在 token 起始处算)与 PowerShell 的 `<# #>`;
//   - 数据正文:PowerShell here-string(`@"…"@`)与 bash here-doc(`<<EOF`)。
func parseCmdSegments(command string) []cmdSegment {
	rs := []rune(command)
	var out []cmdSegment
	var sb strings.Builder
	pending := linkBreak
	tokenStart := true
	quote := rune(0)

	emit := func() {
		t := strings.TrimSpace(sb.String())
		sb.Reset()
		tokenStart = true
		if t != "" {
			out = append(out, cmdSegment{text: t, link: pending})
		}
	}

	for i := 0; i < len(rs); {
		r := rs[i]

		// 引号内:连接符、换行、# 都是字面字符,继续留在同一段
		if quote != 0 {
			if r == '`' && quote == '"' && i+1 < len(rs) { // PowerShell 反引号转义
				sb.WriteRune(r)
				sb.WriteRune(rs[i+1])
				i += 2
				continue
			}
			if r == quote {
				quote = 0
			}
			sb.WriteRune(r)
			i++
			continue
		}

		switch {
		case r == '`' || r == '^':
			// 转义:下一个字符是字面量,不参与分隔
			sb.WriteRune(r)
			if i+1 < len(rs) {
				sb.WriteRune(rs[i+1])
				i += 2
			} else {
				i++
			}
			tokenStart = false

		case r == '\'' || r == '"':
			quote = r
			sb.WriteRune(r)
			tokenStart = false
			i++

		case r == '#' && tokenStart:
			// 行注释:吞到行尾(换行由下面的分支收尾)
			for i < len(rs) && rs[i] != '\n' {
				i++
			}

		case r == '<' && i+1 < len(rs) && rs[i+1] == '#' && tokenStart:
			// PowerShell 块注释 <# ... #>
			if j := indexRunes(rs, i+2, "#>"); j >= 0 {
				i = j + 2
			} else {
				i = len(rs)
			}

		case r == '@' && i+1 < len(rs) && (rs[i+1] == '\'' || rs[i+1] == '"') && restOfLineBlank(rs, i+2):
			// PowerShell here-string:正文是字符串数据,不是命令
			i = skipPowerShellHereString(rs, i)
			tokenStart = false

		case r == '<' && i+1 < len(rs) && rs[i+1] == '<' && !(i+2 < len(rs) && rs[i+2] == '<'):
			// bash here-doc:正文是数据。找不到结束行就按普通字符处理,
			// 免得把后面的命令整段吞掉(漏拦比误拦更糟)。
			if delim, next := parseHeredocDelim(rs, i+2); delim != "" {
				if end, ok := skipHeredocBody(rs, next, delim); ok {
					// 段头(<< 之前)照常判定;正文跳过,结束行之后是新的一行 = 新语句
					emit()
					pending = linkBreak
					i = end
					tokenStart = true
					continue
				}
			}
			sb.WriteString("<<")
			i += 2
			tokenStart = false

		case r == '|':
			if i+1 < len(rs) && rs[i+1] == '|' {
				i += 2
				emit()
				pending = linkBreak // || 是「或者」,不传数据
			} else {
				i++
				emit()
				pending = linkPipe
			}

		case r == '&':
			if i+1 < len(rs) && rs[i+1] == '&' {
				i += 2
			} else {
				i++ // 单 & 也是 cmd 的语句分隔符,PowerShell 里是调用运算符
			}
			emit()
			pending = linkBreak

		case r == ';' || r == '\n' || r == '\r':
			i++
			emit()
			pending = linkBreak

		case r == '(' || r == ')' || r == '}':
			// 子表达式/脚本块的边界:里面的东西会真正执行,但不算新语句
			i++
			emit()
			pending = linkGroup

		case r == '{' && tokenStart:
			i++
			emit()
			pending = linkGroup

		case r == ' ' || r == '\t':
			sb.WriteRune(r)
			tokenStart = true
			i++

		default:
			sb.WriteRune(r)
			tokenStart = false
			i++
		}
	}
	emit()
	return out
}

// splitCmdSegments 只要各段原文(旧签名,给测试与调试用)。
func splitCmdSegments(command string) []string {
	segs := parseCmdSegments(command)
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		out = append(out, s.text)
	}
	return out
}

// indexRunes 在 rs[start:] 里找子串 sub 的下标(没有返回 -1)。
func indexRunes(rs []rune, start int, sub string) int {
	s := string(rs[start:])
	i := strings.Index(s, sub)
	if i < 0 {
		return -1
	}
	return start + len([]rune(s[:i]))
}

// restOfLineBlank 判断 rs[start:] 到行尾是否只有空白。
func restOfLineBlank(rs []rune, start int) bool {
	for j := start; j < len(rs) && rs[j] != '\n'; j++ {
		if rs[j] != ' ' && rs[j] != '\t' && rs[j] != '\r' {
			return false
		}
	}
	return true
}

// skipPowerShellHereString 从 `@"` / `@'` 的 @ 处跳到配对的 "@ / '@ 行之后。
func skipPowerShellHereString(rs []rune, i int) int {
	q := rs[i+1]
	j := i + 2
	for j < len(rs) && rs[j] != '\n' { // 起始行剩余部分
		j++
	}
	if j < len(rs) {
		j++ // 进入正文第一行
	}
	for j < len(rs) {
		if rs[j] == q && j+1 < len(rs) && rs[j+1] == '@' {
			return j + 2
		}
		for j < len(rs) && rs[j] != '\n' {
			j++
		}
		if j < len(rs) {
			j++
		}
	}
	return len(rs)
}

// parseHeredocDelim 解析 bash here-doc 的起始标记(<<EOF / <<'EOF' / <<-EOF),
// 返回定界符与正文起点下标;不像 here-doc 时返回空串。
func parseHeredocDelim(rs []rune, start int) (string, int) {
	i := start
	if i < len(rs) && rs[i] == '-' {
		i++
	}
	for i < len(rs) && (rs[i] == ' ' || rs[i] == '\t') {
		i++
	}
	var q rune
	if i < len(rs) && (rs[i] == '\'' || rs[i] == '"') {
		q = rs[i]
		i++
	}
	var sb strings.Builder
	for i < len(rs) {
		r := rs[i]
		if q != 0 {
			if r == q {
				i++
				q = 0
				break
			}
			sb.WriteRune(r)
			i++
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' ||
			r == ';' || r == '|' || r == '&' || r == '>' || r == '<' {
			break
		}
		sb.WriteRune(r)
		i++
	}
	if q != 0 || sb.Len() == 0 { // 引号没闭合 / 没写定界符:不当 here-doc
		return "", start
	}
	return sb.String(), i
}

// skipHeredocBody 从正文起点找「整行等于 delim」的结束标记,返回其后下标;
// 找不到结束行时 ok=false(这时不当 here-doc 处理)。
func skipHeredocBody(rs []rune, start int, delim string) (int, bool) {
	j := start
	for j < len(rs) && rs[j] != '\n' { // 起始行剩余部分
		j++
	}
	if j >= len(rs) {
		return 0, false
	}
	j++
	for j < len(rs) {
		lineStart := j
		for j < len(rs) && rs[j] != '\n' {
			j++
		}
		if strings.TrimSpace(string(rs[lineStart:j])) == delim {
			if j < len(rs) {
				j++
			}
			return j, true
		}
		if j < len(rs) {
			j++
		}
	}
	return 0, false
}

// tokenizeSegment 把一个语句段切成 (命令名, 参数 token 序列):按空白切分,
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
		if !inQuote && (r == ' ' || r == '\t' || r == '\n' || r == '\r') {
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
// 取值是回给模型的原因。
var bannedCommands = map[string]string{
	// 抹盘 / 分区 / 引导(含 PowerShell 的 Storage 模块 cmdlet)
	"format":           "格式化磁盘",
	"diskpart":         "分区表操作",
	"clear-disk":       "清空磁盘(会抹掉整盘数据)",
	"initialize-disk":  "初始化磁盘(会抹掉整盘数据)",
	"format-volume":    "格式化分区(Clear-Disk 的别名)",
	"remove-partition": "删除分区",
	"set-disk":         "改写磁盘分区表/离线状态(可清空整盘数据)",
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

// dangerousTargets 危险删除目标(小写、已归一化为 / 分隔、去尾斜杠);盘符根
// (任意 X:\)由 isDriveRoot 另外判定,不在这里逐个枚举。
var dangerousTargets = []string{
	`c:/windows`, `c:/program files`, `c:/program files (x86)`,
	`c:/programdata`, `c:/users`, `c:`,
	`/`, `/etc`, `/usr`, `/bin`, `/sbin`, `/var`, `/boot`, `/home`, `/root`, `/opt`,
}

// sqlClients 数据库命令行客户端:只有它们的参数才是真要执行的 SQL。
// 「删库」按这条语义判定,不再对全文扫 `drop database` —— 否则
// `echo "DROP DATABASE prod"`、注释、文档、搜索文字全会被误拦。
var sqlClients = map[string]bool{
	"mysql": true, "mariadb": true, "psql": true, "sqlcmd": true,
	"sqlite3": true, "clickhouse-client": true, "mongosh": true, "mongo": true,
}

// sqlDropRe 真正会删掉整个库/模式的语句。
var sqlDropRe = regexp.MustCompile(`(?i)\bdrop\s+(database|schema)\b|\bdropdatabase\s*\(`)

// forceRecurseFlag 只有 `rm` 之类的删除命令会用到;带上它等于宣告要删根,
// 无需再看目标(从前是全文正则,`grep --no-preserve-root` 也会被误拦)。
const forceRecurseFlag = "--no-preserve-root"

/* ---------------- 判定 ---------------- */

// pathTokenRe 匹配命令文本里的绝对路径 token(Windows 盘符路径、UNC、Unix 风格)。
// 只用于「管道上游段里的删除目标」这一种兜底判定,不参与其他策略。
var pathTokenRe = regexp.MustCompile(`(?i)[a-z]:\\[^\s"'|;()<>]*|\\\\[^\s"'|;()<>]+|/[^\s"'|;()<>]*`)

// pathsInCommand 提取一段命令里出现的绝对路径(供管道下游兜底判定)。
func pathsInCommand(command string) []string {
	return pathTokenRe.FindAllString(command, -1)
}

// pipelineValue 判断一个参数是不是「上游管道喂进来的值」($_ / $PSItem 等):
// `Get-ChildItem C:\Windows | ForEach-Object { Remove-Item $_ -Recurse }` 的目标
// 不在本段字面参数里,得靠上游路径兜底。
func pipelineValue(a string) bool {
	la := strings.ToLower(strings.TrimSpace(a))
	for _, p := range []string{"$_", "$psitem", "$input", "$args"} {
		if la == p || strings.HasPrefix(la, p+".") || strings.HasPrefix(la, p+"[") {
			return true
		}
	}
	return false
}

// hasOwnDeleteTarget 判断这组参数里是否已经指明了删除目标(非开关、非管道值)。
func hasOwnDeleteTarget(args []string) bool {
	for _, a := range args {
		if a == "" {
			continue
		}
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "/") {
			continue // 开关/Unix 风格选项
		}
		if pipelineValue(a) {
			continue
		}
		return true
	}
	return false
}

// dangerousDeleteHit 判断一条删除命令是否命中危险目标。
//
// 先看本段参数;本段一个目标都没有(典型写法
// `Get-ChildItem C:\Windows | Remove-Item -Recurse -Force`)时才看**同一管道链
// 上游**段里的绝对路径。只认上游而不是全文:别的语句(`;` `&&` 换行隔开)里的
// `C:\Windows` 与此处的删除无关,算进来就是误报。
func dangerousDeleteHit(args []string, upstreamPaths []string) bool {
	for _, a := range args {
		if strings.EqualFold(a, forceRecurseFlag) {
			return true
		}
		if dangerousDeleteTarget(a) {
			return true
		}
	}
	if hasOwnDeleteTarget(args) {
		return false
	}
	for _, p := range upstreamPaths {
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
// C:\foo\.. 或 C:\Windows\System32\..\.. 这类写法绕过闸门。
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

// isPSCommandFlag 判断参数是否是 PowerShell 的 -Command(可缩写成 -c / -co / ...)。
func isPSCommandFlag(a string) bool {
	if !strings.HasPrefix(a, "-") {
		return false
	}
	trim := strings.TrimPrefix(a, "-")
	if trim == "" || len(trim) > len("command") {
		return false
	}
	// 只认 -command 的前缀,免得把 -ConfigurationName 之类当成内联脚本
	return strings.HasPrefix("command", trim)
}

// isShellScriptFlag 判断参数是否是 sh/bash 的 -c(-lc / -ec / -xc 这类合写也算)。
func isShellScriptFlag(a string) bool {
	if a == "--command" {
		return true
	}
	if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") {
		return false
	}
	for _, c := range a[1:] {
		if c == 'c' {
			return true
		}
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return false
}

// unwrapScript 若一段是「shell 包装器 + 内联脚本」,返回其内联脚本,供递归检查
// (否则 `cmd /c del /s /q C:\` 里的 del 会绕过闸门)。无内联脚本时返回空。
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
			if isPSCommandFlag(strings.ToLower(a)) {
				return strings.Join(args[i+1:], " ")
			}
		}
	case "bash", "sh", "zsh", "dash", "ksh":
		for i, a := range args {
			if isShellScriptFlag(a) {
				return strings.Join(args[i+1:], " ")
			}
		}
	}
	return ""
}

// powershellEncodedCommand 解出 PowerShell 的 -EncodedCommand / -enc / -e 的
// base64(UTF-16LE)脚本正文:那是要真正执行的脚本,按脚本文本再判一次。
// 解不出可读文本就返回空(不臆断,避免把无关的 -e 参数当脚本)。
func powershellEncodedCommand(args []string) string {
	payload := ""
	for i, a := range args {
		switch strings.ToLower(a) {
		case "-encodedcommand", "-enc", "-ec", "-e":
			if i+1 < len(args) {
				payload = args[i+1]
			}
		}
		if payload != "" {
			break
		}
	}
	if payload == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil || len(raw) < 2 || len(raw)%2 != 0 {
		return ""
	}
	u := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		u = append(u, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	s := string(utf16.Decode(u))
	for _, r := range s {
		if !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return "" // 不是可读脚本(解错了),不臆断
		}
	}
	return s
}

// maxUnwrapDepth 包装器递归检查的最大层数(cmd /c pwsh -Command ...)
const maxUnwrapDepth = 4

// blockedCommand 判断命令是否命中极危规则,命中返回给模型看的原因;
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
	var chainPaths []string // 当前管道链上游段里出现过的绝对路径
	for _, seg := range parseCmdSegments(command) {
		if seg.link == linkBreak {
			chainPaths = nil
		}
		upstream := append([]string(nil), chainPaths...)
		if reason := classifySegment(seg.text, upstream, depth); reason != "" {
			return reason
		}
		chainPaths = append(chainPaths, pathsInCommand(seg.text)...)
	}
	return ""
}

// classifySegment 按语义判定一个语句段:看它的**命令名**与**目标**。
func classifySegment(seg string, upstreamPaths []string, depth int) string {
	cmdName, args := tokenizeSegment(seg)
	if cmdName == "" {
		return ""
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
	if destructiveCommands[name] && dangerousDeleteHit(args, upstreamPaths) {
		return "删除盘根/系统目录/用户目录"
	}
	// 删库:只有数据库客户端的参数才是要执行的 SQL
	if sqlClients[name] && sqlDropRe.MatchString(strings.Join(args, " ")) {
		return "删除数据库/模式(不可恢复)"
	}
	// PowerShell 的 Invoke-Expression / iex:字符串会被当成脚本执行,按脚本再判一次
	if name == "iex" || name == "invoke-expression" {
		if inner := strings.TrimSpace(strings.Join(args, " ")); inner != "" {
			if reason := blockedCommandDepth(inner, depth+1); reason != "" {
				return reason
			}
		}
	}
	if (name == "powershell" || name == "pwsh") && len(args) > 0 {
		if enc := powershellEncodedCommand(args); enc != "" {
			if reason := blockedCommandDepth(enc, depth+1); reason != "" {
				return reason
			}
		}
	}
	if inner := unwrapScript(name, args); inner != "" {
		if reason := blockedCommandDepth(inner, depth+1); reason != "" {
			return reason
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
	return "命令已被宿主硬拦截(极危操作):" + reason +
		"\n命令: " + first +
		"\n这是不可挽回的极危动作:auto / ask 权限模式下一律不执行,重试同一条命令不会成功;" +
		"只有用户把权限模式切到 YOLO 并单次授权才可能放行,你无法自行获得该授权。" +
		"\n请改写成只影响工作区内文件的安全做法;若确实需要执行,请让用户自己在终端里运行。"
}
