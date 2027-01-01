package main

import (
	"context"
	"testing"
	"time"
)

/* MCP 刷新的锁粒度(第二轮审查 P2-2 的回归用例)。
 *
 * 锁住的不变式:
 *  1. 同一台 server 同时只允许一次连接尝试(两个 connectServer 并发会拉起两个
 *     stdio 子进程、互相覆盖连接表);
 *  2. 手动刷新(打开设置页就会触发)不被正在进行的连接挂住 —— 从前心跳整段占着
 *     refreshMu 做网络 IO(每台 10s ping + 30s connect),只要有一台不可达,前端
 *     的 RefreshMCP 就被挂住几十秒到两分钟;
 *  3. 心跳在锁外连出来的连接,只要这台 server 仍然需要就照样装上(不能白连一次、
 *     让 server 等下一轮 60s),期间被删掉/改了配置则丢弃,不把过期连接装回表。 */

// mcpTestApp 构造只含用户配置 server 的 App(关闭内置搜索,排除干扰)。
func mcpTestApp(t *testing.T, servers ...MCPServerConfig) *App {
	t.Helper()
	isolateAppData(t)
	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.DisableBuiltinSearch = true
	cfg.MCPServers = servers
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return a
}

// mcpGhostServer 一台连不上的 server(命令不存在 → 连接快速失败,测试不用等超时)。
func mcpGhostServer(name string) MCPServerConfig {
	return MCPServerConfig{Name: name, Type: "stdio", Command: "definitely-not-exist-cmd-xyz", Enabled: true}
}

// TestRefreshMCPNotBlockedByInFlightConnect 心跳正在连某台(最长 30s)时,
// 手动刷新必须立刻返回并把它报成未连接,而不是等它。
func TestRefreshMCPNotBlockedByInFlightConnect(t *testing.T) {
	a := mcpTestApp(t, mcpGhostServer("slow"))
	// 模拟后台心跳正在连这台 server:连接权在整个 connectServer 期间都被持有
	if !a.mcp.claimConnect("slow") {
		t.Fatal("测试抢占连接权失败")
	}
	defer a.mcp.releaseConnect("slow")

	done := make(chan []MCPStatus, 1)
	go func() { done <- a.RefreshMCP() }()
	select {
	case sts := <-done:
		if len(sts) != 1 || sts[0].Name != "slow" {
			t.Fatalf("刷新状态 = %+v", sts)
		}
		if sts[0].Status != "error" || sts[0].Error == "" {
			t.Fatalf("正在被心跳连接的 server 本次应报未连接: %+v", sts[0])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RefreshMCP 被在飞的连接挂住了(它不该等心跳的连接)")
	}
	// 刷新不能把连接权抢走/清掉:否则会与心跳并发拉起第二个子进程
	if a.mcp.claimConnect("slow") {
		t.Fatal("RefreshMCP 把在飞连接的连接权放开了(会并发重复连接)")
	}
}

// TestEnsureConnectionsDoesNotWaitForRefresh 心跳不该排在 refreshMu 后面:
// 一次手动刷新在跑时(它可能正在连几十秒),心跳这一轮照常做自己的事。
func TestEnsureConnectionsDoesNotWaitForRefresh(t *testing.T) {
	a := mcpTestApp(t, mcpGhostServer("ghost"))
	a.mcp.refreshMu.Lock() // 模拟「一次手动刷新正在跑」
	defer a.mcp.refreshMu.Unlock()

	done := make(chan struct{})
	go func() {
		a.ensureConnections()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ensureConnections 被 refreshMu 挡住了(心跳不该占/等这把锁)")
	}
	// 心跳确实干了自己的活:这台没连上的 server 被尝试重连并记了 error
	a.mcp.mu.Lock()
	conn := a.mcp.conns["ghost"]
	a.mcp.mu.Unlock()
	if conn == nil || conn.status != "error" {
		t.Fatalf("心跳未尝试重连: %+v", conn)
	}
}

// TestHeartbeatConnectInstallsStillWantedServer 连接期间发生过手动刷新,但这台
// server 仍然需要 → 刚连出来的连接照样装上(不能白连一次)。
func TestHeartbeatConnectInstallsStillWantedServer(t *testing.T) {
	sc := mcpGhostServer("ghost")
	a := mcpTestApp(t, sc)
	a.mcp.mu.Lock()
	gen := a.mcp.refreshGen
	a.mcp.refreshGen++ // 模拟期间发生过一次手动刷新
	a.mcp.mu.Unlock()

	if conn := a.connectAndInstall(context.Background(), sc, 0, gen); conn == nil {
		t.Fatal("仍然需要的 server,连接不该被丢弃")
	}
	a.mcp.mu.Lock()
	conn, ok := a.mcp.conns["ghost"]
	a.mcp.mu.Unlock()
	if !ok || conn == nil {
		t.Fatal("连接没装进连接表")
	}
}

// TestHeartbeatConnectDiscardsRemovedServer 连接期间这台 server 被删掉了 →
// 连接必须丢弃(关掉),不能把过期连接装回连接表留下孤儿进程。
func TestHeartbeatConnectDiscardsRemovedServer(t *testing.T) {
	a := mcpTestApp(t) // 设置里没有这台 server(已被删除)
	a.mcp.mu.Lock()
	gen := a.mcp.refreshGen
	a.mcp.refreshGen++ // 模拟期间发生过一次手动刷新(它把已删的 server 摘掉了)
	a.mcp.mu.Unlock()

	if conn := a.connectAndInstall(context.Background(), mcpGhostServer("ghost"), 0, gen); conn != nil {
		t.Fatalf("已不在设置里的 server 不该把连接装回去: %+v", conn)
	}
	a.mcp.mu.Lock()
	_, ok := a.mcp.conns["ghost"]
	a.mcp.mu.Unlock()
	if ok {
		t.Fatal("连接表被过期连接污染")
	}
	// 连接权必须已被释放,否则这台 server 之后每次连接都会被跳过
	if !a.mcp.claimConnect("ghost") {
		t.Fatal("连接权没释放:之后的连接会被一直跳过")
	}
	a.mcp.releaseConnect("ghost")
}
