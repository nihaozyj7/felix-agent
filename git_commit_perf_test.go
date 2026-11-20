package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felix/perfmon"
)

/* ================= 提交分段埋点(R1) =================
 *
 * 一次 CommitWorkspace 要经过「写快照 / 收集候选 / Add / Commit / 生成 diff」
 * 五段,合成一个 ms 数字无法定位长尾(实测出现过 1950s 的提交却分不清卡在哪)。
 * 本测试确认这五段都以独立字段落进 git.commit 事件。
 *
 * 注意:perfmon 只记慢于阈值的操作(git.commit 阈值 200ms),所以这里必须造出
 * 一次「真的慢」的提交(几百个文件 + 几十 MB),否则事件根本不落盘。
 */

// loadPerfEvents 读出目录下所有 perf-*.jsonl 事件。
func loadPerfEvents(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取性能日志目录失败: %v", err)
	}
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "perf-") || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("打开性能日志失败: %v", err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			var rec map[string]any
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
				continue
			}
			out = append(out, rec)
		}
		f.Close()
	}
	return out
}

func TestCommitWorkspacePerfSegments(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-segs"
	a.CreateWorkspace(conv)
	ws := testWorkspacePath(conv)

	logDir := t.TempDir()
	perfmon.SetDir(logDir)
	defer perfmon.SetDir("")

	// 造足够大的改动:Add 要逐个文件读全内容算哈希,先写盘再提交
	payload := strings.Repeat("0123456789abcdef", 8<<10) // 128KB
	for i := 0; i < 300; i++ {
		if err := os.WriteFile(filepath.Join(ws, fileNameFor(i)), []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.CommitWorkspace(conv, "批量", "摘要", json.RawMessage(`[]`))
	perfmon.Flush(2 * time.Second)

	events := loadPerfEvents(t, logDir)
	var commitEvents []map[string]any
	for _, ev := range events {
		if ev["kind"] == "git.commit" {
			commitEvents = append(commitEvents, ev)
		}
	}
	if len(commitEvents) == 0 {
		t.Fatalf("没有 git.commit 事件(提交快于 200ms 阈值?),事件总数 %d", len(events))
	}
	for _, ev := range commitEvents {
		if _, ok := ev["msSnap"]; !ok {
			continue // 阈值内落盘的错误路径事件可能没有分段字段
		}
		for _, field := range []string{"msSnap", "msCand", "msAdd", "msCommit", "msDiff"} {
			if _, ok := ev[field]; !ok {
				t.Fatalf("git.commit 事件缺分段字段 %s: %v", field, ev)
			}
		}
		t.Logf("分段落盘: %v", ev)
		// 至少有一段确实记到了耗时(全 0 说明打点位置不对)
		sum := 0.0
		for _, field := range []string{"msSnap", "msCand", "msAdd", "msCommit", "msDiff"} {
			if v, ok := ev[field].(float64); ok {
				sum += v
			}
		}
		if sum <= 0 {
			t.Fatalf("分段耗时为 0,打点未生效: %v", ev)
		}
		return
	}
	t.Fatalf("git.commit 事件都不带分段字段: %v", commitEvents)
}

// TestCommitWorkspaceBulkEvent 单轮 Add 路径数超过 bulkAddWarnFiles 时,
// 必须单独记一条 git.commit.bulk:长尾提交要能归因到「某一轮跑出了大量产物」。
func TestCommitWorkspaceBulkEvent(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	conv := "conv-bulk"
	a.CreateWorkspace(conv)
	ws := testWorkspacePath(conv)

	logDir := t.TempDir()
	perfmon.SetDir(logDir)
	defer perfmon.SetDir("")

	total := bulkAddWarnFiles + 100
	for i := 0; i < total; i++ {
		if err := os.WriteFile(filepath.Join(ws, fileNameFor(i)), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.CommitWorkspace(conv, "大批量", "", json.RawMessage(`[]`))
	perfmon.Flush(2 * time.Second)

	var bulk map[string]any
	for _, ev := range loadPerfEvents(t, logDir) {
		if ev["kind"] == "git.commit.bulk" {
			bulk = ev
		}
	}
	if bulk == nil {
		t.Fatalf("变更 %d 个文件却没有 git.commit.bulk 事件", total)
	}
	if files, _ := bulk["files"].(float64); int(files) != total {
		t.Fatalf("bulk 事件的 files=%v,期望 %d", bulk["files"], total)
	}
}

// fileNameFor 生成第 i 个测试文件名(分散到不同名字,避免大小写与排序影响)
func fileNameFor(i int) string {
	return "f" + strings.Repeat("0", 3-len(intToStr(i))) + intToStr(i) + ".txt"
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
