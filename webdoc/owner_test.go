package webdoc

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSweepKeepsOwnedDirs 校验属主进程仍存活的 profile 目录不会被清扫掉,
// 即使它的修改时间已经很旧(浏览器运行时不刷新父目录 mtime,时间宽限判断不可靠)。
func TestSweepKeepsOwnedDirs(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), leftoverProfilePrefix)
	if err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// 属主 = 当前进程(存活);同时把目录时间推得很旧
	writeOwnerFile(dir)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatalf("修改目录时间失败: %v", err)
	}
	if !ownerAlive(dir) {
		t.Fatalf("当前进程应被判定为存活属主")
	}

	SweepLeftovers()

	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("活跃实例的 profile 目录不应被删除: %s", dir)
	}
}

// TestSweepRemovesDeadOwnerDirs 属主进程已不在时,目录按残留处理(不再看修改时间)。
func TestSweepRemovesDeadOwnerDirs(t *testing.T) {
	dir, err := os.MkdirTemp(os.TempDir(), leftoverProfilePrefix)
	if err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	// 写入一个必然不存在的 pid(最后区段高位),并保持目录 mtime 新鲜
	if err := os.WriteFile(filepath.Join(dir, ownerFileName), []byte("999999"), 0o644); err != nil {
		t.Fatalf("写属主文件失败: %v", err)
	}
	if ownerAlive(dir) {
		t.Skip("pid 999999 在本机意外存活,跳过")
	}

	rep := SweepLeftovers()

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("属主已死的残留目录应被删除: %s", dir)
	}
	if rep.Dirs < 1 {
		t.Fatalf("报告应统计删除数量,实际 %+v", rep)
	}
}

// TestOwnerAliveNoFile 没有属主文件时(旧版本残留)应返回 false,交由时间宽限兜底。
func TestOwnerAliveNoFile(t *testing.T) {
	dir := t.TempDir()
	if ownerAlive(dir) {
		t.Fatalf("无属主文件时不应判定为存活")
	}
	if hasOwnerFile(dir) {
		t.Fatalf("无属主文件时 hasOwnerFile 应为 false")
	}
	writeOwnerFile(dir)
	if !hasOwnerFile(dir) || !ownerAlive(dir) {
		t.Fatalf("写入属主文件后应判定为当前进程存活")
	}
}
