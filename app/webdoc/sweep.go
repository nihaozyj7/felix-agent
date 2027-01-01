package webdoc

/* 本文件 = 历史残留清扫。
 *
 * 修复前的版本在 felix 被强行结束(任务管理器、崩溃、热重载重启)时会留下无头
 * 浏览器孤儿进程和 %TEMP%\bee-webdoc-* 配置目录,越积越多直到打满 CPU/内存。
 * 新版本靠 Job Object 保证不再产生新的孤儿,这里再兜一层:应用启动时把上次运行
 * 遗留的进程与目录清掉。
 *
 * 保护措施:最近 leftoverGrace 内仍活跃的残留不动,避免误伤另一个正在抓取的
 * felix 实例。
 */

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// leftoverProfilePrefix 无头浏览器临时配置目录前缀。
	leftoverProfilePrefix = "bee-webdoc-"
	// leftoverGrace 最近活跃的残留先不动。
	leftoverGrace = time.Minute
)

// SweepReport 清扫结果。
type SweepReport struct {
	// Dirs 删掉的残留配置目录数。
	Dirs int `json:"dirs"`
	// Procs 结束掉的孤儿浏览器进程数。
	Procs int `json:"procs"`
}

// Empty 是否什么都没清理。
func (r SweepReport) Empty() bool { return r.Dirs == 0 && r.Procs == 0 }

// SweepLeftoversAsync 后台清扫上次运行遗留的浏览器残留(不阻塞调用方)。
func SweepLeftoversAsync() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("清理无头浏览器残留 panic: %v", r)
			}
		}()
		if rep := SweepLeftovers(); !rep.Empty() {
			log.Printf("已清理无头浏览器残留: 结束进程 %d 个, 删除目录 %d 个", rep.Procs, rep.Dirs)
		}
	}()
}

// SweepLeftovers 清理上次运行遗留的无头浏览器进程与配置目录。
// 先杀进程再删目录:孤儿进程持有配置目录里的文件句柄,不先杀则删不掉。
func SweepLeftovers() SweepReport {
	var rep SweepReport
	rep.Procs = sweepOrphanProcs()

	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return rep
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), leftoverProfilePrefix) {
			continue
		}
		dir := filepath.Join(os.TempDir(), e.Name())
		// 属主进程还活着 = 另一个 felix 实例正在抓取,一律不动(时间宽限判断不可靠:
		// 浏览器运行时不刷新 profile 父目录 mtime,长抓取也会早早越过宽限窗口)
		if ownerAlive(dir) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		// 没有属主标记的是升级前的旧残留:读不到属主,只能退回时间宽限
		if !hasOwnerFile(dir) && time.Since(info.ModTime()) < leftoverGrace {
			continue // 可能仍在使用
		}
		if err := os.RemoveAll(dir); err == nil {
			rep.Dirs++
		}
	}
	return rep
}
