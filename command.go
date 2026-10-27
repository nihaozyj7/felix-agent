package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

/* ================= 命令执行 ================= */

const (
	defaultCommandTimeout = 30 * time.Second // 默认 30s:模型不传 timeout 时留足常规命令执行时间
	minCommandTimeout     = 200 * time.Millisecond
	maxCommandTimeout     = 30 * time.Minute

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

// newShellCommand 构造执行命令的子进程(Windows 用 cmd /c 执行临时批处理,
// 其余平台用 sh -c),工作目录为 ws。返回 cmd 与清理函数(删除临时脚本,
// 必须在进程退出后调用,避免 Windows 下 cmd 尚未读完脚本就删的竞态)。
func newShellCommand(command, ws string) (*exec.Cmd, func(), error) {
	cleanup := func() {}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// 直接经 cmd /c 传递含引号命令时,Go 的 \" 转义与 cmd 的引号规则冲突,
		// 会把 python -c "..." 这类命令拆坏,故写入临时 .cmd 批处理再执行。
		// 注意不能带 UTF-8 BOM:中文系统 cmd 按 GBK 读取批处理,BOM 会被解码成
		// "锘緻" 前缀,把 @echo off 破坏成非法命令。
		// 方案:无 BOM 的 UTF-8 文件。前两行(@echo off / chcp 65001)是 ASCII,
		// 初始代码页下正常执行;chcp 65001 切到 UTF-8 后,后续命令行(可含中文)
		// 按 UTF-8 解析,子进程输出也走 UTF-8。
		// 临时批处理写到系统 %TEMP%(随机名,0600):避免落入工作区被 git 收录,
		// 也避免脚本内容(含命令)残留在对话历史快照里。
		tmp, err := os.CreateTemp("", "bee-cmd-*.cmd")
		if err != nil {
			return nil, cleanup, err
		}
		script := tmp.Name()
		cleanup = func() { os.Remove(script) }
		if _, err := tmp.Write([]byte("@echo off\r\nchcp 65001 >nul\r\n" + command + "\r\n")); err != nil {
			tmp.Close()
			cleanup()
			return nil, func() {}, err
		}
		if err := tmp.Close(); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		cmd = exec.Command("cmd", "/c", script)
		// 隐藏命令行窗口:应用是 GUI 程序,不让 cmd 派生新控制台窗口闪现。
		// 只设 CREATE_NO_WINDOW(对它自己的控制台生效);**不要**再加 HideWindow,
		// 那是 STARTF_USESHOWWINDOW + SW_HIDE,会被命令里启动的 GUI 程序继承 →
		// 程序起来了但窗口不可见(与 openers.go / openpath.go 的坑同源)。
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		// python 在管道模式下默认按 locale 编码(GBK)输出,强制 UTF-8
		cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1")
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	cmd.Dir = ws
	return cmd, cleanup, nil
}

// killProcessTree 强制终止 pid 的整棵进程树:
// Windows 用 taskkill /T /F(递归杀全部子进程并隐藏窗口);其余平台 pkill 杀子进程
// 后对主进程发 SIGKILL,避免孤儿进程残留。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if runtime.GOOS == "windows" {
		tk := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		tk.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		_ = tk.Run()
		return
	}
	_ = exec.Command("pkill", "-TERM", "-P", strconv.Itoa(pid)).Run()
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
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

// runCommand 在对话工作区目录下执行命令(Windows 用 cmd /c,其余用 sh -c)。
// 返回内容只包含执行输出(隐藏命令行本身);支持可选 timeout(秒),
// 超时后获取进程句柄强制杀死整个进程树,避免子进程残留。
// background=true 时后台启动:立即返回任务 id,进程与 agent 循环并行运行,
// 后续用 read_background / kill_background / wait_background 管理(见 background.go);
// 后台任务不受 timeout 限制(长驻进程不会被超时误杀)。
// 执行期间调用方(agent 循环)同步阻塞等待结果。
func runCommand(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Command    string  `json:"command"`
		Timeout    float64 `json:"timeout"`    // 可选:超时秒数
		Background bool    `json:"background"` // 可选:true = 后台启动
	}
	if err := json.Unmarshal(args, &p); err != nil {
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

	// 后台模式:启动后立即返回,进程与 agent 循环并行运行
	if p.Background {
		return startBackgroundTask(ctx, command)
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

	cmd, cleanup, err := newShellCommand(command, ws)
	if err != nil {
		return "", err
	}
	defer cleanup()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var output boundedOutput
	cmd.Stdout = &output
	cmd.Stderr = &output

	if err := cmd.Start(); err != nil {
		return "", err
	}
	// 超时/取消时强制杀死整个进程树,释放管道让 Wait 返回
	done := make(chan struct{})
	safeGo("命令超时看门狗", func() {
		select {
		case <-runCtx.Done():
			if cmd.Process != nil {
				killProcessTree(cmd.Process.Pid)
			}
		case <-done:
		}
	})

	waitErr := cmd.Wait()
	close(done)

	out := output.text()
	if out == "" {
		out = "(无输出)"
	}

	if waitErr != nil {
		switch {
		case runCtx.Err() == context.DeadlineExceeded:
			return "", fmt.Errorf("命令执行超时(%.1fs),已强制终止进程树\n%s", timeout.Seconds(), out)
		case runCtx.Err() == context.Canceled:
			return "", fmt.Errorf("命令执行已取消\n%s", out)
		default:
			// 命令非零退出:附带输出
			return "", fmt.Errorf("命令执行失败(%v)\n%s", waitErr, out)
		}
	}
	// 只返回执行输出,不包含命令行本身
	return out, nil
}
