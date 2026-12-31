package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/format/config"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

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
