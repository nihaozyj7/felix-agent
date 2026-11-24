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
	// 命令执行:可能改动任意文件,提交时改用遍历兜底
	if name == shellToolName() {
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
