//go:build windows

package webdoc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

/* 收尾测试只断言「本次实例」的残留。
 *
 * 早期版本按 bee-webdoc- 前缀扫描 %TEMP% 目录与 msedge 进程来统计残留,这在
 * `go test ./...` 下必然 flaky:go 会并行跑各个包的测试进程,根包的 screenshot
 * 测试(以及本机正在运行的 felix 实例)用的是同一个前缀,它们的活跃实例会被算成
 * 本次测试的「残留进程 / 残留目录」。
 * 现在通过 testProfileHook 拿到本次抓取真正用到的 profile 目录,只核对这几个目录
 * 是否被删掉、有没有命令行还引用它们的进程存活。
 */

// trackProfiles 记录本次测试创建的全部 profile 目录(绝对路径)。
func trackProfiles(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var dirs []string
	testProfileHook = func(dir string) {
		mu.Lock()
		defer mu.Unlock()
		dirs = append(dirs, dir)
	}
	t.Cleanup(func() { testProfileHook = nil })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, len(dirs))
		copy(out, dirs)
		return out
	}
}

// browserCmdlines 返回本机全部 msedge 进程的命令行。
func browserCmdlines(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Select-Object -ExpandProperty CommandLine`).Output()
	if err != nil {
		t.Fatalf("查询进程失败: %v", err)
	}
	var lines []string
	for _, line := range strings.Split(string(out), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			lines = append(lines, s)
		}
	}
	return lines
}

// assertClean 断言本次测试用过的 profile 目录都已删除、且没有进程还引用它们。
func assertClean(t *testing.T, dirs []string) {
	t.Helper()
	if len(dirs) == 0 {
		t.Fatal("没有捕获到任何 profile 目录(测试钩子未生效)")
	}
	/* 给系统一点时间回收(优雅退出是异步的)。
	 * 窗口给到 15s:单跑本包时 Edge 约 1~3s 退完,但 `go test ./...` 下各包并行、
	 * 机器负载高时曾观察到 3s 窗口不够而报「残留进程 1 个」的 flaky。放宽上限
	 * 只在失败路径上多等,通过路径仍然一发现干净就返回,不拖慢正常跑。 */
	deadline := time.Now().Add(15 * time.Second)
	for {
		var liveDirs, liveProcs []string
		for _, dir := range dirs {
			if _, err := os.Stat(dir); err == nil {
				liveDirs = append(liveDirs, dir)
			}
		}
		for _, line := range browserCmdlines(t) {
			for _, dir := range dirs {
				// 命令行里出现本次目录名(Edge 把它当 --user-data-dir 传入)
				if strings.Contains(line, filepath.Base(dir)) {
					liveProcs = append(liveProcs, line)
					break
				}
			}
		}
		if len(liveDirs) == 0 && len(liveProcs) == 0 {
			return
		}
		if time.Now().After(deadline) {
			// 失败时把命令行带出来,便于判断是「退得慢」还是「真的没杀干净」
			t.Fatalf("收尾不干净: 残留目录 %v,残留进程 %d 个:\n%s",
				liveDirs, len(liveProcs), strings.Join(liveProcs, "\n"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestBrowserCleanupAfterSuccess 正常抓取结束后不留进程与目录。
func TestBrowserCleanupAfterSuccess(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body><p>done</p></body></html>"))
	}))
	defer srv.Close()

	profiles := trackProfiles(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 90 * time.Second}); err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	assertClean(t, profiles())
}

// TestBrowserCleanupOnCancel 抓取被取消(用户停止/超时)时同样清理干净。
func TestBrowserCleanupOnCancel(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 页面永不完成,等客户端断开
		select {
		case <-r.Context().Done():
		case <-time.After(60 * time.Second):
		}
	}))
	defer srv.Close()

	profiles := trackProfiles(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 4 * time.Second})
	assertClean(t, profiles())
}
