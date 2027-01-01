package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/ctxlog"
)

/* ---------------- 对话持久化:消息正文走磁盘,localStorage 只存索引 ---------------- */

const convSnapshotFile = "conversation.json"

// ConvSnapshot 对话快照(存于 %AppData%\Felix\conversations\<convId>.json,工作区外)
type ConvSnapshot struct {
	ConvId   string          `json:"convId"`
	Title    string          `json:"title"`
	Summary  string          `json:"summary"`
	Time     string          `json:"time"`
	Messages json.RawMessage `json:"messages"` // 前端 ChatMessage[] 原始数据
}

// convSnapshotPath 返回对话消息快照的磁盘路径(%AppData%\Felix\conversations\<convId>.json)。
// 快照是程序自身数据,不落在工作区(工作区仅供 agent/用户使用)。
func convSnapshotPath(convId string) (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "conversations", safeConvID(convId)+".json"), nil
}

/* ---------------- 对话持久化:消息正文走磁盘,localStorage 只存索引 ---------------- */

// errEmptySnapshotOverwrite 新快照为空(nil/null)而盘上已有非空快照时拒绝覆盖。
var errEmptySnapshotOverwrite = errors.New("空快照拒绝覆盖已有对话")

// emptyMessagePayload 判断消息是否为空载荷(nil/空白/"null")。
// 注意:明确的空数组 [] 是合法的「清空对话」,不算空载荷,照常写入。
func emptyMessagePayload(messages json.RawMessage) bool {
	s := strings.TrimSpace(string(messages))
	return s == "" || s == "null"
}

// snapshotHasMessages 判断盘上已有快照是否含消息(空快照守卫用)。
// 快照本身已损坏时不保护:让新数据覆盖掉坏文件。
func snapshotHasMessages(snapPath string) bool {
	data, err := os.ReadFile(snapPath)
	if err != nil {
		return false
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return false
	}
	s := strings.TrimSpace(string(snap.Messages))
	return s != "" && s != "null" && s != "[]"
}

// convSnapshotTimeLayout 快照 Time 字段的时间格式(前端 utils/ids 的 snapshotStamp 同口径)。
const convSnapshotTimeLayout = "2006-01-02 15:04"

// writeConvSnapshot 原子写入对话快照(调用方须持 lockConvWrite)。
// 快照是程序自身数据(10MB 量级),旧的「截断 + 写」在进程被杀/磁盘满/杀软占用
// 时会留下半截 JSON:下次 LoadConversation 解析失败 → 对话打开为空,再下一次
// 保存就把旧历史彻底覆盖。改用 atomicWriteFile(tmp + fsync + rename),
// 要么是完整旧版、要么是完整新版,不会出现半截文件。
//
// savedAt 是「这段对话最后一次活动的本地时刻」("2006-01-02 15:04"),由前端按
// 对话的 updatedAt 传入;空串表示按写入时刻(now)记。
// **不要退回「一律写 now」**:快照 Time 会被前端 LoadConversation 回填成历史栏
// 显示时间与排序键,而前端启动后会把所有对话各保存一次(每条加载完都换了对象引用),
// 于是「一律 now」等于每次开机把全部对话的时间刷成同一个开机时刻(实测 6 个对话
// 的 time 全是 19:24)。
func writeConvSnapshot(convId, title, summary, savedAt string, messages json.RawMessage) error {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return err
	}
	// 盘上已有非空快照时拒绝用空载荷覆盖:A 端解析失败、或前端 bug 传了 nil,
	// 都不该把真实历史清空(清空对话由显式的空数组 [] 表达)。
	if emptyMessagePayload(messages) && snapshotHasMessages(snapPath) {
		return errEmptySnapshotOverwrite
	}
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
		return err
	}
	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: savedAt, Messages: messages}
	if snap.Time == "" {
		snap.Time = time.Now().Format(convSnapshotTimeLayout)
	}
	// 用 json.Marshal 而不是 MarshalIndent:快照是程序自身数据(不给用户看),
	// MarshalIndent 会把 JSON 里的 messages 重新缩进一遍,落盘体积被放大约 30~60%,
	// 每次收尾还多花一趟扫描。
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	// 读旧文件:既用于「内容没变就跳过」,也用于覆写前留存上一版有效快照。
	// 收尾瞬间会先后有 CommitWorkspace 与前端 400ms 防抖的 SaveConversation 两次调用
	// (P2-9),两次内容常常一模一样;内容一致时整次写盘跳过(省掉 fsync 与 .bak 轮转),
	// 比较的是最终字节,所以只有「真的完全相同」才跳过,不改任何语义。
	old, oldErr := os.ReadFile(snapPath)
	if oldErr == nil && bytes.Equal(old, data) {
		return nil
	}
	// 覆写前留存上一版有效快照:主文件损坏时 LoadConversation 会回读同名 .bak,
	// 所以这里必须真的把上一版写出去(否则那段回读是不可达代码)。
	// 旧文件本身已损坏(半截 JSON)时不备份,避免把唯一的好备份覆盖成坏数据
	// —— 与 SaveConfig 存 settings.json.bak 的口径一致。
	if oldErr == nil && len(old) > 0 && json.Valid(old) {
		_ = atomicWriteFile(snapPath+".bak", old, 0o644)
	}
	return atomicWriteFile(snapPath, data, 0o644)
}

// SaveConversation 把对话消息快照写入 %AppData%\Felix\conversations\<convId>.json
// (仅写盘,不提交 git,供前端频繁持久化;版本提交仍由 CommitWorkspace 在对话完成时负责)。
// Ok=true 表示写盘成功;失败时前端不记录"已保存"引用,下次变更可重试。
// savedAt 见 writeConvSnapshot:前端传该对话的最后活动时刻,空串则按 now。
func (a *App) SaveConversation(convId, title, summary, savedAt string, messages json.RawMessage) CommitResult {
	// 与 CommitWorkspace 共用同一把按对话写锁:回复结束瞬间前端的 400ms 防抖保存
	// 与提交是两个独立调用,并发写同一个快照文件会互相覆盖(见 R27)。
	unlock := lockConvWrite(convId)
	defer unlock()
	if err := writeConvSnapshot(convId, title, summary, savedAt, messages); err != nil {
		if errors.Is(err, errEmptySnapshotOverwrite) {
			ctxlog.Emit(convId, "conv_snapshot_reject_empty", nil)
			return CommitResult{Ok: false, Message: "拒绝用空快照覆盖已有对话"}
		}
		ctxlog.Emit(convId, "conv_snapshot_write_fail", map[string]any{"err": err.Error()})
		return CommitResult{Ok: false, Message: "快照写入失败"}
	}
	return CommitResult{Ok: true, Message: "已保存"}
}

// readConvSnapshotFile 读取并解析一份快照文件(备份回读用)。
func readConvSnapshotFile(path string) (ConvSnapshot, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ConvSnapshot{}, false
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ConvSnapshot{}, false
	}
	return snap, true
}

// LoadConversation 读取对话消息快照;无快照时返回空对象(前端按空对话处理)。
// 快照存在但解析失败(截断/损坏)时不静默当空——那会让前端拿空对话覆盖磁盘历史:
// 记 ctxlog 后尝试回读同名 .bak(上一份有效文件),都不可用才返回空。
func (a *App) LoadConversation(convId string) ConvSnapshot {
	snapPath, err := convSnapshotPath(convId)
	if err != nil {
		return ConvSnapshot{}
	}
	data, err := os.ReadFile(snapPath)
	if err != nil {
		if !os.IsNotExist(err) {
			ctxlog.Emit(convId, "conv_snapshot_read_fail", map[string]any{"err": err.Error()})
		}
		return ConvSnapshot{}
	}
	var snap ConvSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		ctxlog.Emit(convId, "conv_snapshot_corrupt", map[string]any{"bytes": len(data), "err": err.Error()})
		log.Printf("对话快照 %s 解析失败(%v),尝试回读备份", filepath.Base(snapPath), err)
		if bak, ok := readConvSnapshotFile(snapPath + ".bak"); ok {
			ctxlog.Emit(convId, "conv_snapshot_recovered", map[string]any{"from": "bak"})
			return bak
		}
		return ConvSnapshot{}
	}
	return snap
}
