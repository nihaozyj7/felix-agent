package main

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

/* ================= 本地图片 URL 通道 =================
 *
 * 气泡里的图片(用户附图缩略图、工具读过的图、大图预览、正文里写的本地图片路径)
 * 一律以 URL 显示,不走 data URI:
 *   - 页面源是 http://wails.localhost,<img src="C:\...\a.png"> 会被 WebView2 直接拒绝
 *     (Not allowed to load local resource),相对路径也没有可用的基准;
 *   - data URI 把 base64 塞进前端状态与渲染结果,体积膨胀 1/3 且毫无语义;
 *   - 把真实路径放进 URL 等于让页面(含 HTML 预览 iframe)能读任意本机文件。
 * 所以由宿主主动登记「哪些文件允许以什么规格显示」,换成一个随机 token 的 URL:
 *   /__felix/img/<token> → AssetServer 的自定义 Handler(见 main.go)现读现缩放回字节。
 * token 不可猜、只对宿主登记过的路径生效;登记 key 里混入 mtime/size,
 * 文件被改写会自动换 token,WebView 缓存不会拿到旧图。
 */

const (
	// localImagePrefix 本地图片 URL 的路径前缀(挂在 AssetServer 的兜底 Handler 上)。
	localImagePrefix = "/__felix/img/"
	// localImageMaxEntries 登记表上限:超出后按登记顺序淘汰最旧的条目(只丢 URL,不丢文件)。
	// 一屏带图消息也就几十张,4096 足够覆盖长对话里的反复滚动。
	localImageMaxEntries = 4096
	// localImageCacheControl 允许 WebView 缓存:token 随文件 mtime/size 变化,内容不会过期。
	localImageCacheControl = "private, max-age=86400, immutable"
)

// localImageEntry 一次登记:哪个文件、按什么规格出图。
type localImageEntry struct {
	key     string // 登记 key(path|maxSide|quality|mtime|size),淘汰时回删 byKey
	path    string
	maxSide int
	quality int
}

// localImageRegistry 进程级登记表:token ↔ 图片规格。
type localImageRegistry struct {
	mu      sync.Mutex
	byKey   map[string]string // 登记 key → token
	byToken map[string]localImageEntry
	order   []string // token 的登记顺序(先进先出淘汰)
}

func newLocalImageRegistry() *localImageRegistry {
	return &localImageRegistry{byKey: map[string]string{}, byToken: map[string]localImageEntry{}}
}

// localImages 进程级登记表:App 方法登记,main.go 的 AssetServer Handler 取字节。
var localImages = newLocalImageRegistry()

// newLocalImageToken 生成不可猜的 token(96 bit 随机,hex 24 字符)。
func newLocalImageToken() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 失败极罕见;退回时间戳没有意义(可猜),直接返回空串让调用方放弃登记
		return ""
	}
	return hex.EncodeToString(b[:])
}

// url 为一个图片路径登记显示规格并返回可直接放进 <img src> 的 URL(失败返回空串)。
// 同一文件同一规格只登记一次(命中时直接回既有 token,不重复解码);
// 新登记前先验证一次缩略图真能生成(魔数/体积/像素上限),失败就不给 URL,
// 让前端回落到文件名占位。
func (r *localImageRegistry) url(path string, maxSide, quality int) string {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return ""
	}
	key := path + "|" + strconv.Itoa(maxSide) + "|" + strconv.Itoa(quality) + "|" +
		strconv.FormatInt(info.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(info.Size(), 10)

	r.mu.Lock()
	if tok, ok := r.byKey[key]; ok {
		r.mu.Unlock()
		return localImagePrefix + tok
	}
	r.mu.Unlock()

	if _, _, err := thumbBytes(path, maxSide, quality); err != nil {
		return ""
	}
	tok := newLocalImageToken()
	if tok == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.byKey[key]; ok { // 并发登记同一个 key:保留先到的 token
		return localImagePrefix + existing
	}
	r.byKey[key] = tok
	r.byToken[tok] = localImageEntry{key: key, path: path, maxSide: maxSide, quality: quality}
	r.order = append(r.order, tok)
	for len(r.order) > localImageMaxEntries {
		old := r.order[0]
		r.order = r.order[1:]
		if e, ok := r.byToken[old]; ok {
			delete(r.byToken, old)
			delete(r.byKey, e.key)
		}
	}
	return localImagePrefix + tok
}

// lookup 按 token 取登记条目。
func (r *localImageRegistry) lookup(token string) (localImageEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byToken[token]
	return e, ok
}

// ServeHTTP 响应 /__felix/img/<token>:现读文件、现缩放,直接回图片字节。
// 未登记的 token 一律 404(登记表是唯一授权来源)。
func (r *localImageRegistry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token, ok := strings.CutPrefix(req.URL.Path, localImagePrefix)
	if !ok || token == "" || strings.ContainsAny(token, "/\\") {
		http.NotFound(w, req)
		return
	}
	entry, ok := r.lookup(token)
	if !ok {
		http.NotFound(w, req)
		return
	}
	mimeType, data, err := thumbBytes(entry.path, entry.maxSide, entry.quality)
	if err != nil {
		http.NotFound(w, req)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mimeType)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", localImageCacheControl)
	w.WriteHeader(http.StatusOK)
	if req.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

// localImageHandler 是 AssetServer 的兜底 Handler(见 main.go):只认 /__felix/img/<token>,
// 其余路径仍按原来的 404 处理。
func localImageHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, localImagePrefix) {
			localImages.ServeHTTP(w, req)
			return
		}
		http.NotFound(w, req)
	})
}
