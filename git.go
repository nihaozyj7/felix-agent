package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"felix/ctxlog"
	"felix/perfmon"
)

/* ================= 版本管理:内置回退 git(影子仓库) =================
 *
 * 每个对话有一个内置回退 git 仓库(懒初始化),元数据(objects/refs 等)位于
 * %AppData%\Felix\git\<convId>,工作区目录本身不生成 .git —— 与用户自身的版本管理
 * 完全隔离。agent 对话完成(有文件修改)时,前端调用 CommitWorkspace 把工作区文件
 * 改动提交一次,并把对话快照写到 %AppData%\Felix\conversations\<convId>.json。
 * 气泡「回退到此回复」通过 RevertWorkspaceCode 把工作区文件硬回退到该版本,
 * 对话截断由前端按消息处理。对话快照与 git 元数据均为程序自身数据,均不落在工作区。
 *
 * 本文件放仓库打开/建仓与提交(CommitWorkspace);其余分文件:
 *   git_snapshot.go  对话消息快照读写(SaveConversation / LoadConversation)
 *   git_excludes.go  影子仓库忽略规则(内置清单 + 用户 git 配置 + 记忆/粘贴排除)
 *   git_diff.go      提交后的「本轮文件变更」diff
 *   git_revert.go    回退到此回复(逐路径写回,不是 HardReset)
 *   git_candidates.go 提交候选集(mtime 预筛)   git_scale.go 规模熔断
 */

/* ---------------- git 仓库操作 ---------------- */

// gitDirFor 返回对话内置回退 git 的元数据目录(%AppData%\Felix\git\<convId>)。
// 与工作区分离:工作区目录内不生成 .git,避免与用户自身的版本管理冲突。
func gitDirFor(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "git", safeConvID(convId)), nil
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

/* batchIndexStorer 把连续的多次 SetIndex 合并成最后一次落盘。
 *
 * go-git 的 Worktree.Add/Remove 每处理一个路径就在结尾调用一次 Storer.SetIndex(),
 * 而 SetIndex 会把**整个索引**重新编码写盘。成本因此与「路径数」成正比、与字节数
 * 无关:实测同一 300 条目索引,每次 Add 都写回 = 521ms,全部 Add 完只写回一次 = 3.8ms;
 * 对应到 CommitWorkspace,300 个 1B 文件 809ms、1 个 38MB 文件仅 261ms。
 *
 * 这里只拦住索引的读写:Index() 首次从真实 storer 读一份并挂起,后续 Add 在这份上改,
 * SetIndex() 只更新挂起的副本。blob 写入、mode/尺寸判定仍由 go-git 自己完成,
 * 所以行为与逐次 SetIndex 完全一致,差别只在落盘次数。调用方必须调 flush() 收尾。
 *
 * 批量化之后的剩余成本(实测 300 个 1B 文件 msAdd 417ms,即约 1.4ms/路径)不在索引上,
 * 而是每个 blob 一次 loose object 写入(objects/xx/<hash> 建文件)+ 两次 Lstat;
 * 1 个 38MB 文件 msAdd 240ms 说明这部分与字节数接近线性。再往下压需要自定义 packfile
 * 批量写对象,不属于本次改动的范围 —— 若将来仍嫌慢,先看埋点里的 files/candBytes 再动手。
 */
type batchIndexStorer struct {
	storage.Storer
	pending *index.Index
}

func (s *batchIndexStorer) Index() (*index.Index, error) {
	if s.pending != nil {
		return s.pending, nil
	}
	idx, err := s.Storer.Index()
	if err != nil {
		return nil, err
	}
	s.pending = idx
	return s.pending, nil
}

func (s *batchIndexStorer) SetIndex(idx *index.Index) error {
	s.pending = idx
	return nil
}

// flush 把挂起的索引写回真实 storer(从未读过索引时什么也不做)
func (s *batchIndexStorer) flush() error {
	if s.pending == nil {
		return nil
	}
	return s.Storer.SetIndex(s.pending)
}

// batchWorktree 返回一个「索引改动只在收尾落盘一次」的 worktree 与其 flush 函数。
// 构造失败时退回原 worktree(逐次落盘),功能不受影响。
func batchWorktree(repo *git.Repository, wt *git.Worktree) (*git.Worktree, func() error, bool) {
	st := &batchIndexStorer{Storer: repo.Storer}
	brepo, err := git.Open(st, wt.Filesystem)
	if err != nil {
		return wt, func() error { return nil }, false
	}
	bw, err := brepo.Worktree()
	if err != nil {
		return wt, func() error { return nil }, false
	}
	bw.Excludes = wt.Excludes
	return bw, st.flush, true
}

// CommitWorkspace 把对话快照与工作区文件改动一起提交。
// 前端在每次对话完成(agent 或普通流式)后调用;无改动时不产生空提交。
func (a *App) CommitWorkspace(convId, title, summary string, messages json.RawMessage) CommitResult {
	// 性能埋点:提交走在前端 await 的同步 RPC 里,慢会直接表现为界面卡住
	sp := perfmon.Start("git.commit", 200, map[string]any{"msgBytes": len(messages)}).Conv(convId)
	defer func() { sp.End(nil) }()
	/* 分段计时:一次提交要经过「写快照 / 收集候选 / Add / Commit / 生成 diff」五段,
	 * 合成一个 ms 数字无法定位长尾(实测出现过 1950s 的提交却分不清卡在哪一段)。
	 * 每跨过一段打一个字段,随 Span 一起落盘;埋点关闭时 sp 为 nil,Field 安全空转。 */
	last := time.Now()
	mark := func(name string) {
		sp.Field(name, float64(time.Since(last).Microseconds())/1000)
		last = time.Now()
	}

	// 同一对话的提交/回退串行,避免并发踩索引(见 workspace_commitlock.go)
	unlock := lockConvWrite(convId)
	defer unlock()
	ws, err := workspaceFor(convId)
	if err != nil {
		return CommitResult{Message: "工作区不可用"}
	}
	// 写对话快照(程序数据,存工作区外):原子写 + 空快照守卫。
	// 空快照拒绝落盘但不阻断版本提交——代码改动仍应被提交,只是不覆盖旧对话历史。
	if err := writeConvSnapshot(convId, title, summary, "", messages); err != nil {
		if errors.Is(err, errEmptySnapshotOverwrite) {
			ctxlog.Emit(convId, "conv_snapshot_reject_empty", nil)
		} else {
			return CommitResult{Message: "快照写入失败"}
		}
	}
	mark("msSnap")

	gitDir, err := gitDirFor(convId)
	if err != nil {
		return CommitResult{Message: "git 目录不可用"}
	}
	/* 规模熔断:首次建仓前探测一次工作区规模,超限则整体关闭该对话的自动快照;
	 * 已判定熔断的对话直接读标记,仅按复核间隔重探 —— 工作区缩小或忽略口径收紧后
	 * 复核通过即自动恢复(见 git_scale.go) */
	if reason := shadowRepoDisabledReason(convId); reason != "" && !scaleCheckDue(convId) {
		return CommitResult{Ok: true, Message: reason}
	}
	if reason := checkShadowRepoScale(convId, ws, gitDir); reason != "" {
		return CommitResult{Ok: true, Message: reason}
	}
	repo, err := ensureGitRepo(ws, gitDir)
	if err != nil {
		return CommitResult{Message: "git 仓库初始化失败:" + err.Error()}
	}
	wt, err := repo.Worktree()
	if err != nil {
		return CommitResult{Message: err.Error()}
	}
	// 记忆文件不进版本历史:忽略规则 + 摘除历史遗留的已跟踪条目(详见 memoryVCSExcluded 注释);
	// 其余忽略规则 = 内置默认清单(最低优先级)+ 用户自己的 git 配置(.gitignore + core.excludesFile),
	// 见 builtinExcludeNames 与 userExcludePatterns
	wt.Excludes = shadowRepoExcludes()
	dropTrackedIgnored(repo)
	/* 候选集替代全量 Status:go-git 的 Status 会把工作区每个文件读出来算哈希,
	 * 几万文件的大工作区里每轮对话结束都要读上 GB 内容(见 git_candidates.go)。
	 * 这里只对「mtime 变过的文件」与「索引里有、磁盘上已没了的文件」动手。 */
	since := headCommitTime(repo)
	tracked := trackedPaths(repo)
	/* 本轮改动精确可知(只有 write/edit,没有 run_command)时只提交这些路径:
	 * 免去遍历整个工作区,也避免把用户随手放进来的无关文件拉进版本历史。
	 * 执行过命令的轮次目标不可知,回退到 mtime 预筛兜底。 */
	dirty, unknownChange := takeDirty(convId)
	var changed, removed []string
	if len(dirty) > 0 && !unknownChange {
		/* 精确路径同样要过一遍忽略规则:走 Status 的旧路径里被忽略文件会被
		 * go-git 判为 Unmodified 直接跳过,改成 SkipStatus 后没人再查,
		 * 不补这一步 MEMORY.md / dist 下的产物就会被推进索引。 */
		for _, p := range dirty {
			if shadowIgnoredPath(ws, p) {
				continue
			}
			changed = append(changed, p)
		}
	} else {
		changed, removed = commitCandidates(ws, since, tracked)
	}
	if len(changed) == 0 && len(removed) == 0 {
		return noChangeResult(repo)
	}
	mark("msCand")
	before := indexHashes(repo, allCandidatePaths(changed, removed))
	/* 候选规模无条件进埋点:某次提交慢到底是「路径多」还是「单文件大」,
	 * 只看 msAdd 分不出来(两者都表现为 Add 段耗时),而这正是长尾归因的分水岭
	 * ——实测 300 个 1B 文件 809ms,1 个 38MB 文件 261ms。
	 * 路径数超 bulkAddWarnFiles 时另发一条明细事件,便于事后定位到具体某一轮。 */
	nCand := len(changed) + len(removed)
	sp.Field("files", nCand)
	sp.Field("candBytes", candidateBytes(ws, allCandidatePaths(changed, removed)))
	if nCand > bulkAddWarnFiles {
		sp.Field("bulkFiles", nCand)
		perfmon.EmitConv(convId, "git.commit.bulk", map[string]any{
			"files": nCand, "added": len(changed), "removed": len(removed), "msgBytes": len(messages),
		})
	}
	/* 逐个 Add 必须跳过 go-git 自带的全量 Status:Worktree.Add 内部无条件调用一次
	 * Status()(只有 AddWithOptions{SkipStatus:true} 能绕开),而 Status 会遍历整个
	 * 工作区并把每个未忽略文件读出来算哈希。候选有 N 个文件时就是 N 次全量扫描:
	 * 实测同一工作区单次 Status ≈240ms,本轮有几百个候选就表现为
	 * 「对话一结束风扇狂转几十秒」(perf 里 msAdd 78~207s、msCommit 却只有 40ms)。
	 * 候选集本身已经用同一套忽略规则筛过(commitCandidates 的 walk / 上面的 dirty 过滤),
	 * 没有理由再让 Status 复查一遍 —— 因此 SkipStatus=true,代价是它无视忽略规则,
	 * 由调用方保证传进来的都是合法候选路径。 */
	addWT, flushIndex, batched := batchWorktree(repo, wt)
	for _, p := range changed {
		if err := addWT.AddWithOptions(&git.AddOptions{Path: p, SkipStatus: true}); err != nil {
			// 候选文件在遍历与 add 之间被删掉(临时文件)时,不该让整次提交失败
			if _, serr := os.Stat(filepath.Join(ws, filepath.FromSlash(p))); serr != nil {
				continue
			}
			return CommitResult{Message: "git add 失败:" + err.Error()}
		}
	}
	for _, p := range removed {
		// 索引里已无该条目(如已被摘除的记忆文件)时 Remove 会报错,忽略即可
		_, _ = addWT.Remove(p)
	}
	// 索引在所有 Add/Remove 之后统一落盘一次(见 batchIndexStorer:逐路径写回是长尾主因)
	if err := flushIndex(); err != nil {
		return CommitResult{Message: "git 索引写入失败:" + err.Error()}
	}
	mark("msAdd")
	sp.Field("indexBatched", batched)
	if !indexChanged(repo, before, changed, removed) {
		// mtime 变了但内容没变(touch、重写同样内容):不产生空提交
		return noChangeResult(repo)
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
		Author: &object.Signature{Name: "felix", Email: "agent@felix.local", When: now},
	})
	if err != nil {
		return CommitResult{Message: "提交失败:" + err.Error()}
	}
	mark("msCommit")
	// 提交成功后计算本轮文件变更(对比父提交),供前端展示在对话末尾
	diff := workspaceDiffFor(repo, ws, hash)
	mark("msDiff")
	return CommitResult{Hash: hash.String(), Committed: true, Ok: true, Message: msg, Diff: diff}
}
