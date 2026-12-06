// Package compact 实现「带沙箱工作区的上下文压缩子 agent」。
//
// 与「一次模型调用吐一段摘要」的旧做法相比,这里把压缩当成一次真正的探索任务:
// 宿主持有的被压缩内容先落盘成文件,子 agent 用 ls/read/grep 自己翻、用
// write/edit 迭代草稿,最后产出一份 JSON 章节。摘要质量的上限因此不再是
// 单次请求的窗口与截断,而是 agent 能否读全、查准、写对。
//
// 本包与宿主解耦:LLM 调用、事件推送、提示词全部由调用方注入,便于用 httptest
// 假服务做表驱动测试。
package compact

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 沙箱的四个逻辑区(子 agent 只看见这四个名字,看不见真实路径)。
const (
	// AreaInput 被压缩内容的原文,只读。宿主写入,子 agent 只能读。
	AreaInput = "input"
	// AreaScratch 草稿与临时文件,每次运行结束后由宿主清空。
	AreaScratch = "scratch"
	// AreaOut 最终产物(chapter.json)所在。
	AreaOut = "out"
	// AreaNotes 子 agent 对每个输入段写的笔记,跨次压缩保留(供复用)。
	AreaNotes = "notes"
)

// Sandbox 压缩子 agent 的工作区:四个逻辑区映射到宿主持有的真实目录。
//
// Notes 与 Run 分开是因为生命周期不同:Run 是本次运行目录(用完即删),
// Notes 要跨多次压缩保留——同一段内容(哈希相同)下次不必重读。
type Sandbox struct {
	Archive string // input/ → 该目录(只读)
	Notes   string // notes/ → 该目录(可写,跨次保留)
	Run     string // scratch/ 与 out/ → 该目录下(可写,运行结束清理)
}

// NewSandbox 创建四个逻辑区(已存在则复用)并返回沙箱。
func NewSandbox(archive, notes, run string) (*Sandbox, error) {
	s := &Sandbox{Archive: archive, Notes: notes, Run: run}
	for _, dir := range []string{archive, notes,
		filepath.Join(run, AreaScratch), filepath.Join(run, AreaOut)} {
		if strings.TrimSpace(dir) == "" {
			return nil, errors.New("压缩工作区目录未指定")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建压缩工作区失败: %w", err)
		}
	}
	return s, nil
}

// Root 返回某个逻辑区的真实根目录(空 = 未知区)。
func (s *Sandbox) Root(area string) string {
	switch area {
	case AreaInput:
		return s.Archive
	case AreaNotes:
		return s.Notes
	case AreaScratch:
		return filepath.Join(s.Run, AreaScratch)
	case AreaOut:
		return filepath.Join(s.Run, AreaOut)
	}
	return ""
}

// AreaOf 判断一个沙箱相对路径属于哪个逻辑区(空 = 不合法)。
func AreaOf(p string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." {
			continue
		}
		switch seg {
		case AreaInput, AreaScratch, AreaOut, AreaNotes:
			return seg
		}
		return ""
	}
	return ""
}

// Resolve 把子 agent 给的相对路径解析成真实绝对路径(全部安全约束在此集中)。
//
// 规则(任何一条不满足即拒绝,不做静默纠正):
//   - 只接受工作区内的相对路径,且必须以 input/ scratch/ out/ notes/ 开头;
//   - 拒绝绝对路径、盘符、UNC、以及任何 .. 段;
//   - 词法规范化后仍须落在对应逻辑区根内;
//   - write=true 时 input/ 拒绝(原始内容不可改);
//   - 目标或其最近已存在祖先经符号链接/junction 逃逸工作区时拒绝(fail-closed)。
func (s *Sandbox) Resolve(p string, write bool) (string, error) {
	raw := strings.TrimSpace(p)
	if raw == "" {
		return "", errors.New("路径不能为空")
	}
	norm := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(norm, "/") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("拒绝:只接受工作区内的相对路径(input/、scratch/、out/、notes/),收到绝对路径 %q", p)
	}
	if len(norm) >= 2 && norm[1] == ':' {
		return "", fmt.Errorf("拒绝:路径不能带盘符(%q)", p)
	}
	area := ""
	var rest []string
	for _, seg := range strings.Split(norm, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("拒绝:路径不能含 ..(%q)", p)
		}
		if area == "" {
			area = seg
			continue
		}
		rest = append(rest, seg)
	}
	writable := area != AreaInput
	switch area {
	case AreaInput, AreaScratch, AreaOut, AreaNotes:
	default:
		return "", fmt.Errorf("拒绝:路径必须以 input/、scratch/、out/ 或 notes/ 开头(收到 %q)", p)
	}
	if write && !writable {
		return "", fmt.Errorf("拒绝:%s/ 是只读区(存放被压缩的原始内容,不可修改)", AreaInput)
	}
	root := s.Root(area)
	if root == "" {
		return "", errors.New("压缩工作区未初始化")
	}
	full := filepath.Join(append([]string{root}, rest...)...)
	if !within(root, full) {
		return "", fmt.Errorf("拒绝:路径逃逸出 %s/(%q)", area, p)
	}
	if err := checkNoEscape(root, full); err != nil {
		return "", err
	}
	return full, nil
}

// Rel 返回真实路径相对其逻辑区的斜杠形式(用于展示与覆盖统计);不在任何区内返回空。
func (s *Sandbox) Rel(full string) string {
	for _, area := range []string{AreaInput, AreaScratch, AreaOut, AreaNotes} {
		root := s.Root(area)
		if root == "" || !within(root, full) {
			continue
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return ""
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return area + "/"
		}
		return area + "/" + rel
	}
	return ""
}

// within 判断 target 是否位于 root 内(允许等于 root)。
func within(root, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

// checkNoEscape 防符号链接/junction 逃逸:沿 root → target 的路径逐段检查,
// 每个已存在的组件展开真实路径后必须仍落在 root 的真实路径内。
//
// 逐段而不是只看最近祖先,是因为 workspace 根自身可能就位于 junction 之下
// (Windows 的 Temp 目录即如此):那时「最近已存在祖先」的真实路径是 root 的父级,
// 拿它跟 root 比较会误判。逐段比较天然避开了这一点。
func checkNoEscape(root, full string) error {
	realRoot, err := resolveReal(root)
	if err != nil {
		return fmt.Errorf("拒绝:无法解析压缩工作区根(%v)", err)
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(full))
	if err != nil {
		return fmt.Errorf("拒绝:无法比较路径(%v)", err)
	}
	cur := filepath.Clean(root)
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "." || seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		if _, lerr := os.Lstat(cur); lerr != nil {
			// 该组件尚不存在:其后也不会存在,没有可逃逸的东西
			break
		}
		real, rerr := filepath.EvalSymlinks(cur)
		if rerr != nil {
			return fmt.Errorf("拒绝:无法解析 %s(%v)", cur, rerr)
		}
		if !within(realRoot, filepath.Clean(real)) {
			return fmt.Errorf("拒绝:%s 经符号链接指向压缩工作区之外", cur)
		}
	}
	return nil
}

// resolveReal 展开路径里的符号链接与 junction;不存在时退回绝对规范化路径。
func resolveReal(p string) (string, error) {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real), nil
	}
	return filepath.Abs(filepath.Clean(p))
}
