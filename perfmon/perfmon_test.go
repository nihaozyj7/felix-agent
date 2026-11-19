package perfmon

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readEvents 读出目录下所有 perf-*.jsonl 事件(按行解析)。
func readEvents(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取日志目录失败: %v", err)
	}
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "perf-") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("打开日志失败: %v", err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			var rec map[string]any
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
				t.Fatalf("日志行不是合法 JSON: %v", err)
			}
			out = append(out, rec)
		}
		f.Close()
	}
	return out
}

func TestEmitWritesJSONL(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")

	Emit("custom", map[string]any{"foo": "bar"})
	EmitConv("conv-1", "custom", map[string]any{"n": 3})
	Flush(2 * time.Second)

	evs := readEvents(t, dir)
	if len(evs) != 2 {
		t.Fatalf("事件数 = %d, 期望 2", len(evs))
	}
	if evs[0]["kind"] != "custom" || evs[0]["foo"] != "bar" {
		t.Fatalf("第一条事件不符: %+v", evs[0])
	}
	if evs[0]["conv"] != nil {
		t.Fatalf("无对话归属时不应写 conv 字段: %+v", evs[0])
	}
	if evs[1]["conv"] != "conv-1" {
		t.Fatalf("带对话归属的事件缺 conv: %+v", evs[1])
	}
	if _, ok := evs[0]["ts"].(float64); !ok {
		t.Fatalf("事件缺少毫秒时间戳 ts: %+v", evs[0])
	}
}

func TestSpanThreshold(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")

	// 快操作:低于阈值不记录
	Start("fast", 500, map[string]any{"x": 1}).End(nil)
	// 慢操作:超过阈值记录
	sp := Start("slow", 10, map[string]any{"x": 2})
	time.Sleep(20 * time.Millisecond)
	ms := sp.End(nil)
	if ms < 10 {
		t.Fatalf("耗时统计异常: %v", ms)
	}
	// 失败操作:即使很快也记录
	Start("fail", 500, nil).End(errors.New("boom"))
	// minMS 为负:无论多快都记录
	Start("always", -1, nil).End(nil)
	Flush(2 * time.Second)

	kinds := map[string]map[string]any{}
	for _, ev := range readEvents(t, dir) {
		kinds[ev["kind"].(string)] = ev
	}
	if _, ok := kinds["fast"]; ok {
		t.Fatal("低于阈值且无错误时不应急记录")
	}
	if kinds["slow"] == nil {
		t.Fatal("超过阈值的操作应记录")
	}
	if kinds["slow"]["x"].(float64) != 2 {
		t.Fatalf("字段未传入: %+v", kinds["slow"])
	}
	if _, ok := kinds["slow"]["ms"].(float64); !ok {
		t.Fatalf("慢操作缺 ms 字段: %+v", kinds["slow"])
	}
	if kinds["fail"] == nil || kinds["fail"]["err"] != "boom" {
		t.Fatalf("失败操作应带 err 记录: %+v", kinds["fail"])
	}
	if kinds["always"] == nil {
		t.Fatal("minMS 为负时应无条件记录")
	}
}

func TestSpanNilSafeWhenDisabled(t *testing.T) {
	SetDir("")
	if Enabled() {
		t.Fatal("SetDir(\"\") 后应处于关闭状态")
	}
	// 关闭时 Start 返回 nil,链式调用与 End 都不能 panic
	sp := Start("x", 0, nil).Conv("c").Field("k", 1)
	if sp != nil {
		t.Fatal("关闭时 Start 应返回 nil")
	}
	if got := sp.End(nil); got != 0 {
		t.Fatalf("nil span 的 End 应返回 0,得到 %v", got)
	}
	if got := sp.Elapsed(); got != 0 {
		t.Fatalf("nil span 的 Elapsed 应返回 0,得到 %v", got)
	}
}

func TestSpanEndIdempotent(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")

	sp := Start("dup", -1, nil)
	sp.End(nil)
	sp.End(nil) // 重复结束不应产生第二条
	Flush(2 * time.Second)
	if n := len(readEvents(t, dir)); n != 1 {
		t.Fatalf("重复 End 应只记录一次,实际 %d 条", n)
	}
}

func TestShouldRecord(t *testing.T) {
	// 用局部状态验证采样记录策略(不动全局采样器状态)
	now := time.Now()
	cases := []struct {
		name    string
		lastRec time.Time
		lastWS  float64
		cpuPct  float64
		wsMB    float64
		want    bool
	}{
		{"首条锚点", time.Time{}, 0, 1, 100, true},
		{"CPU 高", now.Add(-time.Minute), 100, 80, 100, true},
		{"内存跳涨", now.Add(-time.Minute), 100, 5, 320, true},
		{"都正常且未到基线间隔", now.Add(-time.Minute), 100, 5, 120, false},
		{"都正常但到基线间隔", now.Add(-baselineEvery), 100, 5, 120, true},
	}
	for _, c := range cases {
		lastRecord, lastRecWS = c.lastRec, c.lastWS
		if got := shouldRecord(now, c.cpuPct, c.wsMB); got != c.want {
			t.Fatalf("%s: shouldRecord = %v, 期望 %v", c.name, got, c.want)
		}
	}
	lastRecord, lastRecWS = time.Time{}, 0
}

// TestSampleNonEmpty 采样至少能拿到 goroutine 数(各平台都实现)。
func TestSampleNonEmpty(t *testing.T) {
	s := Sample()
	if _, ok := s["goroutines"]; !ok {
		t.Fatalf("采样结果缺 goroutines: %+v", s)
	}
}
