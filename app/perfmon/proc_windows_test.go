//go:build windows

package perfmon

import (
	"testing"

	"golang.org/x/sys/windows"
)

// TestCPUTimeConversion GetProcessTimes 返回的 kernel/user 是「时长」
// (自进程启动起的 100ns 计数),必须按 High<<32|Low 拼装后除以 10000 得到毫秒。
// 旧实现走 Filetime.Nanoseconds()(按 1601 纪元换算),把时长当纪元纳秒,
// 折成 float64 后溢出成 -4.8e12 这样的负巨值(见性能审查报告 §2.3)。
func TestCPUTimeConversion(t *testing.T) {
	cases := []struct {
		name string
		ft   windows.Filetime
		want float64
	}{
		// 156250 × 100ns = 15.625ms,正是报告 §5.1 实测的那条记录
		{"15.625ms", windows.Filetime{LowDateTime: 156250}, 15.625},
		{"1000ms", windows.Filetime{LowDateTime: 10000000}, 1000},
		// 600s = 6e9 个 100ns 计数,低位溢出到 uint32 之外,验证高位参与换算
		{"600s", windows.Filetime{HighDateTime: 1, LowDateTime: 1705032704}, 600000},
		{"zero", windows.Filetime{}, 0},
	}
	for _, c := range cases {
		if got := ftDurationMs(c.ft); got != c.want {
			t.Fatalf("%s: ftDurationMs=%v,期望 %v", c.name, got, c.want)
		}
	}
}

// TestSampleCPUTimeSane 真实进程采样必须给出非负、量级合理的 cpuMs。
// 换算若回退成旧实现,这里会拿到 -4.8e12 级别的负值而失败。
func TestSampleCPUTimeSane(t *testing.T) {
	s := Sample()
	v, ok := s["cpuMs"].(float64)
	if !ok {
		t.Fatalf("Sample 缺少 cpuMs 字段: %v", s)
	}
	if v < 0 {
		t.Fatalf("cpuMs 为负(%v),换算已溢出", v)
	}
	if v > 30*24*3600*1000 {
		t.Fatalf("cpuMs(%v)超过 30 天量级,换算口径可疑", v)
	}
}
