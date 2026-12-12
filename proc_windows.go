//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

/* ================= 子进程静默启动(Windows) =================
 *
 * Felix 是 GUI 程序(没有控制台)。从它启动 cmd.exe 这类控制台程序时,
 * 系统会新建一个黑色控制台窗口,一闪而过或常驻,很不美观。
 *
 * hideWindow 给**控制台**子进程设置 CREATE_NO_WINDOW(0x08000000)+ HideWindow(SW_HIDE),
 * 让启动器脚本(如 code.cmd / cursor.cmd)在后台静默运行,只为把 IDE 拉起来。
 *
 * ⚠️ 千万不要用它包 GUI 程序(explorer.exe / Code.exe / idea64.exe ...):
 * SW_HIDE 是给「直接子进程」的启动显示状态,explorer 会继承它,
 * 于是窗口启动了却不可见(这正是「打开工作区点了没反应」的根因)。
 *
 * 注意:.cmd/.bat 经 cmd.exe 中转时,cmd.exe 自己才是直接子进程,
 * 最终拉起的 GUI 程序是孙进程、不受影响,所以中转场景仍然可以安全使用。
 */

// createNoWindow 对应 win32 CREATE_NO_WINDOW 标志
const createNoWindow = 0x08000000

// configureShellCommand 给命令工具启动的 cmd.exe 设置 CREATE_NO_WINDOW:
// 只隐藏它自己的控制台,**不设** HideWindow —— 命令里可能拉起 GUI 程序
// (如 start notepad.exe / start 某个 exe),SW_HIDE 会被那个直接子进程继承,
// 于是程序起来了但窗口不可见(与 openers.go「打开工作区点了没反应」同源)。
func configureShellCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

/* ================= 交给 cmd.exe 解释的命令行 =================
 *
 * 坑的真相(用 GetCommandLineW 实测过):os/exec 拼命令行时按 **CRT 规则**转义 ——
 * 参数里的每个双引号都写成 `\"`。这对 msvcrt/CommandLineToArgvW 解析的程序是正解,
 * 但 cmd.exe **不认识** `\"`:它看到的是一个反斜杠后面跟着一个引号,照样按自己的
 * 「顺序配对」规则数引号。于是把一整段带引号的命令作为单个参数交给 cmd 时:
 *   exec.Command("cmd", "/c", `start "" /b cmd /c "cd /d %TEMP% & ping ..."`)
 * 实际命令行是
 *   cmd /c "start \"\" /b cmd /c \"cd /d %TEMP% & ping ...\""
 * 引号数量与位置全和 cmd 的期望错开,& 跑到引号外把命令劈成两段,
 * start 的可执行目标被解析成空/`\` —— shell32 随即在 cmd.exe 进程里弹出标题为
 * `\\` 的「Windows 找不到 '\\' 文件」对话框。这正是 go test ./... 每跑一次弹一次的噪音源。
 *
 * 同类问题还会影响「路径带空格」的启动器形式:
 *   cmd.exe /c "C:\Program Files\x\code.cmd" "C:\ws\my conv"
 * Go 只给含空格的参数各套一对引号,整串就有四条引号,cmd 走「剥掉整串首尾引号」的分支,
 * 得到 `C:\Program Files\x\code.cmd" "C:\ws\my conv` —— 路径被截断,同样错。
 *
 * 正解是官方文档的 /s /c 形式:自己把整段命令再包一对引号,/s 让 cmd 只剥这一对外层
 * 引号,内部引号原样交给目标程序(Windows 文件名禁用双引号,直接拼进去无需转义):
 *   cmd /s /c ""C:\a b\x.cmd" "C:\c d""
 */

// cmdScriptCommand 用 cmd.exe 执行一个批处理脚本文件(探测不到 PowerShell 时的兜底 shell)。
// 调用方不应再套 configureShellCommand —— 这里已带 CREATE_NO_WINDOW。
func cmdScriptCommand(script string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `cmd /s /c ""` + script + `""`,
		CreationFlags: createNoWindow,
	}
	return cmd
}

// cmdLauncherCommand 经 cmd.exe 执行 .cmd/.bat 启动器(PATH 里的 code.cmd 之类),
// 并把 target 作为唯一参数传给它;启动器是控制台程序,必须隐藏窗口。
// Args 只是给测试/日志看的形状,真正执行的命令行是 SysProcAttr.CmdLine。
func cmdLauncherCommand(exe, target string) *exec.Cmd {
	cmd := exec.Command("cmd.exe", "/s", "/c", exe, target)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `cmd /s /c ""` + exe + `" "` + target + `""`,
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	return cmd
}

// killProcessTree 强制终止 pid 的整棵进程树:
// taskkill /T 递归结束子进程,/F 强制结束;taskkill 自身的控制台窗口同样隐藏。
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	tk := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	hideWindow(tk)
	_ = tk.Run()
}

// hideWindow 让子进程不弹出控制台窗口(对其他平台见 proc_other.go)
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

/* ================= 进程树(Job Object) =================
 *
 * taskkill /T 是按「父进程 → 子进程」的链递归的:一旦中间层(cmd.exe)先退出,
 * 孙进程就被系统重新挂到别处,链断了再也杀不到。孙进程若是 GUI 程序
 * (如 build\app.exe),会继承 cmd.exe 的 stdout 管道并一直持有,导致 os/exec
 * 的 Wait 等不到 EOF —— 表现为「命令工具超时 60s 后仍卡几十分钟」。
 *
 * Job Object 是内核级容器:成员退出不会脱离容器,TerminateJobObject 一次
 * 就能收干净整棵树,不受父子链断裂影响。
 */

// processTree 追踪一棵由 exec.Cmd 启动的进程树。
// mu 保护 job 与 seen:Kill(超时/用户终止)、Close(正常收尾)与快照 goroutine 可能并发。
type processTree struct {
	mu   sync.Mutex
	pid  int
	job  windows.Handle
	seen map[uint32]uint64 // 运行期间出现过的后代(pid → 创建时间,用来识别 pid 复用)
	// started 命令启动时刻(FILETIME):兜底判定只接受「此后的」新进程,
	// 否则 pid 复用会把早就在跑的老进程当成我们的残留。
	started uint64
	stop    chan struct{}
	once    sync.Once
}

// processTreeScanInterval 后代快照的采样间隔。
// 间隔太长会漏掉「中间层退得比采样快」的孙进程;每次快照是一次 toolhelp 全表
// 遍历(几百进程量级 1~3ms),600ms 一次的开销可以忽略。
const processTreeScanInterval = 600 * time.Millisecond

// stillActive 即 STILL_ACTIVE(GetExitCodeProcess 对未退出进程返回的值)
const stillActive = 259

// newProcessTree 把刚 Start 的子进程纳入 Job,并开始记录它的后代。
// Job 建不起来、或后代根本不在 Job 里时,一切依赖后代快照(见 watch)。
func newProcessTree(cmd *exec.Cmd) *processTree {
	t := &processTree{}
	if cmd == nil || cmd.Process == nil {
		return t
	}
	t.pid = cmd.Process.Pid
	t.job = createJobFor(uint32(t.pid))
	t.seen = make(map[uint32]uint64, 16)
	t.started = filetimeNow()
	t.stop = make(chan struct{})
	safeGo("进程树后代快照", t.watch)
	return t
}

// createJobFor 建一个「句柄关闭即杀掉全部成员」的 Job 并把 pid 纳入;
// 任一步失败返回 0,调用方退化为 taskkill + 后代快照。
func createJobFor(pid uint32) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	// 句柄关闭即杀掉全部成员:应用崩溃/退出时也不留孤儿进程
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

// watch 周期性记录后代 pid。
//
// 为什么非要自己记:本机(Store 版 PowerShell 7)实测 pwsh 拉起的 native 子进程
// **不落在**这个 Job 里 —— Job 内 active 恒为 1(pwsh 自己),cmd.exe / ping.exe
// 都不在成员表里。于是超时强杀唯一能依赖的只有「pid → 父 pid」的链,而链在中间层
// 退出后就断了(孙进程的 ppid 指向已退出的父进程,再连不回 shell)。
// 命令运行期间反复抓后代,就能在链断掉之前把它们的 pid 留下来。
func (t *processTree) watch() {
	ticker := time.NewTicker(processTreeScanInterval)
	defer ticker.Stop()
	t.recordDescendants()
	for {
		select {
		case <-t.stop:
			return
		case <-ticker.C:
			t.recordDescendants()
		}
	}
}

// recordDescendants 把当前的后代 pid 记进 seen(带创建时间,防 pid 复用误杀)。
//
// 两条路都走,因为它们各自漏一半:
//   - 活链:从 shell 出发按「pid → 父 pid」找后代。中间层还活着时最准;
//   - 死父补链 + 创建时间兜底:msedge launcher 这类中间层存活可能不到一个采样周期,
//     它退出后真浏览器的 ppid 永久指向一个死 pid,活链从此走不到它。于是①把已记录
//     的后代 pid 也当 BFS 起点(父 pid 作键的子进程条目仍在快照里)②再把「父进程
//     已不存在、且创建时间晚于命令启动」的进程也算进来。少了这条,2026-11-29 那种
//     「一晚上累积 9 个 swiftshader Edge」的残留对模型仍然是隐形的。
func (t *processTree) recordDescendants() {
	parents := processParents()
	t.mu.Lock()
	roots := make([]uint32, 0, len(t.seen)+1)
	roots = append(roots, uint32(t.pid))
	for pid := range t.seen {
		roots = append(roots, pid)
	}
	started := t.started
	t.mu.Unlock()

	desc := descendantPIDsFrom(roots, parents)
	desc = append(desc, orphanPIDs(parents, started)...)
	if len(desc) == 0 {
		return
	}
	found := make(map[uint32]uint64, len(desc))
	for _, pid := range desc {
		if created, ok := liveProcessCreation(pid); ok && created >= started {
			found[pid] = created
		}
	}
	if len(found) == 0 {
		return
	}
	t.mu.Lock()
	for pid, created := range found {
		if t.seen != nil {
			t.seen[pid] = created
		}
	}
	t.mu.Unlock()
}

// filetimeNow 返回当前时刻的 FILETIME(与进程创建时间同一口径,可直接比较)。
func filetimeNow() uint64 {
	ft := windows.NsecToFiletime(time.Now().UnixNano())
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// orphanPIDs 返回「父进程已经不在进程表里、但自己是在命令启动之后才创建」的进程。
// 用于兜住「短命中间层一次都没被采样到」的情形(见 recordDescendants 的说明)。
// 创建时间下界把误报限制在「命令运行期间新出现的孤儿」,不会把用户早先开的程序算进来。
func orphanPIDs(parents map[uint32]uint32, started uint64) []uint32 {
	var out []uint32
	for pid, ppid := range parents {
		if ppid == 0 || ppid == pid {
			continue
		}
		if _, alive := parents[ppid]; alive {
			continue // 父还在,交给活链处理
		}
		if created, ok := liveProcessCreation(pid); ok && created >= started {
			out = append(out, pid)
		}
	}
	return out
}

// liveProcessCreation 取仍存活进程的创建时间(FILETIME,只用于比对);
// 已退出或无权访问时返回 false。
func liveProcessCreation(pid uint32) (uint64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != stillActive {
		return 0, false
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	return uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), true
}

// Kill 强制终止整棵进程树:先 TerminateJobObject(内核级,不受父子链断裂影响),
// 再用 taskkill /T 兜底(Job 未建立时这是唯一手段)。
//
// 还要额外补一刀:实测 Store 版 PowerShell 7(app execution alias 启动)拉起的
// native 子进程**不会**落在同一个 Job 里(Job 内 active=1 只有 shell 自己),
// 只做 TerminateJobObject + taskkill 会留下 node/powershell 之类的孙进程继续
// 跑、继续占着输出管道与工作目录。因此杀之前先把「pid → 父 pid」快照下来——
// shell 一死父链就断了,那时再枚举已经无从递归。
func (t *processTree) Kill() {
	if t == nil {
		return
	}
	// 先刷新一次后代,再把运行期间记下的后代一起收干净:
	// 中间层(shell / node)已经退出的话,此刻再遍历父链已经追不到孙进程了。
	t.recordDescendants()
	t.mu.Lock()
	job := t.job
	seen := make(map[uint32]uint64, len(t.seen))
	for pid, created := range t.seen {
		seen[pid] = created
	}
	t.mu.Unlock()
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	killProcessTree(t.pid)
	for pid, created := range seen {
		// 创建时间一致才杀:进程早退后 pid 可能已被系统复用给无关进程
		if now, ok := liveProcessCreation(pid); ok && now == created {
			terminatePID(pid)
		}
	}
}

// processParents 快照当前全部进程的 pid→父 pid 映射。
func processParents() map[uint32]uint32 {
	parents := make(map[uint32]uint32, 512)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return parents
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return parents
	}
	for {
		parents[entry.ProcessID] = entry.ParentProcessID
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return parents
}

// descendantPIDsFrom 返回「以 roots 为起点」走到的后代 pid(不含 roots 自身)。
// roots 里可以包含**已经退出**的 pid:子进程条目仍以「父 pid」为键存在于快照里,
// 所以中间层(msedge launcher 之类)退出后,它的子进程还能被找回来。
func descendantPIDsFrom(roots []uint32, parents map[uint32]uint32) []uint32 {
	children := make(map[uint32][]uint32, len(parents))
	for pid, ppid := range parents {
		children[ppid] = append(children[ppid], pid)
	}
	var out []uint32
	seen := make(map[uint32]bool, len(roots)*2)
	queue := make([]uint32, 0, len(roots))
	for _, r := range roots {
		if seen[r] {
			continue
		}
		seen[r] = true
		queue = append(queue, r)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, pid := range children[cur] {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			out = append(out, pid)
			queue = append(queue, pid)
		}
	}
	return out
}

// terminatePID 强杀单个进程;已退出或无权限时静默忽略。
func terminatePID(pid uint32) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
}

/* ================= 命令结束后的残留成员 =================
 *
 * Close 在正常结束时刻意放行残留成员(命令里 start 出来的 GUI 程序是正常产物),
 * 但同一个口子也会放走脚本遗留下来的 headless 浏览器 / 长驻 node:它们继续吃
 * CPU 与内存,而模型完全不知道它们还活着,于是每轮验证再开一个新的。
 * 2026-11-29 整机卡死就是这么来的 —— 一晚上累积了 9 个 swiftshader Edge,
 * 全部活到强制关机。这里把「还剩谁在跑」交回给调用方拼进结果。
 */

// jobBasicAccounting 对应 JOBOBJECT_BASIC_ACCOUNTING_INFORMATION。
// x/sys 只导出了 class 常量,没导出结构体,按 wdm.h 的字段顺序自己声明。
type jobBasicAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// processNames 快照当前全部进程的 pid→映像名,只用于给人看的提示文案。
func processNames() map[uint32]string {
	names := make(map[uint32]string, 512)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return names
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return names
	}
	for {
		names[entry.ProcessID] = windows.UTF16ToString(entry.ExeFile[:])
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return names
}

// Residue 描述「命令已结束,但仍有 N 个后代进程在跑」;没有残留时返回空串。
//
// 判据有两个,取大的那个:
//   - Job 的 ActiveProcesses(只统计真正在 Job 内的成员);
//   - 运行期间记录下来的后代 pid(watch 的功劳)——本机用 pwsh 时前者恒为 0,
//     残留的浏览器/node 全在这份记录里。
//
// 两者都要按创建时间复核存活,免得把已退出或被复用的 pid 报出来。
func (t *processTree) Residue(limit int) string {
	if t == nil {
		return ""
	}
	t.recordDescendants()
	t.mu.Lock()
	job := t.job
	candidates := make(map[uint32]uint64, len(t.seen))
	for pid, created := range t.seen {
		candidates[pid] = created
	}
	t.mu.Unlock()
	active := 0
	if job != 0 {
		var acc jobBasicAccounting
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&acc)), uint32(unsafe.Sizeof(acc)), nil); err == nil {
			active = int(acc.ActiveProcesses)
		}
	}
	var alive []uint32
	for pid, created := range candidates {
		if now, ok := liveProcessCreation(pid); ok && now == created {
			alive = append(alive, pid)
		}
	}
	sort.Slice(alive, func(i, j int) bool { return alive[i] < alive[j] })
	total := active
	if len(alive) > total {
		total = len(alive)
	}
	if total <= 0 {
		return ""
	}
	if limit <= 0 {
		limit = 5
	}
	names := processNames()
	var labels []string
	for _, pid := range alive {
		name := names[pid]
		if name == "" {
			name = "未知进程"
		}
		labels = append(labels, fmt.Sprintf("%s(%d)", name, pid))
		if len(labels) >= limit {
			break
		}
	}
	head := fmt.Sprintf("\n(提示:命令已结束,但仍有 %d 个子进程在运行", total)
	if len(labels) > 0 {
		head += ":" + strings.Join(labels, "、")
		if total > len(labels) {
			head += " 等"
		}
	}
	return head + "。它们会继续占 CPU/内存,如非有意启动请结束它们(taskkill /F /T /PID <pid>))"
}

// Close 释放 Job 句柄。命令正常结束时清掉 KILL_ON_JOB_CLOSE,保留旧行为
// (命令里 start 出来的 GUI 程序照旧存活);只有异常路径才会先 Kill 再 Close。
func (t *processTree) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		if t.stop != nil {
			close(t.stop)
		}
	})
	t.mu.Lock()
	job := t.job
	t.job = 0
	if job != 0 {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		_ = windows.CloseHandle(job)
	}
	t.mu.Unlock()
}
