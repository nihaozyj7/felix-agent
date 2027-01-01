package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
)

/* ================= 对话级脏文件记录 =================
 *
 * 引擎的 ChangedFiles 是「请求级」的:每次 Run 新建一个空列表,请求结束即随
 * ctx 丢弃。而版本提交发生在对话结束后由前端单独发起(RPC 没有 agent ctx),
 * 所以这里按对话维护一份自己的记录:
 *
 *   paths   —— 本轮 write/edit 精确写过的文件(相对工作区路径)
 *   unknown —— 本轮执行过命令工具(动作可能改任意文件)
 *
 * 提交时,「有精确路径且没有未知改动」就直接用这份清单当候选,免去遍历整个
 * 工作区(几万文件时遍历本身也要几百毫秒);否则回退到 mtime 预筛兜底。
 * 记录在 takeDirty 时清空,保证每轮互相独立。
 */

type convDirtyState struct {
	paths   []string
	unknown bool
}

var (
	dirtyMu     sync.Mutex
	dirtyStates = map[string]*convDirtyState{}
)

// noteDirtyPath 登记一个被写工具精确改过的文件(相对工作区路径,去重)
func noteDirtyPath(convId, rel string) {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	if convId == "" || rel == "" || rel == "." || rel == ".." {
		return
	}
	if strings.HasPrefix(rel, "../") {
		return // 工作区外的改动不进影子仓库
	}
	dirtyMu.Lock()
	defer dirtyMu.Unlock()
	st := dirtyStates[convId]
	if st == nil {
		st = &convDirtyState{}
		dirtyStates[convId] = st
	}
	for _, p := range st.paths {
		if p == rel {
			return
		}
	}
	st.paths = append(st.paths, rel)
}

// noteDirtyUnknown 标记「本轮有无法精确追踪目标的写操作」,提交时改用遍历兜底
func noteDirtyUnknown(convId string) {
	if convId == "" {
		return
	}
	dirtyMu.Lock()
	defer dirtyMu.Unlock()
	st := dirtyStates[convId]
	if st == nil {
		st = &convDirtyState{}
		dirtyStates[convId] = st
	}
	st.unknown = true
}

// takeDirty 取出并清空该对话的脏记录
func takeDirty(convId string) (paths []string, unknown bool) {
	if convId == "" {
		return nil, false
	}
	dirtyMu.Lock()
	defer dirtyMu.Unlock()
	st := dirtyStates[convId]
	if st == nil {
		return nil, false
	}
	delete(dirtyStates, convId)
	return st.paths, st.unknown
}

// noteToolWorkspaceChange 工具执行成功后登记对工作区的改动(供版本提交使用)。
// 只有写工具与命令执行会影响工作区,其余工具(ls/read/grep/web_fetch...)直接返回。
func (a *App) noteToolWorkspaceChange(ctx context.Context, name string, args json.RawMessage) {
	convId := ctxConvId(ctx)
	if convId == "" {
		return
	}
	/* 协同 agent 写过的文件也属于主对话工作区的改动:脏路径必须记在主对话名下。
	 * 否则这些路径记在 cl-* 桶里,主对话提交时 takeDirty(主对话) 永远取不到 ——
	 * 协同产出长期停在「未跟踪」,既进不了版本历史,又会被下一次回退(它只按
	 * 已跟踪路径判断)当成遗留垃圾,清理时整批丢掉。映射口径与 workspaceFor 一致。 */
	if main, ok := collabOwnerConv(convId); ok {
		convId = main
	}
	// 命令执行:可能改动任意文件,提交时改用遍历兜底
	// 判定走 isShellTool(连同旧工具名 run_command),不要自己比 shellToolName:
	// 历史重放旧名时漏判会让本轮命令改动不进脏路径,下次回退把它当遗留物整批丢掉。
	if isShellTool(name) {
		noteDirtyUnknown(convId)
		return
	}
	switch name {
	case "write", "edit":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(args, &p); err != nil {
			noteDirtyUnknown(convId)
			return
		}
		full := strings.TrimSpace(p.Path)
		if full == "" {
			return
		}
		ws := ctxWorkspace(ctx)
		if !filepath.IsAbs(full) {
			if ws == "" {
				noteDirtyUnknown(convId)
				return
			}
			full = filepath.Join(ws, full)
		}
		rel, err := filepath.Rel(ws, full)
		if err != nil || strings.HasPrefix(rel, "..") {
			noteDirtyUnknown(convId)
			return
		}
		noteDirtyPath(convId, rel)
	}
}
