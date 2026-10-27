package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

/* ================= 版本管理:内置回退 git(影子仓库) =================
 *
 * 每个对话有一个内置回退 git 仓库(懒初始化),元数据(objects/refs 等)位于
 * %AppData%\bee\git\<convId>,工作区目录本身不生成 .git —— 与用户自身的版本管理
 * 完全隔离。agent 对话完成(有文件修改)时,前端调用 CommitWorkspace 把工作区文件
 * 改动提交一次,并把对话快照关联到该提交(存于 git 目录 snapshots/<hash>.json)。
 * 用户可以查看提交历史并回退——回退同时恢复当时的代码(工作区文件)与对话快照
 * (前端据此恢复对话消息)。对话快照与 git 元数据均为程序自身数据,均不落在工作区。
 */

const convSnapshotFile = "conversation.json"

// ConvSnapshot 对话快照(存于 %AppData%\bee\conversations\<convId>.json,工作区外)
type ConvSnapshot struct {
	ConvId   string          `json:"convId"`
	Title    string          `json:"title"`
	Summary  string          `json:"summary"`
	Time     string          `json:"time"`
	Messages json.RawMessage `json:"messages"` // 前端 ChatMessage[] 原始数据
}

/* ---------------- git 仓库操作 ---------------- */

// gitDirFor 返回对话内置回退 git 的元数据目录(%AppData%\bee\git\<convId>)。
// 与工作区分离:工作区目录内不生成 .git,避免与用户自身的版本管理冲突。
func gitDirFor(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "git", safeConvID(convId)), nil
}

// convSnapshotPath 返回对话消息快照的磁盘路径(%AppData%\bee\conversations\<convId>.json)。
// 快照是程序自身数据,不落在工作区(工作区仅供 agent/用户使用)。
func convSnapshotPath(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "conversations", safeConvID(convId)+".json"), nil
}

// commitSnapshotPath 返回某提交关联的对话快照路径(%AppData%\bee\git\<convId>\snapshots\<hash>.json)。
// CommitWorkspace 提交成功后把当次快照写到此处,RevertWorkspace 据此恢复对话。
// hash 为 CommitWorkspace 生成的提交 hash,或 RevertWorkspace 已通过 Reset 校验的合法提交 hash。
func commitSnapshotPath(convId, hash string) (string, error) {
	gitDir, err := gitDirFor(convId)
	if err != nil {
		return "", err
	}
	return filepath.Join(gitDir, "snapshots", hash+".json"), nil
}

// openWorkspaceRepo 以「元数据在 gitDir、工作区在 ws」的方式打开回退仓库。
// 仓库尚未初始化(HEAD 不存在)时返回 git.ErrRepositoryNotExists。
func openWorkspaceRepo(ws, gitDir string) (*git.Repository, error) {
	s := filesystem.NewStorage(osfs.New(gitDir), cache.NewObjectLRUDefault())
	return git.Open(s, osfs.New(ws))
}

// ensureGitRepo 懒初始化对话的回退 git 仓库,返回 *git.Repository。
// 采用「影子仓库」:git 元数据(objects/refs 等)在 gitDir,工作区在 ws,
// 工作区目录内不生成 .git,与用户自身的版本管理隔离。
func ensureGitRepo(ws, gitDir string) (*git.Repository, error) {
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		return nil, err
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err == git.ErrRepositoryNotExists {
		// 首次:以 bare 方式初始化(storage 不带 worktree),再带 worktree 打开
		s := filesystem.NewStorage(osfs.New(gitDir), cache.NewObjectLRUDefault())
		if _, err := git.Init(s, nil); err != nil {
			return nil, err
		}
		return openWorkspaceRepo(ws, gitDir)
	}
	return repo, err
}

// CommitResult 提交结果
type CommitResult struct {
	Hash      string `json:"hash"`      // 提交 hash(无改动时为 "")
	Committed bool   `json:"committed"` // 是否产生了新提交
	Ok        bool   `json:"ok"`        // 保存/提交是否成功(CommitWorkspace 恒 true)
	Message   string `json:"message"`
	// Diff 本轮对话的文件变更(提交后对比父提交生成;无改动/首次提交时为 nil)。
	// 仅本轮展示,不随对话消息持久化。
	Diff *WorkspaceDiff `json:"diff,omitempty"`
}

/* ---------------- 对话持久化:消息正文走磁盘,localStorage 只存索引 ---------------- */

// SaveConversation 把对话消息快照写入 %AppData%\bee\conversations\<convId>.json
// (仅写盘,不提交 git,供前端频繁持久化;版本提交仍由 CommitWorkspace 在对话完成时负责)。
// Ok=true 表示写盘成功;失败时前端不记录"已保存"引用,下次变更可重试。
func (a *App) SaveConversation(convId, title, summary string, messages json.RawMessage) CommitResult {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return CommitResult{Ok: false, Message: "快照目录不可用"}
	}
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
		return CommitResult{Ok: false, Message: "快照目录不可用"}
	}
	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: time.Now().Format("2006-01-02 15:04"), Messages: messages}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return CommitResult{Ok: false, Message: "快照序列化失败"}
	}
	if err := os.WriteFile(snapPath, data, 0o644); err != nil {
		return CommitResult{Ok: false, Message: "快照写入失败"}
	}
	return CommitResult{Ok: true, Message: "已保存"}
}

// LoadConversation 读取对话消息快照;无快照时返回空对象(前端按空对话处理)。
func (a *App) LoadConversation(convId string) ConvSnapshot {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return ConvSnapshot{}
	}
	var snap ConvSnapshot
	if data, err := os.ReadFile(snapPath); err == nil {
		_ = json.Unmarshal(data, &snap)
	}
	return snap
}

// CommitWorkspace 把对话快照与工作区文件改动一起提交。
// 前端在每次对话完成(agent 或普通流式)后调用;无改动时不产生空提交。
func (a *App) CommitWorkspace(convId, title, summary string, messages json.RawMessage) CommitResult {
	ws, err := workspaceFor(convId)
	if err != nil {
		return CommitResult{Message: "工作区不可用"}
	}
	// 写对话快照(程序数据,存工作区外)
	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: time.Now().Format("2006-01-02 15:04"), Messages: messages}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return CommitResult{Message: "快照序列化失败"}
	}
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return CommitResult{Message: "快照目录不可用"}
	}
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
		return CommitResult{Message: "快照目录不可用"}
	}
	if err := os.WriteFile(snapPath, data, 0o644); err != nil {
		return CommitResult{Message: "快照写入失败"}
	}

	gitDir, err := gitDirFor(convId)
	if err != nil {
		return CommitResult{Message: "git 目录不可用"}
	}
	repo, err := ensureGitRepo(ws, gitDir)
	if err != nil {
		return CommitResult{Message: "git 仓库初始化失败:" + err.Error()}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return CommitResult{Message: err.Error()}
	}
	// 先看有没有实质改动,无改动直接跳过(避免对大型工作区全量 add + 提交)
	st, err := wt.Status()
	if err != nil {
		return CommitResult{Message: err.Error()}
	}
	if st.IsClean() {
		head, _ := repo.Head()
		h := ""
		if head != nil {
			// 返回完整 hash(前端把它记到该条回复上,供「回退到此回复」精确 reset)
			h = head.Hash().String()
		}
		return CommitResult{Hash: h, Committed: false, Ok: true, Message: "无改动,跳过提交"}
	}
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		return CommitResult{Message: "git add 失败:" + err.Error()}
	}

	title = strings.TrimSpace(title)
	if title == "" {
		title = "对话更新"
	}
	if len([]rune(title)) > 40 {
		title = string([]rune(title)[:40])
	}
	msg := "对话: " + title
	now := time.Now()
	hash, err := wt.Commit(msg, &git.CommitOptions{
		Author: &object.Signature{Name: "bee", Email: "agent@bee.local", When: now},
	})
	if err != nil {
		return CommitResult{Message: "提交失败:" + err.Error()}
	}
	// 提交成功后计算本轮文件变更(对比父提交),供前端展示在对话末尾
	diff := workspaceDiffFor(repo, hash)
	// 把本次对话快照关联到该提交(供回退恢复对话);写失败不阻塞提交结果
	if csPath, cerr := commitSnapshotPath(convId, hash.String()); cerr == nil {
		if err := os.MkdirAll(filepath.Dir(csPath), 0o755); err == nil {
			_ = os.WriteFile(csPath, data, 0o644)
		}
	}
	return CommitResult{Hash: hash.String(), Committed: true, Ok: true, Message: msg, Diff: diff}
}

/* ---------------- 对话结束 diff:提交后对比父提交生成 ---------------- */

// FileDiff 单个文件的变更信息(展示在对话末尾的「本轮文件变更」卡片中)
type FileDiff struct {
	Path      string `json:"path"`      // 相对工作区路径(/ 分隔)
	Added     int    `json:"added"`     // 新增行数
	Removed   int    `json:"removed"`   // 删除行数
	Diff      string `json:"diff"`      // unified diff 文本(可能截断;二进制文件为空)
	Truncated bool   `json:"truncated"` // diff 文本是否被截断
}

// WorkspaceDiff 一轮对话的文件变更汇总
type WorkspaceDiff struct {
	Files []FileDiff `json:"files"`
	Total int        `json:"total"` // 变更文件总数
}

// diffTextLimit 单个文件 diff 文本的最大长度(rune),超过截断,防止对话末尾刷屏
const diffTextLimit = 40000

// workspaceDiffFor 计算指定提交相对其父提交的文件变更;首次提交(无父)返回 nil。
func workspaceDiffFor(repo *git.Repository, hash plumbing.Hash) *WorkspaceDiff {
	commit, err := repo.CommitObject(hash)
	if err != nil || commit.NumParents() == 0 {
		return nil
	}
	parent, err := commit.Parent(0)
	if err != nil {
		return nil
	}
	fromTree, err := parent.Tree()
	if err != nil {
		return nil
	}
	toTree, err := commit.Tree()
	if err != nil {
		return nil
	}
	changes, err := object.DiffTree(fromTree, toTree)
	if err != nil {
		return nil
	}
	wd := &WorkspaceDiff{}
	for _, ch := range changes {
		path := ch.To.Name
		if path == "" {
			path = ch.From.Name // 删除的文件只有 From
		}
		patch, err := ch.Patch()
		if err != nil {
			continue
		}
		text := patch.String()
		// 二进制或无法生成文本 diff 的文件:只报文件名,不展开内容
		if strings.Contains(text, "Binary files") || strings.ContainsRune(text, '\x00') {
			wd.Files = append(wd.Files, FileDiff{Path: path})
			continue
		}
		added, removed := diffLineCounts(text)
		truncated := false
		if n := len([]rune(text)); n > diffTextLimit {
			text = string([]rune(text)[:diffTextLimit]) + "\n…(diff 过长,已截断)"
			truncated = true
		}
		wd.Files = append(wd.Files, FileDiff{Path: path, Added: added, Removed: removed, Diff: text, Truncated: truncated})
	}
	sort.Slice(wd.Files, func(i, j int) bool { return wd.Files[i].Path < wd.Files[j].Path })
	wd.Total = len(wd.Files)
	return wd
}

// diffLineCounts 从 unified diff 文本统计新增/删除行数(排除 ---/+++ 头)
func diffLineCounts(text string) (added, removed int) {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return
}

// WorkspaceCommit 一条提交记录
type WorkspaceCommit struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Message string `json:"message"`
	When    string `json:"when"`
	Files   int    `json:"files"`
}

// ListWorkspaceCommits 列出工作区的提交历史(新→旧)
func (a *App) ListWorkspaceCommits(convId string) []WorkspaceCommit {
	ws, err := workspaceFor(convId)
	if err != nil {
		return nil
	}
	gitDir, err := gitDirFor(convId)
	if err != nil {
		return nil
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		return nil // 尚无仓库 → 无提交
	}
	iter, err := repo.Log(&git.LogOptions{})
	if err != nil {
		return nil
	}
	defer iter.Close()
	var out []WorkspaceCommit
	_ = iter.ForEach(func(c *object.Commit) error {
		if len(out) >= 50 {
			return nil
		}
		files := 0
		if st, err := c.Stats(); err == nil {
			files = len(st)
		}
		out = append(out, WorkspaceCommit{
			Hash:    c.Hash.String(),
			Short:   c.Hash.String()[:7],
			Message: c.Message,
			When:    c.Committer.When.Local().Format("2006-01-02 15:04"),
			Files:   files,
		})
		return nil
	})
	return out
}

// RevertResult 回退结果
type RevertResult struct {
	Hash     string        `json:"hash"` // 回退到的提交 hash
	Ok       bool          `json:"ok"`
	Error    string        `json:"error"`
	Snapshot *ConvSnapshot `json:"snapshot,omitempty"` // 该提交的对话快照(前端恢复对话用)
}

// RevertWorkspace 把工作区回退到指定提交(硬回退),返回该提交的对话快照。
func (a *App) RevertWorkspace(convId, hash string) RevertResult {
	ws, err := workspaceFor(convId)
	if err != nil {
		return RevertResult{Error: "工作区不可用"}
	}
	gitDir, err := gitDirFor(convId)
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return RevertResult{Error: err.Error()}
	}
	if err := wt.Reset(&git.ResetOptions{Commit: plumbing.NewHash(hash), Mode: git.HardReset}); err != nil {
		return RevertResult{Error: "回退失败:" + err.Error()}
	}
	// 读取该提交关联的对话快照(工作区外 snapshots/<hash>.json),并同步当前快照
	var snap *ConvSnapshot
	if csPath, cerr := commitSnapshotPath(convId, hash); cerr == nil {
		if data, err := os.ReadFile(csPath); err == nil {
			var s ConvSnapshot
			if json.Unmarshal(data, &s) == nil {
				snap = &s
				if curPath, _ := convSnapshotPath(convId); curPath != "" {
					if err := os.MkdirAll(filepath.Dir(curPath), 0o755); err == nil {
						_ = os.WriteFile(curPath, data, 0o644)
					}
				}
			}
		}
	}
	return RevertResult{Hash: hash, Ok: true, Snapshot: snap}
}

// RevertWorkspaceCode 只把工作区文件硬回退到指定版本,不改动对话快照。
// 供「回退到此回复」使用:对话截断到哪条消息由前端按消息决定,这里只负责代码。
func (a *App) RevertWorkspaceCode(convId, hash string) RevertResult {
	if strings.TrimSpace(hash) == "" {
		return RevertResult{Error: "该回复没有对应的版本"}
	}
	ws, err := workspaceFor(convId)
	if err != nil {
		return RevertResult{Error: "工作区不可用"}
	}
	gitDir, err := gitDirFor(convId)
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	// 兼容短 hash 与旧数据(ResolveRevision 同时支持完整/缩写 hash)
	target, err := repo.ResolveRevision(plumbing.Revision(hash))
	if err != nil || target == nil {
		return RevertResult{Error: "该版本不存在,无法回退"}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return RevertResult{Error: err.Error()}
	}
	if err := wt.Reset(&git.ResetOptions{Commit: *target, Mode: git.HardReset}); err != nil {
		return RevertResult{Error: "回退失败:" + err.Error()}
	}
	return RevertResult{Hash: target.String(), Ok: true}
}

// WorkspaceStatus 工作区当前 git 状态(未提交改动数)
type WorkspaceStatus struct {
	IsRepo  bool     `json:"isRepo"`
	Changed int      `json:"changed"` // 未提交改动文件数
	Files   []string `json:"files"`
}

// GetWorkspaceStatus 返回工作区是否有未提交改动(供前端显示提示)
func (a *App) GetWorkspaceStatus(convId string) WorkspaceStatus {
	ws, err := workspaceFor(convId)
	if err != nil {
		return WorkspaceStatus{}
	}
	gitDir, err := gitDirFor(convId)
	if err != nil {
		return WorkspaceStatus{}
	}
	repo, err := openWorkspaceRepo(ws, gitDir)
	if err != nil {
		return WorkspaceStatus{}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return WorkspaceStatus{}
	}
	st, err := wt.Status()
	if err != nil {
		return WorkspaceStatus{IsRepo: true}
	}
	var files []string
	for f, s := range st {
		if s.Worktree != git.Unmodified || s.Staging != git.Unmodified {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return WorkspaceStatus{IsRepo: true, Changed: len(files), Files: files}
}
