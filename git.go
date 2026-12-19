package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/config"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/utils/merkletrie"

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
 */

const convSnapshotFile = "conversation.json"

// ConvSnapshot 对话快照(存于 %AppData%\Felix\conversations\<convId>.json,工作区外)
type ConvSnapshot struct {
	ConvId   string          `json:"convId"`
	Title    string          `json:"title"`
	Summary  string          `json:"summary"`
	Time     string          `json:"time"`
	Messages json.RawMessage `json:"messages"` // 前端 ChatMessage[] 原始数据
}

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

// convSnapshotPath 返回对话消息快照的磁盘路径(%AppData%\Felix\conversations\<convId>.json)。
// 快照是程序自身数据,不落在工作区(工作区仅供 agent/用户使用)。
func convSnapshotPath(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "conversations", safeConvID(convId)+".json"), nil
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

/* ---------------- 记忆文件不参与版本管理 ----------------
 *
 * AGENTS.md / MEMORY.md 是随使用演进的本地状态(全量注入 system prompt,每个回合都可能变),
 * 不是「某条回复的代码成果」。一旦被影子仓库跟踪就有两个坏结果:
 *   1) 每次记忆变动都产生一个纯记忆提交,污染回退历史;
 *   2) 回退到此回复做 HardReset 时,目标版本里没有该文件就被从工作区**删除**、
 *      有也被覆盖成旧内容 —— 记忆直接丢失。
 * 所以提交侧把它们排除在索引之外(不依赖工作区 .gitignore,含把历史遗留的已跟踪条目摘除),
 * 回退侧在 reset 前后暂存并原样写回。
 */

// memoryVCSExcluded 不纳入版本管理的记忆文件(相对工作区根部)
var memoryVCSExcluded = []string{agentsFile, memoryFile}

// memoryExcludes 返回给 Worktree 的忽略规则;Add 全量与 Status 判定口径一致地跳过记忆文件
// 与粘贴落盘目录(见 paste_text.go:大段粘贴文本是输入材料,不是某条回复的成果)
func memoryExcludes() []gitignore.Pattern {
	out := make([]gitignore.Pattern, 0, len(memoryVCSExcluded)+2)
	for _, name := range memoryVCSExcluded {
		out = append(out, gitignore.ParsePattern(name, nil))
	}
	out = append(out,
		gitignore.ParsePattern(pasteDirName, nil),
		gitignore.ParsePattern(pasteDirName+"/**", nil),
	)
	return out
}

/* ---------------- 忽略规则:内置清单兜底,用户配置可覆盖 ----------------
 *
 * 影子仓库排除两类内容:「不属于某条回复成果」的程序自有内容(记忆文件、粘贴落盘目录),
 * 以及内置默认清单里的常见依赖/构建产物目录(node_modules 等)。后者必须内置:
 * 工作区由程序创建,通常没有 .gitignore,用户级排除文件也常缺位,完全沿用用户配置会让
 * 依赖目录被当源码遍历、哈希、入库,每轮对话收尾都为它们付出可观的 IO 开销。
 * 规则按优先级从低到高(gitignore 语义:最后匹配者获胜):
 *   1) 内置默认清单(builtinExcludeNames):最低优先级,用户可用 ! 规则找回任意一项;
 *   2) 用户级排除文件:core.excludesFile(读 $XDG_CONFIG_HOME/git/config 与 ~/.gitconfig,
 *      后者优先),未配置时用 git 的默认位置 $XDG_CONFIG_HOME/git/ignore
 *      (Windows 上即 %USERPROFILE%\.config\git\ignore);工作区 .gitignore(含子目录)
 *      优先级更高,由调用方按 git 语义叠加(见 workspaceIgnore);
 *   3) 程序自有排除(记忆/粘贴):最高优先级,保证不会被用户规则里的 ! 反转重新纳入历史。
 */

// excludesFileKey git 配置里指向用户级排除文件的键名
const excludesFileKey = "excludesfile"

type excludePatternCache struct {
	path     string
	modTime  time.Time
	size     int64
	patterns []gitignore.Pattern
	loaded   bool
}

var (
	excludePatternMu    sync.Mutex
	excludePatternEntry excludePatternCache
)

/* ---------------- 内置默认忽略清单 ---------------- */

// builtinExcludeNames 常见依赖/构建产物目录与缓存文件(gitignore 语法,大小写敏感)。
// 有意收录构建产物目录(dist/build/out/target/vendor 等):对话工作区里的构建输出不是
// 「某条回复的源码成果」,入库只会让索引与对象库膨胀;确需找回某一项时,在工作区
// .gitignore 里写 ! 规则即可(内置清单是最低优先级)。用户明确拍板:不做设置开关。
var builtinExcludeNames = []string{
	// 版本库内部数据:工作区里可能嵌套用户自己的 git 仓库
	".git/",
	// JS/Node
	"node_modules/", "bower_components/",
	".next/", ".nuxt/", ".output/", ".parcel-cache/", ".turbo/", ".cache/",
	// Python
	"__pycache__/", "*.pyc", ".venv/", "venv/", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/", ".tox/", "*.egg-info/",
	// Java/Android/iOS/Flutter/.NET
	".gradle/", "Pods/", "Carthage/", ".dart_tool/", ".expo/", ".vs/",
	// 构建产物
	"dist/", "build/", "out/", "target/", "vendor/",
	// 测试与工具缓存
	"coverage/", ".nyc_output/", ".terraform/",
}

// builtinExcludePatterns 把内置默认清单编译为忽略规则(纯函数,每次现编译,量小无须缓存)
func builtinExcludePatterns() []gitignore.Pattern {
	out := make([]gitignore.Pattern, 0, len(builtinExcludeNames))
	for _, name := range builtinExcludeNames {
		out = append(out, gitignore.ParsePattern(name, nil))
	}
	return out
}

// shadowRepoExcludes 影子仓库的忽略规则:内置默认清单(最低优先级)+ 用户级排除文件 +
// 记忆/粘贴材料。Status、候选收集、规模判定都按同一份规则走,口径必须只有一份。
func shadowRepoExcludes() []gitignore.Pattern {
	builtin := builtinExcludePatterns()
	user := userExcludePatterns()
	mem := memoryExcludes()
	out := make([]gitignore.Pattern, 0, len(builtin)+len(user)+len(mem))
	out = append(out, builtin...)
	out = append(out, user...)
	return append(out, mem...)
}

// userConfigPaths 用户级 git 配置文件的读取顺序(后者覆盖前者,与 git 一致)
func userConfigPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	configDir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configDir == "" {
		configDir = filepath.Join(home, ".config")
	}
	return []string{
		filepath.Join(configDir, "git", "config"),
		filepath.Join(home, ".gitconfig"),
	}
}

// configExcludesFile 读用户 git 配置里的 core.excludesFile(未配置返回空串)
func configExcludesFile() string {
	val := ""
	for _, p := range userConfigPaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		raw := config.New()
		if err := config.NewDecoder(bytes.NewReader(data)).Decode(raw); err != nil {
			continue
		}
		for _, sec := range raw.Sections {
			if sec.IsName("core") {
				if v := strings.TrimSpace(sec.Options.Get(excludesFileKey)); v != "" {
					val = v
				}
			}
		}
	}
	return expandTilde(val)
}

// expandTilde 展开 git 配置里常见的 ~ 前缀
func expandTilde(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// userExcludeFilePath 用户级排除文件的路径;空串表示用户既没配置也没有默认文件
func userExcludeFilePath() string {
	if p := configExcludesFile(); p != "" {
		return p
	}
	configDir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		configDir = filepath.Join(home, ".config")
	}
	return filepath.Join(configDir, "git", "ignore")
}

// userExcludePatterns 用户级排除文件的规则。
// 带 mtime+size 缓存:每次对话结束都会走 CommitWorkspace,文件通常很小,但没必要反复读盘。
func userExcludePatterns() []gitignore.Pattern {
	path := userExcludeFilePath()
	var modTime time.Time
	var size int64
	if path != "" {
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			path = ""
		} else {
			modTime, size = fi.ModTime(), fi.Size()
		}
	}
	excludePatternMu.Lock()
	defer excludePatternMu.Unlock()
	if excludePatternEntry.loaded && excludePatternEntry.path == path &&
		excludePatternEntry.modTime.Equal(modTime) && excludePatternEntry.size == size {
		return excludePatternEntry.patterns
	}
	patterns := readExcludeFile(path)
	excludePatternEntry = excludePatternCache{path: path, modTime: modTime, size: size, patterns: patterns, loaded: true}
	return patterns
}

// readExcludeFile 解析排除文件:跳过空行与 # 注释,其余按 gitignore 语法(相对仓库根)
func readExcludeFile(path string) []gitignore.Pattern {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []gitignore.Pattern
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \t\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, gitignore.ParsePattern(line, nil))
	}
	return out
}

// isMemoryVCSExcluded 判断相对路径是否是受保护的记忆文件
func isMemoryVCSExcluded(name string) bool {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	for _, p := range memoryVCSExcluded {
		if name == p {
			return true
		}
	}
	return false
}

// isPasteVCSExcluded 判断相对路径是否落在粘贴落盘目录里
func isPasteVCSExcluded(name string) bool {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	return name == pasteDirName || strings.HasPrefix(name, pasteDirName+"/")
}

// dropTrackedIgnored 把已跟踪但不该进版本历史的条目从索引摘除(索引无该条目 + Excludes
// 忽略未跟踪,之后的新提交不再包含它们;这一次摘除本身会在下一次提交里生效,磁盘文件不动)。
// 记忆文件与粘贴落盘目录无条件摘除;其余按影子仓库忽略规则匹配 —— 主要针对内置清单
// 生效前就已入库的历史遗留(如 node_modules):gitignore 对已跟踪文件无效,只能主动摘除。
// shortcut: 匹配不读子目录 .gitignore 的 ! 找回规则(索引遍历无从得知各目录规则),
// 被工作区 .gitignore 找回的目录会被摘掉,下一轮候选收集按 mtime 重新加入。
func dropTrackedIgnored(repo *git.Repository) {
	idx, err := repo.Storer.Index()
	if err != nil {
		return
	}
	matcher := gitignore.NewMatcher(shadowRepoExcludes())
	var drop []string
	for _, e := range idx.Entries {
		name := e.Name
		if isMemoryVCSExcluded(name) || isPasteVCSExcluded(name) ||
			matcher.Match(strings.Split(filepath.ToSlash(name), "/"), false) {
			drop = append(drop, name)
		}
	}
	if len(drop) == 0 {
		return
	}
	for _, name := range drop {
		_, _ = idx.Remove(name)
	}
	_ = repo.Storer.SetIndex(idx)
}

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

/* ---------------- 对话持久化:消息正文走磁盘,localStorage 只存索引 ---------------- */

// errEmptySnapshotOverwrite 新快照为空(nil/null)而盘上已有非空快照时拒绝覆盖。
var errEmptySnapshotOverwrite = errors.New("空快照拒绝覆盖已有对话")

// emptyMessagePayload 判断消息是否为空载荷(nil/空白/"null")。
// 注意:明确的空数组 [] 是合法的「清空对话」,不算空载荷,照常写入。
func emptyMessagePayload(messages json.RawMessage) bool {
	s := strings.TrimSpace(string(messages))
	return s == "" || s == "null"
}

// snapshotHasMessages 判断盘上已有快照是否含消息(空快照守卫用)。
// 快照本身已损坏时不保护:让新数据覆盖掉坏文件。
func snapshotHasMessages(snapPath string) bool {
	data, err := os.ReadFile(snapPath)
	if err != nil {
		return false
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return false
	}
	s := strings.TrimSpace(string(snap.Messages))
	return s != "" && s != "null" && s != "[]"
}

// convSnapshotTimeLayout 快照 Time 字段的时间格式(前端 utils/ids 的 snapshotStamp 同口径)。
const convSnapshotTimeLayout = "2006-01-02 15:04"

// writeConvSnapshot 原子写入对话快照(调用方须持 lockConvWrite)。
// 快照是程序自身数据(10MB 量级),旧的「截断 + 写」在进程被杀/磁盘满/杀软占用
// 时会留下半截 JSON:下次 LoadConversation 解析失败 → 对话打开为空,再下一次
// 保存就把旧历史彻底覆盖。改用 atomicWriteFile(tmp + fsync + rename),
// 要么是完整旧版、要么是完整新版,不会出现半截文件。
//
// savedAt 是「这段对话最后一次活动的本地时刻」("2006-01-02 15:04"),由前端按
// 对话的 updatedAt 传入;空串表示按写入时刻(now)记。
// **不要退回「一律写 now」**:快照 Time 会被前端 LoadConversation 回填成历史栏
// 显示时间与排序键,而前端启动后会把所有对话各保存一次(每条加载完都换了对象引用),
// 于是「一律 now」等于每次开机把全部对话的时间刷成同一个开机时刻(实测 6 个对话
// 的 time 全是 19:24)。
func writeConvSnapshot(convId, title, summary, savedAt string, messages json.RawMessage) error {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return err
	}
	// 盘上已有非空快照时拒绝用空载荷覆盖:A 端解析失败、或前端 bug 传了 nil,
	// 都不该把真实历史清空(清空对话由显式的空数组 [] 表达)。
	if emptyMessagePayload(messages) && snapshotHasMessages(snapPath) {
		return errEmptySnapshotOverwrite
	}
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
		return err
	}
	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: savedAt, Messages: messages}
	if snap.Time == "" {
		snap.Time = time.Now().Format(convSnapshotTimeLayout)
	}
	// 用 json.Marshal 而不是 MarshalIndent:快照是程序自身数据(不给用户看),
	// MarshalIndent 会把 JSON 里的 messages 重新缩进一遍,落盘体积被放大约 30~60%,
	// 每次收尾还多花一趟扫描。
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	// 读旧文件:既用于「内容没变就跳过」,也用于覆写前留存上一版有效快照。
	// 收尾瞬间会先后有 CommitWorkspace 与前端 400ms 防抖的 SaveConversation 两次调用
	// (P2-9),两次内容常常一模一样;内容一致时整次写盘跳过(省掉 fsync 与 .bak 轮转),
	// 比较的是最终字节,所以只有「真的完全相同」才跳过,不改任何语义。
	old, oldErr := os.ReadFile(snapPath)
	if oldErr == nil && bytes.Equal(old, data) {
		return nil
	}
	// 覆写前留存上一版有效快照:主文件损坏时 LoadConversation 会回读同名 .bak,
	// 所以这里必须真的把上一版写出去(否则那段回读是不可达代码)。
	// 旧文件本身已损坏(半截 JSON)时不备份,避免把唯一的好备份覆盖成坏数据
	// —— 与 SaveConfig 存 settings.json.bak 的口径一致。
	if oldErr == nil && len(old) > 0 && json.Valid(old) {
		_ = atomicWriteFile(snapPath+".bak", old, 0o644)
	}
	return atomicWriteFile(snapPath, data, 0o644)
}

// SaveConversation 把对话消息快照写入 %AppData%\Felix\conversations\<convId>.json
// (仅写盘,不提交 git,供前端频繁持久化;版本提交仍由 CommitWorkspace 在对话完成时负责)。
// Ok=true 表示写盘成功;失败时前端不记录"已保存"引用,下次变更可重试。
// savedAt 见 writeConvSnapshot:前端传该对话的最后活动时刻,空串则按 now。
func (a *App) SaveConversation(convId, title, summary, savedAt string, messages json.RawMessage) CommitResult {
	// 与 CommitWorkspace 共用同一把按对话写锁:回复结束瞬间前端的 400ms 防抖保存
	// 与提交是两个独立调用,并发写同一个快照文件会互相覆盖(见 R27)。
	unlock := lockConvWrite(convId)
	defer unlock()
	if err := writeConvSnapshot(convId, title, summary, savedAt, messages); err != nil {
		if errors.Is(err, errEmptySnapshotOverwrite) {
			ctxlog.Emit(convId, "conv_snapshot_reject_empty", nil)
			return CommitResult{Ok: false, Message: "拒绝用空快照覆盖已有对话"}
		}
		ctxlog.Emit(convId, "conv_snapshot_write_fail", map[string]any{"err": err.Error()})
		return CommitResult{Ok: false, Message: "快照写入失败"}
	}
	return CommitResult{Ok: true, Message: "已保存"}
}

// readConvSnapshotFile 读取并解析一份快照文件(备份回读用)。
func readConvSnapshotFile(path string) (ConvSnapshot, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ConvSnapshot{}, false
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ConvSnapshot{}, false
	}
	return snap, true
}

// LoadConversation 读取对话消息快照;无快照时返回空对象(前端按空对话处理)。
// 快照存在但解析失败(截断/损坏)时不静默当空——那会让前端拿空对话覆盖磁盘历史:
// 记 ctxlog 后尝试回读同名 .bak(上一份有效文件),都不可用才返回空。
func (a *App) LoadConversation(convId string) ConvSnapshot {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return ConvSnapshot{}
	}
	data, err := os.ReadFile(snapPath)
	if err != nil {
		if !os.IsNotExist(err) {
			ctxlog.Emit(convId, "conv_snapshot_read_fail", map[string]any{"err": err.Error()})
		}
		return ConvSnapshot{}
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		ctxlog.Emit(convId, "conv_snapshot_corrupt", map[string]any{"bytes": len(data), "err": err.Error()})
		log.Printf("对话快照 %s 解析失败(%v),尝试回读备份", filepath.Base(snapPath), err)
		if bak, ok := readConvSnapshotFile(snapPath + ".bak"); ok {
			ctxlog.Emit(convId, "conv_snapshot_recovered", map[string]any{"from": "bak"})
			return bak
		}
		return ConvSnapshot{}
	}
	return snap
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

/* ---------------- 对话结束 diff:提交后对比父提交生成 ---------------- */

// FileDiff 单个文件的变更信息(展示在对话末尾的「本轮文件变更」卡片中)
type FileDiff struct {
	Path      string `json:"path"`      // 相对工作区路径(/ 分隔)
	Added     int    `json:"added"`     // 新增行数
	Removed   int    `json:"removed"`   // 删除行数
	Diff      string `json:"diff"`      // unified diff 文本(可能截断;二进制文件为空)
	Truncated bool   `json:"truncated"` // diff 文本是否被截断
	Note      string `json:"note"`      // 未生成 diff 的原因(文件过大/变更过多),有值时 Diff 为空
}

// WorkspaceDiff 一轮对话的文件变更汇总
type WorkspaceDiff struct {
	Files   []FileDiff `json:"files"`
	Total   int        `json:"total"`   // 变更文件总数(含只列名、未生成 diff 的)
	Skipped int        `json:"skipped"` // 因体积/数量上限未生成 diff 的文件数
}

// diffTextLimit 单个文件 diff 文本的最大长度(rune),超过截断,防止对话末尾刷屏
const diffTextLimit = 40000

/* diff 生成的两道上限(见性能审查报告 R2)
 *
 * ch.Patch() 是纯 CPU 且没有上限:一轮提交若涉及几百个大文件(或几个几十 MB 的
 * 文本),逐个生成 unified diff 会把「回复收尾」拖成十几秒 —— 而这段计算发生在
 * 前端 await 的 RPC 里。这两道闸把成本封住:超出部分只报文件名,不生成内容。 */
const (
	// diffMaxFiles 最多为多少个文件生成 unified diff
	diffMaxFiles = 200
	// diffMaxFileBytes 单文件超过该大小不生成 diff(超大文本/二进制的 patch 成本高、展示价值低)
	diffMaxFileBytes = 2 << 20
	// diffMaxListed 最多列出多少个变更文件名(再多的只计数)
	diffMaxListed = 1000
)

// bulkAddWarnFiles 单轮 Add 路径数超过它时单独记一条 git.commit.bulk
const bulkAddWarnFiles = 500

// workspaceDiffFor 计算指定提交相对其父提交的文件变更;首次提交(无父)返回 nil。
func workspaceDiffFor(repo *git.Repository, ws string, hash plumbing.Hash) *WorkspaceDiff {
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
		// 记忆文件与粘贴材料不进版本历史:摘除跟踪时会在提交里表现为删除,不在卡片里展示
		if isMemoryVCSExcluded(path) || isPasteVCSExcluded(path) {
			continue
		}
		// 超出数量/体积上限:只报文件名,不付 patch 生成的 CPU 成本
		if len(wd.Files) >= diffMaxListed {
			wd.Skipped++
			continue
		}
		if len(wd.Files) >= diffMaxFiles {
			wd.Files = append(wd.Files, FileDiff{Path: path, Note: "变更文件过多,仅列名"})
			wd.Skipped++
			continue
		}
		if sz := changeSize(ws, path); sz > diffMaxFileBytes {
			wd.Files = append(wd.Files, FileDiff{Path: path, Note: "文件 " + humanBytes(sz) + ",未生成 diff"})
			wd.Skipped++
			continue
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

// changeSize 用 os.Stat 量「变更后」的文件大小(纯删除的文件 stat 不到,返回 -1)。
// 比从对象库取 blob 便宜得多:这里只用来决定「要不要生成 diff」,不需要精确摘要。
func changeSize(ws, path string) int64 {
	info, err := os.Stat(filepath.Join(ws, filepath.FromSlash(path)))
	if err != nil {
		return -1
	}
	return info.Size()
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
