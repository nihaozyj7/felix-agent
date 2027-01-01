package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

/* ---------------- 删除对话:回收登记、磁盘与进程侧资源 ---------------- */

// DeleteWorkspace 删除对话的工作区登记,磁盘清理由后台 goroutine 完成(不阻塞前端)。
// 大工作区做 os.RemoveAll 可能耗时很久,若同步执行,前端点「删除」后会明显卡一下;
// 索引登记必须同步移除 —— 否则期间新建对话可能复用到即将被删掉的路径。
func (a *App) DeleteWorkspace(convId string) {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return
	}
	// 先停掉该对话仍在跑的协同 agent:它们与主对话共享工作区,不停就会在
	// 「对话已被删除」之后继续改用户的文件
	if m := a.CollabManager(); m != nil {
		m.stopAll(convId, "对话已删除")
	}
	// 后台任务同理:对话没了,它的后台进程既没有界面入口可见也没人杀得掉 ——
	// 关闭应用时关闭保护还会把它数进去,弹「还有后台任务没结束」却查不到是哪个
	_ = writeLoop(convId, nil)
	a.releaseBgTasksForConv(convId)
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return
	}
	p, ok := idx.get(convId)
	if ok {
		_ = idx.remove(convId)
	}
	go deleteWorkspaceData(convId, p, ok)
}

// ForgetConvRuntime 对话被「历史保留条数」自动裁剪出历史时调用:回收它的进程侧资源
// —— 停掉它的协同 agent、终止并移除它名下的后台任务。
// 与 DeleteWorkspace 的区别:不动磁盘上的工作区与快照(裁剪不是显式删除)。
// 不回收的话,被裁对话的后台进程无人可见、无人能杀,却在关闭应用时被关闭保护
// 数进去(前端找不到出处)。
func (a *App) ForgetConvRuntime(convId string) {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return
	}
	if m := a.CollabManager(); m != nil {
		m.stopAll(convId, "对话已移出历史")
	}
	a.releaseBgTasksForConv(convId)
}

// deleteWorkspaceNow 同步完成删除(移除登记 + 清理磁盘),供测试与需要确定性结果的调用方使用。
func deleteWorkspaceNow(convId string) {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return
	}
	p, ok := idx.get(convId)
	if ok {
		_ = idx.remove(convId)
	}
	deleteWorkspaceData(convId, p, ok)
}

// deleteWorkspaceData 清理对话工作区的磁盘数据(调用前索引登记已同步移除)。
// 仅当工作区是应用自动创建的(位于 workspaceRoot 内)时删除文件夹;
// 用户手动打开的外部文件夹只移除登记,绝不删除用户数据。
func deleteWorkspaceData(convId, path string, registered bool) {
	if registered {
		if root, err := workspaceRoot(); err == nil && isTempWorkspacePath(root, path) {
			// 若该文件夹仍被其他对话复用(ReuseWorkspace 共享),只移除登记不删文件夹,
			// 避免误删其它对话的工作区
			if !workspacePathShared(path) {
				_ = os.RemoveAll(path)
			}
		}
	}
	// 清理该对话的内置回退 git 元数据目录(工作区外 git 目录,含 snapshots)
	if gitDir, err := gitDirFor(convId); err == nil {
		_ = os.RemoveAll(gitDir)
	}
	// 清理该对话的消息快照与备份(工作区外 conversations 目录)
	if snapPath, err := convSnapshotPath(convId); err == nil {
		_ = os.Remove(snapPath)
		// 备份里是整份对话正文,删除对话时必须一并清掉(否则成了孤儿,还残留隐私数据)
		_ = os.Remove(snapPath + ".bak")
	}
	// 清理该对话的工具结果缓存(工作区外 toolcache 目录)
	clearToolCache(convId)
	// 清理该对话的附件目录(工作区外 attachments 目录):附件与对话同生命周期
	clearAttachments(convId)
	// 清理该对话的压缩工作区(存档段、复用笔记、运行目录)
	clearCompactDir(convId)
	// 清掉该对话的「重复读取去重」记录:对话都没了,记录不该继续留在进程里
	forgetReadsByConv(convId)
}

// workspacePathShared 判断工作区路径是否仍被其它对话映射(用于删除对话时决定是否删文件夹)。
// 调用时机在 idx.remove(convId) 之后,此时磁盘索引已不含当前对话,若仍有条目指向同一路径即为共享。
func workspacePathShared(path string) bool {
	return workspacePathSharedExcept(path, "")
}

// workspacePathSharedExcept 同 workspacePathShared,但忽略指定对话(用于「尚未删除」时的预判)。
func workspacePathSharedExcept(path, ignoreConvID string) bool {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return false
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for convID, p := range idx.Workspaces {
		if convID == ignoreConvID {
			continue
		}
		if p == path {
			return true
		}
	}
	return false
}

/* ---------------- 删除前的影响评估(供前端提示用户) ---------------- */

// workspaceScanLimit 统计条目上限:点击删除时只需知道「有没有内容、大概多少」,
// 巨大工作区做全量遍历会让删除前的探测也变得很慢,故超过上限即提前结束。
const workspaceScanLimit = 2000

// WorkspaceDeleteImpact 删除对话对工作区的影响(前端据此决定是否弹确认)
type WorkspaceDeleteImpact struct {
	Path      string `json:"path"`      // 工作区路径(未登记时为空)
	Managed   bool   `json:"managed"`   // 是否为应用自动创建的内置工作区(删除会连带删文件夹)
	Shared    bool   `json:"shared"`    // 是否仍被其它对话复用(仅移除登记,不删文件)
	Files     int    `json:"files"`     // 文件数(达到上限时按上限计)
	Dirs      int    `json:"dirs"`      // 子目录数(不含工作区根)
	Truncated bool   `json:"truncated"` // 条目过多,统计提前结束
}

// InspectWorkspaceForDelete 评估删除对话对工作区的影响:是否内置工作区、是否共享、有多少文件。
// 只读,不改动任何登记与文件。
func (a *App) InspectWorkspaceForDelete(convId string) WorkspaceDeleteImpact {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return WorkspaceDeleteImpact{}
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return WorkspaceDeleteImpact{}
	}
	p, ok := idx.get(convId)
	if !ok || p == "" {
		return WorkspaceDeleteImpact{}
	}
	impact := WorkspaceDeleteImpact{Path: p, Shared: workspacePathSharedExcept(p, convId)}
	if root, err := workspaceRoot(); err == nil && isTempWorkspacePath(root, p) {
		impact.Managed = true // 自动工作区 = 位于 workspace 根目录下的默认文件夹
	}
	impact.Files, impact.Dirs, impact.Truncated = countWorkspaceEntries(p)
	return impact
}

// countWorkspaceEntries 统计目录下的文件/子目录数量,超过 workspaceScanLimit 条即停止。
func countWorkspaceEntries(root string) (files, dirs int, truncated bool) {
	scanned := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return nil // 无权限项跳过,不影响统计
		}
		scanned++
		if scanned > workspaceScanLimit {
			truncated = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			dirs++
		} else {
			files++
		}
		return nil
	})
	return files, dirs, truncated
}
