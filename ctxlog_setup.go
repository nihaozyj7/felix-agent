package main

import (
	"path/filepath"

	"felix/ctxlog"
)

/* ================= 上下文埋点开关 =================
 *
 * 埋点默认开启:只记数值与计数(每轮上下文占用、压缩前后、工具结果回填体积、
 * 真实 usage 与估算偏差),不记对话正文,写入 %AppData%\Felix\logs\ctx-*.jsonl。
 * 设置里可关闭(disableCtxLog);目录不可写时静默降级,不影响对话。
 */

// initCtxLog 按设置初始化埋点目录(应用启动时调用一次)。
func (a *App) initCtxLog() {
	cfg := a.loadSettings()
	if cfg.DisableCtxLog {
		ctxlog.SetDir("")
		return
	}
	dir, err := appDir()
	if err != nil {
		ctxlog.SetDir("")
		return
	}
	ctxlog.SetDir(filepath.Join(dir, "logs"))
}

// CtxLogDir 返回上下文埋点所在目录(供前端/诊断跳转;埋点关闭时同样返回路径)。
func (a *App) CtxLogDir() string {
	dir, err := appDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "logs")
}
