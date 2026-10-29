package main

/*
 * 剪贴板「任意对象」粘贴
 *
 * WebView2 里 JS 的 File 对象没有真实路径,文件夹更是完全读不到内容,
 * 所以「从资源管理器复制一个文件/文件夹后按 Ctrl+V」这条路前端走不通。
 * 由宿主直接读 Windows 剪贴板的 CF_HDROP 格式拿路径列表(资源管理器复制
 * 文件/文件夹时写的就是它),再走与拖放、文件对话框完全一致的 classifyPaths
 * 分流:
 *   - 图片 / 视频 → 归档进对话附件目录,作为附件
 *   - 其它文件 / 文件夹 → 作为文件附件(路径进附件清单)
 *
 * 剪贴板里没有文件格式时(纯文本、截图位图)返回 HasFiles=false,
 * 前端回退到原有逻辑:纯文本照常粘贴,截图仍读成 data URI 交给 SavePastedImage。
 */

// ClipboardAttachments 一次剪贴板粘贴的分流结果。
type ClipboardAttachments struct {
	DroppedPaths
	// HasFiles 剪贴板里是否存在文件格式(CF_HDROP)。
	// 为 false 时前端不应清空输入框,而应按原有粘贴逻辑处理(文本/截图)。
	HasFiles bool `json:"hasFiles"`
}

// clipboardFilePathReader 从系统剪贴板读取文件路径列表。
// 声明成变量以便测试注入,生产走 Win32 的 CF_HDROP(见 clipboard_windows.go)。
var clipboardFilePathReader = readClipboardFilesFromOS

// PasteClipboardAttachments 读取剪贴板里的文件/文件夹并分流成附件。
// convId 决定媒体附件落到哪个对话的附件目录。
func (a *App) PasteClipboardAttachments(convId string) ClipboardAttachments {
	paths, err := clipboardFilePathReader()
	if err != nil {
		return ClipboardAttachments{DroppedPaths: DroppedPaths{Errors: []string{err.Error()}}}
	}
	if len(paths) == 0 {
		return ClipboardAttachments{}
	}
	return ClipboardAttachments{DroppedPaths: a.classifyPaths(convId, paths), HasFiles: true}
}
