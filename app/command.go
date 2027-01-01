package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"felix/agent"

	"golang.org/x/text/encoding/simplifiedchinese"
)

/* ================= 命令执行 ================= */

const (
	defaultCommandTimeout = 30 * time.Second // 默认 30s:模型不传 timeout 时留足常规命令执行时间
	minCommandTimeout     = 200 * time.Millisecond
	maxCommandTimeout     = 30 * time.Minute

	// 超时/取消后等进程真正退出的宽限期,以及进程退出后等管道关闭的宽限期。
	// 后者是必须的:命令里若拉起了 GUI 程序(如 build\app.exe),shell 会立刻
	// 退出而那个程序仍继承着 stdout 管道,os/exec 的 Wait 等不到 EOF 就永远挂住
	// —— 这正是「超时 60s 却卡半小时」的根因。
	commandKillGrace = 5 * time.Second
	commandWaitDelay = 2 * time.Second

	// 返回给模型的字符数上限(按 rune 计,不再与字节数混用)。
	commandOutputLimit = 8000

	// 子进程输出的捕获上限:头部整段保留 + 尾部滚动窗口,中间超出部分丢弃并计数。
	// 头部 256KB 足够覆盖「只保留前缀」的常规需求(约 8.7 万汉字,远超 8000 字符),
	// 因此绝大多数命令(输出 < 256KB)的行为与改造前完全一致;而 npm run build /
	// 日志刷屏这类多兆输出不再把整份内容堆进内存。
	commandCaptureHead = 256 << 10
	commandCaptureTail = 32 << 10

	// 输出超过捕获上限时,最终文本的头部/尾部各保留多少字符。
	commandTruncHeadRunes = 5600
	commandTruncTailRunes = 2000
)

// shellKind 本机 shell 类型(命令工具用哪种 shell 解释命令)。
type shellKind int

const (
	shellPosix shellKind = iota // 非 Windows:sh -c
	shellPS7                    // Windows:pwsh(PowerShell 7),执行临时 .ps1
	shellPS5                    // Windows:powershell(PowerShell 5.1),执行临时 .ps1
	shellCmd                    // Windows 兜底:cmd /c 执行临时 .cmd
)

// shellInfo 探测结果:类型 + 可执行文件路径。
type shellInfo struct {
	kind shellKind
	path string
}

var (
	shellOnce  sync.Once
	shellCache shellInfo
)

// detectShell 探测本机 shell:Windows 优先 PowerShell 7(pwsh),其次 Windows
// PowerShell 5.1,最后回退 cmd.exe;其他平台用 sh。结果缓存(进程生命周期内
// PATH 不会变),代价只有首次一次 LookPath。
//
// 为什么不再固定用 cmd.exe:本机是单人自用环境,PATH 上必有 pwsh,
// 而 cmd 的引号/编码/语法坑(见下)远多于 PowerShell。
func detectShell() shellInfo {
	shellOnce.Do(func() {
		if runtime.GOOS != "windows" {
			shellCache = shellInfo{kind: shellPosix, path: "sh"}
			return
		}
		cands := []struct {
			kind shellKind
			name string
		}{
			{shellPS7, "pwsh"},
			{shellPS5, "powershell"},
			{shellCmd, "cmd"},
		}
		for _, c := range cands {
			if p, err := exec.LookPath(c.name); err == nil {
				shellCache = shellInfo{kind: c.kind, path: p}
				return
			}
		}
		shellCache = shellInfo{kind: shellCmd, path: "cmd"}
	})
	return shellCache
}

// shellToolName 命令执行工具的**工具名**,随探测到的 shell 变化:
// pwsh / powershell / cmd / sh。工具名就是 shell 名,模型看到工具列表即知道
// 该写哪种语法的命令,不必再在描述里反复交代「本机是 PowerShell 不是 cmd」。
func shellToolName() string {
	switch detectShell().kind {
	case shellPS7:
		return "pwsh"
	case shellPS5:
		return "powershell"
	case shellCmd:
		return "cmd"
	}
	return "sh"
}

// isShellTool 判断是否为命令执行工具:工具名随本机 shell 变化(pwsh 等),
// 历史对话里还留有旧名 run_command,一并认作命令工具。
func isShellTool(name string) bool {
	return name == "run_command" || name == shellToolName()
}

// shellLabel 返回给模型与报错文本看的 shell 名称。
// PowerShell 脚本前后缀。
//   - $ErrorActionPreference 保持 Continue:让错误照样打到 stderr,模型能看到;
//   - Console.OutputEncoding 设为 UTF-8:否则中文输出按系统代码页(OEM/GBK)
//     写进管道,回来是乱码;
//   - $ProgressPreference 关掉进度条:Invoke-WebRequest 之类的进度会刷满 stderr;
//   - 尾部补 exit $LASTEXITCODE:pwsh -File 本身不传递原生命令的退出码
//     (git/go/npm 失败也返回 0),不补的话工具会把失败当成功。
const (
	psPrelude  = "$ErrorActionPreference = 'Continue'\r\n$ProgressPreference = 'SilentlyContinue'\r\n[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\r\n"
	psEpilogue = "\r\nif ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\r\n"
)

// newShellCommand 构造执行命令的子进程。Windows 上把命令写入临时 .ps1 交给
// PowerShell 执行(探测不到 PowerShell 才回退 cmd /c + 临时 .cmd);其他平台
// 用 sh -c。工作目录为 ws;返回 cmd 与清理函数(删除临时脚本,必须在进程退出
// 后调用,避免解释器尚未读完脚本就被删的竞态)。
func newShellCommand(command, ws string) (*exec.Cmd, func(), error) {
	si := detectShell()
	switch si.kind {
	case shellPosix:
		cmd := exec.Command("sh", "-c", command)
		configureShellCommand(cmd)
		cmd.Dir = ws
		return cmd, func() {}, nil
	case shellCmd:
		return newCmdShellCommand(command, ws)
	}
	return newPSShellCommand(command, ws, si)
}

// newPSShellCommand 把命令写成临时 .ps1 后交给 PowerShell 执行。
//
// 用 -File 而不是 -Command:命令含引号/换行时,-Command 的引号转义与 Go 侧
// 转义会打架(与当初 cmd 不用 /c 直传是同一个坑);写文件还能让多行脚本原样
// 执行,不必折成一行。
//
// 脚本带 UTF-8 BOM:Windows PowerShell 5.1 读无 BOM 文件按 ANSI(中文系统为
// GBK)解码,中文会烂;PowerShell 7 也正确跳过 BOM。临时脚本落在系统 %TEMP%,
// 避免落入工作区被 git 收录、也避免命令内容残留在对话快照里。
func newPSShellCommand(command, ws string, si shellInfo) (*exec.Cmd, func(), error) {
	tmp, err := os.CreateTemp("", "felix-cmd-*.ps1")
	if err != nil {
		return nil, func() {}, err
	}
	script := tmp.Name()
	cleanup := func() { os.Remove(script) }
	if _, err := tmp.WriteString("\ufeff" + psPrelude + command + psEpilogue); err != nil {
		tmp.Close()
		cleanup()
		return nil, func() {}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return nil, func() {}, err
	}
	cmd := exec.Command(si.path, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	// 隐藏控制台窗口:应用是 GUI 程序,不让 shell 派生新窗口闪现(见 proc_windows.go)。
	configureShellCommand(cmd)
	// python 在管道模式下默认按 locale 编码(GBK)输出,强制 UTF-8;
	// NO_COLOR 关掉 PowerShell 7 的 ANSI 上色——错误信息里的 \x1b[31;1m 之类
	// 会当成正文塞给模型,既占 token 又干扰阅读。
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1", "NO_COLOR=1")
	cmd.Dir = ws
	return cmd, cleanup, nil
}

// newCmdShellCommand 是探测不到 PowerShell 时的兜底:cmd /c 执行临时批处理。
// 注意不能带 UTF-8 BOM:中文系统 cmd 按 GBK 读取批处理,BOM 会被解码成
// "锘緻" 前缀,把 @echo off 破坏成非法命令。前两行是 ASCII,初始代码页下正常
// 执行;chcp 65001 切到 UTF-8 后,后续命令行(可含中文)按 UTF-8 解析。
func newCmdShellCommand(command, ws string) (*exec.Cmd, func(), error) {
	tmp, err := os.CreateTemp("", "felix-cmd-*.cmd")
	if err != nil {
		return nil, func() {}, err
	}
	script := tmp.Name()
	cleanup := func() { os.Remove(script) }
	if _, err := tmp.WriteString("@echo off\r\nchcp 65001 >nul\r\n" + command + "\r\n"); err != nil {
		tmp.Close()
		cleanup()
		return nil, func() {}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return nil, func() {}, err
	}
	// 不能写 exec.Command("cmd", "/c", script):Go 会把脚本路径里的引号转义成 `\"`,
	// cmd 不认这种转义,临时目录含空格(& 之类元字符)时路径就被拆坏
	// (见 proc_windows.go 的 cmdScriptCommand)。
	cmd := cmdScriptCommand(script)
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1")
	cmd.Dir = ws
	return cmd, cleanup, nil
}

// decodeOutput 归一化子进程输出编码:已是合法 UTF-8 直接返回;
// 否则(中文 Windows 子进程仍按 GBK 输出)尝试 GBK→UTF-8 转码,避免乱码。
func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if dec, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(dec)
	}
	return string(b)
}

// boundedOutput 是有上限的子进程输出捕获器:先填满 head(整段保留),
// head 满后写入滚动窗口 tail(只留最近 commandCaptureTail 字节),被挤出的字节
// 累加进 dropped。总内存恒定 ≈ commandCaptureHead + commandCaptureTail,
// 不再随子进程输出量增长(npm run build / 日志刷屏不再把整份输出堆进内存)。
//
// 顺带修掉一个数据竞争:os/exec 在 Stdout 与 Stderr 都不是同一个 *os.File 时
// 会各起一个 goroutine 拷贝管道,两者指向同一个 writer 就是并发调用 Write,
// 而原先的 bytes.Buffer 并非并发安全。这里用互斥锁串行化。
type boundedOutput struct {
	mu      sync.Mutex
	head    []byte
	tail    []byte
	dropped int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if room := commandCaptureHead - len(b.head); room > 0 {
		if n <= room {
			b.head = append(b.head, p...)
			return n, nil
		}
		b.head = append(b.head, p[:room]...)
		p = p[room:]
	}
	// 头部已满:余下字节进尾部滚动窗口,溢出部分计入丢弃量
	b.tail = append(b.tail, p...)
	if excess := len(b.tail) - commandCaptureTail; excess > 0 {
		b.tail = append(b.tail[:0], b.tail[excess:]...)
		b.dropped += int64(excess)
	}
	return n, nil
}

// snapshot 取出捕获结果(返回副本,可在锁外安全解码)。
func (b *boundedOutput) snapshot() (head, tail []byte, dropped int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.head...), append([]byte(nil), b.tail...), b.dropped
}

// text 把捕获结果组装成最终返回文本。
// 未溢出:整段解码后按字符数上限截断(与改造前行为一致);
// 溢出:头部前缀 + 省略说明 + 尾部结尾(命令的报错信息通常落在结尾)。
func (b *boundedOutput) text() string {
	head, tail, dropped := b.snapshot()
	if dropped == 0 {
		out := strings.TrimSpace(decodeOutput(append(head, tail...)))
		if cut, ok := cutRunesTail(out, commandOutputLimit); ok {
			return cut + "\n…(输出过长,已截断)"
		}
		return out
	}
	// 分段解码前先裁掉被切断的多字节序列,减少乱码
	headText, _ := cutRunesTail(strings.TrimSpace(decodeOutput(cutPartialUTF8Tail(head))), commandTruncHeadRunes)
	tailText := keepRunesTail(strings.TrimSpace(decodeOutput(cutPartialUTF8Head(tail))), commandTruncTailRunes)
	return headText + fmt.Sprintf("\n…(输出过长,已省略中间 %d 字节)\n", dropped) + tailText
}

// cutRunesTail 把 s 截到最多 n 个 rune(按 rune 边界),返回结果与是否发生截断。
func cutRunesTail(s string, n int) (string, bool) {
	if n <= 0 {
		return "", s != ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i], true
		}
		count++
	}
	return s, false
}

// keepRunesTail 只保留 s 最后 n 个 rune。
func keepRunesTail(s string, n int) string {
	if n <= 0 {
		return ""
	}
	total := utf8.RuneCountInString(s)
	if total <= n {
		return s
	}
	skip := total - n
	count := 0
	for i := range s {
		if count == skip {
			return s[i:]
		}
		count++
	}
	return s
}

// cutPartialUTF8Tail 裁掉 b 末尾可能被切断的不完整 UTF-8 序列(最多 3 字节),
// 避免分段解码时把半个汉字解成乱码。
func cutPartialUTF8Tail(b []byte) []byte {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

// cutPartialUTF8Head 跳过 b 开头可能残留的 UTF-8 续字节(最多 3 字节)。
func cutPartialUTF8Head(b []byte) []byte {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[1:]
	}
	return b
}

// isNoOutput 判断在 commandFailureText 眼里「这条命令是不是什么也没打印」。
// out 在调用点已被替换成占位符 "(无输出)",这里一并算作无输出。
func isNoOutput(out string) bool {
	t := strings.TrimSpace(out)
	return t == "" || t == "(无输出)"
}

// commandFailureText 组装「命令失败」的错误文本。
//
// 失败且没有任何输出时只回一句 "exit status 1",等于让模型盲试:历史数据里
// 381 次「同工具连续重试」大多是这种情况。这里补上退出码、执行目录、命令首行,
// 并按本机 shell 列出常见原因,让它换个方向而不是重跑同一条命令。
func commandFailureText(waitErr error, out, command, dir string) string {
	code := "非零"
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = strconv.Itoa(exitErr.ExitCode())
	}
	first := strings.TrimSpace(command)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	first = truncate(first, 120)

	var sb strings.Builder
	fmt.Fprintf(&sb, "命令执行失败(退出码 %s)", code)
	if isNoOutput(out) {
		switch detectShell().kind {
		case shellCmd:
			sb.WriteString(",且没有任何输出——通常是命令不存在、拼错或语法不被 cmd.exe 接受")
			sb.WriteString("\n常见原因:命令名拼错或不在 PATH;用了 head/tail/ls/grep/rm/cp 等 Unix 命令;用了 Select-Object/Remove-Item 等 PowerShell cmdlet;多行脚本被拆坏(先 write 成文件再执行);要在子目录执行却没填 workdir。")
			sb.WriteString("\n不要原样重试:先 `where 命令名` 确认它存在,或换成等价写法(type / powershell -NoProfile -Command);列目录与搜文本改用 ls / grep 工具。")
		default:
			sb.WriteString(",且没有任何输出——通常是命令不存在、拼错或 PowerShell 语法错误")
			sb.WriteString("\n常见原因:命令名拼错或不在 PATH;用了 PowerShell 没有的 head/tail/findstr/grep(改用 Select-Object -First/-Last;列目录与搜文本改用 ls / grep 工具);管道/重定向写法不对;要在子目录执行却没填 workdir。")
			sb.WriteString("\n不要原样重试:先 `Get-Command 命令名`(或 `where.exe 命令名`)确认它存在,再考虑换等价写法。")
		}
	} else {
		sb.WriteString(",输出见下")
	}
	fmt.Fprintf(&sb, "\n执行目录: %s\n命令: %s", dir, first)
	if !isNoOutput(out) {
		sb.WriteString("\n" + out)
	}
	return sb.String()
}

// resolveWorkdir 解析命令工具的 workdir 参数,返回真正的执行目录:
//   - 空            → 工作区根目录(默认,与改造前行为一致);
//   - 相对路径      → 相对工作区(如 "frontend"、"build/bin");
//   - 绝对路径      → 原样使用(允许指向工作区外:权限确认条会原样显示命令行与参数,
//     且命令本身本来就能 cd 到任何地方,这里不额外收紧,只把目录写准)。
//
// 目录不存在 / 不是目录时当场报错:让模型立刻看到「路径写错了」,
// 而不是在错误目录里跑完再猜为什么找不到文件。
func resolveWorkdir(ws, workdir string) (string, error) {
	w := strings.TrimSpace(workdir)
	if w == "" {
		return ws, nil
	}
	// 模型常把路径连引号一起塞进来("D:\\proj"),去掉更宽容
	w = strings.Trim(w, `"'`)
	if !filepath.IsAbs(w) {
		w = filepath.Join(ws, w)
	}
	w = filepath.Clean(w)
	info, err := os.Stat(w)
	if err != nil {
		return "", fmt.Errorf("workdir 不存在:%s(相对路径相对工作区,%s)", w, ws)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir 不是目录:%s", w)
	}
	return w, nil
}

// runCommand 在对话工作区目录下执行命令(shell 由 detectShell 探测:Windows
// 优先 pwsh,其余平台 sh)。
// 返回内容只包含执行输出(隐藏命令行本身);支持可选 timeout(秒),
// 超时后获取进程句柄强制杀死整个进程树,避免子进程残留。
// background=true 时后台启动:立即返回任务 id,进程与 agent 循环并行运行,
// 后续用 background(action=read|wait|kill) 管理(见 background.go);
// 后台任务不受 timeout 限制(长驻进程不会被超时误杀)。
// 执行期间调用方(agent 循环)同步阻塞等待结果。
func runCommand(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Command    string  `json:"command"`
		Workdir    string  `json:"workdir"`    // 可选:执行目录(默认工作区根目录)
		Timeout    float64 `json:"timeout"`    // 可选:超时秒数
		Background bool    `json:"background"` // 可选:true = 后台启动
	}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	command := strings.TrimSpace(p.Command)
	if command == "" {
		return "", fmt.Errorf("command 不能为空")
	}

	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法执行命令")
	}
	dir, err := resolveWorkdir(ws, p.Workdir)
	if err != nil {
		return "", err
	}

	// 前后台共用最后一道闸；授权绑定本次完整参数，不能挪给其他命令。
	if reason := blockedCommand(command); reason != "" && !agent.CriticalApproved(ctx, args) {
		return "", errors.New(blockedCommandText(command, reason))
	}

	// 后台模式:启动后立即返回,进程与 agent 循环并行运行
	if p.Background {
		return startBackgroundTask(ctx, command, dir)
	}

	timeout := defaultCommandTimeout
	if p.Timeout > 0 {
		timeout = time.Duration(p.Timeout * float64(time.Second))
		if timeout < minCommandTimeout {
			timeout = minCommandTimeout
		}
		if timeout > maxCommandTimeout {
			timeout = maxCommandTimeout
		}
	}

	cmd, cleanup, err := newShellCommand(command, dir)
	if err != nil {
		return "", err
	}
	defer cleanup()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var output boundedOutput
	cmd.Stdout = &output
	cmd.Stderr = &output
	// 进程退出后若管道仍被残留进程占着,最多再等 commandWaitDelay,
	// 之后由 os/exec 关闭管道让 Wait 返回 ErrWaitDelay(而不是无限阻塞)。
	cmd.WaitDelay = commandWaitDelay

	if err := cmd.Start(); err != nil {
		return "", err
	}
	// 用 Job Object 追踪整棵进程树:taskkill 靠父子链递归,shell 一旦先退出,
	// 孙进程就被重新挂到别处、链断了再也杀不到,而它恰好持有 stdout 管道。
	tree := newProcessTree(cmd)
	defer tree.Close()

	// 等待退出;超时/取消时强杀整棵树,并在宽限期过后无论如何都返回,
	// 保证调用方(agent 循环)不会因为没有输出 EOF 而永远卡住。
	waitDone := make(chan error, 1)
	safeGo("命令退出等待", func() { waitDone <- cmd.Wait() })

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-runCtx.Done():
		tree.Kill()
		select {
		case waitErr = <-waitDone:
		case <-time.After(commandKillGrace):
			waitErr = exec.ErrWaitDelay
		}
	}

	out := output.text()
	if out == "" {
		out = "(无输出)"
	}
	// 结束后仍有后代存活时把清单带回给模型:headless 浏览器这类残留没人知道
	// 它还活着,会一直吃 CPU/内存(见 proc_windows.go Residue 的说明)。
	residue := tree.Residue(5)

	// 命令本身已结束,但拉起的进程(如 GUI 程序)仍继承并占着输出管道:
	// 不再无限等 EOF,也不杀那个进程(命令的正常产物),带上已捕获输出返回。
	if errors.Is(waitErr, exec.ErrWaitDelay) && runCtx.Err() == nil {
		return out + "\n(命令已结束,但仍有子进程持有输出管道,已停止等待其后继输出)" + residue, nil
	}

	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("命令执行超时(%.1fs),已强制终止进程树:长命令请把 timeout 调大(上限 1800 秒);长驻进程改用 background=true\n%s", timeout.Seconds(), out)
		}
		return "", fmt.Errorf("命令执行已取消\n%s", out)
	}
	if waitErr != nil {
		// 命令非零退出:附带退出码、执行目录与常见原因(无输出时尤其重要)
		return "", errors.New(commandFailureText(waitErr, out, command, dir))
	}
	// 只返回执行输出,不包含命令行本身
	return out + residue, nil
}
