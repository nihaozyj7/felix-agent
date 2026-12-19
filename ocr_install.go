package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

/* ================= OCR 引擎/模型按需下载 =================
 *
 * 软件默认不打包 OCR 推理引擎与模型;首次启用 OCR 工具时从 npm 包下载:
 *   - @arcships/light-ocr-win32-x64(只取 package/native/onnxruntime.dll)
 *   - @arcships/light-ocr-model-ppocrv6-tiny(PP-OCRv6 Tiny 的 det/rec/dictionary)
 *
 * 落盘位置 %AppData%\Felix\ocr\:{onnxruntime.dll, det.onnx, rec.onnx, dictionary.json}。
 * 下载后按固定 SHA-256 校验(防止下载损坏/包被替换),先写 .download 临时文件,
 * 全部校验通过后再原子改名;失败时清理临时文件并保留原有可用文件。
 */

// 下载地址(测试可替换;生产固定这两个 npm 版本,下载后按 SHA-256 强校验)。
var (
	ocrRuntimeTarballURL = "https://registry.npmjs.org/@arcships/light-ocr-win32-x64/-/light-ocr-win32-x64-0.5.9.tgz"
	ocrModelTarballURL   = "https://registry.npmjs.org/@arcships/light-ocr-model-ppocrv6-tiny/-/light-ocr-model-ppocrv6-tiny-0.1.0.tgz"
)

// ocrKitFile 一个需要落盘的 OCR 运行文件(及校验值/大小)。
type ocrKitFile struct {
	Name   string
	Size   int64
	SHA256 string
}

var ocrKitFiles = []ocrKitFile{
	{"onnxruntime.dll", 14203464, "b95efb2113b603bbbf3f191061c5516a871ed546893c820e4f3b7b6c358dbf2a"},
	{"det.onnx", 1780590, "193bab7a04fca699a6c82e6abb5b81bdb28177f0abd4062552b04908dafb19f8"},
	{"rec.onnx", 4462639, "9ef676d6ed3c88256a2d92c640c44f25b0c40947e111b14b8be8f594091563e6"},
	{"dictionary.json", 41009, "7db82ee59f535f27cedd9f5893e24bf5ed141ef51f5cb076d88053968102c1d1"},
}

// ocrEngineMu 串行化引擎加载/识别/卸载与下载覆盖(下载覆盖前必须先卸载占用的 dll)。
var ocrEngineMu sync.Mutex

// ocrDir 返回 OCR 运行文件目录(不负责创建)。
func ocrDir() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ocr"), nil
}

// ocrInstalledIn 检查目录内四个 OCR 运行文件是否齐全且大小匹配。
func ocrInstalledIn(dir string) bool {
	if dir == "" {
		return false
	}
	for _, f := range ocrKitFiles {
		info, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil || info.IsDir() || info.Size() != f.Size {
			return false
		}
	}
	return true
}

// ocrAvailable 当前机器上的 OCR 运行文件是否已安装齐全。
func ocrAvailable() bool {
	dir, err := ocrDir()
	return err == nil && ocrInstalledIn(dir)
}

// OCRStatus OCR 工具与运行文件的当前状态(设置界面轮询显示)。
type OCRStatus struct {
	Enabled     bool    `json:"enabled"`
	Installed   bool    `json:"installed"`
	Downloading bool    `json:"downloading"`
	Progress    float64 `json:"progress"` // 0~100
	Error       string  `json:"error"`
	Dir         string  `json:"dir"`
}

var ocrDownloadState struct {
	mu          sync.Mutex
	downloading bool
	progress    float64
	err         string
}

// OCRStatus 返回 OCR 当前启用/安装/下载状态。
func (a *App) OCRStatus() OCRStatus {
	dir, _ := ocrDir()
	cfg := a.loadSettings()
	st := OCRStatus{Enabled: cfg.OCREnabled, Installed: ocrInstalledIn(dir), Dir: dir}
	ocrDownloadState.mu.Lock()
	st.Downloading = ocrDownloadState.downloading
	st.Progress = ocrDownloadState.progress
	st.Error = ocrDownloadState.err
	ocrDownloadState.mu.Unlock()
	return st
}

// OCRDownload 启动后台下载 OCR 推理引擎与模型(不阻塞前端;进度用 OCRStatus 轮询)。
func (a *App) OCRDownload() error {
	ocrDownloadState.mu.Lock()
	if ocrDownloadState.downloading {
		ocrDownloadState.mu.Unlock()
		return fmt.Errorf("OCR 引擎与模型正在下载中")
	}
	ocrDownloadState.downloading = true
	ocrDownloadState.progress = 0
	ocrDownloadState.err = ""
	ocrDownloadState.mu.Unlock()

	safeGo("下载 OCR 引擎与模型", func() {
		err := downloadOCRKit()
		ocrDownloadState.mu.Lock()
		ocrDownloadState.downloading = false
		if err != nil {
			ocrDownloadState.err = err.Error()
		} else {
			ocrDownloadState.progress = 100
		}
		ocrDownloadState.mu.Unlock()
	})
	return nil
}

func setOCRProgress(p float64) {
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	ocrDownloadState.mu.Lock()
	ocrDownloadState.progress = p
	ocrDownloadState.mu.Unlock()
}

// downloadOCRKit 下载两个 npm tarball,只提取所需文件,校验后原子替换到 ocrDir。
func downloadOCRKit() error {
	dir, err := ocrDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 OCR 目录失败: %v", err)
	}
	// 覆盖 dll 前先卸载已加载的引擎(否则 Windows 上文件被占用无法替换)。
	ocrEngineMu.Lock()
	defer ocrEngineMu.Unlock()
	ocrEngineUnload()

	client := &http.Client{Timeout: 10 * time.Minute}
	// 抽取顺序:先运行库(0~78%),再模型(78~100%)。
	runtimeTmp, err := ocrDownloadTarball(client, ocrRuntimeTarballURL, dir, map[string]string{
		"package/native/onnxruntime.dll": "onnxruntime.dll",
	}, 0, 78)
	if err != nil {
		return fmt.Errorf("下载 OCR 推理引擎失败: %v", err)
	}
	modelTmp, err := ocrDownloadTarball(client, ocrModelTarballURL, dir, map[string]string{
		"package/bundle/det/inference.onnx":  "det.onnx",
		"package/bundle/rec/inference.onnx":  "rec.onnx",
		"package/bundle/rec/dictionary.json": "dictionary.json",
	}, 78, 22)
	if err != nil {
		for _, p := range runtimeTmp {
			_ = os.Remove(p)
		}
		return fmt.Errorf("下载 OCR 模型失败: %v", err)
	}
	allTmp := map[string]string{}
	for k, v := range runtimeTmp {
		allTmp[k] = v
	}
	for k, v := range modelTmp {
		allTmp[k] = v
	}
	// 清理任何失败路径留下的临时文件
	cleanup := func() {
		for _, p := range allTmp {
			_ = os.Remove(p)
		}
	}
	// 先全部校验:大小 + SHA-256
	for _, f := range ocrKitFiles {
		tmp, ok := allTmp[f.Name]
		if !ok {
			cleanup()
			return fmt.Errorf("下载包中缺少 %s", f.Name)
		}
		info, serr := os.Stat(tmp)
		if serr != nil {
			cleanup()
			return fmt.Errorf("读取下载文件 %s 失败: %v", f.Name, serr)
		}
		if info.Size() != f.Size {
			cleanup()
			return fmt.Errorf("%s 大小不符(期望 %d,实际 %d)", f.Name, f.Size, info.Size())
		}
		sum, herr := fileSHA256(tmp)
		if herr != nil {
			cleanup()
			return fmt.Errorf("校验 %s 失败: %v", f.Name, herr)
		}
		if !strings.EqualFold(sum, f.SHA256) {
			cleanup()
			return fmt.Errorf("%s 校验失败(下载内容与预期版本不一致)", f.Name)
		}
	}
	// 全部校验通过后再改名覆盖
	for _, f := range ocrKitFiles {
		tmp := allTmp[f.Name]
		dst := filepath.Join(dir, f.Name)
		if rerr := os.Rename(tmp, dst); rerr != nil {
			cleanup()
			return fmt.Errorf("写入 %s 失败: %v", f.Name, rerr)
		}
		delete(allTmp, f.Name)
	}
	setOCRProgress(100)
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type ocrProgressReader struct {
	r          io.Reader
	total      int64
	read       int64
	base, span float64
}

func (p *ocrProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.read += int64(n)
		if p.total > 0 {
			frac := float64(p.read) / float64(p.total)
			if frac > 1 {
				frac = 1
			}
			setOCRProgress(p.base + p.span*frac)
		}
	}
	return n, err
}

// ocrDownloadTarball 下载一个 npm tarball,把 wanted 里列出的文件解到 dir 下的临时文件,
// 返回 目标文件名 → 临时文件路径。进度按该阶段 base~base+span 更新。
func ocrDownloadTarball(client *http.Client, url, dir string, wanted map[string]string, base, span float64) (map[string]string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Felix-OCR-Installer")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body := &ocrProgressReader{r: resp.Body, total: resp.ContentLength, base: base, span: span}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, fmt.Errorf("解压失败: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string]string{}
	cleanup := func() {
		for _, p := range out {
			_ = os.Remove(p)
		}
	}
	for {
		hdr, nerr := tr.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			cleanup()
			return nil, fmt.Errorf("读取下载包失败: %v", nerr)
		}
		name := strings.TrimPrefix(strings.ReplaceAll(hdr.Name, "\\", "/"), "./")
		target, ok := wanted[name]
		if !ok {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		tmp := filepath.Join(dir, target+".download")
		f, ferr := os.Create(tmp)
		if ferr != nil {
			cleanup()
			return nil, fmt.Errorf("创建临时文件失败: %v", ferr)
		}
		_, cerr := io.Copy(f, tr)
		closeErr := f.Close()
		if cerr != nil || closeErr != nil {
			_ = os.Remove(tmp)
			cleanup()
			if cerr != nil {
				return nil, fmt.Errorf("写入 %s 失败: %v", target, cerr)
			}
			return nil, fmt.Errorf("写入 %s 失败: %v", target, closeErr)
		}
		out[target] = tmp
	}
	// 所有临时文件必须都拿到了
	for _, target := range wanted {
		if _, ok := out[target]; !ok {
			cleanup()
			return nil, fmt.Errorf("下载包缺少 %s", target)
		}
	}
	setOCRProgress(base + span)
	return out, nil
}
