package main

/* ================= 图片临时目录清扫 =================
 *
 * 两处会把图片落到 %AppData%\Felix\temp:
 *   - temp\<对话id>\:模型不支持读图时,用户附件被复制到这里并拼进提示词(路径文本);
 *   - temp\pasted\  :输入区粘贴的截图(data URI 落盘成文件)。
 *
 * 这些文件只在对应上下文里有意义(历史消息引用的路径),但没人清理就会无限增长。
 * 启动时清掉超过 tempImageMaxAge 的条目:足够久到用户不会再回看那条历史消息,
 * 又不至于每次启动就把最近的附件删掉。
 */

import (
	"log"
	"os"
	"path/filepath"
	"time"
)

// tempImageMaxAge 图片临时文件的保留期。
const tempImageMaxAge = 7 * 24 * time.Hour

// SweepTempImagesAsync 后台清扫陈旧的图片临时文件(不阻塞启动)。
func SweepTempImagesAsync() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("清理图片临时文件 panic: %v", r)
			}
		}()
		if n := SweepTempImages(); n > 0 {
			log.Printf("已清理图片临时文件 %d 个", n)
		}
	}()
}

// SweepTempImages 删除 temp 目录下超过保留期的文件,并清掉清空后的子目录。
// 返回删除的文件数;目录不存在时返回 0(不视为错误)。
func SweepTempImages() int {
	base, err := appDataDir()
	if err != nil {
		return 0
	}
	root := filepath.Join(base, "temp")
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-tempImageMaxAge)
	removed := 0
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		if e.IsDir() {
			removed += sweepTempDir(path, cutoff)
			continue
		}
		if info, ierr := e.Info(); ierr == nil && info.ModTime().Before(cutoff) {
			if os.Remove(path) == nil {
				removed++
			}
		}
	}
	return removed
}

// sweepTempDir 递归清理目录下陈旧文件;目录清空后一并删除。
func sweepTempDir(dir string, cutoff time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			removed += sweepTempDir(path, cutoff)
			if rest, rerr := os.ReadDir(path); rerr == nil && len(rest) == 0 {
				_ = os.Remove(path)
			}
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(path) == nil {
			removed++
		}
	}
	// 本轮删空后整个对话目录也删掉(下次用到会自动重建)
	if rest, rerr := os.ReadDir(dir); rerr == nil && len(rest) == 0 {
		_ = os.Remove(dir)
	}
	return removed
}
