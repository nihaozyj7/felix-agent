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

// perfTestSetup 把埋点指向临时目录,返回目录与「读全部事件」的函数。
func perfTestSetup(t *testing.T) (string, func() []map[string]any) {
	t.Helper()
	dir := t.TempDir()
	perfmon.SetDir(dir)
	t.Cleanup(func() { perfmon.SetDir("") })
	read := func() []map[string]any {
		perfmon.Flush(2 * time.Second)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("读日志目录失败: %v", err)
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
					t.Fatalf("日志行非法: %v", err)
				}
				out = append(out, rec)
			}
			f.Close()
		}
		return out
	}
	return dir, read
}

func TestPerfReportArray(t *testing.T) {
	a := &App{}
	_, read := perfTestSetup(t)

	payload := `[{"kind":"frame","fps":18,"longMs":420,"uiTs":1730000000000},` +
		`{"kind":"snapshot","conv":"c1","msgs":42}]`
	if err := a.PerfReport(payload); err != "" {
		t.Fatalf("上报失败: %s", err)
	}

	evs := read()
	if len(evs) != 2 {
		t.Fatalf("事件数 = %d, 期望 2", len(evs))
	}
	if evs[0]["kind"] != "ui.frame" || evs[1]["kind"] != "ui.snapshot" {
		t.Fatalf("前端事件应统一加 ui. 前缀: %+v", evs)
	}
	if evs[0]["fps"].(float64) != 18 {
		t.Fatalf("字段丢失: %+v", evs[0])
	}
	// 前端时间戳保留到 reportedTs(与后端落盘时间对照可观测量上报延迟)
	if evs[0]["reportedTs"].(float64) != 1730000000000 {
		t.Fatalf("reportedTs 应为前端时间戳: %+v", evs[0])
	}
	if _, ok := evs[0]["uiTs"]; ok {
		t.Fatalf("uiTs 应被改名,否则两个时间戳含义混淆: %+v", evs[0])
	}
	if evs[1]["conv"] != "c1" {
		t.Fatalf("业务字段 conv 应原样保留: %+v", evs[1])
	}
}

func TestPerfReportSingleObjectAndErrors(t *testing.T) {
	a := &App{}
	perfTestSetup(t)

	// 单个对象也应接受
	if err := a.PerfReport(`{"kind":"snapshot","note":"手动"}`); err != "" {
		t.Fatalf("单个对象上报失败: %s", err)
	}
	if err := a.PerfReport(""); err == "" {
		t.Fatal("空载荷应报错")
	}
	if err := a.PerfReport("{不是 json"); err == "" {
		t.Fatal("非法 JSON 应报错")
	}
	// 超限载荷直接拒绝,不落盘
	big := `{"kind":"x","pad":"` + strings.Repeat("a", perfPayloadLimit) + `"}`
	if err := a.PerfReport(big); err == "" {
		t.Fatal("超限载荷应被拒绝")
	}
}

func TestPerfReportDisabledIsNoop(t *testing.T) {
	a := &App{}
	perfmon.SetDir("")
	defer perfmon.SetDir("")
	if err := a.PerfReport(`{"kind":"frame"}`); err != "" {
		t.Fatalf("埋点关闭时应静默成功,得到: %s", err)
	}
}

// TestPerfDump 转储应写出 dump 事件且带 goroutine 聚合。
func TestPerfDump(t *testing.T) {
	a := &App{}
	_, read := perfTestSetup(t)

	msg := a.PerfDump()
	if !strings.HasPrefix(msg, "已记录性能现场") {
		t.Fatalf("返回摘要不符: %s", msg)
	}
	evs := read()
	if len(evs) != 1 || evs[0]["kind"] != "dump" {
		t.Fatalf("应有且仅有一条 dump 事件: %+v", evs)
	}
	if _, ok := evs[0]["goroutines"].(float64); !ok {
		t.Fatalf("dump 缺 goroutines 字段: %+v", evs[0])
	}
	if _, ok := evs[0]["top"].([]any); !ok {
		t.Fatalf("dump 缺 goroutine 聚合 top 字段: %+v", evs[0])
	}
}

// TestGoroutineTopGrouping 验证按顶层函数聚合(goroutine 数取得到、名字非空)。
func TestGoroutineTopGrouping(t *testing.T) {
	top := goroutineTop()
	if len(top) == 0 {
		t.Fatal("应至少聚合出一个 goroutine 分组")
	}
	for _, s := range top {
		if !strings.Contains(s, " × ") {
			t.Fatalf("分组格式应为「函数 × 数量」: %s", s)
		}
		// 必须取到函数名(含包名的点号),而不是 pprof 聚合格式里的地址串
		if strings.HasPrefix(s, "1 @ 0x") || !strings.Contains(s, ".") {
			t.Fatalf("分组项应是函数名而非地址: %s", s)
		}
	}
}

// TestInitPerfLogRespectsSwitch 开关打开时不启用埋点目录。
func TestInitPerfLogRespectsSwitch(t *testing.T) {
	isolateAppData(t)
	a := newTestApp(t)
	if err := a.SaveConfig(Settings{DisablePerfLog: true}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	a.initPerfLog()
	if perfmon.Enabled() {
		t.Fatal("disablePerfLog=true 时埋点应关闭")
	}
}
