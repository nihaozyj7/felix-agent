package main

import (
	"crypto/rand"
	"encoding/hex"
	"image"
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

// localImageEntry 一次登记:哪个文件、按什么规格出图,以及出图后的像素尺寸。
type localImageEntry struct {
	key     string // 登记 key(path|maxSide|quality|mtime|size),淘汰时回删 byKey
	path    string
	maxSide int
	quality int
	w, h    int // 出图后的像素尺寸(解不出时为 0,前端据此不预留版面)
}

// localImageView 前端拿到的登记结果:URL + 出图像素尺寸。
//
// 为什么要带尺寸:气泡里的图片在字节到达前没有固有尺寸,先渲染占位再换成 <img>
// 会让消息高度跳一次;虚拟滚动按消息高度算渲染窗口,一次高度跳变就会连带改窗口、
// 触发测量与重排 —— 表现就是「加载图片时消息区闪一下」。带上宽高后前端直接用
// width/height 属性(配合 CSS max-width:100%)把最终版面先占住,加载完成不再改变布局。
type localImageView struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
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
// 走严格校验:先真的生成一次缩略图确认能出图(解码/缩放失败不给 URL)。
func (r *localImageRegistry) url(path string, maxSide, quality int) string {
	return r.register(path, maxSide, quality, true).URL
}

// view 与 url 同义,另带出图后的像素尺寸;用轻校验(只看文件头)换速度。
//
// 为什么气泡图不能跟 url 一样做实解码:解码+缩放一张大图要几十到几百毫秒,
// 这段时间前端只能先显示占位文字,图一到位消息高度就从一行跳成几百 px——
// 虚拟滚动按高度算渲染窗口,这一跳会连带改窗口与滚动位置,表现为加载图片时消息区跳/闪。
// 这里只读文件头(微秒级)就把 URL 与宽高一起给前端,版面先占住;
// 真正的解码/缩放留到 GET /__felix/img/<token> 时做(失败就 404,前端回落成按钮)。
func (r *localImageRegistry) view(path string, maxSide, quality int) localImageView {
	return r.register(path, maxSide, quality, false)
}

// register 登记一张图片(同等键只登记一次,命中直接复用 token)。
// strict=true 时先做一次完整出图验证;否则只校验魔数/体积与图片头尺寸。
func (r *localImageRegistry) register(path string, maxSide, quality int, strict bool) localImageView {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxImageBytes {
		return localImageView{}
	}
	key := path + "|" + strconv.Itoa(maxSide) + "|" + strconv.Itoa(quality) + "|" +
		strconv.FormatInt(info.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(info.Size(), 10)

	r.mu.Lock()
	if tok, ok := r.byKey[key]; ok {
		e := r.byToken[tok]
		r.mu.Unlock()
		return localImageView{URL: localImagePrefix + tok, Width: e.w, Height: e.h}
	}
	r.mu.Unlock()

	if sniffFileImageMime(path) == "" {
		return localImageView{}
	}
	if strict {
		if _, _, err := thumbBytes(path, maxSide, quality); err != nil {
			return localImageView{}
		}
	}
	w, h := imageFileDims(path, maxSide)
	tok := newLocalImageToken()
	if tok == "" {
		return localImageView{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.byKey[key]; ok { // 并发登记同一个 key:保留先到的 token
		e := r.byToken[existing]
		return localImageView{URL: localImagePrefix + existing, Width: e.w, Height: e.h}
	}
	r.byKey[key] = tok
	r.byToken[tok] = localImageEntry{key: key, path: path, maxSide: maxSide, quality: quality, w: w, h: h}
	r.order = append(r.order, tok)
	for len(r.order) > localImageMaxEntries {
		old := r.order[0]
		r.order = r.order[1:]
		if e, ok := r.byToken[old]; ok {
			delete(r.byToken, old)
			delete(r.byKey, e.key)
		}
	}
	return localImageView{URL: localImagePrefix + tok, Width: w, Height: h}
}

// imageFileDims 只读图片头,返回出图后(长边 ≤ maxSide)的像素尺寸。
// 读不到头或无标准库解码器(webp/bmp)时返回 0,0(前端不预留版面)。
func imageFileDims(path string, maxSide int) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	if maxSide > 0 {
		return fitWithin(cfg.Width, cfg.Height, maxSide)
	}
	return cfg.Width, cfg.Height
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
