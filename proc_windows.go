//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"sync"
	"syscall"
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
// mu 保护 job:Wait goroutine 收尾(Close)与超时/用户 kill(Kill)可能并发。
type processTree struct {
	mu  sync.Mutex
	pid int
	job windows.Handle
}

// newProcessTree 把刚 Start 的子进程纳入 Job;任一步失败都退化为 taskkill 兜底。
func newProcessTree(cmd *exec.Cmd) *processTree {
	t := &processTree{}
	if cmd == nil || cmd.Process == nil {
		return t
	}
	t.pid = cmd.Process.Pid

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return t
	}
	// 句柄关闭即杀掉全部成员:应用崩溃/退出时也不留孤儿进程
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return t
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(t.pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return t
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		_ = windows.CloseHandle(job)
		return t
	}
	t.job = job
	return t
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
	descendants := descendantPIDs(uint32(t.pid), processParents())
	t.mu.Lock()
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
	}
	t.mu.Unlock()
	killProcessTree(t.pid)
	for _, pid := range descendants {
		terminatePID(pid)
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

// descendantPIDs 返回 root 的全部后代 pid(广度优先,基于 processParents 的快照)。
func descendantPIDs(root uint32, parents map[uint32]uint32) []uint32 {
	var out []uint32
	seen := map[uint32]bool{root: true}
	queue := []uint32{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for pid, ppid := range parents {
			if ppid == cur && !seen[pid] {
				seen[pid] = true
				out = append(out, pid)
				queue = append(queue, pid)
			}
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

// Close 释放 Job 句柄。命令正常结束时清掉 KILL_ON_JOB_CLOSE,保留旧行为
// (命令里 start 出来的 GUI 程序照旧存活);只有异常路径才会先 Kill 再 Close。
func (t *processTree) Close() {
	if t == nil {
		return
	}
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
