package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* ================= 压缩记录(每次压缩一条,可回看) =================
 *
 * 用户对压缩最常见的不满不是「压了什么」,而是「不知道它做了什么、省了多少」:
 * 面板只显示当前占用,压完一次之后没有任何痕迹。
 * 这里按对话追加一条记录(参考 gemini-cli 的 tokens_before/after 遥测与
 * codex 把压缩记录随会话保存的做法),面板据此显示「前 → 后、耗时、方式」。
 *
 * 记录文件与 archive 同目录(compact/<convId>/log.jsonl),随对话删除一起清理。
 */

// compactModeDigest 确定性瘦身直接出结果(0 模型调用)。
const (
	compactModeDigest   = "digest"
	compactModeOneShot  = "oneshot"
	compactModeSubAgent = "subagent"
)

// CompactRecord 一次压缩的记录。
type CompactRecord struct {
	At           string `json:"at"`           // 完成时刻(RFC3339,本地时区)
	Mode         string `json:"mode"`         // digest | oneshot | subagent
	BeforeTokens int    `json:"beforeTokens"` // 压缩前消息估算
	AfterTokens  int    `json:"afterTokens"`  // 压缩后消息估算
	DurationMs   int64  `json:"durationMs"`
	KeptUserMsgs int    `json:"keptUserMsgs"` // 逐字保留的用户原话条数
	Segments     int    `json:"segments"`     // 覆盖的段数
	SummaryRunes int    `json:"summaryRunes"` // 摘要字符数
	Model        string `json:"model"`        // 摘要用的模型(0 调用时为空)
	Inflated     bool   `json:"inflated"`     // 压缩后没有变小,已回滚
}

// compactRecordFile 记录文件路径(与 archive 同一个对话目录)。
func compactRecordFile(convId string) (string, error) {
	root, err := compactRootDir(convId)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "log.jsonl"), nil
}

// appendCompactRecord 追加一条压缩记录。失败不影响压缩本身(只是少一条历史)。
func appendCompactRecord(convId string, rec CompactRecord) {
	if strings.TrimSpace(convId) == "" {
		return
	}
	path, err := compactRecordFile(convId)
	if err != nil {
		return
	}
	if rec.At == "" {
		rec.At = time.Now().Format(time.RFC3339)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

// compactHistoryLimit 面板最多显示几条记录(再多也没人看)。
const compactHistoryLimit = 20

// CompactHistory 读取该对话最近的压缩记录(新的在前)。
// 供上下文面板显示;没有记录时返回空切片(前端按空态处理)。
// 必须返回**非 nil** 切片:nil 切片序列化成 JSON 的 null,前端 `history.length`
// 会直接抛异常 —— 而渲染期异常会让整个弹层被 Vue 换成注释节点(面板凭空消失,
// 且开关状态仍是「打开」,再点按钮打不开)。所以这里一律给空切片。
func (a *App) CompactHistory(convId string) []CompactRecord {
	empty := []CompactRecord{}
	if strings.TrimSpace(convId) == "" {
		return empty
	}
	path, err := compactRecordFile(convId)
	if err != nil {
		return empty
	}
	f, err := os.Open(path)
	if err != nil {
		return empty
	}
	defer f.Close()
	var all []CompactRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec CompactRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue // 损坏的行跳过,不影响其余记录
		}
		all = append(all, rec)
	}
	// 倒序(新的在前),只留最近若干条
	out := make([]CompactRecord, 0, compactHistoryLimit)
	for i := len(all) - 1; i >= 0 && len(out) < compactHistoryLimit; i-- {
		out = append(out, all[i])
	}
	return out
}
