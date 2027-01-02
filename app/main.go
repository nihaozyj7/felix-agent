package main

import (
	"context"
	"embed"
	"log"
	"os"
	"time"

	"felix/ctxlog"
	"felix/perfmon"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// felix --acp:以 ACP(Agent Client Protocol)agent 形态跑,供编辑器/其它客户端
	// 经 stdio 调用;不创建窗口。GUI 路径完全不受影响。
	if acpModeRequested(os.Args[1:]) {
		os.Exit(runACPAgent())
	}

	started := time.Now()
	app := NewApp()

	err := wails.Run(&options.App{
		Title:     "Felix",
		Width:     1200,
		Height:    800,
		MinWidth:  920,
		MinHeight: 640,
		// 自定义标题栏:隐藏系统标题栏,由前端自绘(拖拽区 + 窗口控制按钮)
		Frameless: true,
		AssetServer: &assetserver.Options{
			Assets: assets,
			// 兜底 Handler:本地图片 URL(/__felix/img/<token>,见 localimage.go)。
			// Assets 里没有的 GET 请求才会落到这里,其余路径仍按原来的 404 处理。
			Handler: localImageHandler(),
		},
		// 窗口底色跟随上次使用的主题:WebView2 画出第一帧之前,窗口里显示的就是这块颜色。
		// 固定用深色底会让浅色主题的用户每次启动先闪一下黑窗口。
		BackgroundColour: windowBackground(app.loadSettings().Theme),
		// 文件拖放:开启后宿主接管拖放,拖入结束通过 wails:file-drop 事件把真实路径交给前端
		// (WebView 里的 JS 拿不到 File.path,所以路径必须由 Go 侧提供)
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop: true,
		},
		OnStartup: func(ctx context.Context) {
			// Windows 下 Wails 在嵌入 WebView2 后回调；先取时刻，等日志开关初始化再写。
			webviewMs := time.Since(started).Milliseconds()
			app.startup(ctx)
			perfmon.Emit("startup", map[string]any{"mainTs": started.UnixMilli(), "webviewMs": webviewMs})
			restoreWindowState() // 恢复上次关闭时的窗口位置/尺寸
		},
		OnBeforeClose: func(ctx context.Context) bool {
			/* 关闭保护:有进行中的任务(正在生成回复 / 运行中的后台任务)且用户尚未确认时,
			 * 先拦下关闭并让前端弹确认框;用户点「仍然关闭」→ ConfirmQuit 置位后重走这里。 */
			if block, streams, bgTasks := app.shouldBlockClose(); block {
				app.emitCloseConfirm(streams, bgTasks)
				return true // 阻止关闭,等前端确认
			}
			mobileWeb.stop()              // 应用退出时关闭局域网服务
			saveWindowState()             // 记录关闭时的窗口位置/尺寸
			app.killAllBackground()       // 应用退出时终止全部运行中的后台任务,防止进程残留
			app.mcp.stopAutoReconnect()   // 停止 MCP 后台保活
			ocrEngineUnload()             // 卸载 OCR 动态库(若已加载)
			ctxlog.Flush(2 * time.Second) // 把队列里的上下文埋点写完,避免退出丢最后几条
			return false
		},
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
			Theme:                windows.SystemDefault,
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}

// windowBackground 返回窗口底色:取值与 theme.css 的 --bg 一致(深色 #212129、
// 浅色 #F0EFF3)。它只在 WebView2 画出第一帧之前可见,所以必须跟当前主题同色,
// 否则浅色主题启动时会先看到一块深色窗口。
func windowBackground(theme string) *options.RGBA {
	if theme == "light" {
		return &options.RGBA{R: 0xF0, G: 0xEF, B: 0xF3, A: 255}
	}
	return &options.RGBA{R: 0x21, G: 0x21, B: 0x29, A: 255}
}
