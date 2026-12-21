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

/* ================= 后台任务:命令工具 background:true =================
 *
 * 让 agent 启动长驻进程(如游戏控制程序、本地服务器)后与对话并行运行,
 * 而不是被同步命令工具阻塞到超时。参考 reasonix 的
 * bash(run_in_background) / bash_output / kill_shell / wait 裁剪:
 *   -命令工具增加 background 参数:启动即返回任务 id
 *   - background(action=read):读取任务输出与状态(offset 续读,filter 行过滤)
 *   - background(action=kill):强制终止进程树
 *   - background(action=wait):阻塞等待任务结束
 *
 * 安全模型:
 *   - 任务按对话隔离:read/kill/wait 仅限本对话启动的任务(防跨对话操控)
 *   - 任务不挂 agent 的 ctx:用户停止对话不误杀后台进程;应用退出时统一清理
 *   - 输出环形缓冲(保留最近 200K 字符),退出后仍可读取
 */

const (
	bgBufMaxChars     = 200 * 1024 // 输出缓冲上限(字符),超出丢弃最旧
	maxBgTasksPerConv = 20         // 每对话最多保留的任务数(超限淘汰已退出的最旧任务)
)

/* ---------------- 输出环形缓冲 ---------------- */

// bgOutput 后台任务输出缓冲:按 UTF-8 字符追加,保留最近 bgBufMaxChars 字符。
type bgOutput struct {
	mu  sync.Mutex
	buf []rune
	// dropped 已从头部丢弃的字符总数:offset 对外按「绝对字符偏移」计,
	// 缓冲回绕后旧 offset 仍能落到现有 buf 的正确位置(而不是越界返回空)。
	dropped int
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
		o.dropped += drop
		rest := append([]rune(nil), o.buf[oldDrop:]...)
		rest = append(rest, rs[drop-oldDrop:]...)
		o.buf = rest
	} else {
		o.buf = append(o.buf, rs...)
	}
	return len(p), nil
}

// ReadFrom 在**一次加锁**内取从 offset 到末尾的文本与新的绝对偏移。
// offset 是绝对字符偏移(上次返回的 newOffset);若指向的旧内容已被环形缓冲
// 挤掉,则从当前最早保留处开始返回(不丢后续新内容)。
func (o *bgOutput) ReadFrom(offset int) (string, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if offset < 0 {
		offset = 0
	}
	end := o.dropped + len(o.buf)
	if offset < o.dropped {
		offset = o.dropped
	}
	if offset > end {
		offset = end
	}
	return string(o.buf[offset-o.dropped:]), end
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

// bgTask 一个后台任务(命令工具 background:true 启动的进程)
type bgTask struct {
	id       string // 任务 id,如 bg-<unixnano>
	convId   string // 所属对话 id(隔离维度)
	command  string // 原始命令
	pid      int
	started  time.Time
	tree     *processTree // 进程树(Job Object)句柄:kill 时能收干净脱离父子链的孙进程
	mu       sync.Mutex
	exited   bool // 进程已退出
	exitCode int
	output   *bgOutput
	done     chan struct{} // 进程退出时关闭
}

// killTree 强制终止整棵进程树:优先用 Job Object(收得掉已脱离父子链的孙进程)
func (t *bgTask) killTree() {
	if t.tree != nil {
		t.tree.Kill()
		return
	}
	killProcessTree(t.pid)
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
func (t *bgTask) ReadOutput(offset int) (string, int) { return t.output.ReadFrom(offset) }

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

// bgOwnerConv 后台任务的归属对话:协同 agent(cl-*)名下的任务归到它的主对话。
// 协同 agent 的 ctxConvId 是 cl-*,而「后台」面板、KillBackgroundTask 与
// background(action=*) 都是按主对话 id 过滤/校验的 —— 不归一化的话这些任务
// 在任何界面都看不到(却在跑),应用关闭时又会被关闭保护数进去。
func bgOwnerConv(convId string) string {
	if main, ok := collabOwnerConv(convId); ok {
		return main
	}
	return convId
}

// registerBgTask 注册后台任务;该对话任务数超限时淘汰最旧的已退出任务。
func (a *App) registerBgTask(t *bgTask) {
	a.bgMu.Lock()
	defer a.bgMu.Unlock()
	if a.bgTasks == nil {
		a.bgTasks = map[string]*bgTask{}
	}
	a.bgTasks[t.id] = t
	// 统计本对话全部任务(协同 agent 名下的任务归它的主对话一起算)
	owner := bgOwnerConv(t.convId)
	convTasks := make([]*bgTask, 0, len(a.bgTasks))
	for _, bt := range a.bgTasks {
		if bgOwnerConv(bt.convId) == owner {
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
	if convId := bgOwnerConv(ctxConvId(ctx)); convId != "" && bgOwnerConv(t.convId) != convId {
		return nil, fmt.Errorf("拒绝:后台任务 %s 不属于当前对话", id)
	}
	return t, nil
}

// releaseBgTasksForConv 终止并移除该对话名下的全部后台任务(对话被删除或
// 自动裁剪出历史时调用)。
// 不回收的话:任务留在 bgTasks 里跑,而对话已从界面消失,「后台」面板按
// 当前对话 id 取不到它,用户在任何地方都看不到也杀不掉它;关闭应用时
// 关闭保护却会把它数进去 —— 弹「还有后台任务没结束」但找不到是哪个。
func (a *App) releaseBgTasksForConv(convId string) {
	owner := bgOwnerConv(convId)
	if owner == "" {
		return
	}
	a.bgMu.Lock()
	tasks := make([]*bgTask, 0)
	for id, t := range a.bgTasks {
		if bgOwnerConv(t.convId) == owner {
			tasks = append(tasks, t)
			delete(a.bgTasks, id)
		}
	}
	a.bgMu.Unlock()
	for _, t := range tasks {
		if exited, _ := t.ExitInfo(); !exited {
			t.killTree()
		}
	}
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
			t.killTree()
		}
	}
}

/* ---------------- 前端「后台任务」面板(宿主侧 API) ---------------- */

// BgTaskInfo 后台任务的展示快照(前端面板用,不含输出正文)。
type BgTaskInfo struct {
	Id        string `json:"id"`
	Command   string `json:"command"`
	Pid       int    `json:"pid"`
	Running   bool   `json:"running"`
	ExitCode  int    `json:"exitCode"`
	StartedMs int64  `json:"startedMs"` // 启动时刻(unix 毫秒),前端据此显示运行时长
	Status    string `json:"status"`    // 状态展示文本(运行中/已退出)
}

// ListBackgroundTasks 列出某对话的后台任务:运行中的排在前面,同组按启动时间倒序。
// convId 为空视为不筛选(前端总会传当前对话 id);没有任务时返回空切片而非 nil,
// 让前端拿到的始终是数组。
func (a *App) ListBackgroundTasks(convId string) []BgTaskInfo {
	a.bgMu.Lock()
	owner := bgOwnerConv(convId)
	list := make([]*bgTask, 0, len(a.bgTasks))
	for _, t := range a.bgTasks {
		if convId == "" || bgOwnerConv(t.convId) == owner {
			list = append(list, t)
		}
	}
	a.bgMu.Unlock()

	out := make([]BgTaskInfo, 0, len(list))
	for _, t := range list {
		exited, code := t.ExitInfo()
		out = append(out, BgTaskInfo{
			Id:        t.id,
			Command:   t.command,
			Pid:       t.pid,
			Running:   !exited,
			ExitCode:  code,
			StartedMs: t.started.UnixMilli(),
			Status:    t.statusText(),
		})
	}
	// 运行中的优先(用户点开面板就是想看谁还在跑),其余按启动时间新→旧
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return out[i].StartedMs > out[j].StartedMs
	})
	return out
}

// KillBackgroundTask 手动结束本对话的一个后台任务(前端面板的「结束任务」按钮)。
// 口径与 background(action=kill) 一致:最多等 3 秒,仍未退出就报错。
func (a *App) KillBackgroundTask(convId, taskId string) (string, error) {
	a.bgMu.Lock()
	t, ok := a.bgTasks[taskId]
	a.bgMu.Unlock()
	if !ok {
		return "", fmt.Errorf("未找到后台任务 %s(任务 id 错误或已被清理)", taskId)
	}
	if convId != "" && bgOwnerConv(t.convId) != bgOwnerConv(convId) {
		return "", fmt.Errorf("拒绝:后台任务 %s 不属于当前对话", taskId)
	}
	if exited, exitCode := t.ExitInfo(); exited {
		return fmt.Sprintf("任务 %s 已退出(退出码 %d),无需结束", taskId, exitCode), nil
	}
	pid := t.pid
	t.killTree()
	select {
	case <-t.Done():
		_, exitCode := t.ExitInfo()
		return fmt.Sprintf("已结束任务 %s(pid=%d,退出码 %d)", taskId, pid, exitCode), nil
	case <-time.After(3 * time.Second):
		return "", fmt.Errorf("结束信号已发送,但进程(pid=%d)未在 3 秒内退出", pid)
	}
}

/* ---------------- 启动与三个管理工具 ---------------- */

// startBackgroundTask 后台启动命令:立即注册任务并返回任务 id。
// 进程不挂 agent ctx(用户停止对话不误杀),由 goroutine 等待退出并收集输出。
func startBackgroundTask(ctx context.Context, command, dir string) (string, error) {
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return "", fmt.Errorf("当前对话无工作区,无法启动后台任务")
	}
	if dir == "" {
		dir = ws
	}
	cmd, cleanup, err := newShellCommand(command, dir)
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
	// 命令拉起的程序继承管道时会话不至于永远等不到 EOF
	cmd.WaitDelay = commandWaitDelay
	if err := cmd.Start(); err != nil {
		cleanup()
		return "", err
	}
	t.pid = cmd.Process.Pid
	t.started = time.Now()
	t.tree = newProcessTree(cmd)

	host := agent.HostFrom(ctx)
	host.RegisterBgTask(t)

	// 等待退出:收尾输出 → 清理临时脚本 → 标记退出 → 关 done
	// panic 兜底:该 goroutine 若 panic,未捕获会直接终止整个应用;
	// 且 done 不关闭会让 background(action=wait) 永远挂住,所以在 defer 里统一收尾。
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
		if t.tree != nil {
			// 任务进程退出、拉起的东西还活着时(典型的「脚本起完浏览器自己退出」),
			// 把残留名单写进任务输出:否则它们悄悄累积,任何界面都看不到。
			if note := t.tree.Residue(5); note != "" {
				_, _ = t.output.Write([]byte(note + "\n"))
			}
			t.tree.Close() // 清掉 KILL_ON_JOB_CLOSE:正常退出的任务不误杀残留成员
		}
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

	return fmt.Sprintf("后台任务已启动:\n任务 id: %s\npid: %d\n命令: %s\n\n后续用 background(action=read, task_id=%s) 读取输出,action=kill 终止,action=wait 等待结束。",
		t.id, t.pid, command, t.id), nil
}

func init() {
	registerTool(&Tool{
		Name:     "background",
		ReadOnly: false,
		ReadOnlyByArgs: func(args json.RawMessage) bool {
			var p struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return false
			}
			// 读输出与等待都是只读;只有 kill 会终止进程,需要确认
			a := strings.TrimSpace(p.Action)
			return a == "read" || a == "wait"
		},
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"action": { "type": "string", "enum": ["read", "wait", "kill"], "description": "操作:read 读输出、wait 等待结束、kill 终止进程树" },
				"task_id": { "type": "string", "description": "后台任务 id(启动时返回)" },
				"offset": { "type": "integer", "minimum": 0, "description": "read 用:绝对字符偏移,默认 0;传上次返回的最新 offset 续读" },
				"filter": { "type": "string", "description": "read 用:正则,只返回匹配的行" },
				"timeout": { "type": "number", "description": "wait 用:最多等待秒数,默认 60,上限 600" }
			},
			"required": ["action", "task_id"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Action  string  `json:"action"`
				TaskID  string  `json:"task_id"`
				Offset  int     `json:"offset"`
				Filter  string  `json:"filter"`
				Timeout float64 `json:"timeout"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.TaskID) == "" {
				return "", fmt.Errorf("task_id 不能为空")
			}
			switch strings.TrimSpace(p.Action) {
			case "read":
				{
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
				}
			case "kill":
				{
					host := agent.HostFrom(ctx)
					t, err := host.GetBgTask(ctx, p.TaskID)
					if err != nil {
						return "", err
					}
					exited, exitCode := t.ExitInfo()
					if exited {
						return fmt.Sprintf("任务 %s 已退出(退出码 %d),无需终止。输出仍可用 background(action=read) 读取。", p.TaskID, exitCode), nil
					}
					pid := t.Pid()
					if bt, ok := t.(*bgTask); ok {
						bt.killTree()
					} else {
						killProcessTree(pid)
					}
					select {
					case <-t.Done():
						_, exitCode = t.ExitInfo()
						return fmt.Sprintf("已终止任务 %s(pid=%d,退出码 %d)", p.TaskID, pid, exitCode), nil
					case <-time.After(3 * time.Second):
						return "", fmt.Errorf("终止信号已发送,但进程(pid=%d)未在 3 秒内退出", pid)
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
			case "wait":
				{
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
						return fmt.Sprintf("等待超时(%.0fs),任务仍在%s。可再次 background(action=wait) 或 background(action=read) 查看进展。",
							timeout.Seconds(), t.StatusText()), nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
			default:
				return "", fmt.Errorf("action 必须是 read / wait / kill,收到 %q", p.Action)
			}
		},
	})
}
