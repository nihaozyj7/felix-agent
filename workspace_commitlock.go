package main

import "sync"

/* ================= 提交串行化 =================
 *
 * 版本提交是「遍历 + 算哈希 + 写对象 + 更新索引」的组合动作,同一次提交本身
 * 不能被拆开。前端在每条回复收尾时都会调一次 CommitWorkspace,用户连发、
 * 或同时点「回退」时就会出现同一对话的两个写操作并发跑同一个仓库,
 * 轻则互相覆盖索引,重则留下半完成的提交。
 *
 * 这里按对话加一把锁:同一对话的提交/回退串行,不同对话之间仍然并行
 * (每个对话是独立的影子仓库,互不相干)。
 */

var (
	convWriteMu    sync.Mutex
	convWriteLocks = map[string]*sync.Mutex{}
)

// lockConvWrite 取得该对话的写锁,返回释放函数
func lockConvWrite(convId string) func() {
	convWriteMu.Lock()
	m := convWriteLocks[convId]
	if m == nil {
		m = &sync.Mutex{}
		convWriteLocks[convId] = m
	}
	convWriteMu.Unlock()
	m.Lock()
	return m.Unlock
}
