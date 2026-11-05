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

// configureShellCommand 给 run_command 启动的 cmd.exe 设置 CREATE_NO_WINDOW:
// 只隐藏它自己的控制台,**不设** HideWindow —— 命令里可能拉起 GUI 程序
// (如 start notepad.exe / start 某个 exe),SW_HIDE 会被那个直接子进程继承,
// 于是程序起来了但窗口不可见(与 openers.go「打开工作区点了没反应」同源)。
func configureShellCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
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
 * 的 Wait 等不到 EOF —— 表现为「run_command 超时 60s 后仍卡几十分钟」。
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
func (t *processTree) Kill() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.job != 0 {
		_ = windows.TerminateJobObject(t.job, 1)
	}
	t.mu.Unlock()
	killProcessTree(t.pid)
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
