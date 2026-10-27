//go:build windows

package webdoc

import (
	"os/exec"
	"strconv"
	"strings"
)

// sweepOrphanProcs 结束命令行里带 bee-webdoc 前缀的 Edge/Chrome 进程(即本包起的
// 无头实例)。用 CIM 查命令行:Win32_Process.CommandLine 只有管理员对部分进程才
// 可见,取不到就跳过,不影响目录清理。
func sweepOrphanProcs() int {
	// 只处理启动超过 leftoverGrace 的进程,避免误伤另一个正在抓取的实例。
	script := `$cut = (Get-Date).AddSeconds(-` + strconv.Itoa(int(leftoverGrace.Seconds())) + `)
Get-CimInstance Win32_Process -Filter "Name='msedge.exe' or Name='chrome.exe' or Name='chromium.exe'" |
  Where-Object { $_.CommandLine -like '*` + leftoverProfilePrefix + `*' -and $_.CreationDate -ne $null -and $_.CreationDate -lt $cut } |
  ForEach-Object { $_.ProcessId }`
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return 0
	}
	killed := 0
	for _, line := range strings.Split(string(out), "\n") {
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || pid <= 0 {
			continue
		}
		// 整棵树一起结束(渲染进程是子进程)
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run(); err == nil {
			killed++
		}
	}
	return killed
}
