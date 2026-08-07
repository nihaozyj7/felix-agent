
package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestServeHtmlPreviewServer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>ok</h1><script src=\"app.js\"></script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 直接操作预览服务全局状态(模拟 ServeHtmlPreview 的设置)
	previewMu.Lock()
	previewDir = dir
	previewMu.Unlock()
	ensurePreviewServer()
	previewMu.Lock()
	port := previewPort
	previewMu.Unlock()
	if port == 0 {
		t.Fatal("preview server not started")
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/index.html", port))
	if err != nil {
		t.Fatalf("GET index.html: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(body, []byte("ok")) {
		t.Fatalf("index.html body mismatch: %s", body)
	}
	resp2, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/app.js", port))
	if err != nil {
		t.Fatalf("GET app.js: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !bytes.Contains(body2, []byte("console.log")) {
		t.Fatalf("app.js body mismatch: %s", body2)
	}
	previewMu.Lock()
	previewSrv.Close()
	previewSrv = nil
	previewPort = 0
	previewDir = ""
	previewMu.Unlock()
}
