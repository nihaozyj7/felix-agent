//go:build windows

package webdoc

import (
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createNoWindow Windows 的 CREATE_NO_WINDOW 标志。
// 注意:不要用 HideWindow(SW_HIDE),该隐藏状态会被 GUI 子进程继承导致窗口不可见。
const createNoWindow = 0x08000000

// browserJob 兜底容器:一个带 KILL_ON_JOB_CLOSE 的 Job Object。
//
// 句柄随本进程存活且从不主动关闭:无论 felix 正常退出、崩溃,还是被任务管理器
// 强制结束(此时 Go 的 defer 不会执行),系统都会在句柄随进程销毁时连带结束
// job 内的全部进程,无头浏览器不会变成孤儿进程常驻。
var (
	browserJobOnce sync.Once
	browserJobH    windows.Handle
	browserJobErr  error
)

// ensureBrowserJob 懒创建 job(失败只记录,不影响抓取)。
func ensureBrowserJob() (windows.Handle, error) {
	browserJobOnce.Do(func() {
		h, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			browserJobErr = fmt.Errorf("创建任务容器失败: %w", err)
			return
		}
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			_ = windows.CloseHandle(h)
			browserJobErr = fmt.Errorf("配置任务容器失败: %w", err)
			return
		}
		browserJobH = h // 句柄故意不关闭
	})
	return browserJobH, browserJobErr
}

// hideConsole 给控制台子进程设置 CREATE_NO_WINDOW,避免闪出黑窗。
// 同上:只加 CREATE_NO_WINDOW,不设 HideWindow。
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// configureBrowserCmd 给浏览器进程设置无控制台窗口。
func configureBrowserCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// startBrowserCmd 启动浏览器进程并纳入 job 兜底。
func startBrowserCmd(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	if h, err := ensureBrowserJob(); err == nil && h != 0 && cmd.Process != nil {
		assignToJob(h, cmd.Process.Pid)
	}
	return nil
}

// assignToJob 把进程加入 job(失败静默:普通结束路径仍有 taskkill 兜底)。
func assignToJob(job windows.Handle, pid int) {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(h) }()
	_ = windows.AssignProcessToJobObject(job, h)
}

// killBrowserCmd 结束浏览器及其整棵进程树(渲染进程是子进程)。
// 必须走 runHiddenOK:taskkill 是控制台程序,裸 exec.Command 会让桌面壳闪一下黑窗。
func killBrowserCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	if err := runHiddenOK("taskkill", "/T", "/F", "/PID", pid); err != nil {
		_ = cmd.Process.Kill()
	}
}

// processAlive 报告 pid 对应的进程是否仍存活(供残留清扫判断 profile 目录属主)。
func processAlive(pid int) bool {
	const processQueryLimitedInformation = 0x1000
	h, err := windows.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259 // STILL_ACTIVE
	return code == stillActive
}
