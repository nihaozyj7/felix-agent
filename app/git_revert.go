package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/utils/merkletrie"

	"felix/ctxlog"
)

// snapshotMemoryFiles 备份工作区记忆文件的当前内容(仅当文件确实不存在时跳过;
// 其他读取错误必须上报,否则 restoreMemoryFiles 会把「读取失败」误当成
// 「原本不存在」而删掉用户的 AGENTS.md / MEMORY.md)。
func snapshotMemoryFiles(ws string) (map[string][]byte, error) {
	saved := make(map[string][]byte, len(memoryVCSExcluded))
	for _, name := range memoryVCSExcluded {
		data, err := os.ReadFile(filepath.Join(ws, name))
		if err == nil {
			saved[name] = data
			continue
		}
		if os.IsNotExist(err) {
			continue
		}
		return nil, fmt.Errorf("读取 %s 失败: %w", name, err)
	}
	return saved, nil
}

// restoreMemoryFiles 把暂存的记忆文件写回工作区:
// 原本存在的恢复原内容(HardReset 可能删掉或覆盖成旧版),原本不存在的不允许被回退「复活」。
func restoreMemoryFiles(ws string, saved map[string][]byte) {
	for _, name := range memoryVCSExcluded {
		target := filepath.Join(ws, name)
		if data, ok := saved[name]; ok {
			if cur, err := os.ReadFile(target); err == nil && bytes.Equal(cur, data) {
				continue
			}
			_ = os.MkdirAll(filepath.Dir(target), 0o755)
			// 走 atomicWriteFile(与记忆保存同一落盘方式):回退中途断电不能留半截 MEMORY.md/AGENTS.md
			_ = atomicWriteFile(target, data, 0o644)
			continue
		}
		_ = os.Remove(target)
	}
}

// RevertResult 回退结果
type RevertResult struct {
	Hash  string `json:"hash"` // 回退到的提交 hash
	Ok    bool   `json:"ok"`
	Error string `json:"error"`
	// Restored/Deleted 本次回退写回与删除的已跟踪文件数(未跟踪文件一律不动)
	Restored int `json:"restored"`
	Deleted  int `json:"deleted"`
	// SafeRef 回退前的版本引用(refs/felix/pre-revert/<ts>),供反悔时找回
	SafeRef string `json:"safeRef"`
}

/* ---------------- 回退:逐路径写回,不再用 HardReset ----------------
 *
 * 曾经用 wt.Reset(HardReset)。go-git 的 hard reset 不做任何忽略过滤:它把工作区里
 * 凡是「不在索引里」的文件全删掉 —— node_modules/、dist/、.venv/、用户自己的 .env,
 * 以及 .gitignore 本身(隔离实验实测:22 个条目回退后只剩 2 个)。而「回退到此回复」
 * 是产品主功能,一次点击就能毁掉一个真实项目工作区。
 * 现在改成按 HEAD..target 的 DiffTree 逐路径写回:只动两个版本之间真有差异的
 * 已跟踪路径,未跟踪文件一个都不碰。
 * 不要再改回「给 HardReset 设 wt.Excludes」的写法 —— reset 路径根本不过忽略规则
 * (go-git worktree_status.go 的 includeIgnored 在 HardReset 分支是 false),那是白做。
 */

// revertProtectedNames 回退删除时永不删除的工作区根文件名。
// .gitignore/.gitattributes 是版本管理的「输入」而不是产物:删掉它们会让下一次提交
// 把 node_modules 当源码拉进索引(进而触发规模熔断,版本功能永久失效)。
var revertProtectedNames = []string{".gitignore", ".gitattributes"}

// revertPathProtected 判断相对路径是否禁止被回退删除/覆盖(记忆文件、粘贴材料、忽略口径文件)
func revertPathProtected(rel string) bool {
	if isMemoryVCSExcluded(rel) || isPasteVCSExcluded(rel) {
		return true
	}
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	for _, n := range revertProtectedNames {
		if strings.EqualFold(rel, n) {
			return true
		}
	}
	return false
}

// revertSafePath 校验提交里的路径条目可以安全落到工作区内(绝对路径/上跳一律拒绝,
// 提交内容虽然由我们自己产生,但索引可被外部工具改写,不能当成可信输入)
func revertSafePath(rel string) bool {
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") {
		return false
	}
	clean := path.Clean(filepath.ToSlash(rel))
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// revertWriteBlob 把目标版本的文件内容流式写回工作区(临时文件 + rename 原子落盘)。
// 权限沿用磁盘上的现有权限位,目标不存在时才用提交里的 mode。
func revertWriteBlob(ws string, rel string, blob object.Blob, mode filemode.FileMode) error {
	dst := filepath.Join(ws, filepath.FromSlash(rel))
	/* 回退写回同样要过真实路径校验:中间目录被换成 junction 指向工作区外时,
	 * CreateTemp/Rename 会直接改写外部文件。 */
	if err := secureWriteTarget(ws, dst); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if mode == filemode.Executable {
		perm = 0o755
	}
	if info, err := os.Stat(dst); err == nil {
		perm = info.Mode().Perm()
	}
	r, err := blob.Reader()
	if err != nil {
		return err
	}
	defer r.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".felix-revert-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// revertPruneDirs 删掉回退后变空的父目录(只向上到工作区根为止)
func revertPruneDirs(ws, rel string) {
	dir := filepath.Dir(filepath.Join(ws, filepath.FromSlash(rel)))
	root := filepath.Clean(ws)
	for {
		dir = filepath.Clean(dir)
		if dir == root || !strings.HasPrefix(dir, root+string(filepath.Separator)) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return // 非空或无权删除:停在这里
		}
		dir = filepath.Dir(dir)
	}
}

// revertSyncPaths 把工作区里「head..target 有差异的已跟踪路径」同步为 target 的内容。
// 返回写回与删除的路径数;未跟踪文件不参与,也不会被删除。
func revertSyncPaths(repo *git.Repository, ws string, wt *git.Worktree, headCommit, targetCommit *object.Commit) (restored, deleted int, err error) {
	fromTree, err := headCommit.Tree()
	if err != nil {
		return 0, 0, err
	}
	toTree, err := targetCommit.Tree()
	if err != nil {
		return 0, 0, err
	}
	changes, err := object.DiffTree(fromTree, toTree)
	if err != nil {
		return 0, 0, err
	}
	// 索引改动统一在收尾落盘一次(与提交侧同一套:逐路径写回是长尾主因)
	addWT, flushIndex, _ := batchWorktree(repo, wt)
	for _, ch := range changes {
		act, aerr := ch.Action()
		if aerr != nil {
			continue
		}
		switch act {
		case merkletrie.Delete:
			rel := ch.From.Name
			if revertPathProtected(rel) || !revertSafePath(rel) {
				continue
			}
			dst := filepath.Join(ws, filepath.FromSlash(rel))
			/* 目标路径经符号链接/junction 指向工作区外时不删:回退只该动工作区内的文件 */
			if serr := secureWriteTarget(ws, dst); serr != nil {
				continue
			}
			_, _ = addWT.Remove(rel)
			if rerr := os.Remove(dst); rerr == nil {
				deleted++
				revertPruneDirs(ws, rel)
			}
		case merkletrie.Insert, merkletrie.Modify:
			rel := ch.To.Name
			if revertPathProtected(rel) || !revertSafePath(rel) {
				continue
			}
			if !ch.To.TreeEntry.Mode.IsFile() {
				continue
			}
			f, ferr := toTree.File(rel)
			if ferr != nil {
				continue
			}
			if werr := revertWriteBlob(ws, rel, f.Blob, ch.To.TreeEntry.Mode); werr != nil {
				return restored, deleted, werr
			}
			if aerr2 := addWT.AddWithOptions(&git.AddOptions{Path: rel, SkipStatus: true}); aerr2 != nil {
				return restored, deleted, aerr2
			}
			restored++
		}
	}
	/* 上面只同步了「两个版本之间存在差异」的路径,但回退的语义是「工作区等于该版本」:
	 * 提交之后用户手工改过、还没提交的已跟踪文件也必须恢复,否则回退到最新那条回复
	 * (target == HEAD,没有版本差异)会什么都不做,而旧实现(HardReset)是恢复的。 */
	n, err := revertRestoreTracked(repo, ws, toTree, addWT)
	restored += n
	if err != nil {
		return restored, deleted, err
	}
	if err := flushIndex(); err != nil {
		return restored, deleted, err
	}
	return restored, deleted, nil
}

// revertRestoreTracked 把「工作区内容与 target 版本不一致的已跟踪文件」恢复成 target 内容。
// 走 stat 快速路径(大小 + mtime 与索引条目一致就跳过),只在两者不匹配时才读内容算哈希,
// 因此几万个文件的仓库也只是几万次 stat。
func revertRestoreTracked(repo *git.Repository, ws string, targetTree *object.Tree, addWT *git.Worktree) (int, error) {
	idx, err := repo.Storer.Index()
	if err != nil {
		return 0, nil // 没有索引:退化成「只同步版本差异」,不阻断回退
	}
	entries := make(map[string]*index.Entry, len(idx.Entries))
	for _, e := range idx.Entries {
		entries[e.Name] = e
	}
	restored := 0
	err = targetTree.Files().ForEach(func(f *object.File) error {
		name := f.Name
		if revertPathProtected(name) || !revertSafePath(name) {
			return nil
		}
		if !f.Mode.IsFile() {
			return nil
		}
		dst := filepath.Join(ws, filepath.FromSlash(name))
		info, serr := os.Stat(dst)
		if serr == nil && info.IsDir() {
			return nil
		}
		need := true
		if e, ok := entries[name]; ok && serr == nil {
			if e.Size == uint32(info.Size()) && e.ModifiedAt.Equal(info.ModTime()) {
				return nil // stat 快速路径:大小与 mtime 都没变 → 未改动
			}
			if e.Size == uint32(info.Size()) {
				// 大小相同但 mtime 变了:读内容比哈希,避免「只是被 touch 过」时重写
				if data, rerr := os.ReadFile(dst); rerr == nil {
					if plumbing.ComputeHash(plumbing.BlobObject, data) == e.Hash {
						return nil
					}
				}
			}
		}
		if !need {
			return nil
		}
		if werr := revertWriteBlob(ws, name, f.Blob, f.Mode); werr != nil {
			return werr
		}
		if aerr := addWT.AddWithOptions(&git.AddOptions{Path: name, SkipStatus: true}); aerr != nil {
			return aerr
		}
		restored++
		return nil
	})
	return restored, err
}

// RevertWorkspaceCode 只把工作区文件回退到指定版本,不改动对话快照。
// 供「回退到此回复」使用:对话截断到哪条消息由前端按消息决定,这里只负责代码。
func (a *App) RevertWorkspaceCode(convId, hash string) RevertResult {
	// 与提交共用同一把锁:回退过程中不能被另一个提交穿插
	unlock := lockConvWrite(convId)
	defer unlock()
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
	/* 熔断对话不提供回退:熔断意味着工作区规模超限、索引已冻结,
	 * 此时「回退」的删除面最大(它按冻结的旧索引判断哪些文件该删),
	 * 提交侧早就不再做快照,回退语义已不可信。 */
	if reason := shadowRepoDisabledReason(convId); reason != "" {
		return RevertResult{Error: "内置版本管理已关闭(" + reason + "),无法回退"}
	}
	// 兼容短 hash 与旧数据(ResolveRevision 同时支持完整/缩写 hash)
	target, err := repo.ResolveRevision(plumbing.Revision(hash))
	if err != nil || target == nil {
		return RevertResult{Error: "该版本不存在,无法回退"}
	}
	targetCommit, err := repo.CommitObject(*target)
	if err != nil {
		return RevertResult{Error: "该版本不存在,无法回退"}
	}
	headRef, err := repo.Head()
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	headCommit, err := repo.CommitObject(headRef.Hash())
	if err != nil {
		return RevertResult{Error: "该对话尚无版本历史"}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return RevertResult{Error: err.Error()}
	}
	// 安全引用:回退前把当前 HEAD 记下来,用户反悔时还能找回回退前的版本
	safeRef := fmt.Sprintf("refs/felix/pre-revert/%d", time.Now().Unix())
	if err := repo.Storer.SetReference(plumbing.NewHashReference(plumbing.ReferenceName(safeRef), headRef.Hash())); err != nil {
		safeRef = "" // 记不下就继续:安全引用是兜底,不是回退的前置条件
	}
	saved, snapErr := snapshotMemoryFiles(ws)
	if snapErr != nil {
		return RevertResult{Error: "回退未执行:无法备份记忆文件(" + snapErr.Error() + ")"}
	}
	savedPastes := snapshotPasteFiles(ws)
	restored, deleted, err := revertSyncPaths(repo, ws, wt, headCommit, targetCommit)
	restoreMemoryFiles(ws, saved)
	restorePasteFiles(convId, ws, savedPastes)
	if err != nil {
		// 已写回的部分不会自动反悔:把安全引用一并报出来,便于人工恢复
		ctxlog.Emit(convId, "revert_partial_fail", map[string]any{
			"err": err.Error(), "restored": restored, "deleted": deleted, "safeRef": safeRef,
		})
		if safeRef != "" {
			return RevertResult{Error: "回退未能完成:" + err.Error() + "(回退前的版本已保存在 " + safeRef + ")", Restored: restored, Deleted: deleted, SafeRef: safeRef}
		}
		return RevertResult{Error: "回退未能完成:" + err.Error(), Restored: restored, Deleted: deleted}
	}
	/* HEAD 指向目标版本。用分支引用名而不是 HEAD 本身:HEAD 通常是符号引用
	 * (refs/heads/master),直接写 HEAD 会把它变成 detached,之后提交会分叉。 */
	if err := repo.Storer.SetReference(plumbing.NewHashReference(headRef.Name(), *target)); err != nil {
		return RevertResult{Error: "回退后无法更新版本指针:" + err.Error(), Restored: restored, Deleted: deleted, SafeRef: safeRef}
	}
	return RevertResult{Hash: target.String(), Ok: true, Restored: restored, Deleted: deleted, SafeRef: safeRef}
}
