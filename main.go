package main

import (
	"context"
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app := NewApp()

	err := wails.Run(&options.App{
		Title:     "NyaaChat",
		Width:     1200,
		Height:    800,
		MinWidth:  920,
		MinHeight: 640,
		// 自定义标题栏:隐藏系统标题栏,由前端自绘(拖拽区 + 窗口控制按钮)
		Frameless: true,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 30, G: 30, B: 30, A: 255},
		OnStartup: func(ctx context.Context) {
			app.startup(ctx)
			restoreWindowState() // 恢复上次关闭时的窗口位置/尺寸
		},
		OnBeforeClose: func(ctx context.Context) bool {
			saveWindowState()       // 记录关闭时的窗口位置/尺寸
			app.killAllBackground() // 应用退出时终止全部运行中的后台任务,防止进程残留
			app.mcp.stopAutoReconnect() // 停止 MCP 后台保活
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
