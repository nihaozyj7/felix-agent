//go:build windows

package webdoc

import (
	"os/exec"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobProcessIDList JOBOBJECT_BASIC_PROCESS_ID_LIST 的简化版(只为查进程数)。
type jobProcessIDList struct {
	numberOfAssignedProcesses uint32
	numberOfProcessIdsInList  uint32
	processIdList             [64]uintptr
}

// jobProcessCount 查询 job 内当前进程数。
func jobProcessCount(t *testing.T, job windows.Handle) uint32 {
	t.Helper()
	var list jobProcessIDList
	if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil); err != nil {
		t.Fatalf("查询任务容器失败: %v", err)
	}
	return list.numberOfProcessIdsInList
}

// TestBrowserJobKillsOnHostExit 验证 startBrowserCmd 会把浏览器进程放进
// KILL_ON_JOB_CLOSE 容器(这是「宿主进程被强杀也不留孤儿」的根本保证)。
func TestBrowserJobKillsOnHostExit(t *testing.T) {
	job, err := ensureBrowserJob()
	if err != nil {
		t.Fatalf("创建任务容器失败: %v", err)
	}
	if job == 0 {
		t.Fatal("任务容器句柄为空")
	}
	before := jobProcessCount(t, job)

	// 用 ping 模拟一个长驻子进程(Windows 自带,60 次约 60 秒)
	cmd := exec.Command("cmd", "/c", "ping", "-n", "60", "127.0.0.1")
	configureBrowserCmd(cmd)
	if err := startBrowserCmd(cmd); err != nil {
		t.Fatalf("启动子进程失败: %v", err)
	}
	defer killBrowserCmd(cmd)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if jobProcessCount(t, job) > before {
			return // 成功入容器
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("子进程未进入任务容器(before=%d, after=%d)", before, jobProcessCount(t, job))
}
