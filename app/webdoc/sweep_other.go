//go:build !windows

package webdoc

// sweepOrphanProcs 非 Windows 平台暂不做进程清扫(启动时只清配置目录)。
func sweepOrphanProcs() int { return 0 }
