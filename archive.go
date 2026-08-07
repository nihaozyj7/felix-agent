package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

/* ================= 上下文归档:被压缩/裁剪的原始消息落盘 =================
 *
 * 借鉴 reasonix 的「canonical 永不真删,只装投影」:上下文压缩/免费裁剪会从
 * 模型可见消息中移除旧内容,但被移除的原始消息先归档到磁盘,可追溯、可恢复
 * (当前不提供 UI 恢复,仅保证不永久丢失;后续可加「查看归档」能力)。
 *
 * 目录在 `%AppData%\nyaachat\archive\<convId>\`(工作区外,与 toolcache 同级):
 *   - 不污染工作区 git 仓库与对话快照;
 *   - 随对话删除一并清理;
 *   - 每次压缩写一个新文件 `<unix纳秒>.json`(JSON 数组,含时间戳与角色),
 *     文件名时间排序即压缩历史顺序;文件权限 0600(可能含敏感内容)。
 */

// archiveDir 返回对话的上下文归档目录(不存在则创建)。
// convId 非法(路径穿越等)时用 hash 替代,防前端传入 "../"。
func archiveDir(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	if !isValidConvID(convId) {
		convId = hashConvID(convId)
	}
	dir := filepath.Join(base, "archive", convId)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// archiveSeq 归档文件名的进程内序号:与纳秒时间戳组合,防止同值(Windows 时钟粒度
// 可能让连续两次 UnixNano 相同)导致文件被覆盖
var archiveSeq uint64

// writeArchive 把被压缩/裁剪移除的消息落盘归档。失败不阻断压缩(静默忽略,
// 归档是防御性兜底,不是主流程)。
func writeArchive(convId string, msgs []map[string]any) {
	if len(msgs) == 0 {
		return
	}
	dir, err := archiveDir(convId)
	if err != nil {
		return
	}
	// 归档消息只保留模型可见字段 + 时间戳,避免带出内部状态
	records := make([]map[string]any, 0, len(msgs))
	now := time.Now().Format(time.RFC3339Nano)
	for _, m := range msgs {
		rec := map[string]any{"ts": now}
		if role, ok := m["role"].(string); ok {
			rec["role"] = role
		}
		if c, ok := m["content"].(string); ok && c != "" {
			rec["content"] = c
		}
		if id, ok := m["tool_call_id"].(string); ok && id != "" {
			rec["tool_call_id"] = id
		}
		if tc, ok := m["tool_calls"]; ok {
			rec["tool_calls"] = tc
		}
		records = append(records, rec)
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%d.json", time.Now().UnixNano(), atomic.AddUint64(&archiveSeq, 1)))
	_ = os.WriteFile(path, data, 0o600)
}

// clearArchive 删除对话的整个上下文归档目录(删除对话时调用)
func clearArchive(convId string) {
	base, err := appDataDir()
	if err != nil {
		return
	}
	if !isValidConvID(convId) {
		convId = hashConvID(convId)
	}
	_ = os.RemoveAll(filepath.Join(base, "archive", convId))
}

// hashConvID 非法 convId 生成稳定 hash 别名(与 toolcache.go 同款),防路径穿越
func hashConvID(convId string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(convId))
	return fmt.Sprintf("x-%x", h.Sum32())
}

// archiveFiles 列出对话的归档文件(测试/调试用;按文件名排序 = 压缩时间顺序)
func archiveFiles(convId string) []string {
	base, err := appDataDir()
	if err != nil {
		return nil
	}
	if !isValidConvID(convId) {
		convId = hashConvID(convId)
	}
	entries, err := os.ReadDir(filepath.Join(base, "archive", convId))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, e.Name())
		}
	}
	return out
}
