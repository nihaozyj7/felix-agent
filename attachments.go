package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 粘贴位图的落盘目录 =================
 *
 * 只有「剪贴板里只有像素、没有本地路径」的附件(截图/录屏位图)需要写到这里:
 * %AppData%\Felix\attachments\<对话id>\ ——那是它唯一的物化位置。
 *
 * 用户拖入/选择/从资源管理器复制粘贴的文件、文件夹、图片、视频**不再复制**(见
 * filedrop.go classifyPaths):消息里记的就是用户自己的绝对路径,不额外占磁盘,
 * 也不会出现「模型看到的路径和用户实际位置对不上」。
 *
 * 为什么不放 temp:temp 下的文件会被 SweepTempImages 按 7 天保留期清掉,而历史消息
 * 只存路径,一旦被清就再也读不到;粘贴内容属于对话内容本身,生命周期应当与对话一致
 * (删除对话时由 deleteWorkspaceData 一并清理)。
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

// clearAttachments 删除该对话的附件目录(删除对话时调用)。
func clearAttachments(convId string) {
	base, err := appDataDir()
	if err != nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(base, attachmentsDirName, safeConvID(convId)))
}
