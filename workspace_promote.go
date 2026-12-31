package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

/* ---------------- 临时对话 → 永久对话 ---------------- */

// WorkspacePromoteResult 「转为永久对话」的结果(Path = 改名/搬迁后的工作区路径)
type WorkspacePromoteResult struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// isTempWorkspacePath 判定「临时对话的默认工作区」:位于 workspace 根下的直接子目录。
// 历史栏分组按这个口径把这类对话归进「临时对话」组,删除对话时也按它决定是否连带删除文件夹。
// 「转为永久对话」因此必须把文件夹搬出 workspace 根(见 permanentWorkspaceRoot):
// 只要还留在根下,它就仍是临时目录,删对话时会被连带删掉。
func isTempWorkspacePath(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	cp := filepath.Clean(p)
	return strings.EqualFold(filepath.Dir(cp), filepath.Clean(root)) && pathInWorkspace(root, cp)
}

// permanentWorkspaceRoot 返回「原地重命名」时永久对话工作区的存放目录 %AppData%\Felix\projects。
func permanentWorkspaceRoot() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "projects")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

// PromoteWorkspace 把临时对话的工作区(位于 workspace 根下的直接子目录)转为永久对话的工作区:
//   - destParent 为空 → 原地重命名:搬进 Felix 自己的持久目录 %AppData%\Felix\projects\<name>
//     (不打乱用户目录,只是换个有意义的名字);
//   - destParent 非空 → 移动并重命名:把整个工作区文件夹搬到 <destParent>\<name>。
//
// 两种方式都不改文件夹里的内容,只搬目录 + 改写 index.json 登记;转完之后它不再是
// 「临时对话」(分组里成为独立项目组,删除对话也不再连带删文件夹)。
func (a *App) PromoteWorkspace(convId, name, destParent string) WorkspacePromoteResult {
	convId = strings.TrimSpace(convId)
	if !isValidConvID(convId) {
		return WorkspacePromoteResult{Error: "非法对话 id"}
	}
	rawName := strings.TrimSpace(name)
	if rawName == "" {
		return WorkspacePromoteResult{Error: "请输入新的名称"}
	}
	folder := sanitizeFolderName(rawName)
	cur, ok := workspaceIfRegistered(convId)
	if !ok || cur == "" {
		return WorkspacePromoteResult{Error: "该对话还没有工作区"}
	}
	root, err := workspaceRoot()
	if err != nil {
		return WorkspacePromoteResult{Error: err.Error()}
	}
	if !isTempWorkspacePath(root, cur) {
		return WorkspacePromoteResult{Error: "该对话已经是永久对话"}
	}
	var target string
	if dest := strings.TrimSpace(destParent); dest == "" {
		perm, perr := permanentWorkspaceRoot()
		if perr != nil {
			return WorkspacePromoteResult{Error: perr.Error()}
		}
		target = filepath.Join(perm, folder)
	} else {
		abs, aerr := filepath.Abs(dest)
		if aerr != nil {
			return WorkspacePromoteResult{Error: "目标目录不可用:" + aerr.Error()}
		}
		if info, serr := os.Stat(abs); serr != nil || !info.IsDir() {
			return WorkspacePromoteResult{Error: "目标目录不存在:" + abs}
		}
		// 落在临时工作区根下的目录一律会被当成临时对话(连同删除对话时的连带删除),不接受
		if pathInWorkspace(root, abs) {
			return WorkspacePromoteResult{Error: "不能放在临时工作区目录下,请另选一个目录"}
		}
		target = filepath.Join(abs, folder)
	}
	cur = filepath.Clean(cur)
	if _, serr := os.Stat(target); serr == nil {
		return WorkspacePromoteResult{Error: "目标已存在:" + target}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return WorkspacePromoteResult{Error: "无法创建目标目录:" + err.Error()}
	}
	if err := moveDir(cur, target); err != nil {
		return WorkspacePromoteResult{Error: "移动工作区失败:" + err.Error()}
	}
	if err := (&workspaceIndex{}).rewritePath(cur, target, convId); err != nil {
		// 登记没改成:把文件夹搬回原处,避免「目录搬走了但登记还指着旧路径」
		_ = moveDir(target, cur)
		return WorkspacePromoteResult{Error: "更新工作区登记失败:" + err.Error()}
	}
	return WorkspacePromoteResult{Path: target}
}

// moveDir 把目录 src 整个搬到 dst(含全部内容)。
// 先试 os.Rename(同卷瞬时完成);跨卷(如 C: 的 AppData 搬到 D: 的项目目录)会失败,
// 此时退化为「复制全部内容 → 复制成功后再删源目录」,保证源目录不会在复制失败时被删掉。
func moveDir(src, dst string) error {
	renameErr := os.Rename(src, dst)
	if renameErr == nil {
		return nil
	}
	if err := copyDirTree(src, dst); err != nil {
		_ = os.RemoveAll(dst) // 清掉复制到一半的目标,不留半成品
		return renameErr
	}
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("已复制到新位置,但删除原目录失败: %w", err)
	}
	return nil
}

// copyDirTree 递归复制目录(仅普通文件与子目录;符号链接等特殊文件报错而不是静默跳过)
func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("不支持复制非普通文件:%s", rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFileContents(p, target, info.Mode().Perm())
	})
}

// copyFileContents 流式复制单个文件(不整份读进内存,避免大文件把内存打满)
func copyFileContents(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
