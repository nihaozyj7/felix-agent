package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 对话附件持久目录 =================
 *
 * 用户附带的图片 / 视频 / 文件一律复制到 %AppData%\Felix\attachments\<对话id>\,
 * 消息里只记这个路径。
 *
 * 为什么不放 temp(旧做法):temp 下的文件会被 SweepTempImages 按 7 天保留期清掉,
 * 而历史消息只存路径,一旦被清,附图缩略图加载失败、模型也再也读不到那个文件,
 * 表现就是「前几天发的图现在拿不到了」。附件属于对话内容本身,生命周期应当与
 * 对话一致(删除对话时由 deleteWorkspaceData 一并清理),而不是随时效过期。
 *
 * 同一次拖入的多个文件保持原名(便于模型从路径认出内容),重名才追加序号;
 * 同一路径重复拖入时命中「已在附件目录内」的短路分支,不会产生副本。
 */

// attachmentsDirName 附件根目录名(位于应用数据目录下)
const attachmentsDirName = "attachments"

// attachmentDir 返回对话附件目录 %AppData%\Felix\attachments\<对话id>(懒创建)。
func attachmentDir(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, attachmentsDirName, safeConvID(convId))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// persistAttachment 把 src 复制到该对话的附件目录,返回目标文件的绝对路径。
// 失败时返回空串与原因(调用方据此把条目降级为原路径或报错)。
func persistAttachment(convId, src string) (string, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", fmt.Errorf("路径为空")
	}
	info, err := os.Stat(src)
	if err != nil {
		return "", fmt.Errorf("无法读取文件:%v", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("不是文件")
	}
	dir, err := attachmentDir(convId)
	if err != nil {
		return "", fmt.Errorf("无法创建附件目录:%v", err)
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		abs = src
	}
	// 已在附件目录内(同一路径重复拖入 / 粘贴落盘后再次登记):不产生副本
	if strings.EqualFold(filepath.Dir(abs), dir) {
		return abs, nil
	}
	dst := uniqueFilePath(dir, sanitizeFileName(filepath.Base(abs)))
	if err := copyFileTo(abs, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// sanitizeFileName 清洗文件名中 Windows 不允许的字符(来源不可信:剪贴板给的名字)。
func sanitizeFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "未命名附件"
	}
	return name
}

// uniqueFilePath 在 dir 下为 name 找一个未被占用的路径:同名时追加 -1、-2 ……
// (保留扩展名,便于模型从路径判断文件类型)。
func uniqueFilePath(dir, name string) string {
	dst := filepath.Join(dir, name)
	if !fileExists(dst) {
		return dst
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if !fileExists(cand) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%d_%s", os.Getpid(), name))
}

// fileExists 判断路径是否已存在(目录也算占用)。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// copyFileTo 复制文件(不保留原始时间戳,内容一致即可)。中途失败时删掉半个目标文件。
func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("读取失败:%v", err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("写入失败:%v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("复制失败:%v", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("写入失败:%v", err)
	}
	return nil
}

// clearAttachments 删除该对话的附件目录(删除对话时调用)。
func clearAttachments(convId string) {
	base, err := appDataDir()
	if err != nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(base, attachmentsDirName, safeConvID(convId)))
}
