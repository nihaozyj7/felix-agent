package main

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

/* ================= 提交候选集(mtime 预筛) =================
 *
 * go-git 的 Worktree.Status() 不信任索引里的 stat 缓存,会把工作区每个文件
 * 读出来算 SHA-1;AddOptions{All:true} 同样是全量重算。工作区有几万文件时
 * (解包后的 APK、依赖目录)每轮对话结束都要读上 GB 内容,这是提交卡顿的主因。
 *
 * 这里改成分两步,读盘量从「全部文件内容」降到「只读变化的文件」:
 *   1) stat 预筛:遍历工作区只看 mtime,挑出上次提交之后动过的文件;
 *   2) index 反查:索引里有、磁盘上已经没有的,作为删除候选。
 * 只有这些候选会被真正读内容算哈希,其余文件一个字节都不读。
 * 忽略规则与影子仓库保持同一份口径(内置默认清单 / 用户 .gitignore / 用户级排除 / 程序自有排除)。
 */

// candidateMtimeSlack mtime 比较的宽容量。文件系统时间戳精度、以及「提交发生在
// 修改之后的同一秒」都会让边界上的改动被漏掉,所以往回放宽 2 秒,宁可多算几个。
const candidateMtimeSlack = 2 * time.Second

// workspaceIgnore 逐层累积 .gitignore 规则的遍历器。
// git 的忽略规则是目录作用域的:子目录 .gitignore 只影响该子树,
// 所以递归进出目录时要对应地压栈/弹栈。
type workspaceIgnore struct {
	root     string
	patterns []gitignore.Pattern
}

func newWorkspaceIgnore(root string, base []gitignore.Pattern) *workspaceIgnore {
	return &workspaceIgnore{root: root, patterns: append([]gitignore.Pattern{}, base...)}
}

// readDirIgnorePatterns 读取单个目录的 .gitignore(不递归),规则经 domain(该目录
// 相对工作区根的路径段)限定作用域。刻意不用 gitignore.ReadPatterns:它会独立地把
// 整棵树再遍历一遍去找 .gitignore,且不知道内置/用户忽略规则,必然整个钻进
// node_modules —— 依赖目录被走两遍正是提交卡顿的一半来源。
func readDirIgnorePatterns(dir string, parts []string) []gitignore.Pattern {
	f, err := os.Open(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []gitignore.Pattern
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, gitignore.ParsePattern(line, parts))
	}
	return out
}

// walk 递归遍历 dir,对每个未被忽略的文件调用 fn(rel, info)。
// rel 是相对工作区、以 / 分隔的路径。
func (w *workspaceIgnore) walk(dir string, parts []string, fn func(rel string, info fs.FileInfo)) {
	mark := len(w.patterns)
	if pats := readDirIgnorePatterns(dir, parts); len(pats) > 0 {
		w.patterns = append(w.patterns, pats...)
	}
	defer func() { w.patterns = w.patterns[:mark] }()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	matcher := gitignore.NewMatcher(w.patterns)
	for _, e := range entries {
		name := e.Name()
		// 影子仓库的工作区里不该出现 .git,但用户可能自己放了一个
		if dir == w.root && name == ".git" {
			continue
		}
		child := make([]string, len(parts)+1)
		copy(child, parts)
		child[len(parts)] = name

		if e.IsDir() {
			if matcher.Match(child, true) {
				continue
			}
			w.walk(filepath.Join(dir, name), child, fn)
			continue
		}
		if matcher.Match(child, false) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		fn(strings.Join(child, "/"), info)
	}
}

// shadowIgnoredPath 判断工作区内某条相对路径是否被影子仓库的忽略规则排除。
// commitCandidates 的 walk 只在「全量遍历」时才用得上;走 takeDirty 精确路径的提交
// 没有遍历过程,必须逐条判断,所以这里把同一份规则(内置清单 + 用户级 + 记忆)作为
// 根级基线,再逐层叠加沿途各目录的 .gitignore —— 口径与 walk 完全一致,避免两处规则漂移。
func shadowIgnoredPath(ws, rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	patterns := shadowRepoExcludes()
	for i := 0; i < len(parts); i++ {
		dir := filepath.Join(ws, filepath.FromSlash(strings.Join(parts[:i], "/")))
		patterns = append(patterns, readDirIgnorePatterns(dir, parts[:i])...)
	}
	return gitignore.NewMatcher(patterns).Match(parts, false)
}

// commitCandidates 挑出本轮需要纳入提交的路径:
//   changed —— 工作区里 mtime 晚于 since(上次提交时间)的文件;
//   removed —— 索引里存在但工作区已不存在的文件。
//
// 两者都是相对工作区、/ 分隔的路径,已按字典序排好。since 为零值时
// (尚无任何提交)全部文件都是候选。
func commitCandidates(ws string, since time.Time, tracked []string) (changed, removed []string) {
	ignore := newWorkspaceIgnore(ws, shadowRepoExcludes())
	base := since.Add(-candidateMtimeSlack)
	if since.IsZero() {
		base = time.Time{}
	}
	seen := make(map[string]bool, len(tracked))
	ignore.walk(ws, nil, func(rel string, info fs.FileInfo) {
		seen[rel] = true
		mt := info.ModTime()
		if base.IsZero() || mt.After(base) || mt.Equal(base) {
			changed = append(changed, rel)
		}
	})
	for _, rel := range tracked {
		if !seen[rel] {
			removed = append(removed, rel)
		}
	}
	sort.Strings(changed)
	sort.Strings(removed)
	return changed, removed
}

// headCommitTime 返回 HEAD 提交时间;仓库尚无提交时返回零值
func headCommitTime(repo *git.Repository) time.Time {
	head, err := repo.Head()
	if err != nil {
		return time.Time{}
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return time.Time{}
	}
	return commit.Committer.When
}

// trackedPaths 取索引里已跟踪的相对路径
func trackedPaths(repo *git.Repository) []string {
	idx, err := repo.Storer.Index()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(idx.Entries))
	for _, e := range idx.Entries {
		out = append(out, e.Name)
	}
	return out
}

// indexHashes 取索引中指定路径的 blob 哈希(缺失即不在结果里)
func indexHashes(repo *git.Repository, paths []string) map[string]plumbing.Hash {
	out := make(map[string]plumbing.Hash, len(paths))
	idx, err := repo.Storer.Index()
	if err != nil {
		return out
	}
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	for _, e := range idx.Entries {
		if want[e.Name] {
			out[e.Name] = e.Hash
		}
	}
	return out
}

// allCandidatePaths 合并改动与删除候选(去重交给调用方语义:两者本就互斥)
func allCandidatePaths(changed, removed []string) []string {
	out := make([]string, 0, len(changed)+len(removed))
	out = append(out, changed...)
	return append(out, removed...)
}

// candidateBytes 累计候选文件的字节数(只 stat,不读内容):用于提交耗时埋点里
// 区分「路径多」与「单文件大」。已不存在的路径计 0。
func candidateBytes(ws string, paths []string) int64 {
	var total int64
	for _, p := range paths {
		if info, err := os.Stat(filepath.Join(ws, filepath.FromSlash(p))); err == nil {
			total += info.Size()
		}
	}
	return total
}

// indexChanged 判断索引在这些候选路径上是否真的发生了变化。
// mtime 变了内容没变时 Add 不会更新索引,此时不该产生空提交。
func indexChanged(repo *git.Repository, before map[string]plumbing.Hash, changed, removed []string) bool {
	after := indexHashes(repo, allCandidatePaths(changed, removed))
	for _, p := range changed {
		if before[p] != after[p] {
			return true
		}
	}
	for _, p := range removed {
		if _, ok := before[p]; ok {
			// 原来在索引里:现在没了才算真变化
			if _, still := after[p]; !still {
				return true
			}
		}
	}
	return false
}

// noChangeResult 无改动时的返回(带上当前 HEAD,供前端记录回退锚点)
func noChangeResult(repo *git.Repository) CommitResult {
	h := ""
	if head, err := repo.Head(); err == nil {
		h = head.Hash().String()
	}
	return CommitResult{Hash: h, Committed: false, Ok: true, Message: "无改动,跳过提交"}
}
