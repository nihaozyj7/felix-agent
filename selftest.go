package main

/* ================= 端到端自检注入(仅本地验证用) =================
 *
 * 用途:在真实的 Wails 窗口里驱动界面做端到端验证(见 scripts/e2e-round-compact.mjs)。
 *
 * 为什么需要它:外部投递到窗口的键鼠事件进不了 WebView2(前台锁),CDP 也不生效,
 * 所以「模拟用户输入 → 观察真实渲染与落盘结果」只能从页面内部发起。
 * 本钩子把 FELIX_SELFTEST_JS 里的一段 JS 在窗口起来后注入执行。
 *
 * 约束:
 *   - 不设该环境变量时是空操作(zero cost),不影响正常启动;
 *   - 只在本进程自己的 WebView2 里执行,不跨进程、不对外暴露入口。
 */

import (
	"context"
	"os"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// selftestInject 读 FELIX_SELFTEST_JS 并注入页面(留 3s 等前端挂载完成)。
func selftestInject(ctx context.Context) {
	js := strings.TrimSpace(os.Getenv("FELIX_SELFTEST_JS"))
	if js == "" {
		return
	}
	go func() {
		time.Sleep(3 * time.Second)
		wailsruntime.WindowExecJS(ctx, js)
	}()
}
