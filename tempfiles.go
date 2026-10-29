package main

/* ================= 临时文件清扫 =================
 *
 * temp 目录下现在只有一类内容:
 *   - temp\video\...:view_video 抽帧过程中的中间文件(用完即删,残留的靠这里清)。
 *
 * 注意:用户附件不落 temp。拖入/选择/从资源管理器粘贴的文件、文件夹、图片、视频
 * 一律不复制(见 filedrop.go classifyPaths);只有剪贴板里没有路径的位图(截图/录屏)
 * 需要物化,归档在 %AppData%\Felix\attachments\<对话id>\(attachments.go),
 * 随对话删除清理,不受本文件保留期影响。
 *
 * 这些临时文件只在对应上下文里有意义,但没人清理就会无限增长。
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
