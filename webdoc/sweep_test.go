package webdoc

import (
	"os"
	"testing"
	"time"
)

// TestSweepLeftoversRemovesStaleDirs 陈旧残留目录被清掉,刚活跃过的保留。
func TestSweepLeftoversRemovesStaleDirs(t *testing.T) {
	temp := os.TempDir()
	stale, err := os.MkdirTemp(temp, leftoverProfilePrefix)
	if err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	fresh, err := os.MkdirTemp(temp, leftoverProfilePrefix)
	if err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	defer os.RemoveAll(fresh)

	// 把 stale 的修改时间推早到宽限期之外,模拟上次运行遗留
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatalf("修改目录时间失败: %v", err)
	}

	rep := SweepLeftovers()

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("陈旧残留目录应被删除: %s", stale)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("刚活跃过的目录不应被删除: %s", fresh)
	}
	if rep.Dirs < 1 {
		t.Fatalf("报告应统计删除数量,实际 %+v", rep)
	}
}
