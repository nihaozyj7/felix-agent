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
// 只统计「相对测试开始新增」的残留:测试机可能同时有别的 felix 实例在抓取。
func assertClean(t *testing.T, before map[string]bool, beforeProcs map[string]bool) {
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
		procs := 0
		for _, cmdline := range orphanBrowserProcs(t) {
			if !beforeProcs[cmdline] {
				procs++
			}
		}
		if leftovers == 0 && procs == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("收尾不干净: 新增残留目录 %d 个,新增残留进程 %d 个", leftovers, procs)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// procSnapshot 记录测试开始时的无头浏览器进程(按命令行),便于只统计新增残留。
func procSnapshot(t *testing.T) map[string]bool {
	t.Helper()
	out := make(map[string]bool)
	for _, cmdline := range orphanBrowserProcs(t) {
		out[cmdline] = true
	}
	return out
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
	beforeProcs := procSnapshot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 90 * time.Second}); err != nil {
		t.Fatalf("抓取失败: %v", err)
	}
	assertClean(t, before, beforeProcs)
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
	beforeProcs := procSnapshot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 4 * time.Second})
	assertClean(t, before, beforeProcs)
}
