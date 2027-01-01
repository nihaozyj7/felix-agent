package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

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
