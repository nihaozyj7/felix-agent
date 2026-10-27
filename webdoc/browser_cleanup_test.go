//go:build windows

package webdoc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// tempProfiles 列出 %TEMP% 下无头浏览器遗留的配置目录。
func tempProfiles(t *testing.T) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		t.Fatalf("读取临时目录失败: %v", err)
	}
	out := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "bee-webdoc-") {
			out[e.Name()] = true
		}
	}
	return out
}

// orphanBrowserProcs 返回命令行里带 bee-webdoc 的 Edge 进程(即本包起的无头实例)。
func orphanBrowserProcs(t *testing.T) []string {
	t.Helper()
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		`Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Select-Object -ExpandProperty CommandLine`).Output()
	if err != nil {
		t.Fatalf("查询进程失败: %v", err)
	}
	var hits []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "bee-webdoc-") {
			hits = append(hits, strings.TrimSpace(line))
		}
	}
	return hits
}

// assertClean 断言这次抓取没有留下配置目录与无头进程。
func assertClean(t *testing.T, before map[string]bool) {
	t.Helper()
	// 给系统一点时间回收(优雅退出是异步的)
	deadline := time.Now().Add(3 * time.Second)
	for {
		leftovers := 0
		for name := range tempProfiles(t) {
			if !before[name] {
				leftovers++
			}
		}
		procs := orphanBrowserProcs(t)
		if leftovers == 0 && len(procs) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("收尾不干净: 新增残留目录 %d 个,残留进程 %d 个", leftovers, len(procs))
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

	}))
	defer srv.Close()

	before := tempProfiles(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 90 * time.Second}); err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	assertClean(t, before)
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

	before := tempProfiles(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 4 * time.Second})
	assertClean(t, before)
}
