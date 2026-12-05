package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

/* ================= 输入区 @ 引用的工作区文件清单 =================
 *
 * 输入框里打 `@` 时前端要一份「当前对话工作区里有什么」的候选清单,
 * 拿到后在前端本地做过滤(@ 每敲一个字符都问一次后端太浪费 IPC)。
 * 口径与 ls 工具一致:内置忽略清单 + 用户级排除 + 工作区根 .gitignore,
 * 跳过 .git 内部、依赖目录子树、对话快照文件;记忆文件(AGENTS.md/MEMORY.md)照常可见。
 * 条目数触顶时置 truncated 并如实告诉前端,不让用户以为「工作区里只有这些」。
 */

// WorkspaceFileEntry 工作区里的一个条目(路径相对工作区根;目录以 / 结尾)
type WorkspaceFileEntry struct {
	Rel   string `json:"rel"`
	IsDir bool   `json:"isDir"`
}

// WorkspaceFileList @ 补全用的工作区清单
type WorkspaceFileList struct {
	// 工作区绝对路径(前端据此把选中的相对路径拼成绝对路径交给附件链路)
	Root      string               `json:"root"`
	Entries   []WorkspaceFileEntry `json:"entries"`
	Truncated bool                 `json:"truncated"`
	Error     string               `json:"error"`
}

// workspaceFileListLimit 候选清单条目上限:大项目也够 @ 到绝大多数文件,
// 又不至于把整棵目录树送进前端内存。
const workspaceFileListLimit = 2000

// ListWorkspaceFiles 列出当前对话工作区里的文件与文件夹(供输入框 @ 引用)。
// 只读、不做内容读取:前端选中后仍走既有的附件链路(发送时只带绝对路径)。
func (a *App) ListWorkspaceFiles(convId string) WorkspaceFileList {
	out := WorkspaceFileList{Entries: []WorkspaceFileEntry{}}
	if strings.TrimSpace(convId) == "" {
		out.Error = "新对话还没有工作区,发送第一条消息后再 @ 引用文件"
		return out
	}
	ws, ok := workspaceIfRegistered(convId)
	if !ok || ws == "" {
		out.Error = "当前对话还没有工作区"
		return out
	}
	out.Root = ws
	if st, serr := os.Stat(ws); serr != nil || !st.IsDir() {
		out.Error = "工作区目录不存在"
		return out
	}
	var matcher gitignore.Matcher
	if m, merr := loadGitignoreMatcher(ws); merr == nil && m != nil {
		matcher = m
	}
	_ = filepath.WalkDir(ws, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil // 跳过无法访问的条目
		}
		if p == ws {
			return nil
		}
		rel, rerr := filepath.Rel(ws, p)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			// git 内部目录与依赖目录:既不展示也不下钻(与 ls 一致)
			if d.Name() == ".git" || isSkipDir(d.Name()) {
				return filepath.SkipDir
			}
		} else if d.Name() == convSnapshotFile {
			// 对话快照是本程序私有数据,不该被 @ 到
			return nil
		}
		if matcher != nil && matcher.Match(strings.Split(relSlash, "/"), d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out.Entries) >= workspaceFileListLimit {
			out.Truncated = true
			return filepath.SkipAll
		}
		name := relSlash
		if d.IsDir() {
			name += "/"
		}
		out.Entries = append(out.Entries, WorkspaceFileEntry{Rel: name, IsDir: d.IsDir()})
		return nil
	})
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Rel < out.Entries[j].Rel })
	return out
}
