//go:build windows

package webdoc

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// leftoverProfileNamePattern 从浏览器命令行里抠出 profile 目录名(--user-data-dir=...)。
var leftoverProfileNamePattern = regexp.MustCompile(regexp.QuoteMeta(leftoverProfilePrefix) + `[^\s"']+`)

// sweepOrphanProcs 结束命令行里带 bee-webdoc 前缀的 Edge/Chrome 进程(即本包起的
// 无头实例)。用 CIM 查命令行:Win32_Process.CommandLine 只有管理员对部分进程才
// 可见,取不到就跳过,不影响目录清理。
//
// 是否误伤活跃实例:不看进程创建时间(长抓取的进程会早早超过任何宽限窗口),
// 而是从命令行抠出 profile 目录名,读该目录的属主 pid——属主仍存活说明是正在
// 使用的实例,跳过。
func sweepOrphanProcs() int {
	script := `Get-CimInstance Win32_Process -Filter "Name='msedge.exe' or Name='chrome.exe' or Name='chromium.exe'" |
  Where-Object { $_.CommandLine -like '*` + leftoverProfilePrefix + `*' } |
  ForEach-Object { "$($_.ProcessId)|$($_.CommandLine)" }`
	out, err := runHidden("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	if err != nil {
		return 0
	}
	killed := 0
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidText, cmdline, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(pidText))
		if err != nil || pid <= 0 {
			continue
		}
		// 命令行里锁定 profile 目录:属主存活则说明这个浏览器仍被活跃实例使用
		name := leftoverProfileNamePattern.FindString(cmdline)
		if name == "" {
			continue // 判断不了归属,保守跳过
		}
		dir := filepath.Join(os.TempDir(), name)
		if ownerAlive(dir) {
			continue
		}
		// 整棵树一起结束(渲染进程是子进程)
		if err := runHiddenOK("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)); err == nil {
			killed++
		}
	}
	return killed
}
