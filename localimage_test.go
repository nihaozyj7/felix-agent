package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// getLocalImage 走 registry 的 ServeHTTP 取一张已登记 URL 的字节,返回 MIME 与字节。
func getLocalImage(t *testing.T, r *localImageRegistry, url string) (string, []byte) {
	t.Helper()
	if !strings.HasPrefix(url, localImagePrefix) {
		t.Fatalf("不是本地图片 URL: %q", url)
	}
	req := httptest.NewRequest(http.MethodGet, url, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s → %d, want 200", url, rec.Code)
	}
	return rec.Header().Get("Content-Type"), rec.Body.Bytes()
}

// TestLocalImageRegistryServesBytes 校验登记的 URL 能取回图片字节,且不是 data URI。
func TestLocalImageRegistryServesBytes(t *testing.T) {
	r := newLocalImageRegistry()
	path := writeTestPNG(t, t.TempDir(), "shot.png", 64, 32)
	u := r.url(path, thumbMaxSide, thumbJPEGQuality)
	if u == "" {
		t.Fatal("应登记成功")
	}
	mt, data := getLocalImage(t, r, u)
	if mt != "image/png" {
		t.Fatalf("Content-Type 应为 image/png,实际 %q", mt)
	}
	if w, h := imageDims(t, data); w != 64 || h != 32 {
		t.Fatalf("图片尺寸应为 64×32,实际 %d×%d", w, h)
	}
	// 同一文件同一规格只登记一次:再要一次应拿到同一个 token
	if again := r.url(path, thumbMaxSide, thumbJPEGQuality); again != u {
		t.Fatalf("同文件同规格应复用 token:%q vs %q", again, u)
	}
}

// TestLocalImageRegistryViewDims 校验登记结果带出出图后的像素尺寸(前端拿它先占版面)。
func TestLocalImageRegistryViewDims(t *testing.T) {
	r := newLocalImageRegistry()
	dir := t.TempDir()
	big := writeTestPNG(t, dir, "big.png", 800, 400)
	v := r.view(big, thumbMaxSide, thumbJPEGQuality)
	if v.URL == "" {
		t.Fatal("应登记成功")
	}
	// 出了缩略图谱:长边 800 → 320,宽高比保持 2:1
	if v.Width != thumbMaxSide || v.Height != thumbMaxSide/2 {
		t.Fatalf("缩略图尺寸应为 %d×%d,实际 %d×%d", thumbMaxSide, thumbMaxSide/2, v.Width, v.Height)
	}
	// 与 URL 通道取回的字节尺寸一致、且与 url() 复用同一个 token
	_, data := getLocalImage(t, r, v.URL)
	if w, h := imageDims(t, data); w != v.Width || h != v.Height {
		t.Fatalf("回传尺寸 %d×%d 与字节尺寸 %d×%d 不一致", v.Width, v.Height, w, h)
	}
	if got := r.url(big, thumbMaxSide, thumbJPEGQuality); got != v.URL {
		t.Fatalf("view 与 url 应复用同一 token:%q vs %q", got, v.URL)
	}
	// 小图原样返回:尺寸不变
	small := writeTestPNG(t, dir, "small.png", 40, 30)
	if sv := r.view(small, thumbMaxSide, thumbJPEGQuality); sv.Width != 40 || sv.Height != 30 {
		t.Fatalf("小图尺寸应为 40×30,实际 %d×%d", sv.Width, sv.Height)
	}
}

// TestLocalImageRegistryRejectsUnknownToken 校验未登记的 token 一律 404。
func TestLocalImageRegistryRejectsUnknownToken(t *testing.T) {
	r := newLocalImageRegistry()
	for _, u := range []string{localImagePrefix + "deadbeef", localImagePrefix, "/other/path"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s → %d, want 404", u, rec.Code)
		}
	}
}

// TestLocalImageRegistryRefreshesOnChange 校验文件被改写后换新 token(缓存不会拿到旧图)。
func TestLocalImageRegistryRefreshesOnChange(t *testing.T) {
	r := newLocalImageRegistry()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := r.url(path, thumbMaxSide, thumbJPEGQuality)
	if first != "" {
		t.Fatalf("不是图片不应登记,实际 %q", first)
	}

	writeTestPNG(t, dir, "b.png", 32, 32)
	u1 := r.url(filepath.Join(dir, "b.png"), thumbMaxSide, thumbJPEGQuality)
	if u1 == "" {
		t.Fatal("有效图片应登记成功")
	}
	// 改内容(尺寸也变):应换 token
	writeTestPNG(t, dir, "b.png", 48, 48)
	u2 := r.url(filepath.Join(dir, "b.png"), thumbMaxSide, thumbJPEGQuality)
	if u2 == "" || u2 == u1 {
		t.Fatalf("文件改写后应换新 token:%q → %q", u1, u2)
	}
}

// TestLocalImageRegistryRejectsBadFiles 校验读不到/目录/非图片都不给 URL。
func TestLocalImageRegistryRejectsBadFiles(t *testing.T) {
	r := newLocalImageRegistry()
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake.png")
	if err := os.WriteFile(fake, []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "nope.png"), dir, fake} {
		if u := r.url(p, thumbMaxSide, thumbJPEGQuality); u != "" {
			t.Fatalf("%s 不应登记,实际 %q", p, u)
		}
	}
}

// TestLocalImageHandler 校验 AssetServer 兜底 Handler:图片路径走 registry,其余 404。
func TestLocalImageHandler(t *testing.T) {
	path := writeTestPNG(t, t.TempDir(), "h.png", 16, 16)
	u := localImages.url(path, thumbMaxSide, thumbJPEGQuality)
	if u == "" {
		t.Fatal("应登记成功")
	}
	h := localImageHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("图片 URL 应 200 且有内容,实际 %d / %d 字节", rec.Code, rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/no/such/thing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("其余路径应 404,实际 %d", rec.Code)
	}
}

// TestLocalImageRegistryEvicts 校验登记表有上限:超限后最旧的 token 失效。
func TestLocalImageRegistryEvicts(t *testing.T) {
	r := newLocalImageRegistry()
	dir := t.TempDir()
	writeTestPNG(t, dir, "e.png", 16, 16)
	first := r.url(filepath.Join(dir, "e.png"), thumbMaxSide, thumbJPEGQuality)
	if first == "" {
		t.Fatal("应登记成功")
	}
	// 用不同规格塞满登记表(同一文件不同 maxSide 也会各占一条)
	for i := 1; i <= localImageMaxEntries; i++ {
		r.url(filepath.Join(dir, "e.png"), thumbMaxSide+i, thumbJPEGQuality)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, first, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("最旧 token 应被淘汰(404),实际 %d", rec.Code)
	}
}
