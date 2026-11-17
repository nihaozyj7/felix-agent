package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

/* ================= 提交串行化 ================= */

// TestCommitWorkspaceConcurrent 同一对话并发提交:不报错,且只产生一个提交
func TestCommitWorkspaceConcurrent(t *testing.T) {
	isolateAppData(t)
	a := &App{}
	conv := "conv-concurrent"
	ws := a.CreateWorkspace(conv)
	msgs := json.RawMessage(`[]`)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	var committed int32
	results := make([]CommitResult, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := a.CommitWorkspace(conv, "并发", "", msgs)
			results[i] = r
			if r.Committed {
				atomic.AddInt32(&committed, 1)
			}
		}(i)
	}
	wg.Wait()

	if got := atomic.LoadInt32(&committed); got != 1 {
		t.Fatalf("并发提交应只产生 1 个提交,实得 %d", got)
	}
	for i, r := range results {
		if !r.Ok && !r.Committed {
			t.Fatalf("第 %d 次调用失败: %+v", i, r)
		}
	}
	// 仓库仍然可用:索引里能看到 a.txt
	if tracked := trackedNames(t, repoOfApp(t, conv)); !tracked["a.txt"] {
		t.Fatal("并发提交后索引损坏")
	}
}

// TestLockConvWriteIndependent 不同对话的锁互不阻塞,同对话释放后可再次获取
func TestLockConvWriteIndependent(t *testing.T) {
	unlockA := lockConvWrite("lock-a")
	done := make(chan struct{})
	go func() {
		unlockB := lockConvWrite("lock-b")
		unlockB()
		close(done)
	}()
	select {
	case <-done:
	case <-make(chan struct{}):
		t.Fatal("不同对话的锁不应互相阻塞")
	}
	unlockA()
	unlockA2 := lockConvWrite("lock-a")
	unlockA2()
}
