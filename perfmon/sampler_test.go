package perfmon

import (
	"runtime"
	"testing"
	"time"
)

// TestSamplerEmitsProcEvent 启动采样器后必须落一条 proc 事件,且字段口径正确:
//   - intervalS 标明采样间隔;
//   - cpuMs 若存在必须非负(换算错误时会是大负数,见性能审查报告 §2.3);
//   - cpuPct 是「单核百分比」,故另有 cores 与 cpuPctAllCores 供换算。
//
// 第一次采样一定落盘(lastRecord 为零值,作为启动锚点),所以这里不必等到
// 「异常才记录」的条件成立。
func TestSamplerEmitsProcEvent(t *testing.T) {
	dir := t.TempDir()
	SetDir(dir)
	defer SetDir("")
	StartSampler(50 * time.Millisecond)
	time.Sleep(400 * time.Millisecond)
	Flush(2 * time.Second)

	var proc map[string]any
	for _, ev := range readEvents(t, dir) {
		if ev["kind"] == "proc" {
			proc = ev
			break
		}
	}
	if proc == nil {
		t.Fatal("采样器没有落任何 proc 事件")
	}
	if _, ok := proc["intervalS"]; !ok {
		t.Fatalf("proc 事件缺 intervalS: %v", proc)
	}
	if v, ok := proc["cpuMs"].(float64); ok && v < 0 {
		t.Fatalf("cpuMs 为负(%v),换算溢出", v)
	}
	if runtime.GOOS == "windows" {
		if cores, ok := proc["cores"].(float64); !ok || cores < 1 {
			t.Fatalf("proc 事件缺 cores: %v", proc)
		}
		if _, ok := proc["cpuPctAllCores"].(float64); !ok {
			t.Fatalf("proc 事件缺 cpuPctAllCores: %v", proc)
		}
	}
}
