package webdoc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestBrowserSingleInstance 并发抓取时同一时刻只跑一个无头浏览器实例。
func TestBrowserSingleInstance(t *testing.T) {
	if _, err := browserBinary(); err != nil {
		t.Skipf("本机无可用浏览器,跳过: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(jsPage("单实例测试")))
	}))
	defer srv.Close()

	browserPeak.Store(0)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			if _, err := Fetch(ctx, Options{URL: srv.URL, Mode: ModeBrowser, Timeout: 120 * time.Second}); err != nil {
				t.Errorf("并发抓取失败: %v", err)
			}
		}()
	}
	wg.Wait()

	if peak := browserPeak.Load(); peak > 1 {
		t.Fatalf("并发时同时运行了 %d 个无头浏览器实例,应互斥为 1", peak)
	}
	if n := browserInUse.Load(); n != 0 {
		t.Fatalf("名额未归还: 仍占用 %d", n)
	}
}
