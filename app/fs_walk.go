package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

type walkStats struct{ Hidden, Failed int }

// ls 和 grep共用路径口径。根目录错误不可恢复;子树失败保留其他结果。
func walkFiles(ctx context.Context, root string, visit func(full, rel string, d os.DirEntry) error) (walkStats, error) {
	var stats walkStats
	if pathHasGitSegment(root) {
		return stats, fmt.Errorf("%s 是 git 内部目录,不允许列出", root)
	}
	ws := ctxWorkspace(ctx)
	var matcher gitignore.Matcher
	if ws != "" && pathInWorkspace(ws, root) {
		m, err := loadGitignoreMatcher(ws)
		if err != nil {
			return stats, fmt.Errorf("读取忽略规则失败: %w", err)
		}
		matcher = m
	}
	err := filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if walkCanceled(ctx) {
			return filepath.SkipAll
		}
		if full == root {
			if err != nil {
				return fmt.Errorf("无法读取目录 %s: %w", root, err)
			}
			if !d.IsDir() {
				return fmt.Errorf("%s 不是目录", root)
			}
			return nil
		}
		if err != nil {
			stats.Failed++
			return nil
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		// 显式目标走引擎审批；递归遍历不跟随链接或 Windows 重解析点。
		hidden := d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 || strings.EqualFold(d.Name(), ".git") || strings.EqualFold(d.Name(), convSnapshotFile)
		if !hidden && matcher != nil {
			wr, err := filepath.Rel(ws, full)
			if err != nil {
				return err
			}
			hidden = matcher.Match(strings.Split(filepath.ToSlash(wr), "/"), d.IsDir())
		}
		if hidden {
			stats.Hidden++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err := visit(full, rel, d); err != nil {
			return err
		}
		if d.IsDir() && isSkipDir(d.Name()) {
			return filepath.SkipDir
		}
		return nil
	})
	return stats, err
}

func validateGlob(pattern string) error {
	for i, part := range strings.Split(normalizeGlobPattern(pattern), "/") {
		if _, err := path.Match(part, ""); err != nil {
			return fmt.Errorf("glob 模式无效: 第 %d 段 %q: %w", i+1, part, err)
		}
	}
	return nil
}

// 总数最多多统计 2 万项,而不是只允许访问前 2 万项。
type listingPage struct {
	offset, limit, total, bytes int
	entries                     []string
	overflow                    bool
}

func (p *listingPage) count() bool {
	p.total++
	if p.total-p.offset > 20000 {
		p.total--
		p.overflow = true
		return false
	}
	return true
}
func (p *listingPage) render(root string, stats walkStats) string {
	var b strings.Builder
	if stats.Failed > 0 {
		fmt.Fprintf(&b, "结果不完整: %d 项未能读取\n", stats.Failed)
	}
	total := fmt.Sprint(p.total)
	if p.overflow {
		total += "+"
	}
	n := len(p.entries)
	end := p.offset + n
	fmt.Fprintf(&b, "目录 %s 共 %s 项", root, total)
	if n == 0 && p.total > 0 {
		fmt.Fprintf(&b, ",offset=%d 已越过末条", p.offset)
	} else if n > 0 && n < p.total {
		fmt.Fprintf(&b, ",本次列出第 %d~%d 项", p.offset+1, end)
	}
	if end < p.total {
		fmt.Fprintf(&b, ",继续翻页用 offset=%d", end)
	}
	if stats.Hidden > 0 {
		fmt.Fprintf(&b, "(已隐藏 %d 项)", stats.Hidden)
	}
	return b.String() + ":\n" + strings.Join(p.entries, "\n")
}

func listFiles(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Path, Filter, Type string
		Depth, Limit       *int
		Offset             int
		Size, Time         bool
	}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	page := listingPage{offset: p.Offset, limit: 1000}
	if p.Limit != nil {
		page.limit = *p.Limit
	}
	if page.offset < 0 || page.limit < 1 || page.limit > 1000 {
		return "", fmt.Errorf("offset 不能为负数,limit 应为 1~1000")
	}
	root := p.Path
	switch p.Type {
	case "", "all", "file", "dir":
	default:
		return "", fmt.Errorf("type 应为 all/file/dir")
	}
	// 文件名过滤默认只看本层;路径模式按段推导深度,显式 depth 优先。
	depth := 0
	var pat globParts
	if strings.ContainsAny(p.Filter, `/\`) {
		if err := validateGlob(p.Filter); err != nil {
			return "", err
		}
		pat = strings.Split(normalizeGlobPattern(p.Filter), "/")
		depth = len(pat) - 1
		for _, part := range pat {
			if part == "**" {
				depth = -1
				break
			}
		}
	} else if _, err := path.Match(strings.ToLower(strings.TrimSpace(p.Filter)), ""); err != nil {
		return "", fmt.Errorf("filter 模式无效: %w", err)
	}
	if p.Depth != nil {
		depth = *p.Depth
	}
	if strings.TrimSpace(root) == "" {
		root = ctxWorkspace(ctx)
	}
	root, err := resolveInWorkspace(ctx, root)
	if err != nil {
		return "", err
	}
	failed := 0
	stats, err := walkFiles(ctx, root, func(_, rel string, d os.DirEntry) error {
		var next error
		if d.IsDir() && depth >= 0 && strings.Count(rel, "/") >= depth {
			next = filepath.SkipDir
		}
		if (p.Type == "file" && d.IsDir()) || (p.Type == "dir" && !d.IsDir()) {
			return next
		}
		if pat != nil {
			if !pat.match(rel) {
				return next
			}
		} else if !matchNameFilter(p.Filter, d.Name()) {
			return next
		}
		if !page.count() {
			return filepath.SkipAll
		}
		if page.total <= page.offset || len(page.entries) >= page.limit || page.bytes >= 32000 {
			return next
		}
		if d.IsDir() {
			rel += "/"
		} else if p.Time || p.Size {
			if info, err := d.Info(); err != nil {
				failed++
			} else {
				if p.Size {
					rel += fmt.Sprintf("\t(%d bytes)", info.Size())
				}
				if p.Time {
					rel += "\t" + info.ModTime().Format("2006-01-02 15:04")
				}
			}
		}
		page.entries = append(page.entries, rel)
		page.bytes += len(rel) + 1
		return next
	})
	if err != nil {
		return "", err
	}
	if walkCanceled(ctx) {
		return "遍历已取消，结果不完整", nil
	}
	stats.Failed += failed
	return page.render(root, stats), nil
}

// 只回退到最近的 **,避免多个递归通配符产生组合爆炸。
type globParts []string

func (pp globParts) match(name string) bool {
	np := strings.Split(strings.Trim(name, "/"), "/")
	i, j, star, retry := 0, 0, -1, 0
	for j < len(np) {
		if i < len(pp) {
			if pp[i] == "**" {
				star, retry = i, j
				i++
				continue
			}
			if ok, _ := path.Match(pp[i], np[j]); ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		retry++
		i, j = star+1, retry
	}
	for i < len(pp) && pp[i] == "**" {
		i++
	}
	return i == len(pp)
}
