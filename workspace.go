package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	stdruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

/* ================= 工作区:对话拥有独立的磁盘文件夹 =================
 *
 * 每个对话有一个 id,在 `%AppData%\bee\workspace\<convId>\` 下拥有
 * 一个专属文件夹(默认工作区)。当前对话的 agent 对该文件夹拥有所有权:
 * 写入类工具默认只能落在当前对话的工作区内。
 *
 * 用户也可手动打开一个文件夹 → 打开一个新文件夹并创建新对话,把该文件夹设为
 * 新对话的工作区。映射表持久化在 workspace/index.json。
 */

const workspaceIndexFile = "index.json"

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

func appDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "bee")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// workspaceRoot 返回全部对话工作区的根目录 %AppData%\bee\workspace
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

type workspaceIndex struct {
	mu         sync.Mutex
	Workspaces map[string]string `json:"workspaces"` // convId -> 工作区路径
	path       string
}

// workspaceIdxMu 全局串行化 index.json 的读-改-写:
// loadWorkspaceIndex 每次读盘新建实例,若 set/remove 只改自己实例的内存 map
// 再整体写回,并发调用(多对话并行发消息懒创建工作区)会互相覆盖丢失条目。
// 因此 set/remove 必须在锁内基于"磁盘最新状态"合并后写回。
var workspaceIdxMu sync.Mutex

func loadWorkspaceIndex() (*workspaceIndex, error) {
	root, err := workspaceRoot()
	if err != nil {
		return nil, err
	}
	idx := &workspaceIndex{Workspaces: map[string]string{}, path: filepath.Join(root, workspaceIndexFile)}
	if data, err := os.ReadFile(idx.path); err == nil {
		_ = json.Unmarshal(data, idx)
	}
	if idx.Workspaces == nil {
		idx.Workspaces = map[string]string{}
	}
	return idx, nil
}

func (idx *workspaceIndex) save() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(idx.path, data, 0o644)
}

func (idx *workspaceIndex) get(convId string) (string, bool) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	p, ok := idx.Workspaces[convId]
	return p, ok
}

func (idx *workspaceIndex) set(convId, path string) error {
	// 锁内基于磁盘最新状态合并,避免并发写互相覆盖(见 workspaceIdxMu 注释)
	workspaceIdxMu.Lock()
	defer workspaceIdxMu.Unlock()
	latest, err := loadWorkspaceIndex()
	if err != nil {
		return err
	}
	latest.mu.Lock()
	latest.Workspaces[convId] = path
	latest.mu.Unlock()
	return latest.save()
}

func (idx *workspaceIndex) remove(convId string) error {
	workspaceIdxMu.Lock()
	defer workspaceIdxMu.Unlock()
	latest, err := loadWorkspaceIndex()
	if err != nil {
		return err
	}
	latest.mu.Lock()
	if _, ok := latest.Workspaces[convId]; ok {
		delete(latest.Workspaces, convId)
		latest.mu.Unlock()
		return latest.save()
	}
	latest.mu.Unlock()
	return nil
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

// GetWorkspace 返回对话的工作区路径(未登记时返回空)
func (a *App) GetWorkspace(convId string) string {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return ""
	}
	p, _ := idx.get(convId)
	return p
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

// DeleteWorkspace 删除对话的工作区登记,磁盘清理由后台 goroutine 完成(不阻塞前端)。
// 大工作区做 os.RemoveAll 可能耗时很久,若同步执行,前端点「删除」后会明显卡一下;
// 索引登记必须同步移除 —— 否则期间新建对话可能复用到即将被删掉的路径。
func (a *App) DeleteWorkspace(convId string) {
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
	go deleteWorkspaceData(convId, p, ok)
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
		if root, err := workspaceRoot(); err == nil && pathInWorkspace(root, path) && filepath.Dir(path) == root {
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
	// 清理该对话的消息快照(工作区外 conversations 目录)
	if snapPath, err := convSnapshotPath(convId); err == nil {
		_ = os.Remove(snapPath)
	}
	// 清理该对话的工具结果缓存(工作区外 toolcache 目录)
	clearToolCache(convId)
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
	if root, err := workspaceRoot(); err == nil && pathInWorkspace(root, p) && filepath.Dir(p) == root {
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

// SaveAttachment 把展示附件保存到用户选择的位置(弹出保存对话框,复制文件)。
// 仅允许保存当前对话工作区内的文件(工作区所有权)。
func (a *App) SaveAttachment(convId, srcPath string) string {
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return ""
	}
	src, err := filepath.Abs(srcPath)
	if err != nil {
		return ""
	}
	if !pathInWorkspace(ws, src) {
		return "" // 拒绝工作区外的附件另存
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return ""
	}
	dst, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "保存附件",
		DefaultFilename: filepath.Base(src),
	})
	if err != nil || dst == "" {
		return "" // 用户取消
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return ""
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return ""
	}
	return dst
}

// SaveAttachmentResult 附件保存结果
type SaveAttachmentResult struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// SaveBatchFolder 把一批展示附件(同一 show_files 调用的文件)整体另存为一个文件夹。
// 弹出目录选择框,在所选目录下创建 group 子目录(有分组名时)并复制全部文件;
// 仅允许保存当前对话工作区内的文件。
func (a *App) SaveBatchFolder(convId, group string, paths []string) SaveAttachmentResult {
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return SaveAttachmentResult{Error: "工作区不可用"}
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择保存位置(将新建文件夹存放全部文件)",
	})
	if err != nil || dir == "" {
		return SaveAttachmentResult{Error: "已取消"}
	}
	target := dir
	if strings.TrimSpace(group) != "" {
		target = filepath.Join(dir, sanitizeFolderName(group))
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return SaveAttachmentResult{Error: "创建文件夹失败:" + err.Error()}
	}
	saved := 0
	for _, p := range paths {
		src, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if !pathInWorkspace(ws, src) {
			continue // 工作区外的文件不复制
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(target, filepath.Base(src)), data, 0o644); err != nil {
			continue
		}
		saved++
	}
	if saved == 0 {
		return SaveAttachmentResult{Error: "没有可保存的文件"}
	}
	return SaveAttachmentResult{Path: target}
}

// sanitizeFolderName 清洗分组名,去除文件系统非法字符,防止路径注入
func sanitizeFolderName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "files"
	}
	var sb strings.Builder
	for _, r := range name {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			sb.WriteRune('_')
		default:
			sb.WriteRune(r)
		}
	}
	out := strings.Trim(sb.String(), " .")
	if out == "" {
		return "files"
	}
	return out
}

// ReadAttachmentResult 附件读取结果(HTML 预览等用)
type ReadAttachmentResult struct {
	Content string `json:"content"`
	Error   string `json:"error"`
}

// ReadAttachment 读取对话工作区内附件的内容(用于 HTML 附件预览)。
// 与 SaveAttachment 同样受工作区所有权约束;超过 2MB 拒绝。
func (a *App) ReadAttachment(convId, srcPath string) ReadAttachmentResult {
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return ReadAttachmentResult{Error: "工作区不可用"}
	}
	src, err := filepath.Abs(srcPath)
	if err != nil {
		return ReadAttachmentResult{Error: err.Error()}
	}
	if !pathInWorkspace(ws, src) {
		return ReadAttachmentResult{Error: "拒绝访问工作区外文件"}
	}
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return ReadAttachmentResult{Error: "文件不可读"}
	}
	if info.Size() > 2<<20 {
		return ReadAttachmentResult{Error: "文件过大(超过 2MB),无法预览"}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return ReadAttachmentResult{Error: err.Error()}
	}
	return ReadAttachmentResult{Content: string(data)}
}

// OpenWorkspaceInExplorer 在系统资源管理器中打开对话工作区(状态栏点击触发)
func (a *App) OpenWorkspaceInExplorer(convId string) string {
	ws, err := workspaceFor(convId)
	if err != nil || ws == "" {
		return ""
	}
	if stdruntime.GOOS == "windows" {
		// explorer 启动不等待,避免阻塞
		_ = exec.Command("explorer", ws).Start()
	} else {
		_ = exec.Command("xdg-open", ws).Start()
	}
	return ws
}

// OpenDirInExplorer 在系统资源管理器中打开指定目录(设置界面点击技能目录路径等)
func (a *App) OpenDirInExplorer(path string) bool {
	if path == "" {
		return false
	}
	switch stdruntime.GOOS {
	case "windows":
		_ = exec.Command("explorer", path).Start()
	case "darwin":
		_ = exec.Command("open", path).Start()
	default:
		_ = exec.Command("xdg-open", path).Start()
	}
	return true
}

// WorkspaceOpenResult 打开文件夹创建新对话的返回
type WorkspaceOpenResult struct {
	ConvId string `json:"convId"`
	Path   string `json:"path"`
	Error  string `json:"error"`
}

// SelectDirectory 仅弹出文件夹选择框并返回路径(设置界面添加技能目录等用,不产生对话)
func (a *App) SelectDirectory() string {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择文件夹",
	})
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

// OpenWorkspaceFolder 弹出文件夹选择框;用户选择后创建一个新对话,
// 并把所选文件夹设为新对话的工作区(返回新对话 id 与路径)。
func (a *App) OpenWorkspaceFolder() WorkspaceOpenResult {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择文件夹作为新对话的工作区",
	})
	if err != nil {
		return WorkspaceOpenResult{Error: "选择文件夹失败:" + err.Error()}
	}
	if dir == "" {
		return WorkspaceOpenResult{Error: "已取消"} // 用户取消,非错误,前端据此不动作
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return WorkspaceOpenResult{Error: err.Error()}
	}
	convId := fmt.Sprintf("ws-%d", time.Now().UnixNano())
	_ = idx.set(convId, abs)
	return WorkspaceOpenResult{ConvId: convId, Path: abs}
}

// WorkspaceListResult 对话工作区概览
type WorkspaceListResult struct {
	ConvId string `json:"convId"`
	Path   string `json:"path"`
}

// ListWorkspaces 列出全部登记的工作区(设置/调试用)
func (a *App) ListWorkspaces() []WorkspaceListResult {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return nil
	}
	idx.mu.Lock()
	keys := make([]string, 0, len(idx.Workspaces))
	for k := range idx.Workspaces {
		keys = append(keys, k)
	}
	idx.mu.Unlock()
	sort.Strings(keys)
	out := make([]WorkspaceListResult, 0, len(keys))
	for _, k := range keys {
		p, _ := idx.get(k)
		if p != "" {
			out = append(out, WorkspaceListResult{ConvId: k, Path: p})
		}
	}
	return out
}

// workspaceFor 供 agent 工具层使用:取对话工作区;未登记(老对话)时懒创建默认工作区
func workspaceFor(convId string) (string, error) {
	idx, err := loadWorkspaceIndex()
	if err != nil {
		return "", err
	}
	if p, ok := idx.get(convId); ok && p != "" {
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
	_ = idx.set(convId, path)
	return path, nil
}

// ctxWorkspace 从 agent 上下文取工作区路径(供工具执行)
func ctxWorkspace(ctx context.Context) string {
	if v, ok := ctx.Value(agentCtxKey("workspace")).(string); ok {
		return v
	}
	return ""
}

// pathInWorkspace 判断目标路径是否位于工作区内(允许直接等于工作区)
func pathInWorkspace(ws, target string) bool {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(ws, target)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

// secureWriteTarget 校验写入目标安全:词法上在工作区内,
// 且沿目录链解析最近的已存在祖先,其真实路径仍不逃逸工作区
// (防 symlink/junction 写穿,包括"中间级是 symlink + 深路径尚不存在"的场景)。
// 目标已存在时若其本身是符号链接也拒绝。
func secureWriteTarget(ws, target string) error {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	if !pathInWorkspace(ws, target) {
		return fmt.Errorf("拒绝:写入路径超出工作区(工作区所有权)")
	}
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝:目标文件是符号链接")
		}
	}
	// 从父目录向上找最近的已存在祖先,解析真实路径必须仍在工作区内
	dir := filepath.Dir(target)
	for {
		if _, err := os.Lstat(dir); err == nil {
			// fail-closed:解析失败(权限等)也拒绝,不做静默放行
			real, rerr := filepath.EvalSymlinks(dir)
			if rerr != nil {
				return fmt.Errorf("拒绝:无法解析目标目录(%v)", rerr)
			}
			if !pathInWorkspace(ws, real) {
				return fmt.Errorf("拒绝:目标目录经符号链接指向工作区外")
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}
