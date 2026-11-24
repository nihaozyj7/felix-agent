package webdoc

/* 本文件 = 无头浏览器渲染层。
 *
 * 用本机已安装的 Edge / Chrome 起一个 headless 实例,通过 CDP(DevTools 协议)
 * 导航到目标页,等 JS 执行、DOM 稳定后取回 outerHTML。这样做能拿到 SPA 渲染
 * 结果,也比纯 HTTP 请求更接近真实浏览器(真实 TLS 指纹 + 完整 JS 环境)。
 *
 * 不引入 chromedp / rod 等重型依赖,只用 gorilla/websocket 手写最小 CDP 客户端:
 *   call(method, params) → 发 {"id":n,...},由读循环把响应回填到对应 channel。
 */

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// 渲染等待参数:页面 readyState 与 DOM 稳定窗口
const (
	// browserStartTimeout 等待浏览器打开调试端口的超时。
	browserStartTimeout = 20 * time.Second
	// browserLoadTimeout 等待页面 readyState=complete 的超时。
	browserLoadTimeout = 12 * time.Second
	// browserStableWindow 页面文本长度保持不变的判定窗口(让 SPA 渲染完)。
	browserStableWindow = 2500 * time.Millisecond
	// browserStableTicks 文本长度连续多少次不变视为渲染完成。
	browserStableTicks = 3
)

// browserPathCache 浏览器可执行文件探测结果缓存。
var (
	browserPathOnce sync.Once
	browserPathVal  string
	browserPathErr  error
)

// browserBinary 返回可用的 Chromium 系浏览器路径(带缓存)。
// 可用环境变量 BEE_WEB_BROWSER 显式指定。
func browserBinary() (string, error) {
	browserPathOnce.Do(func() {
		if custom := strings.TrimSpace(os.Getenv("BEE_WEB_BROWSER")); custom != "" {
			if _, err := os.Stat(custom); err == nil {
				browserPathVal = custom
				return
			}
		}
		for _, cand := range browserCandidates() {
			if strings.ContainsAny(cand, `/\`) {
				if _, err := os.Stat(cand); err == nil {
					browserPathVal = cand
					return
				}
				continue
			}
			if p, err := exec.LookPath(cand); err == nil {
				browserPathVal = p
				return
			}
		}
		browserPathErr = errors.New("未找到可用的 Edge/Chrome(可用环境变量 BEE_WEB_BROWSER 指定浏览器路径)")
	})
	return browserPathVal, browserPathErr
}

// browserCandidates 候选浏览器:Windows 走安装目录,其他平台走 PATH 命令名。
func browserCandidates() []string {
	if runtime.GOOS == "windows" {
		var dirs []string
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			if v := os.Getenv(env); v != "" {
				dirs = append(dirs, v)
			}
		}
		rel := []string{
			filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join("Chromium", "Application", "chrome.exe"),
		}
		out := make([]string, 0, len(dirs)*len(rel))
		for _, d := range dirs {
			for _, r := range rel {
				out = append(out, filepath.Join(d, r))
			}
		}
		return out
	}
	return []string{"microsoft-edge", "microsoft-edge-stable", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"}
}

// testProfileHook 测试钩子:每个 profile 目录创建后回调一次。
// 清理测试靠它精确定位「本次实例」的目录,不再扫描 %TEMP% 全体前缀目录与全体
// 无头 Edge 进程 —— 同一台机器上并发的其它测试进程(如根包的 screenshot 测试)
// 用的是同一个 bee-webdoc- 前缀,按前缀全局统计会把别人的活实例误判成自己的残留。
var testProfileHook func(string)

// withPage 启动浏览器 → 连接一个 page target → 执行 fn → 收尾(关浏览器、删配置目录)。//
// 抓取正文(renderPage)与截图(Screenshot)共用这套启停流程:两者的差别只在
// 「连上之后干什么」,因此启动/清理逻辑必须只有一份,否则两处收尾容易漏步骤。
func withPage(ctx context.Context, bin string, fn func(conn *cdpConn) error) error {
	profileDir, err := os.MkdirTemp("", "bee-webdoc-")
	if err != nil {
		return fmt.Errorf("创建临时浏览器配置目录失败: %w", err)
	}
	// 属主标记:启动清扫据此判断该目录是否仍被活跃实例使用(见 owner.go)
	writeOwnerFile(profileDir)
	if testProfileHook != nil {
		testProfileHook(profileDir)
	}

	cmd := exec.Command(bin, browserArgs(profileDir)...)
	configureBrowserCmd(cmd)
	if err := startBrowserCmd(cmd); err != nil {
		_ = os.RemoveAll(profileDir)
		return fmt.Errorf("启动浏览器失败: %w", err)
	}
	exit := newBrowserExit(cmd)

	// 收尾:优雅关闭 → 强杀兜底 → 确认退出 → 删配置目录。
	// 注意 port 由闭包捕获,取的是最终值(启动失败时为 0)。
	port := 0
	defer func() {
		stopBrowser(cmd, exit, port)
		discardProfileDir(profileDir)
	}()

	port, err = waitDevToolsPort(ctx, profileDir)
	if err != nil {
		return err
	}
	wsURL, err := newPageTarget(ctx, port)
	if err != nil {
		return err
	}
	conn, err := dialCDP(ctx, wsURL)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.call(ctx, "Page.enable", nil); err != nil {
		return err
	}
	return fn(conn)
}

// renderPage 启动浏览器 → 导航 → 等 DOM 稳定 → 返回 (outerHTML, 最终地址)。
func renderPage(ctx context.Context, bin, target string) (string, string, error) {
	var html, finalURL string
	err := withPage(ctx, bin, func(conn *cdpConn) error {
		if _, err := conn.call(ctx, "Page.navigate", map[string]any{"url": target}); err != nil {
			return err
		}
		// DOM 没稳定也尽量把现有内容取回来(部分站点会一直挂长连接)
		if err := waitPageReady(ctx, conn); err != nil {
			if h, u, eerr := evalPage(ctx, conn); eerr == nil && strings.TrimSpace(h) != "" {
				html, finalURL = h, u
				return nil
			}
			return err
		}
		var eerr error
		html, finalURL, eerr = evalPage(ctx, conn)
		return eerr
	})
	if err != nil {
		return "", "", err
	}
	return html, finalURL, nil
}

// browserArgs 组装启动参数(尽量贴近真实浏览器,降低反爬识别概率)。
//
// --window-size 只是兜底:headless 下它含浏览器外框、不等于 CSS 视口,精确视口由
// 截图前的 Emulation.setDeviceMetricsOverride 设定(见 screenshot.go)。
// --allow-file-access-from-files 让 file:// 页面能读到同目录的脚本与样式,
// 否则本地 dist/index.html 的 ES module 会被同源策略挡掉,截出未渲染的骨架。
func browserArgs(profileDir string) []string {
	vp := DefaultViewport
	return []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--disable-blink-features=AutomationControlled",
		"--hide-scrollbars",
		"--mute-audio",
		fmt.Sprintf("--window-size=%d,%d", vp.Width, vp.Height),
		"--allow-file-access-from-files",
		"--lang=zh-CN",
		"--user-agent=" + userAgent,
		"about:blank",
	}
}

// waitDevToolsPort 轮询 user-data-dir 下的 DevToolsActivePort 文件取调试端口。
func waitDevToolsPort(ctx context.Context, profileDir string) (int, error) {
	file := filepath.Join(profileDir, "DevToolsActivePort")
	deadline := time.Now().Add(browserStartTimeout)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(file); err == nil {
			line := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
			if port, perr := strconv.Atoi(strings.TrimSpace(line)); perr == nil && port > 0 {
				return port, nil
			}
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return 0, errors.New("浏览器调试端口未就绪(启动超时)")
}

// newPageTarget 新建一个标签页,返回其 CDP WebSocket 地址。
func newPageTarget(ctx context.Context, port int) (string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/new?about:blank", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接浏览器调试端口失败: %w", err)
	}
	defer resp.Body.Close()
	var info struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", fmt.Errorf("解析调试目标失败: %w", err)
	}
	if info.WebSocketDebuggerURL == "" {
		return "", errors.New("浏览器未返回调试目标地址")
	}
	return info.WebSocketDebuggerURL, nil
}

/* ---------------- 最小 CDP 客户端 ---------------- */

// cdpReply 一次 CDP 调用的结果。
type cdpReply struct {
	result json.RawMessage
	err    error
}

// cdpConn 极简 CDP 客户端:只支持「请求-响应」与事件通知。
type cdpConn struct {
	ws      *websocket.Conn
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan cdpReply
	events  chan string
	closed  chan struct{}
	closeMe sync.Once
	readErr error
}

// dialCDP 连接一个 page target 的调试地址。
func dialCDP(ctx context.Context, wsURL string) (*cdpConn, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, resp, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		// 握手失败时 resp 可能非 nil(拿到了非 101 的响应),必须关掉
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, fmt.Errorf("连接浏览器调试通道失败: %w", err)
	}
	c := &cdpConn{
		ws:      ws,
		pending: make(map[int64]chan cdpReply),
		events:  make(chan string, 64),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// readLoop 把响应回填到等待的 channel,事件投递到 events(满了丢弃)。
func (c *cdpConn) readLoop() {
	defer c.shutdown(errors.New("调试通道已关闭"))
	for {
		_, msg, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		var frame struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(msg, &frame); err != nil {
			continue
		}
		if frame.ID != 0 {
			c.mu.Lock()
			ch := c.pending[frame.ID]
			delete(c.pending, frame.ID)
			c.mu.Unlock()
			if ch == nil {
				continue
			}
			if frame.Error != nil {
				ch <- cdpReply{err: errors.New(frame.Error.Message)}
			} else {
				ch <- cdpReply{result: frame.Result}
			}
			continue
		}
		if frame.Method != "" {
			select {
			case c.events <- frame.Method:
			default: // 事件积压时丢弃,当前只关心页面加载事件
			}
		}
	}
}

// shutdown 关闭连接并唤醒所有等待者。
func (c *cdpConn) shutdown(err error) {
	c.closeMe.Do(func() {
		c.readErr = err
		close(c.closed)
		c.mu.Lock()
		for id, ch := range c.pending {
			ch <- cdpReply{err: err}
			delete(c.pending, id)
		}
		c.mu.Unlock()
		_ = c.ws.Close()
	})
}

// Close 关闭连接。
func (c *cdpConn) Close() { c.shutdown(errors.New("调试通道已关闭")) }

// call 执行一次 CDP 命令并等待结果。
func (c *cdpConn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	payload := map[string]any{"id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ch := make(chan cdpReply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.ws.WriteMessage(websocket.TextMessage, data); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errors.New("调试通道已关闭")
	case r := <-ch:
		return r.result, r.err
	}
}

/* ---------------- 页面就绪与取值 ---------------- */

// waitPageReady 等 readyState=complete,再等正文长度稳定(SPA 异步渲染)。
func waitPageReady(ctx context.Context, c *cdpConn) error {
	loadCtx, cancel := context.WithTimeout(ctx, browserLoadTimeout)
	defer cancel()
	deadline := time.Now().Add(browserLoadTimeout)
	for time.Now().Before(deadline) {
		state, err := evalString(loadCtx, c, "document.readyState")
		if err == nil && state == "complete" {
			break
		}
		select {
		case <-loadCtx.Done():
			return loadCtx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}

	// 先固定等 1s,给首屏脚本执行时间(否则 readyState 刚 complete 就判定稳定,拿到空壳)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(minDuration(browserStableWindow/2, time.Second)):
	}

	// 正文长度连续稳定若干次即认为渲染完成(最多等 browserStableWindow)
	stableDeadline := time.Now().Add(browserStableWindow)
	last := -1
	same := 0
	for time.Now().Before(stableDeadline) {
		text, err := evalString(ctx, c, "(() => { const b = document.body; return String(b ? b.innerText.length : 0); })()")
		if err != nil {
			break
		}
		n, _ := strconv.Atoi(strings.TrimSpace(text))
		if n == last && n > 0 {
			same++
			if same >= browserStableTicks {
				return nil
			}
		} else {
			same = 0
		}
		last = n
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil
}

// evalPage 取回渲染后的 outerHTML、标题与最终地址。
func evalPage(ctx context.Context, c *cdpConn) (string, string, error) {
	const expr = `(() => JSON.stringify({
		html: document.documentElement ? document.documentElement.outerHTML : "",
		title: document.title || "",
		url: location.href
	}))()`
	raw, err := evalString(ctx, c, expr)
	if err != nil {
		return "", "", err
	}
	var node struct {
		HTML  string `json:"html"`
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal([]byte(raw), &node); err != nil {
		return "", "", fmt.Errorf("解析页面内容失败: %w", err)
	}
	if node.URL == "" {
		node.URL = "about:blank"
	}
	return node.HTML, node.URL, nil
}

// evalString 执行 JS 表达式并把返回值转成字符串。
func evalString(ctx context.Context, c *cdpConn, expr string) (string, error) {
	raw, err := c.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.ExceptionDetails != nil {
		return "", fmt.Errorf("页面脚本异常: %s", out.ExceptionDetails.Text)
	}
	switch v := out.Result.Value.(type) {
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	case nil:
		return "", nil
	default:
		return fmt.Sprint(v), nil
	}
}
