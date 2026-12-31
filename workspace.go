package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

/* ================= 工作区:对话拥有独立的磁盘文件夹 =================
 *
 * 每个对话有一个 id,在 `%AppData%\Felix\workspace\<convId>\` 下拥有
 * 一个专属文件夹(默认工作区)。当前对话的 agent 对该文件夹拥有所有权:
 * 写入类工具默认只能落在当前对话的工作区内。
 *
 * 用户也可手动打开一个文件夹 → 打开一个新文件夹并创建新对话,把该文件夹设为
 * 新对话的工作区。映射表持久化在 workspace/index.json(见 workspace_index.go)。
 *
 * 本文件只放:convId/目录基础工具、暴露给前端的工作区接口、以及读取工作区的
 * 两个入口(workspaceFor 懒创建 / workspaceIfRegistered 只读)。其余分文件:
 *   workspace_index.go    索引持久化与缓存
 *   workspace_promote.go  临时对话 → 永久对话(搬目录 + 改登记)
 *   workspace_delete.go   删除对话与删除前的影响评估
 *   workspace_attachment.go  工作区内附件的另存/读取
 *   workspace_open.go     资源管理器打开、选择目录、打开文件夹建新对话
 *   workspace_path.go     路径安全(工作区边界、symlink/junction 真实路径)
 */

// validConvID 校验对话 id 字符集(防 index.json 手工篡改导致路径逃逸)
var validConvID = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)

func isValidConvID(convId string) bool {
	return validConvID.MatchString(convId)
}

// safeConvID 把 convId 清洗为安全的路径段(非法字符集时用 fnv hash 替代),
// 供 appData 下按 convId 命名的目录/文件使用,防路径逃逸(同 toolcache 约定)。
func safeConvID(convId string) string {
	if isValidConvID(convId) {
		return convId
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(convId))
	return fmt.Sprintf("x-%x", h.Sum32())
}

// appDataDir 返回应用数据目录(%AppData%\Felix),与 settingsDir 同源
func appDataDir() (string, error) {
	return appDir()
}

// workspaceRoot 返回全部对话工作区的根目录 %AppData%\Felix\workspace
func workspaceRoot() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

/* ---------------- 暴露给前端的接口 ---------------- */

// CreateWorkspace 为新对话创建默认工作区文件夹(<root>/<convId>),登记映射并返回路径。
// 已存在映射时直接返回(幂等)。
func (a *App) CreateWorkspace(convId string) string {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return ""
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return ""
	}
	if p, ok := idx.get(convId); ok && p != "" {
		return p
	}
	root, err := workspaceRoot()
	if err != nil {
		return ""
	}
	path := filepath.Join(root, convId)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return ""
	}
	_ = idx.set(convId, path)
	return path
}

// ReuseWorkspace 把 fromConvId 的工作区路径复用给 toConvId(新对话复用同一工作区,
// 不新建文件夹)。返回登记后的工作区路径;fromConvId 未登记时懒创建其默认工作区后复用。
func (a *App) ReuseWorkspace(toConvId, fromConvId string) string {
	toConvId = strings.TrimSpace(toConvId)
	if !isValidConvID(toConvId) {
		return ""
	}
	ws, err := workspaceFor(fromConvId)
	if err != nil || ws == "" {
		return ""
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return ""
	}
	if err := idx.set(toConvId, ws); err != nil {
		return ""
	}
	return ws
}

// ReuseWorkspacePath 把已有工作区路径 path 登记给 toConvId(不新建对话,只登记)。
// 专供历史栏的「空分组」下新建对话:组里已经没有对话可以当复用来源(ReuseWorkspace
// 需要一个 fromConvId),只能按组头记下的路径登记。目录已不存在(用户删了文件夹)时
// 重建空目录,让新建的对话能直接在这个项目下干活。
func (a *App) ReuseWorkspacePath(toConvId, path string) string {
	toConvId = strings.TrimSpace(toConvId)
	path = strings.TrimSpace(path)
	if !isValidConvID(toConvId) || path == "" {
		return ""
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return ""
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return ""
	}
	if err := idx.set(toConvId, path); err != nil {
		return ""
	}
	return path
}

// WorkspaceRootDir 返回临时工作区根目录(%AppData%\Felix\workspace)。
// 前端据此判断某对话的工作区是「应用自建的临时工作区」(路径在根目录下)
// 还是「用户打开的文件夹」,历史栏分组模式依赖该区分。失败时返回空串。
func (a *App) WorkspaceRootDir() string {
	root, err := workspaceRoot()
	if err != nil {
		return ""
	}
	return root
}

// RegisteredWorkspaces 返回「对话 id → 已登记工作区路径」的只读快照(不懒创建、不写盘)。
// 前端启动时用它回填每个对话的工作区:UI 状态索引(uistate)里的 workspace 只是镜像,
// 一旦丢失(旧版本写回、手工改文件、迁移),状态栏会显示「无工作区」、历史栏把它归到
// 临时对话组,而对话实际一直在自己的工作区里干活(工具与 system prompt 只认后端登记)。
// 权威永远在 workspace/index.json,前端那份随时可以按本接口重建。
func (a *App) RegisteredWorkspaces() map[string]string {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return map[string]string{}
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	out := make(map[string]string, len(idx.Workspaces))
	for id, p := range idx.Workspaces {
		if p != "" {
			out[id] = p
		}
	}
	return out
}

// workspaceFor 供 agent 工具层使用:取对话工作区;未登记(老对话)时懒创建默认工作区。
//
// 只读接口不要用它 —— 懒创建会写 index.json,见 workspaceIfRegistered 的说明。
func workspaceFor(convId string) (string, error) {
	// 协同 agent 与主对话共享工作区:cl-* 归属回主对话,不另建目录(见 collab.go)
	if main, ok := collabOwnerConv(convId); ok {
		convId = main
	}
	if p, ok := workspaceIfRegistered(convId); ok {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", err
		}
		return p, nil
	}
	if !isValidConvID(convId) {
		return "", fmt.Errorf("非法对话 id")
	}
	root, err := workspaceRoot()
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, convId)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	/* 登记用「已有登记优先」:并发时另一路可能刚登记了真实工作区
	 * (ReuseWorkspace 复用项目文件夹),这里是兜底默认值,不能覆盖它 */
	effective, err := (&workspaceIndex{}).setIfAbsent(convId, path)
	if err != nil {
		return "", err
	}
	return effective, nil
}

// workspaceIfRegistered 只取**已存在**的工作区,不创建文件夹、不写 index.json。
//
// 为什么需要它:读路径(任务面板、@ 文件清单、记忆面板、附件预览/另存、打开工作区)
// 若走 workspaceFor,会为「刚建好、还没登记」的新对话懒创建并登记
// %AppData%\Felix\workspace\<id>,与同一时刻前端发起的 ReuseWorkspace 竞争;
// 一旦懒创建后写盘,新对话的工作区就被记成临时目录(实测:新建对话总是变临时工作区)。
//
// 兼容老对话:未登记但磁盘上已有默认工作区目录时照样返回(老版本留下的目录),
// 仍然不创建、不登记。
func workspaceIfRegistered(convId string) (string, bool) {
	// 协同 agent 的 convId 归属回主对话(只读路径同样要映射,否则会为 cl-* 懒建目录)
	if main, ok := collabOwnerConv(convId); ok {
		convId = main
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return "", false
	}
	if p, ok := idx.get(convId); ok && p != "" {
		return p, true
	}
	if !isValidConvID(convId) {
		return "", false
	}
	root, err := workspaceRoot()
	if err != nil {
		return "", false
	}
	p := filepath.Join(root, convId)
	if st, serr := os.Stat(p); serr == nil && st.IsDir() {
		return p, true
	}
	return "", false
}

// ctxWorkspace 从 agent 上下文取工作区路径(供工具执行)
func ctxWorkspace(ctx context.Context) string {
	if v, ok := ctx.Value(agentCtxKey("workspace")).(string); ok {
		return v
	}
	return ""
}
