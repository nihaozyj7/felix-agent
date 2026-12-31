package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ---------------- 路径安全:工作区边界与真实路径 ---------------- */

// pathInWorkspace 判断目标路径是否位于工作区内(允许直接等于工作区)
func pathInWorkspace(ws, target string) bool {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(ws, target)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

// secureWriteTarget 校验写入目标安全:词法上在工作区内,
// 且沿目录链解析最近的已存在祖先,其真实路径仍不逃逸工作区
// (防 symlink/junction 写穿,包括"中间级是 symlink + 深路径尚不存在"的场景)。
// 目标已存在时若其本身是符号链接也拒绝。
func secureWriteTarget(ws, target string) error {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	if !pathInWorkspace(ws, target) {
		return fmt.Errorf("拒绝:写入路径超出工作区(工作区所有权)")
	}
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝:目标文件是符号链接")
		}
	}
	real, err := resolveRealAncestor(target)
	if err != nil {
		// fail-closed:解析失败(权限等)也拒绝,不做静默放行
		return fmt.Errorf("拒绝:无法解析目标目录(%v)", err)
	}
	if !realPathInWorkspace(ws, real) {
		return fmt.Errorf("拒绝:目标目录经符号链接指向工作区外")
	}
	return nil
}

// realPathInWorkspace 判断解析后的真实路径是否仍属于工作区。
// 工作区自身可能就是符号链接(如 macOS 的 /var → /private/var、Windows 的
// junction),因此按「原样」与「解析后」两种形式都比较一次,避免误判逃逸。
func realPathInWorkspace(ws, real string) bool {
	if pathInWorkspace(ws, real) {
		return true
	}
	if wsReal, err := resolveRealPath(ws); err == nil {
		return pathInWorkspace(wsReal, real)
	}
	return false
}

// resolveRealAncestor 从 target 的父目录向上找到最近的已存在祖先,返回其真实路径
// (解析 symlink/junction 之后)。secureWriteTarget 与 targetEscapesWorkspace 共用它,
// 保证「是否越界」与「是否需要用户确认」两处判定完全一致。
func resolveRealAncestor(target string) (string, error) {
	dir := filepath.Dir(filepath.Clean(target))
	for {
		if _, err := os.Lstat(dir); err == nil {
			return resolveRealPath(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("未找到已存在的祖先目录")
		}
		dir = parent
	}
}

// resolveRealPath 展开路径里的符号链接与 junction,返回真实路径。
// filepath.EvalSymlinks 只处理符号链接:实测(Go 1.25/Windows)junction 的 Lstat 不带
// ModeSymlink、EvalSymlinks 会原样返回,而 junction 恰恰是普通用户无需特权就能创建的
// 穿透手段,所以这里再用 os.Readlink 逐段补一遍。
func resolveRealPath(p string) (string, error) {
	cur, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	// junction 可能指向另一个 junction,展开结果不稳定就多来几轮(碰环则原样返回)
	for i := 0; i < 4; i++ {
		next, changed := expandJunctions(cur)
		if !changed {
			break
		}
		cur = next
	}
	return cur, nil
}

// expandJunctions 逐段尝试 Readlink,把 reparse point 展开成其目标路径,
// 返回展开结果与是否发生过替换。普通目录 Readlink 报错,跳过即可。
func expandJunctions(p string) (string, bool) {
	vol := filepath.VolumeName(p)
	cur := vol + string(filepath.Separator)
	changed := false
	for _, seg := range strings.Split(strings.TrimPrefix(p, vol), string(filepath.Separator)) {
		if seg == "" {
			continue
		}
		cur = filepath.Join(cur, seg)
		tgt, err := os.Readlink(cur)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(tgt) {
			tgt = filepath.Join(filepath.Dir(cur), tgt)
		}
		cur = filepath.Clean(tgt)
		changed = true
	}
	return cur, changed
}

// targetEscapesWorkspace 报告写入目标是否实际逃逸工作区(词法越界,或经 symlink
// 穿透到工作区外)。目标本身是符号链接不算逃逸(那种情况由 secureWriteTarget 直接拒绝)。
// 引擎用它决定是否弹确认条,因此必须与 secureWriteTarget 用同一套真实路径解析,
// 否则会出现「确认条永不出现、错误提示却让用户去点确认条」的死角。
func targetEscapesWorkspace(ws, target string) bool {
	ws = filepath.Clean(ws)
	target = filepath.Clean(target)
	if !pathInWorkspace(ws, target) {
		return true
	}
	real, err := resolveRealAncestor(target)
	if err != nil {
		return true // fail-closed:解析不出来就交给用户确认,不静默放行
	}
	return !realPathInWorkspace(ws, real)
}
