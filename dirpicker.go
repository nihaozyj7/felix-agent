package main

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

/* ================= 附件选择器(应用内) =================
 *
 * 输入区附件按钮只有一个入口,但 Windows 系统文件对话框不能同时选文件与文件夹
 * (选了文件夹就只能选文件夹),所以选择器由前端自绘、这里只提供「列目录」能力:
 * 前端浏览盘符与目录、勾选任意条目(文件与文件夹可混选),确认后把路径数组交给
 * HandleDroppedPaths 按拖放同一套规则分流(classifyPaths)。
 */

// FilePickerEntry 选择器里的一个条目。
type FilePickerEntry struct {
	// Name 显示名(盘符条目形如 "C:")
	Name string `json:"name"`
	// Path 绝对路径
	Path string `json:"path"`
	// IsDir 是否为文件夹
	IsDir bool `json:"isDir"`
	// Size 文件字节数(文件夹为 0)
	Size int64 `json:"size"`
	// ModUnix 最后修改时间(Unix 秒;0 = 未知)
	ModUnix int64 `json:"modUnix"`
}

// FilePickerListing 一次列目录的结果。
type FilePickerListing struct {
	// Path 当前目录(空 = 盘符列表视图)
	Path string `json:"path"`
	// Parent 上级目录(空 = 已在盘符列表或盘符根,此时「上级」回到盘符列表)
	Parent string `json:"parent"`
	// Roots 本机盘符(每行都带,前端切盘用)
	Roots []FilePickerEntry `json:"roots"`
	// Entries 当前目录条目(文件夹在前,各自按名称排序)
	Entries []FilePickerEntry `json:"entries"`
	// Error 无法读取时的说明(此时 Entries 为空)
	Error string `json:"error"`
}

// filePickerMaxEntries 单次列出的条目上限:一次读进几万条会把界面拖住,
// 超出部分不列出并在 Error 里说明(选择器仍可继续进其它目录)。
const filePickerMaxEntries = 2000

// ListDirPicker 列出目录内容供附件选择器浏览。
// path 为空时返回盘符列表;到达盘符根时 Parent 为空(前端据此回到盘符列表)。
func (a *App) ListDirPicker(path string) FilePickerListing {
	out := FilePickerListing{Roots: pickerRoots()}
	p := strings.TrimSpace(path)
	if p == "" {
		out.Entries = out.Roots
		return out
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		out.Error = "路径无效"
		return out
	}
	abs = filepath.Clean(abs)
	items, err := os.ReadDir(abs)
	if err != nil {
		out.Path = abs
		out.Error = "无法打开该目录(可能没有访问权限)"
		return out
	}
	out.Path = abs
	if parent := filepath.Dir(abs); parent != abs {
		out.Parent = parent
	}
	entries := make([]FilePickerEntry, 0, len(items))
	for _, it := range items {
		if len(entries) >= filePickerMaxEntries {
			out.Error = "条目过多,仅列出前 " + strconv.Itoa(filePickerMaxEntries) + " 项"
			break
		}
		info, ierr := it.Info()
		if ierr != nil {
			continue // 列目录期间被删掉/无权限的条目直接跳过
		}
		entries = append(entries, FilePickerEntry{
			Name:    it.Name(),
			Path:    filepath.Join(abs, it.Name()),
			IsDir:   it.IsDir(),
			Size:    info.Size(),
			ModUnix: info.ModTime().Unix(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir // 文件夹在前
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	out.Entries = entries
	return out
}

/* ================= 网格视图缩略图 ================= */

// FilePickerThumb 选择器网格视图里一个图片条目的缩略图。
type FilePickerThumb struct {
	// Path 原图绝对路径(前端按此对号入座)
	Path string `json:"path"`
	// DataURI 缩略图 data URI(约 160px 长边的 JPEG/PNG)
	DataURI string `json:"dataUri"`
}

const (
	// pickerThumbMaxSide 网格缩略图长边上限:卡片图区约 88px,160 够 2x 屏清晰。
	pickerThumbMaxSide = 160
	// pickerThumbQuality 缩略图 JPEG 质量(网格里看图辨内容,不需要高保真)。
	pickerThumbQuality = 76
	// pickerThumbMaxCount 一次最多取多少张:整个目录几百张图时全解码会把界面拖住,
	// 超出的条目退回显示格式图标。
	pickerThumbMaxCount = 200
	// pickerThumbWorkers 解码并发数(解码是纯 CPU 活,再高只会抢主线程)。
	pickerThumbWorkers = 4
)

// ReadPickerThumbs 批量生成缩略图(选择器网格视图用)。
// 只处理图片扩展名的条目;读不动/不是真图片的条目不出现在结果里(前端回落显示图标)。
// 结果按 paths 顺序返回,顺序稳定便于前端缓存。
func (a *App) ReadPickerThumbs(paths []string) []FilePickerThumb {
	targets := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || !isImagePath(p) {
			continue
		}
		targets = append(targets, p)
		if len(targets) >= pickerThumbMaxCount {
			break
		}
	}
	if len(targets) == 0 {
		return nil
	}
	uris := make([]string, len(targets))
	idx := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < pickerThumbWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				// 失败留空串,最后统一过滤
				if uri, err := thumbDataURI(targets[i], pickerThumbMaxSide, pickerThumbQuality); err == nil {
					uris[i] = uri
				}
			}
		}()
	}
	for i := range targets {
		idx <- i
	}
	close(idx)
	wg.Wait()

	out := make([]FilePickerThumb, 0, len(targets))
	for i, p := range targets {
		if uris[i] == "" {
			continue
		}
		out = append(out, FilePickerThumb{Path: p, DataURI: uris[i]})
	}
	return out
}

// pickerRoots 枚举本机盘符(选择器的顶层列表)。
func pickerRoots() []FilePickerEntry {
	roots := make([]FilePickerEntry, 0, 4)
	for c := 'A'; c <= 'Z'; c++ {
		drive := string(c) + `:\`
		if info, err := os.Stat(drive); err == nil && info.IsDir() {
			roots = append(roots, FilePickerEntry{Name: string(c) + ":", Path: drive, IsDir: true})
		}
	}
	return roots
}
