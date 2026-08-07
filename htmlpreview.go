package main

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
)

/* ================= HTML 附件预览:本机静态服务 =================
 *
 * HTML 附件若用 srcDoc(内容)预览,其相对引用的 css/js 无法加载
 * (about:srcdoc 没有文件基址)。这里启动一个仅监听 127.0.0.1 的
 * 静态文件服务,托管当前附件所在目录,预览时 iframe 直接加载
 * http://127.0.0.1:<port>/<文件名>,相对资源正常生效。
 * 服务单例常驻,目录随预览请求切换;只服务用户工作区内的文件。
 */

var (
	previewMu  sync.Mutex
	previewSrv *http.Server
	previewDir string
	previewPort int
)

// ensurePreviewServer 幂等启动本机预览服务(随机端口,后台常驻)
func ensurePreviewServer() {
	previewMu.Lock()
	defer previewMu.Unlock()
	if previewSrv != nil {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		previewMu.Lock()
		dir := previewDir
		previewMu.Unlock()
		if dir == "" {
			http.NotFound(w, r)
			return
		}
		http.FileServer(http.Dir(dir)).ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	previewPort = ln.Addr().(*net.TCPAddr).Port
	previewSrv = &http.Server{Handler: mux}
	go func() { _ = previewSrv.Serve(ln) }()
}

// ServeHtmlPreview 返回附件 HTML 的本地预览 URL(仅限当前对话工作区内文件)。
// 前端 iframe 用该 URL 加载,相对 css/js 资源可正常生效。
func (a *App) ServeHtmlPreview(convId, path string) string {
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return ""
	}
	src, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if !pathInWorkspace(ws, src) {
		return "" // 拒绝工作区外文件
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return ""
	}

	ensurePreviewServer()

	previewMu.Lock()
	previewDir = filepath.Dir(src)
	port := previewPort
	previewMu.Unlock()
	if port == 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/%s", port, url.PathEscape(filepath.Base(src)))
}
