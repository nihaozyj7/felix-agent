package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 工具结果缓存:大结果落盘,上下文只回填「预览 + 文件地址」 =================
 *
 * agent 工具循环中,大结果(read/命令工具/grep 等)不再全文回填给模型,
 * 而是写入工作区外的缓存目录,回填文本只含「预览 + 缓存文件绝对路径」;
 * 模型需要完整内容时用 read(start_line/end_line 行号翻页)自行读取。
 *
 * 缓存目录在 `%AppData%\Felix\toolcache\<convId>\`(工作区外):
 *   - 不污染工作区 git 仓库(CommitWorkspace 的 git add -A 不会收录)与对话快照;
 *   - 随对话删除一并清理;
 *   - 文件按「工具名-参数hash」命名:同一工具同一参数命中同一文件,天然去重。
 * 缓存内容可能含敏感命令输出,文件权限 0600。
 */

// toolCacheDir 返回对话的工具结果缓存目录(不存在则创建)。
// convId 必须合法(同工作区约束 ^[A-Za-z0-9_\-]{1,64}$),非法时用 hash 替代,
// 防止前端传入 "../" 等造成路径逃逸。
func toolCacheDir(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "toolcache", safeConvID(convId))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// writeToolCache 把工具结果写入缓存文件,返回绝对路径。
// args 参与命名:同一工具同一参数的重复调用命中同一文件(幂等覆盖)。
// 内容与已落盘完全一致时跳过写盘(高频重复调用避免反复全量写盘)。
func writeToolCache(convId, toolName string, args json.RawMessage, content string) (string, error) {
	return writeToolCacheExt(convId, toolName, args, content, ".txt")
}

// writeToolCacheExt 同 writeToolCache,可指定扩展名(如 web_fetch 用 ".md" 存正文)。
func writeToolCacheExt(convId, toolName string, args json.RawMessage, content, ext string) (string, error) {
	dir, err := toolCacheDir(convId)
	if err != nil {
		return "", err
	}
	h := fnv.New32a()
	_, _ = h.Write(args)
	name := fmt.Sprintf("%s-%x%s", sanitizeCacheName(toolName), h.Sum32(), ext)
	path := filepath.Join(dir, name)
	if old, rerr := os.ReadFile(path); rerr == nil && string(old) == content {
		return path, nil
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// sanitizeCacheName 清洗工具名为安全文件名(非法字符替换为下划线)
func sanitizeCacheName(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	if sb.Len() == 0 {
		return "tool"
	}
	return sb.String()
}

// clearToolCache 删除对话的整个工具结果缓存目录(删除对话时调用)
func clearToolCache(convId string) {
	base, err := appDataDir()
	if err != nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(base, "toolcache", safeConvID(convId)))
}
