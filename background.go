package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"felix/agent"
)

/* ================= 后台任务:run_command background:true =================
 *
 * 让 agent 启动长驻进程(如游戏控制程序、本地服务器)后与对话并行运行,
 * 而不是被同步 run_command 阻塞到超时。参考 reasonix 的
 * bash(run_in_background) / bash_output / kill_shell / wait 裁剪:
 *   - run_command 增加 background 参数:启动即返回任务 id
 *   - read_background:读取任务输出与状态(offset 续读,filter 行过滤)
 *   - kill_background:强制终止进程树
 *   - wait_background:阻塞等待任务结束
 *
 * 安全模型:
 *   - 任务按对话隔离:read/kill/wait 仅限本对话启动的任务(防跨对话操控)
 *   - 任务不挂 agent 的 ctx:用户停止对话不误杀后台进程;应用退出时统一清理
 *   - 输出环形缓冲(保留最近 200K 字符),退出后仍可读取
 */

const (
	bgBufMaxChars   = 200 * 1024 // 输出缓冲上限(字符),超出丢弃最旧
	maxBgTasksPerConv = 20        // 每对话最多保留的任务数(超限淘汰已退出的最旧任务)
)

/* ---------------- 输出环形缓冲 ---------------- */

// bgOutput 后台任务输出缓冲:按 UTF-8 字符追加,保留最近 bgBufMaxChars 字符。
type bgOutput struct {
	mu  sync.Mutex
	buf []rune
}

func newBGOutput() *bgOutput { return &bgOutput{} }

// Write 追加一段已解码文本(io.Writer 接口);总长超上限时从头丢弃最旧字符,保留尾部。
func (o *bgOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	rs := []rune(string(p))
	drop := len(o.buf) + len(rs) - bgBufMaxChars
	if drop > 0 {
		// 优先从旧缓冲头部丢弃,不足再从新内容头部丢,始终保留尾部字符
		oldDrop := drop
		if oldDrop > len(o.buf) {
			oldDrop = len(o.buf)
		}
		rest := append([]rune(nil), o.buf[oldDrop:]...)
		rest = append(rest, rs[drop-oldDrop:]...)
		o.buf = rest
	} else {
		o.buf = append(o.buf, rs...)
	}
	return len(p), nil
}

// Len 当前缓冲字符数(也是"最新 offset")
func (o *bgOutput) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.buf)
}

// Slice 返回从 offset(字符偏移,0 = 开头)到末尾的文本;offset 越界时返回空。
func (o *bgOutput) Slice(offset int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if offset < 0 {
		offset = 0
	}
	if offset >= len(o.buf) {
		return ""
	}
	return string(o.buf[offset:])
}

/* ---------------- 行缓冲写入器(子进程 stdout/stderr) ---------------- */

// bgLineWriter 把子进程原始字节按行切分后经 decodeOutput 转码写入缓冲,
// 行边界不切断多字节 UTF-8 字符(分块读取+整块解码会误判编码)。
type bgLineWriter struct {
	mu     sync.Mutex
	carry  []byte // 未完成行
	output *bgOutput
}

func (w *bgLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.carry = append(w.carry, p...)
	for {
		i := bytes.IndexByte(w.carry, '\n')
		if i < 0 {
			break
		}
		line := w.carry[:i]
		w.carry = w.carry[i+1:]
		_, _ = w.output.Write([]byte(decodeOutput(line) + "\n"))
	}
	return len(p), nil
}

// Flush 进程退出后把残留的无换行尾部写入缓冲
func (w *bgLineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.carry) > 0 {
		_, _ = w.output.Write([]byte(decodeOutput(w.carry)))
		w.carry = nil
	}
}

/* ---------------- 任务与注册表 ---------------- */

// bgTask 一个后台任务(run_command background:true 启动的进程)
type bgTask struct {
	id      string // 任务 id,如 bg-<unixnano>
	convId  string // 所属对话 id(隔离维度)
	command string // 原始命令
	pid     int
	started time.Time
	mu      sync.Mutex
	exited  bool // 进程已退出
	exitCode int
	output  *bgOutput
	done    chan struct{} // 进程退出时关闭
}

// statusText 任务状态的展示文本
func (t *bgTask) statusText() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return fmt.Sprintf("已退出(退出码 %d)", t.exitCode)
	}
	return fmt.Sprintf("运行中(pid=%d,已运行 %s)", t.pid, time.Since(t.started).Round(time.Second))
}

/* ---------------- BgTask 接口实现(agent.BgTask) ---------------- */

// Command 原始命令。
func (t *bgTask) Command() string { return t.command }

// StatusText 任务状态展示文本。
func (t *bgTask) StatusText() string { return t.statusText() }

// ReadOutput 读取输出(offset 续读),返回文本与最新 offset。
func (t *bgTask) ReadOutput(offset int) (string, int) { return t.output.Slice(offset), t.output.Len() }

// ExitInfo 是否已退出与退出码。
func (t *bgTask) ExitInfo() (bool, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exited, t.exitCode
}

// Pid 进程 id。
func (t *bgTask) Pid() int { return t.pid }

// Done 进程退出时关闭。
func (t *bgTask) Done() <-chan struct{} { return t.done }

// ctxConvId 从 agent 上下文取对话 id
func ctxConvId(ctx context.Context) string {
	if v, ok := ctx.Value(agentCtxKey("convId")).(string); ok {
		return v
	}
	return ""
}

// registerBgTask 注册后台任务;该对话任务数超限时淘汰最旧的已退出任务。
func (a *App) registerBgTask(t *bgTask) {
	a.bgMu.Lock()
	defer a.bgMu.Unlock()
	if a.bgTasks == nil {
		a.bgTasks = map[string]*bgTask{}
	}
	a.bgTasks[t.id] = t
	// 统计本对话全部任务
	convTasks := make([]*bgTask, 0, len(a.bgTasks))
	for _, bt := range a.bgTasks {
		if bt.convId == t.convId {
			convTasks = append(convTasks, bt)
		}
	}
	if len(convTasks) <= maxBgTasksPerConv {
		return
	}
	// 超限:按启动时间升序,优先淘汰已退出的最旧任务,删到不超上限即停
	sort.Slice(convTasks, func(i, j int) bool { return convTasks[i].started.Before(convTasks[j].started) })
	removed := 0
	for _, bt := range convTasks {
		bt.mu.Lock()
		exited := bt.exited
		bt.mu.Unlock()
		if !exited {
			continue // 运行中的任务不淘汰
		}
		delete(a.bgTasks, bt.id)
		removed++
		if len(convTasks)-removed <= maxBgTasksPerConv {
			break
		}
	}
}

// getBgTask 按 id 取任务,并校验属于当前对话(对话隔离)
func (a *App) getBgTask(ctx context.Context, id string) (*bgTask, error) {
	a.bgMu.Lock()
	t, ok := a.bgTasks[id]
	a.bgMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("未找到后台任务 %s(任务 id 错误或已被清理)", id)
	}
	if convId := ctxConvId(ctx); convId != "" && t.convId != convId {
		return nil, fmt.Errorf("拒绝:后台任务 %s 不属于当前对话", id)
	}
	return t, nil
}

// killAllBackground 终止全部运行中的后台任务(应用退出时调用)
func (a *App) killAllBackground() {
	a.bgMu.Lock()
	tasks := make([]*bgTask, 0, len(a.bgTasks))
	for _, t := range a.bgTasks {
		tasks = append(tasks, t)
	}
	a.bgMu.Unlock()
	for _, t := range tasks {
		t.mu.Lock()
		exited := t.exited
		t.mu.Unlock()
		if !exited {
			killProcessTree(t.pid)
		}
	}
}

/* ---------------- 启动与三个管理工具 ---------------- */

// startBackgroundTask 后台启动命令:立即注册任务并返回任务 id。
// 进程不挂 agent ctx(用户停止对话不误杀),由 goroutine 等待退出并收集输出。
func startBackgroundTask(ctx context.Context, command string) (string, error) {
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法启动后台任务")
	}
	cmd, cleanup, err := newShellCommand(command, ws)
	if err != nil {
		return "", err
	}
	t := &bgTask{
		id:      fmt.Sprintf("bg-%d", time.Now().UnixNano()),
		convId:  ctxConvId(ctx),
		command: command,
		output:  newBGOutput(),
		done:    make(chan struct{}),
	}
	w := &bgLineWriter{output: t.output}
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Start(); err != nil {
		cleanup()
		return "", err
	}
	t.pid = cmd.Process.Pid
	t.started = time.Now()

	host := agent.HostFrom(ctx)
	host.RegisterBgTask(t)

	// 等待退出:收尾输出 → 清理临时脚本 → 标记退出 → 关 done
	// panic 兜底:该 goroutine 若 panic,未捕获会直接终止整个应用;
	// 且 done 不关闭会让 wait_background 永远挂住,所以在 defer 里统一收尾。
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[panic] 后台任务 %s 等待: %v\n%s", t.id, r, debug.Stack())
				t.mu.Lock()
				t.exited = true
				t.exitCode = -1
				t.mu.Unlock()
			}
			close(t.done)
		}()
		waitErr := cmd.Wait()
		w.Flush()
		cleanup()
		t.mu.Lock()
		t.exited = true
		t.exitCode = 0
		if waitErr != nil {
			if ee, ok := waitErr.(*exec.ExitError); ok {
				t.exitCode = ee.ExitCode()
			} else {
				t.exitCode = -1
			}
		}
		t.mu.Unlock()
	}()

	return fmt.Sprintf("后台任务已启动:\n任务 id: %s\npid: %d\n命令: %s\n\n后续用 read_background(task_id=%s) 读取输出,kill_background 终止,wait_background 等待结束。",
		t.id, t.pid, command, t.id), nil
}

func init() {
	registerTool(&Tool{
		Name:        "read_background",
		Description: "读取后台任务(由 run_command 的 background:true 启动)的输出与状态。offset 为字符偏移(不传从头读;返回结果末尾会给出最新 offset,传回即可续读,避免重复输出);filter 可传正则只保留匹配行。任务结束后输出仍可读取。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": { "type": "string", "description": "后台任务 id(启动时返回)" },
				"offset": { "type": "number", "description": "可选:从该字符偏移开始读取,用于续读(取上次返回的最新 offset)" },
				"filter": { "type": "string", "description": "可选:正则,只返回匹配的行" }
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				TaskID string `json:"task_id"`
				Offset int    `json:"offset"`
				Filter string `json:"filter"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.TaskID) == "" {
				return "", fmt.Errorf("task_id 不能为空")
			}
			host := agent.HostFrom(ctx)
			t, err := host.GetBgTask(ctx, p.TaskID)
			if err != nil {
				return "", err
			}
			text, newOffset := t.ReadOutput(p.Offset)
			if strings.TrimSpace(p.Filter) != "" {
				re, rerr := regexp.Compile(p.Filter)
				if rerr != nil {
					return "", fmt.Errorf("filter 正则无效: %v", rerr)
				}
				var kept []string
				for _, ln := range strings.Split(text, "\n") {
					if re.MatchString(ln) {
						kept = append(kept, ln)
					}
				}
				text = strings.Join(kept, "\n")
			}
			start := p.Offset
			if start < 0 {
				start = 0
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "任务 %s 状态: %s\n命令: %s\n--- 输出(offset %d-%d) ---\n", p.TaskID, t.StatusText(), t.Command(), start, newOffset)
			if strings.TrimSpace(text) == "" {
				sb.WriteString("(暂无新输出)")
			} else {
				sb.WriteString(text)
				if !strings.HasSuffix(text, "\n") {
					sb.WriteString("\n")
				}
			}
			fmt.Fprintf(&sb, "---\n最新 offset: %d(下次传 offset=%d 可只读新增部分)", newOffset, newOffset)
			return sb.String(), nil
		},
	})

	registerTool(&Tool{
		Name:        "kill_background",
		Description: "终止后台任务(run_command background:true 启动)。强制结束整个进程树;对已结束的任务返回其退出码。终止后该任务输出仍可用 read_background 读取。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": { "type": "string", "description": "后台任务 id(启动时返回)" }
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				TaskID string `json:"task_id"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.TaskID) == "" {
				return "", fmt.Errorf("task_id 不能为空")
			}
			host := agent.HostFrom(ctx)
			t, err := host.GetBgTask(ctx, p.TaskID)
			if err != nil {
				return "", err
			}
			exited, exitCode := t.ExitInfo()
			if exited {
				return fmt.Sprintf("任务 %s 已退出(退出码 %d),无需终止。输出仍可用 read_background 读取。", p.TaskID, exitCode), nil
			}
			pid := t.Pid()
			killProcessTree(pid)
			select {
			case <-t.Done():
				_, exitCode = t.ExitInfo()
				return fmt.Sprintf("已终止任务 %s(pid=%d,退出码 %d)", p.TaskID, pid, exitCode), nil
			case <-time.After(3 * time.Second):
				return "", fmt.Errorf("终止信号已发送,但进程(pid=%d)未在 3 秒内退出", pid)
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	})

	registerTool(&Tool{
		Name:        "wait_background",
		Description: "阻塞等待后台任务(run_command background:true 启动)结束,返回最终状态与全部输出。timeout 为最多等待秒数(默认 60,上限 600);超时返回当前状态,可再次等待或改读 read_background。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": { "type": "string", "description": "后台任务 id(启动时返回)" },
				"timeout": { "type": "number", "description": "可选:最多等待秒数,默认 60,上限 600" }
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				TaskID  string  `json:"task_id"`
				Timeout float64 `json:"timeout"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.TaskID) == "" {
				return "", fmt.Errorf("task_id 不能为空")
			}
			host := agent.HostFrom(ctx)
			t, err := host.GetBgTask(ctx, p.TaskID)
			if err != nil {
				return "", err
			}
			timeout := 60 * time.Second
			if p.Timeout > 0 {
				d := time.Duration(p.Timeout * float64(time.Second))
				if d > 600*time.Second {
					d = 600 * time.Second
				}
				timeout = d
			}
			select {
			case <-t.Done():
				_, exitCode := t.ExitInfo()
				output, _ := t.ReadOutput(0)
				return fmt.Sprintf("任务 %s 已结束(退出码 %d)\n命令: %s\n--- 全部输出 ---\n%s",
					p.TaskID, exitCode, t.Command(), strings.TrimSpace(output)), nil
			case <-time.After(timeout):
				return fmt.Sprintf("等待超时(%.0fs),任务仍在%s。可再次 wait_background 或 read_background 查看进展。",
					timeout.Seconds(), t.StatusText()), nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	})
}
