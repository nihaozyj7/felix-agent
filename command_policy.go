package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

/* ================= run_command 危险模式识别 =================
 *
 * yolo 模式下对命令做静态风险分类:仅放行「低危」命令,命中敏感规则(高危命令、
 * 敏感组合、工作区外路径)仍需用户确认。auto / ask 模式维持全确认(不调用本分类)。
 *
 * 设计要点:
 *   - 不用命令白名单(命令固定但参数难固定,白名单易被绕过/误伤),而是黑名单+
 *     危险模式识别,与参数形态无关;
 *   - 命令先按 cmd 连接符(| & ; 换行)切段,每段独立评估——管道里藏 rm 也能抓到;
 *   - 规则分三层:高危命令表 / 敏感组合(命令+参数关键词) / 路径越界(工作区所有权
 *     边界,复用现有安全模型,最可靠);
 *   - 静态分析无法对抗刻意混淆(变量拼接等),目标只是拦截「意外高危操作」;
 *     宁可多问,不可漏放(解析失败一律按高危处理)。
 */

type CommandRisk int

const (
	CommandRiskLow  CommandRisk = iota // 可放行
	CommandRiskHigh                    // 需要确认
)

/* ---------------- 解析层:cmd 命令切分与 tokenize ---------------- */

// splitCmdSegments 按 cmd 连接符(| & ; 换行)把整条命令切成多段。
// 注意:cmd.exe 中双引号**不保护**连接符(echo "a & b" 实际会执行 b),
// 因此引号内也切分——宁可多切段(只增检查),不可漏切(可能放行危险段);
// ^ 转义跳过下一字符(被转义的连接符不切分)。返回的段可能为空,调用方跳过。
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
		if r == '^' {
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

// tokenizeSegment 把一个命令段切成 token 序列:按空白切分,双引号内空白算一个
// token,^ 转义保留下一字符;跳过重定向 token(> >> < 2> 等,含 cmd 的 2>&1 形态)。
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
		if r == '^' {
			escaped = true
			continue
		}
		if r == '"' {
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

	// 去重定向 token:> >> < 单独成 token 时,其后紧跟的目标也归入重定向;
	// 2>file 这类自含目标的形式仅跳过自身,不影响后续命令。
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

// isRedirectToken 判断是否为重定向 token(如 >、>>、<、2>、1>>、2>&1 残留等)
func isRedirectToken(t string) bool {
	if t == ">" || t == "<" || t == ">>" || t == "<<" {
		return true
	}
	// 数字前缀 + 重定向符:2> 1>> 3<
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

// normalizeCmdName 规范化命令名:去前导 @(批处理 @echo)、去路径、去扩展名、小写。
func normalizeCmdName(name string) string {
	n := strings.TrimPrefix(name, "@")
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

/* ---------------- 规则层 ---------------- */

// highRiskExact 高危命令(无论参数):破坏性/系统级操作。
var highRiskExact = map[string]bool{
	// Windows cmd / PowerShell
	"del": true, "erase": true, "rmdir": true, "rd": true,
	"format": true, "diskpart": true, "bcdedit": true,
	"shutdown": true, "restart": true, "reboot": true, "poweroff": true, "halt": true,
	"remove-item": true, "clear-disk": true, "initialize-disk": true,
	"dism": true, "sfc": true, "bootrec": true,
	// Unix
	"rm": true, "dd": true, "fdisk": true, "parted": true, "chown": true,
}

// highRiskPrefixes 前缀匹配的高危命令(如 mkfs.ext4)
var highRiskPrefixes = []string{"mkfs", "format-volume"}

func isHighRiskCommand(name string) bool {
	if highRiskExact[name] {
		return true
	}
	for _, p := range highRiskPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// sensitiveRule 敏感组合:命令名 + 必须出现的关键词(must) + 任一出现的关键词(any)。
// 命中即高危。any 为空表示只看 must。
type sensitiveRule struct {
	cmd  string
	must []string
	any  []string
}

// sensitiveRules 内置敏感组合规则。关键词按参数 token 小写子串匹配,
// 允许少量误报(宁可多问)。标志类短词(如 -f)故意用宽松子串,以覆盖 -fd/-fdx 组合。
var sensitiveRules = []sensitiveRule{
	// git 危险操作
	{cmd: "git", must: []string{"push"}, any: []string{"--force", "-f", "--force-with-lease"}},
	{cmd: "git", must: []string{"reset"}, any: []string{"--hard"}},
	{cmd: "git", must: []string{"clean"}, any: []string{"-f", "--force"}},
	{cmd: "git", must: []string{"checkout"}, any: []string{"--", "."}},
	{cmd: "git", must: []string{"branch"}, any: []string{"-d", "--delete"}},
	// 发布/卸载类
	{cmd: "npm", must: []string{"publish"}},
	{cmd: "yarn", must: []string{"publish"}},
	{cmd: "pnpm", must: []string{"publish"}},
	{cmd: "pip", must: []string{"uninstall"}},
	{cmd: "poetry", must: []string{"remove"}},
	// 容器/编排
	{cmd: "docker", must: []string{"rmi"}},
	{cmd: "docker", must: []string{"rm"}, any: []string{"-f", "--force"}},
	{cmd: "docker", must: []string{"system", "prune"}},
	{cmd: "docker", must: []string{"volume", "rm"}},
	{cmd: "kubectl", must: []string{"delete"}},
	// 数据库
	{cmd: "mysql", must: []string{"drop"}},
	{cmd: "mysql", must: []string{"truncate"}},
	{cmd: "psql", must: []string{"drop"}},
	{cmd: "psql", must: []string{"truncate"}},
	{cmd: "sqlite3", must: []string{"drop"}},
	{cmd: "sqlite3", must: []string{"truncate"}},
	// 注册表/进程
	{cmd: "reg", must: []string{"delete"}},
	{cmd: "taskkill", must: []string{"/f"}},
	{cmd: "pkill", must: []string{"-9"}},
	{cmd: "kill", must: []string{"-9"}},
	// find 删除/批量执行(不做只读豁免)
	{cmd: "find", must: []string{"-delete"}},
	{cmd: "find", must: []string{"-exec"}},
}

// ruleHit 判断一段命令是否命中敏感组合
func ruleHit(rule sensitiveRule, cmdName string, args []string) bool {
	if rule.cmd != cmdName {
		return false
	}
	lowerArgs := make([]string, len(args))
	for i, a := range args {
		lowerArgs[i] = strings.ToLower(a)
	}
	for _, nd := range rule.must {
		if !containsAny(lowerArgs, nd) {
			return false
		}
	}
	if len(rule.any) == 0 {
		return true
	}
	for _, nd := range rule.any {
		if containsAny(lowerArgs, nd) {
			return true
		}
	}
	return false
}

func containsAny(tokens []string, needle string) bool {
	for _, t := range tokens {
		if strings.Contains(t, needle) {
			return true
		}
	}
	return false
}

// readOnlyCommands 只读/无副作用命令:不做路径越界检查(echo C:\Windows 不应拦截)。
// 注意:find 有 -delete/-exec 会写文件,不豁免(走敏感组合规则)。
var readOnlyCommands = map[string]bool{
	"echo": true, "dir": true, "ls": true, "type": true, "cat": true, "more": true,
	"where": true, "which": true, "whoami": true, "hostname": true,
	"cls": true, "clear": true, "date": true, "time": true, "ver": true,
	"pwd": true, "cd": true, "findstr": true, "grep": true, "help": true,
}

// pathEscapesWorkspace 检查参数中的显式路径是否落在工作区外。
// 只对非只读命令生效;路径形态:含路径分隔符、盘符或 .. 的 token(排除标志/URL/等号赋值)。
func pathEscapesWorkspace(ws, cmdName string, args []string) bool {
	if ws == "" || readOnlyCommands[cmdName] {
		return false
	}
	for _, a := range args {
		if a == "" || a == "." || a == "-" {
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue // 长短标志(-f --force 等)
		}
		// cmd 单段开关(/s /p)跳过;含多级或点号视为路径(/tmp/x、/etc/passwd)
		if strings.HasPrefix(a, "/") && !isWindowsPath(a) && !hasPathShape(a[1:]) {
			continue
		}
		lower := strings.ToLower(a)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "ftp://") || strings.HasPrefix(lower, "file://") {
			continue
		}
		if strings.Contains(a, "=") && !strings.ContainsAny(a, `/\`) {
			continue // KEY=VALUE 环境变量赋值
		}
		if !strings.ContainsAny(a, `/\:`) && !strings.Contains(a, "..") {
			continue // 不像路径
		}
		if strings.Contains(a, "%") {
			return true // %VAR% 变量无法静态解析 → 无法验证即拦截
		}
		if isOutsideWS(ws, resolveCmdPath(ws, a)) {
			return true
		}
	}
	return false
}

// hasPathShape 判断字符串是否带路径形态(含第二个分隔符或点号)
func hasPathShape(s string) bool {
	return strings.ContainsAny(s, `/\`) || strings.Contains(s, ".")
}

// isWindowsPath 判断是否 Windows 盘符路径(如 C:\x),避免把 /flag 误当路径
func isWindowsPath(s string) bool {
	return len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

/* ---------------- 分类入口 ---------------- */

// redirectTargetRe 提取重定向目标(> file、1>log、2>err 等)
var redirectTargetRe = regexp.MustCompile(`[<>]{1,2}\s*([^\s<>&|;]+)`)

// redirectEscapesWorkspace 检查重定向目标是否落在工作区外。
// 与命令是否只读无关:echo 打印路径无害,但 `echo x > C:\Windows\f` 可写任意文件。
func redirectEscapesWorkspace(ws, seg string) bool {
	if ws == "" {
		return false
	}
	for _, m := range redirectTargetRe.FindAllStringSubmatch(seg, -1) {
		target := strings.Trim(m[1], `"`)
		if target == "" || isRedirectToken(target) || allDigits(target) {
			continue // 2>&1 的 1 等数字不是路径
		}
		if strings.Contains(target, "%") {
			return true // %VAR% 变量无法静态解析 → 无法验证即拦截
		}
		if isOutsideWS(ws, resolveCmdPath(ws, target)) {
			return true
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// classifyCommand 对整条命令做静态风险分类:任何一段命中规则即整体高危。
func classifyCommand(command, ws string) CommandRisk {
	return classifyCommandDepth(command, ws, 0)
}

// maxWrapperDepth shell 包装器递归分析的最大嵌套深度
const maxWrapperDepth = 5

// shellWrappers 包装器命令:其参数内含真正的脚本/命令,需递归分析
// (cmd /c、bash -c、powershell -Command 等,否则 `cmd /c del /q x` 会绕过高危表)
var shellWrappers = map[string]bool{
	"cmd": true, "powershell": true, "pwsh": true,
	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true,
	"ssh": true, "wsl": true, "docker": true, "kubectl": true,
}

// wrapperScript 提取包装器命令中要执行的脚本字符串。
// 返回 (script, reliable):reliable=false 表示无法可靠定位命令起点(选项过多、
// 执行脚本文件等),调用方应按高危处理(宁可多问);script 为空且 reliable=true
// 表示包装器无脚本(如 ssh host、docker ps),按普通命令继续检查。
// name 为已 normalizeCmdName 归一的命令名(小写)。
func wrapperScript(name string, args []string) (string, bool) {
	switch name {
	case "cmd":
		for i, a := range args {
			if la := strings.ToLower(a); la == "/c" || la == "/k" {
				return strings.Join(args[i+1:], " "), true // /c 后全是脚本,边界明确
			}
		}
		return "", true
	case "powershell", "pwsh":
		for i, a := range args {
			if la := strings.ToLower(a); la == "-c" || la == "-command" || la == "--command" {
				return strings.Join(args[i+1:], " "), true
			}
		}
		// 无 -Command:可能是执行脚本文件(powershell x.ps1),内容无法静态分析
		if len(args) > 0 {
			return "", false
		}
		return "", true
	case "bash", "sh", "zsh", "dash", "ksh":
		for i, a := range args {
			if a == "-c" {
				return strings.Join(args[i+1:], " "), true
			}
		}
		// 无 -c:可能是执行脚本文件(bash script.sh),内容无法静态分析
		if len(args) > 0 {
			return "", false
		}
		return "", true
	case "ssh":
		// ssh [opts] host [cmd...]:带选项时无法可靠定位 host(选项枚举不可穷尽,
		// -L/-R/-D 等会挤位)→ 判不可靠;无选项时第一个非选项是 host,其后是脚本
		if len(args) > 0 && strings.HasPrefix(args[0], "-") {
			return "", false
		}
		if len(args) >= 2 {
			return strings.Join(args[1:], " "), true
		}
		return "", true // 只有 host,无脚本
	case "wsl":
		// wsl [opts] script:带选项无法可靠定位脚本起点
		if len(args) > 0 && strings.HasPrefix(args[0], "-") {
			return "", false
		}
		if len(args) > 0 {
			return strings.Join(args, " "), true
		}
		return "", true
	case "docker":
		// docker exec [opts] <container> <cmd> / docker run [opts] <img> <cmd>:
		// 选项之后无法可靠区分容器名与命令 → 带选项判不可靠
		for i, a := range args {
			if a == "exec" || a == "run" {
				if i+1 < len(args) && strings.HasPrefix(args[i+1], "-") {
					return "", false
				}
				if i+2 < len(args) {
					return strings.Join(args[i+2:], " "), true
				}
				return "", true
			}
		}
		return "", true // docker ps / images 等非执行形态
	case "kubectl":
		// kubectl exec [opts] pod [--] cmd
		for i, a := range args {
			if a == "exec" {
				if i+1 < len(args) && strings.HasPrefix(args[i+1], "-") {
					return "", false
				}
				j := i + 2 // pod 名之后
				if j < len(args) && args[j] == "--" {
					j++
				}
				if j < len(args) {
					return strings.Join(args[j:], " "), true
				}
				return "", true
			}
		}
		return "", true
	}
	return "", true
}

// resolveCmdPath 把命令参数中的路径按 cmd 语义解析为绝对路径:
// Windows 上以 \ 或 / 开头的路径锚定**当前卷根**(cmd 中 \x 等价于 C:\x,
// 不是相对工作区);其余按绝对路径原样 / 相对路径锚定工作区。
func resolveCmdPath(ws, token string) string {
	if runtime.GOOS == "windows" && (strings.HasPrefix(token, `\\`) || strings.HasPrefix(token, "/")) {
		if vol := filepath.VolumeName(ws); vol != "" {
			return filepath.Clean(vol + string(filepath.Separator) + strings.TrimLeft(token, `\/`))
		}
	}
	if !filepath.IsAbs(token) {
		return filepath.Join(ws, filepath.Clean(token))
	}
	return filepath.Clean(token)
}

// isOutsideWS 判断解析后的绝对路径是否在工作区之外
func isOutsideWS(ws, p string) bool {
	rel, err := filepath.Rel(ws, p)
	if err != nil {
		return true // 跨卷等无法比较 → 视为越界
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// classifyCommandDepth 内部实现:depth 限制 shell 包装器递归层数
// (cmd /c "bash -c ..." 等嵌套),超限按高危处理(看不懂就多问)。
func classifyCommandDepth(command, ws string, depth int) CommandRisk {
	if depth > maxWrapperDepth {
		return CommandRiskHigh
	}
	for _, seg := range splitCmdSegments(command) {
		// 重定向目标越界检查独立于命令:纯重定向段(> C:\x)没有命令名也要查
		if redirectEscapesWorkspace(ws, seg) {
			return CommandRiskHigh
		}
		cmdName, args := tokenizeSegment(seg)
		if cmdName == "" {
			continue
		}
		name := normalizeCmdName(cmdName)
		if isHighRiskCommand(name) {
			return CommandRiskHigh
		}
		// shell 包装器:递归分析其脚本参数,防止 cmd /c del 等绕过高危表;
		// 无法可靠定位命令起点(选项/脚本文件)→ 按高危处理
		if shellWrappers[name] {
			script, reliable := wrapperScript(name, args)
			if !reliable {
				return CommandRiskHigh
			}
			if script != "" {
				if classifyCommandDepth(script, ws, depth+1) == CommandRiskHigh {
					return CommandRiskHigh
				}
				continue
			}
		}
		for _, rule := range sensitiveRules {
			if ruleHit(rule, name, args) {
				return CommandRiskHigh
			}
		}
		if pathEscapesWorkspace(ws, name, args) {
			return CommandRiskHigh
		}
	}
	return CommandRiskLow
}

// classifyCommandArgs 从工具参数 JSON 中提取 command 并分类;
// 参数缺失或解析失败一律按高危处理(宁可多问)。
func classifyCommandArgs(args json.RawMessage, ws string) CommandRisk {
	var p struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Command) == "" {
		return CommandRiskHigh
	}
	return classifyCommand(p.Command, ws)
}

// runCommandYoloSkipConfirm 判断工具在 yolo 模式下是否可直接放行(动作级风险):
// 仅当全局模式为 yolo,且该动作被判定为低危。
//
// 目前覆盖两类:
//   - run_command:命令被 classifyCommand 判为低危;
//   - desktop:写类动作(click/type/key/launch/close…)——它们只影响用户眼前的
//     桌面,不删文件不改代码;yolo 模式本就是「别问我」的语义,再逐次打断
//     会把一串 GUI 冒烟测试变成不停点确认。风险更高的 run_command 仍走命令分类。
func runCommandYoloSkipConfirm(cfg Settings, tool *Tool, args json.RawMessage, ws string) bool {
	if cfg.PermissionMode != "yolo" {
		return false
	}
	switch tool.Name {
	case "run_command":
		return classifyCommandArgs(args, ws) == CommandRiskLow
	case "desktop":
		return true
	}
	return false
}
