package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"felix/ctxlog"
)

/* ================= 工作区:对话拥有独立的磁盘文件夹 =================
 *
 * 每个对话有一个 id,在 `%AppData%\Felix\workspace\<convId>\` 下拥有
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

/* 工作区索引是全项目唯一「丢了就不可自愈」的登记表:
 * 前端 UI 状态里的 workspace 只是镜像(启动时按这里回填),对话的 system prompt 与
 * 工具路径全部只认这张表。所以它必须原子写 + 留备份 + 读侧不吞错 ——
 * 半截 JSON 若被当成「空表」,下一次懒创建 set 就会拿空表 merge 整体写回,
 * 全部登记一次性消失,所有项目对话静默改道到临时工作区。 */

// workspaceIndexBak 上一次有效索引的备份(主文件损坏时的恢复来源)
const workspaceIndexBak = workspaceIndexFile + ".bak"

// errWorkspaceIndexCorrupt 索引主文件损坏且没有可用备份。
// 这个错误会让所有「读-改-写」路径直接放弃写入(见 set/setIfAbsent/remove):
// 拿空表写回等于销毁登记,比「这次没登记上」严重得多。
var errWorkspaceIndexCorrupt = errors.New("工作区索引损坏且无可用备份")

// decodeWorkspaceIndex 严格解析一份索引数据;用于主文件与 .bak 两条路径
func decodeWorkspaceIndex(data []byte) (map[string]string, error) {
	var decoded struct {
		Workspaces map[string]string `json:"workspaces"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(decoded.Workspaces))
	for id, p := range decoded.Workspaces {
		if p != "" {
			out[id] = p
		}
	}
	return out, nil
}

// workspaceIndex 磁盘缓存:loadWorkspaceIndex 被高频调用(每次 workspaceFor /
// workspaceIfRegistered,前端两个轮询每 3 秒各一次),之前每次都读盘+JSON 解析。
// 按 index.json 的 mtime+size 失效;返回给调用方的是克隆 Map,避免调用方修改污染缓存。
var (
	wsIndexCacheMu sync.Mutex
	wsIndexCache   struct {
		valid      bool
		path       string
		sig        settingsFileSig
		workspaces map[string]string
	}
)

func cloneWorkspaceMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func invalidateWorkspaceIndexCache() {
	wsIndexCacheMu.Lock()
	wsIndexCache.valid = false
	wsIndexCacheMu.Unlock()
}

func loadWorkspaceIndex() (*workspaceIndex, error) {
	root, err := workspaceRoot()
	if err != nil {
		return nil, err
	}
	idx := &workspaceIndex{Workspaces: map[string]string{}, path: filepath.Join(root, workspaceIndexFile)}
	sig := settingsSigOf(idx.path)
	wsIndexCacheMu.Lock()
	if wsIndexCache.valid && wsIndexCache.path == idx.path && wsIndexCache.sig.equal(sig) {
		idx.Workspaces = cloneWorkspaceMap(wsIndexCache.workspaces)
		wsIndexCacheMu.Unlock()
		return idx, nil
	}
	wsIndexCacheMu.Unlock()
	data, err := os.ReadFile(idx.path)
	if err != nil {
		if !os.IsNotExist(err) {
			// 读不出来(权限/占用)时不能当成空表:调用方会把空表写回,登记全丢
			log.Printf("工作区索引读取失败(%v)", err)
			return idx, errWorkspaceIndexCorrupt
		}
		return idx, nil // 首次启动还没有索引,属正常情况
	}
	workspaces, derr := decodeWorkspaceIndex(data)
	if derr == nil {
		idx.Workspaces = workspaces
		wsIndexCacheMu.Lock()
		wsIndexCache.valid = true
		wsIndexCache.path = idx.path
		wsIndexCache.sig = sig
		wsIndexCache.workspaces = cloneWorkspaceMap(workspaces)
		wsIndexCacheMu.Unlock()
		return idx, nil
	}
	// 主文件损坏(截断/写坏):先记日志,再回读备份,绝不静默按空表处理
	log.Printf("工作区索引解析失败(%v),尝试回读 %s", derr, workspaceIndexBak)
	ctxlog.Emit("", "workspace_index_corrupt", map[string]any{"bytes": len(data), "err": derr.Error()})
	if bakData, berr := os.ReadFile(idx.path + ".bak"); berr == nil {
		if bakWorkspaces, berr := decodeWorkspaceIndex(bakData); berr == nil {
			log.Printf("已从 %s 恢复工作区索引(%d 条登记)", workspaceIndexBak, len(bakWorkspaces))
			ctxlog.Emit("", "workspace_index_recovered", map[string]any{"from": workspaceIndexBak, "count": len(bakWorkspaces)})
			idx.Workspaces = bakWorkspaces
			return idx, nil
		}
	}
	log.Printf("工作区索引损坏且无可用备份:本次不写入索引,以免抹掉已有登记")
	return idx, errWorkspaceIndexCorrupt
}

func (idx *workspaceIndex) save() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	// 覆写前留上一版(旧文件本身已损坏时不备份,避免把好备份覆盖成坏数据),
	// 两处写盘都走原子写(tmp + fsync + rename),避免截断留下半截 index.json。
	if old, rerr := os.ReadFile(idx.path); rerr == nil && len(old) > 0 && json.Valid(old) {
		_ = atomicWriteFile(idx.path+".bak", old, 0o644)
	}
	if err := atomicWriteFile(idx.path, data, 0o644); err != nil {
		return err
	}
	invalidateWorkspaceIndexCache()
	return nil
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

// setIfAbsent 登记映射,但**已有登记时保留原值**(与 set 的「无条件覆盖」不同)。
// 返回实际生效的路径。专供「懒创建默认工作区」使用:并发场景下,显式登记
// (ReuseWorkspace / OpenWorkspaceFolder)与懒创建可能同时发生,懒创建是兜底行为,
// 绝不能把已经登记的真实工作区改成 %AppData%\Felix\workspace\<id> 临时目录。
func (idx *workspaceIndex) setIfAbsent(convId, path string) (string, error) {
	workspaceIdxMu.Lock()
	defer workspaceIdxMu.Unlock()
	latest, err := loadWorkspaceIndex()
	if err != nil {
		return "", err
	}
	latest.mu.Lock()
	if p, ok := latest.Workspaces[convId]; ok && p != "" {
		latest.mu.Unlock()
		return p, nil // 已登记:以已登记的为准
	}
	latest.Workspaces[convId] = path
	latest.mu.Unlock()
	if err := latest.save(); err != nil {
		return "", err
	}
	return path, nil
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

/* ---------------- 临时对话 → 永久对话 ---------------- */

// WorkspacePromoteResult 「转为永久对话」的结果(Path = 改名/搬迁后的工作区路径)
type WorkspacePromoteResult struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// isTempWorkspacePath 判定「临时对话的默认工作区」:位于 workspace 根下的直接子目录。
// 历史栏分组按这个口径把这类对话归进「临时对话」组,删除对话时也按它决定是否连带删除文件夹。
// 「转为永久对话」因此必须把文件夹搬出 workspace 根(见 permanentWorkspaceRoot):
// 只要还留在根下,它就仍是临时目录,删对话时会被连带删掉。
func isTempWorkspacePath(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	cp := filepath.Clean(p)
	return strings.EqualFold(filepath.Dir(cp), filepath.Clean(root)) && pathInWorkspace(root, cp)
}

// permanentWorkspaceRoot 返回「原地重命名」时永久对话工作区的存放目录 %AppData%\Felix\projects。
func permanentWorkspaceRoot() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "projects")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

// samePath 词法上是否同一路径(Windows 大小写不敏感)
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// rewritePath 把索引里指向 oldPath 的全部登记改写到 newPath(共享同一工作区的对话一并跟随),
// 并确保 convId 自身登记为 newPath。锁内基于磁盘最新状态合并(同 set)。
func (idx *workspaceIndex) rewritePath(oldPath, newPath, convId string) error {
	workspaceIdxMu.Lock()
	defer workspaceIdxMu.Unlock()
	latest, err := loadWorkspaceIndex()
	if err != nil {
		return err
	}
	changed := false
	latest.mu.Lock()
	for id, p := range latest.Workspaces {
		if samePath(p, oldPath) {
			latest.Workspaces[id] = newPath
			changed = true
		}
	}
	if !samePath(latest.Workspaces[convId], newPath) {
		latest.Workspaces[convId] = newPath
		changed = true
	}
	latest.mu.Unlock()
	if !changed {
		return nil
	}
	return latest.save()
}

// PromoteWorkspace 把临时对话的工作区(位于 workspace 根下的直接子目录)转为永久对话的工作区:
//   - destParent 为空 → 原地重命名:搬进 Felix 自己的持久目录 %AppData%\Felix\projects\<name>
//     (不打乱用户目录,只是换个有意义的名字);
//   - destParent 非空 → 移动并重命名:把整个工作区文件夹搬到 <destParent>\<name>。
//
// 两种方式都不改文件夹里的内容,只搬目录 + 改写 index.json 登记;转完之后它不再是
// 「临时对话」(分组里成为独立项目组,删除对话也不再连带删文件夹)。
func (a *App) PromoteWorkspace(convId, name, destParent string) WorkspacePromoteResult {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return WorkspacePromoteResult{Error: "非法对话 id"}
	}
	rawName := strings.TrimSpace(name)
	if rawName == "" {
		return WorkspacePromoteResult{Error: "请输入新的名称"}
	}
	folder := sanitizeFolderName(rawName)
	cur, ok := workspaceIfRegistered(convId)
	if !ok || cur == "" {
		return WorkspacePromoteResult{Error: "该对话还没有工作区"}
	}
	root, err := workspaceRoot()
	if err != nil {
		return WorkspacePromoteResult{Error: err.Error()}
	}
	if !isTempWorkspacePath(root, cur) {
		return WorkspacePromoteResult{Error: "该对话已经是永久对话"}
	}
	var target string
	if dest := strings.TrimSpace(destParent); dest == "" {
		perm, perr := permanentWorkspaceRoot()
		if perr != nil {
			return WorkspacePromoteResult{Error: perr.Error()}
		}
		target = filepath.Join(perm, folder)
	} else {
		abs, aerr := filepath.Abs(dest)
		if aerr != nil {
			return WorkspacePromoteResult{Error: "目标目录不可用:" + aerr.Error()}
		}
		if info, serr := os.Stat(abs); serr != nil || !info.IsDir() {
			return WorkspacePromoteResult{Error: "目标目录不存在:" + abs}
		}
		// 落在临时工作区根下的目录一律会被当成临时对话(连同删除对话时的连带删除),不接受
		if pathInWorkspace(root, abs) {
			return WorkspacePromoteResult{Error: "不能放在临时工作区目录下,请另选一个目录"}
		}
		target = filepath.Join(abs, folder)
	}
	cur = filepath.Clean(cur)
	if _, serr := os.Stat(target); serr == nil {
		return WorkspacePromoteResult{Error: "目标已存在:" + target}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return WorkspacePromoteResult{Error: "无法创建目标目录:" + err.Error()}
	}
	if err := moveDir(cur, target); err != nil {
		return WorkspacePromoteResult{Error: "移动工作区失败:" + err.Error()}
	}
	if err := (&workspaceIndex{}).rewritePath(cur, target, convId); err != nil {
		// 登记没改成:把文件夹搬回原处,避免「目录搬走了但登记还指着旧路径」
		_ = moveDir(target, cur)
		return WorkspacePromoteResult{Error: "更新工作区登记失败:" + err.Error()}
	}
	return WorkspacePromoteResult{Path: target}
}

// moveDir 把目录 src 整个搬到 dst(含全部内容)。
// 先试 os.Rename(同卷瞬时完成);跨卷(如 C: 的 AppData 搬到 D: 的项目目录)会失败,
// 此时退化为「复制全部内容 → 复制成功后再删源目录」,保证源目录不会在复制失败时被删掉。
func moveDir(src, dst string) error {
	renameErr := os.Rename(src, dst)
	if renameErr == nil {
		return nil
	}
	if err := copyDirTree(src, dst); err != nil {
		_ = os.RemoveAll(dst) // 清掉复制到一半的目标,不留半成品
		return renameErr
	}
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("已复制到新位置,但删除原目录失败: %w", err)
	}
	return nil
}

// copyDirTree 递归复制目录(仅普通文件与子目录;符号链接等特殊文件报错而不是静默跳过)
func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("不支持复制非普通文件:%s", rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFileContents(p, target, info.Mode().Perm())
	})
}

// copyFileContents 流式复制单个文件(不整份读进内存,避免大文件把内存打满)
func copyFileContents(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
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

// SaveAttachment 把展示附件保存到用户选择的位置(弹出保存对话框,复制文件)。
// 仅允许保存当前对话工作区内的文件(工作区所有权)。
func (a *App) SaveAttachment(convId, srcPath string) string {
	/* 只读/导出路径:工作区未登记就当作不可用,绝不在这里懒创建(否则会把
	 * 新对话的工作区登记成临时目录,见 workspaceIfRegistered) */
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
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
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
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
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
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
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		return ""
	}
	// 启动不等待,避免阻塞 UI;跨平台分支与隐藏标志统一由 openDirWithSystem 处理
	openDirWithSystem(ws)
	return ws
}

// OpenDirInExplorer 在系统资源管理器中打开指定目录(设置界面点击技能目录路径等)。
// 目录不存在时返回 false:绝不把不存在的路径交给 explorer(会弹出
// 「Windows 找不到 'xxx' 文件」对话框,见 openpath.go OpenExternal 的说明)。
func (a *App) OpenDirInExplorer(path string) bool {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return false
	}
	openDirWithSystem(path)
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
	real, err := resolveRealAncestor(target)
	if err != nil {
		// fail-closed:解析失败(权限等)也拒绝,不做静默放行
		return fmt.Errorf("拒绝:无法解析目标目录(%v)", err)
	}
	if !realPathInWorkspace(ws, real) {
		return fmt.Errorf("拒绝:目标目录经符号链接指向工作区外")
	}
	return nil
}

// realPathInWorkspace 判断解析后的真实路径是否仍属于工作区。
// 工作区自身可能就是符号链接(如 macOS 的 /var → /private/var、Windows 的
// junction),因此按「原样」与「解析后」两种形式都比较一次,避免误判逃逸。
func realPathInWorkspace(ws, real string) bool {
	if pathInWorkspace(ws, real) {
		return true
	}
	if wsReal, err := resolveRealPath(ws); err == nil {
		return pathInWorkspace(wsReal, real)
	}
	return false
}

// resolveRealAncestor 从 target 的父目录向上找到最近的已存在祖先,返回其真实路径
// (解析 symlink/junction 之后)。secureWriteTarget 与 targetEscapesWorkspace 共用它,
// 保证「是否越界」与「是否需要用户确认」两处判定完全一致。
func resolveRealAncestor(target string) (string, error) {
	dir := filepath.Dir(filepath.Clean(target))
	for {
		if _, err := os.Lstat(dir); err == nil {
			return resolveRealPath(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("未找到已存在的祖先目录")
		}
		dir = parent
	}
}

// resolveRealPath 展开路径里的符号链接与 junction,返回真实路径。
// filepath.EvalSymlinks 只处理符号链接:实测(Go 1.25/Windows)junction 的 Lstat 不带
// ModeSymlink、EvalSymlinks 会原样返回,而 junction 恰恰是普通用户无需特权就能创建的
// 穿透手段,所以这里再用 os.Readlink 逐段补一遍。
func resolveRealPath(p string) (string, error) {
	cur, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	// junction 可能指向另一个 junction,展开结果不稳定就多来几轮(碰环则原样返回)
	for i := 0; i < 4; i++ {
		next, changed := expandJunctions(cur)
		if !changed {
			break
		}
		cur = next
	}
	return cur, nil
}

// expandJunctions 逐段尝试 Readlink,把 reparse point 展开成其目标路径,
// 返回展开结果与是否发生过替换。普通目录 Readlink 报错,跳过即可。
func expandJunctions(p string) (string, bool) {
	vol := filepath.VolumeName(p)
	cur := vol + string(filepath.Separator)
	changed := false
	for _, seg := range strings.Split(strings.TrimPrefix(p, vol), string(filepath.Separator)) {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		tgt, err := os.Readlink(cur)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(tgt) {
			tgt = filepath.Join(filepath.Dir(cur), tgt)
		}
		cur = filepath.Clean(tgt)
		changed = true
	}
	return cur, changed
}

// targetEscapesWorkspace 报告写入目标是否实际逃逸工作区(词法越界,或经 symlink
// 穿透到工作区外)。目标本身是符号链接不算逃逸(那种情况由 secureWriteTarget 直接拒绝)。
// 引擎用它决定是否弹确认条,因此必须与 secureWriteTarget 用同一套真实路径解析,
// 否则会出现「确认条永不出现、错误提示却让用户去点确认条」的死角。
func targetEscapesWorkspace(ws, target string) bool {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	if !pathInWorkspace(ws, target) {
		return true
	}
	real, err := resolveRealAncestor(target)
	if err != nil {
		return true // fail-closed:解析不出来就交给用户确认,不静默放行
	}
	return !realPathInWorkspace(ws, real)
}
