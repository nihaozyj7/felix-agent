package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"felix/ctxlog"
)

/* ================= 工作区索引 workspace/index.json =================
 *
 * convId → 工作区路径的唯一登记表,持久化在 %AppData%\Felix\workspace\index.json。
 * 它是全项目唯一「丢了就不可自愈」的登记表:前端 UI 状态里的 workspace 只是镜像,
 * 对话的 system prompt 与工具路径全部只认它。读写口径(原子写 + .bak 回读 +
 * 读侧不吞错 + 锁内按盘上最新状态合并)全在本文件,改动前先读函数上的注释。
 */

const workspaceIndexFile = "index.json"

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
