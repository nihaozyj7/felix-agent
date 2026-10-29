package main

import (
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ================= 输入区附件统一入口 =================
 *
 * 附件按钮只有一个:打开文件选择框即可一次挑选任意对象(文件 / 图片 / 视频),
 * 图片与视频进媒体附件,其它文件与文件夹进文件附件,文件夹另走 PickFolder。
 * 分流规则与拖放、剪贴板粘贴完全一致(共用 classifyPaths),避免各入口行为分叉。
 */

// PickAttachments 打开文件选择框(图片与视频 / 图片 / 视频 / 所有文件),结果按拖放同一套规则分流。
// convId 决定媒体附件落到哪个对话的附件目录。
// 用户取消或处于浏览器预览模式(无 runtime 上下文)时返回空结果。
func (a *App) PickAttachments(convId string) DroppedPaths {
	if a.ctx == nil {
		return DroppedPaths{}
	}
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "添加附件",
		Filters: []runtime.FileFilter{
			// 「所有文件」放第一个:这个入口的本意是接受任意对象,
			// 默认过滤器不该把非媒体文件挡在外面
			{DisplayName: "所有文件", Pattern: "*.*"},
			{DisplayName: "图片与视频", Pattern: imageExtensions + ";" + videoExtensions},
			{DisplayName: "图片", Pattern: imageExtensions},
			{DisplayName: "视频", Pattern: videoExtensions},
		},
	})
	if err != nil || len(paths) == 0 {
		return DroppedPaths{}
	}
	return a.classifyPaths(convId, paths)
}

// PickFolder 打开目录选择框,返回所选目录绝对路径(取消或无可用的对话框上下文时返回空串)。
// 文件夹不能与文件同时选(系统对话框限制),所以单独一个入口;返回的路径由前端作为文件夹附件。
func (a *App) PickFolder() string {
	if a.ctx == nil {
		return ""
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "添加文件夹"})
	if err != nil {
		return ""
	}
	return dir
}
