package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"felix/builtinmcp"
	"felix/drawmcp"
)

/* ================= MCP:模型接入外部能力(接入入口,不内置任何 server) =================
 *
 * 用户通过设置界面配置 MCP server(stdio / http / sse 三种传输),应用作为
 * MCP 客户端连接 server,把其 tools/list 暴露的工具以 `mcp__<server>__<tool>`
 * 命名提供给模型(与 Claude Code / reasonix 命名一致)。
 * 安装/启用即授权:已连接 server 的全部工具直接执行,权限只由
 * 全局 permissionMode 与工作区所有权约束。
 */

type MCPToolInfo struct {
	Name        string `json:"name"`        // 全名 mcp__<server>__<tool>
	RawName     string `json:"rawName"`     // server 内的原始工具名
	Description string `json:"description"` // 描述
	ReadOnly    bool   `json:"readOnly"`    // 是否只读(来自 Annotations.ReadOnlyHint)
}

type MCPStatus struct {
	Name      string        `json:"name"`
	Type      string        `json:"type"`
	Enabled   bool          `json:"enabled"`
	Status    string        `json:"status"` // "disabled" | "connected" | "error"
	Error     string        `json:"error"`
	ToolCount int           `json:"toolCount"`
	Tools     []MCPToolInfo `json:"tools"`
}

type mcpConn struct {
	cfg    MCPServerConfig
	client client.MCPClient
	cancel context.CancelFunc
	status string
	err    string
	tools  []mcp.Tool
	// 保活与重连状态(均在 mcp.mu 下读写):
	// pingMiss 连续心跳失败次数,达到 mcpPingMissLimit 才判定断线;
	// failCount/lastTryAt 记录连续连接失败次数与上次尝试时间,用于指数退避。
	pingMiss  int
	failCount int
	lastTryAt time.Time
	// schemas 是 tools 对应的 OpenAI function schema 缓存:连接成功时构建一次。
	// 这两个字段在 connectServer 里赋值后不再变化,可以在锁外安全读取;
	// 避免每轮对话都持锁对全部工具做一遍 json.Marshal→Unmarshal。
	schemas []map[string]any
}

// mcpManager 管理全部已连接 server(单例挂在 App 上)
type mcpManager struct {
	mu sync.Mutex
	// refreshMu 只序列化**并发的手动刷新**(RefreshMCP):两次刷新同时改连接表
	// 会互相摘除/覆盖对方的连接。后台心跳不占这把锁 —— 它曾经整段(逐个 Ping
	// 10s + 逐个 connect 30s)持锁,只要有一个 server 不可达,前端在心跳窗口里
	// 打开设置页就被挂住几十秒到两分钟。现在心跳与刷新只按 server 名互斥
	// (见 connecting),真正的网络 IO 一律在锁外。
	refreshMu sync.Mutex
	conns     map[string]*mcpConn
	// connecting 正在连接中的 server 名(由 mu 保护)。心跳与手动刷新可能同时想连
	// 同一个 server:两个 connectServer 并发会拉起两个 stdio 子进程、互相覆盖连接表。
	// 后到者直接跳过这次连接(心跳下个 60s 再来,手动刷新则按「未连接」报状态)。
	connecting map[string]bool
	// refreshGen 「手动刷新代次」:RefreshMCP 每次改连接表前 +1(由 mu 保护)。
	// 心跳在锁外连出来的连接若跨过了这个代次,说明期间有手动刷新动过配置,
	// 它的结果可能已不符合当前配置(server 被删/改了)→ 丢弃,不能装回连接表。
	refreshGen int64
	// client 是 ACP 客户端经 session/new 随会话下发的 server(按名索引,生命周期跟随进程)。
	// 它们不写进 settings.json,但与用户配置的 server 走完全相同的连接/心跳/工具暴露链路,
	// 因此并发读写一律在 mu 下进行,取并集的入口是 App.mcpServers。
	client map[string]MCPServerConfig

	// builtin 构造内置 server(由 App 注入,工具调用时读取最新设置得到密钥);
	// nil 表示不提供内置能力
	draw    func() *server.MCPServer
	builtin func(name string) (*server.MCPServer, bool)

	autoOnce sync.Once
	autoMu   sync.Mutex    // 保护 autoStop 的读取/关闭,避免重复 close panic
	autoStop chan struct{} // 关闭后后台保活循环退出
}

func newMCPManager() *mcpManager {
	return &mcpManager{
		conns:      map[string]*mcpConn{},
		connecting: map[string]bool{},
		client:     map[string]MCPServerConfig{},
	}
}

// claimConnect 抢占某个 server 的连接权。false = 别人正在连它,本次跳过。
func (m *mcpManager) claimConnect(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.connecting == nil {
		m.connecting = map[string]bool{}
	}
	if m.connecting[name] {
		return false
	}
	m.connecting[name] = true
	return true
}

// releaseConnect 释放某 server 的连接权(连完/放弃都要调)。
func (m *mcpManager) releaseConnect(name string) {
	m.mu.Lock()
	delete(m.connecting, name)
	m.mu.Unlock()
}

/* ---------------- 连接 / 重连 ---------------- */

// mergeConfiguredServers 把启用中的搜索和第三方绘图服务 合并进用户配置列表。
// 内置 server 不在 settings.json 的 mcpServers 里登记(避免被用户删除/编辑),
// 但参与连接、状态汇总与工具暴露;用户若自行配了同名 server 则不重复添加。
func mergeConfiguredServers(cfg Settings) []MCPServerConfig {
	out := make([]MCPServerConfig, 0, len(cfg.MCPServers)+2)
	out = append(out, cfg.MCPServers...)
	has := func(name string) bool {
		for _, sc := range out {
			if strings.TrimSpace(sc.Name) == name {
				return true
			}
		}
		return false
	}
	if !cfg.DisableBuiltinSearch && !has(builtinmcp.DeepSeekName) {
		out = append(out, MCPServerConfig{Name: builtinmcp.DeepSeekName, Type: "builtin", Enabled: true})
	}
	// AI 绘图:设置里填了绘图密钥才接入(密钥就是开关,清空即停用)
	if !cfg.DisableDraw && strings.TrimSpace(cfg.DrawAPIKey) != "" && !has(drawmcp.DrawName) {
		out = append(out, MCPServerConfig{Name: drawmcp.DrawName, Type: "images", Enabled: true})
	}
	return out
}

// mcpServers 汇总本进程要连的全部 server:用户配置 ∪ 内置 ∪ ACP 客户端下发。
// 同名以用户配置为准(客户端下发的不覆盖本机显式设置,避免远端悄悄改本机行为)。
// 这是连接/状态/工具 schema 三处的唯一取数口径 —— 少一处,客户端下发的 server
// 就会被 RefreshMCP 的「清理已删除 server」逻辑当成幽灵关掉。
func (a *App) mcpServers() []MCPServerConfig {
	out := mergeConfiguredServers(a.loadSettings())
	seen := make(map[string]bool, len(out))
	for _, sc := range out {
		if name := strings.TrimSpace(sc.Name); name != "" {
			seen[name] = true
		}
	}
	a.mcp.mu.Lock()
	extra := make([]MCPServerConfig, 0, len(a.mcp.client))
	for _, sc := range a.mcp.client {
		extra = append(extra, sc)
	}
	a.mcp.mu.Unlock()
	// map 遍历无序:排序后再拼接,保证 toConnect 顺序稳定(日志与状态列表可复现)
	sort.Slice(extra, func(i, j int) bool { return extra[i].Name < extra[j].Name })
	for _, sc := range extra {
		name := strings.TrimSpace(sc.Name)
		if name == "" || seen[name] {
			continue
		}
		out = append(out, sc)
		seen[name] = true
	}
	return out
}

// AttachClientMCPServers 登记 ACP 客户端随会话下发的 server,并尽力把它们连上。
// 登记后 RefreshMCP / 心跳重连 / 工具 schema 全部自然覆盖,不需要另写一套连接逻辑。
// 连接在后台做,但最多等 mcpAttachWait:客户端通常在建完会话立刻发 prompt,
// 异步连接会让第一轮对话看不到这些工具。
func (a *App) AttachClientMCPServers(servers []MCPServerConfig) {
	if len(servers) == 0 {
		return
	}
	a.mcp.mu.Lock()
	for _, sc := range servers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		sc.Name, sc.Enabled = name, true
		a.mcp.client[name] = sc
	}
	a.mcp.mu.Unlock()

	done := make(chan struct{})
	safeGo("客户端 MCP 连接", func() {
		defer close(done)
		a.RefreshMCP()
	})
	select {
	case <-done:
	case <-time.After(mcpAttachWait):
		// 连不上不阻塞建会话:配置已登记,心跳循环会继续重试
		log.Printf("客户端下发的 MCP server 尚未就绪,转后台连接")
	}
}

// mcpRefreshBudget 一次 RefreshMCP 的总时限。单台 server 的连接上限 30s 只是单次,
// 多台 server(尤其都不可达)不能让这个 RPC 无限挂住:超时后还没连的按未连接报,
// 下一次刷新/心跳会接着连。
const mcpRefreshBudget = 60 * time.Second

// RefreshMCP 按当前设置连接/断开全部 MCP server,返回最新状态列表。
// 连接过程在锁外执行(每 server 最长 30s),不阻塞 agent 工具循环;
// 整次刷新受 mcpRefreshBudget 约束,且不再被后台心跳挂住(见 ensureConnections)。
func (a *App) RefreshMCP() []MCPStatus {
	a.mcp.refreshMu.Lock()
	defer a.mcp.refreshMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), mcpRefreshBudget)
	defer cancel()
	servers := a.mcpServers()

	// 第一步:短锁对比配置,确定需要(重新)连接的 server,并摘除旧连接
	var toConnect []MCPServerConfig
	var closing []*mcpConn        // 已摘除、待锁外关闭的连接(Close 可能阻塞数秒)
	prevFails := map[string]int{} // 上次连续失败次数,用于失败后的退避累加
	a.mcp.mu.Lock()
	enabled := map[string]bool{}
	for _, sc := range servers {
		if name := strings.TrimSpace(sc.Name); name != "" {
			enabled[name] = sc.Enabled
		}
	}
	for _, sc := range servers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		if !sc.Enabled {
			closing = append(closing, a.mcp.detachLocked(name))
			continue
		}
		if conn, ok := a.mcp.conns[name]; ok {
			if reflect.DeepEqual(conn.cfg, sc) && conn.status == "connected" {
				continue // 配置未变且已连接 → 复用
			}
			prevFails[name] = conn.failCount
		}
		closing = append(closing, a.mcp.detachLocked(name))
		toConnect = append(toConnect, sc)
	}
	// 清理设置中已删除的 server
	for name := range a.mcp.conns {
		if !enabled[name] {
			closing = append(closing, a.mcp.detachLocked(name))
		}
	}
	// 告知在飞的心跳:连接表被手动刷新改过了(它的结果可能已不符合当前配置)
	a.mcp.refreshGen++
	gen := a.mcp.refreshGen
	a.mcp.mu.Unlock()
	// 锁外关闭:stdio 的 Close 会等子进程退出(数秒),绝不能占着锁
	for _, c := range closing {
		closeMCPConn(c)
	}

	// 第二步:锁外逐个连接(手动刷新/进设置页不受退避限制,但仍累计失败次数)
	// 后台心跳正在连某一台时不去等它(等一次最长 30s 的连接正是要消灭的卡顿):
	// 那台 server 会由心跳连完自己装上,本次状态先按「未连接」报。
	for _, sc := range toConnect {
		if ctx.Err() != nil {
			break // 本次刷新已超时:剩下的按未连接报,下次刷新/心跳再连
		}
		a.connectAndInstall(ctx, sc, prevFails[strings.TrimSpace(sc.Name)], gen)
	}

	// 第三步:汇总状态(启用但未连上统一报 error,与 MCPStatusList 口径一致)
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	statuses := make([]MCPStatus, 0, len(servers))
	for _, sc := range servers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		if !sc.Enabled {
			statuses = append(statuses, MCPStatus{Name: name, Type: sc.Type, Enabled: false, Status: "disabled"})
			continue
		}
		statuses = append(statuses, a.mcp.connStatusLockedOrError(name, sc))
	}
	return statuses
}

// connectAndInstall 连一个 server 并装进连接表(网络 IO 全在锁外,只有短锁做簿记):
// 抢占该 server 的连接权 → 连接 → 装表 → 释放连接权。
//
// gen 是发起本次连接时的「手动刷新代次」:代次变了说明期间有手动刷新动过连接表,
// 此时装表前先复核这台 server 现在是否仍按同一配置启用 —— 仍然需要就照装
// (刚连成功的连接不该白丢),已被删除/改了配置就丢弃并关掉它。
// 返回装进表里的连接;返回 nil 表示这次没抢到连接权或结果已作废(调用方按「没连上」处理)。
func (a *App) connectAndInstall(ctx context.Context, sc MCPServerConfig, prevFails int, gen int64) *mcpConn {
	name := strings.TrimSpace(sc.Name)
	if !a.mcp.claimConnect(name) {
		return nil // 别人(手动刷新/心跳)正在连它:本次跳过,不并发拉第二个子进程
	}
	defer a.mcp.releaseConnect(name)
	conn := a.mcp.connectServer(ctx, sc)
	if conn.status == "connected" {
		conn.failCount = 0
	} else {
		conn.failCount = prevFails + 1
	}
	a.mcp.mu.Lock()
	genChanged := a.mcp.refreshGen != gen
	a.mcp.mu.Unlock()
	if genChanged && !a.serverStillWanted(sc) {
		closeMCPConn(conn) // 锁外关:stdio 的 Close 会等子进程退出数秒
		return nil
	}
	a.mcp.mu.Lock()
	displaced := a.mcp.conns[name]
	a.mcp.conns[name] = conn
	a.mcp.mu.Unlock()
	closeMCPConn(displaced) // 被顶替的旧连接同样在锁外关
	return conn
}

// serverStillWanted 复核某台 server 现在是否仍按同一配置启用(用于锁外连出来的
// 连接在装表前确认:期间可能有手动刷新改过配置、删过这台 server)。
func (a *App) serverStillWanted(sc MCPServerConfig) bool {
	name := strings.TrimSpace(sc.Name)
	for _, cur := range a.mcpServers() {
		if strings.TrimSpace(cur.Name) == name {
			return cur.Enabled && reflect.DeepEqual(cur, sc)
		}
	}
	return false
}

// MCPStatusList 只读返回当前连接状态(不重连)
func (a *App) MCPStatusList() []MCPStatus {
	servers := a.mcpServers()
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	statuses := make([]MCPStatus, 0, len(servers))
	for _, sc := range servers {
		name := strings.TrimSpace(sc.Name)
		if name == "" {
			continue
		}
		statuses = append(statuses, a.mcp.connStatusLockedOrError(name, sc))
	}
	return statuses
}

// connStatusLockedOrError 汇总单个 server 状态(须持 mcp.mu):
// 未启用 → disabled;已连接 → connected;启用但未连上 → error(口径统一,不再区分 connecting/disabled)。
func (m *mcpManager) connStatusLockedOrError(name string, sc MCPServerConfig) MCPStatus {
	if !sc.Enabled {
		return MCPStatus{Name: name, Type: sc.Type, Enabled: false, Status: "disabled"}
	}
	if conn, ok := m.conns[name]; ok && conn.status == "connected" {
		return m.connStatusLocked(conn)
	}
	if conn, ok := m.conns[name]; ok && conn.err != "" {
		return MCPStatus{Name: name, Type: sc.Type, Enabled: true, Status: "error", Error: conn.err}
	}
	return MCPStatus{Name: name, Type: sc.Type, Enabled: true, Status: "error", Error: "未连接"}
}

// detachLocked 把某 server 的连接从表里摘下来并返回,由调用方在**锁外**关闭。
// 不能在锁内 Close:stdio 客户端的 Close 是「等 2s → Kill → 等 3s」(约 5~8 秒),
// 而 m.mu 是每轮组装工具 schema 的必经之路 —— 一次 MCP 断线就能把所有对话卡住几秒。
func (m *mcpManager) detachLocked(name string) *mcpConn {
	conn, ok := m.conns[name]
	if !ok {
		return nil
	}
	delete(m.conns, name)
	return conn
}

// closeMCPConn 关闭一条已经从连接表里摘除的连接(锁外调用)。
func closeMCPConn(conn *mcpConn) {
	if conn == nil {
		return
	}
	if conn.client != nil {
		_ = conn.client.Close() // 释放 stdio 子进程/SSE 读取 goroutine
	}
	if conn.cancel != nil {
		conn.cancel()
	}
}

/* ---------------- 后台自动保活(心跳 + 断线重连) ---------------- */

// startAutoReconnect 启动后台保活 goroutine:定期 Ping 已连接 server,
// 失败或未连接时自动重连,避免长时间运行后连接静默断开(不依赖手动刷新)。
// 幂等:重复调用只启动一次。
func (m *mcpManager) startAutoReconnect(a *App) {
	m.autoOnce.Do(func() {
		stop := make(chan struct{})
		m.autoMu.Lock()
		m.autoStop = stop
		m.autoMu.Unlock()
		// panic 兜底:保活循环是常驻 goroutine,任何 panic 都会让整个应用闪退。
		// 循环持有自己的 stop 通道引用,所以 stopAutoReconnect 置 nil 后它仍能正常退出。
		safeGo("MCP 保活循环", func() { m.autoReconnectLoop(a, stop) })
	})
}

// stopAutoReconnect 停止后台保活(应用退出时调用)。幂等:重复调用安全,
// 退出流程(Wails OnBeforeClose 可能多次触发)不会再因 close 已关闭通道而 panic。
func (m *mcpManager) stopAutoReconnect() {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	if m.autoStop != nil {
		close(m.autoStop)
		m.autoStop = nil
	}
}

// autoReconnectLoop 保活主循环:每 60s 探测一次(轻量,仅在失败/断线时重连)。
func (m *mcpManager) autoReconnectLoop(a *App, stop <-chan struct{}) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			a.ensureConnections()
		}
	}
}

// mcpAttachWait 建会话时为「客户端下发的 server」等连接的上限。
// 本地 http server 是毫秒级;给到 5s 是为了容忍冷启动的 stdio 进程,
// 超时也不失败——配置已登记,心跳循环会接着重试。
const mcpAttachWait = 5 * time.Second

// mcpPingTimeout 心跳超时:10s 内无响应视为断线
const mcpPingTimeout = 10 * time.Second

// mcpPingMissLimit 连续心跳失败多少次才判定断线并重连:
// 单次超时(server 正忙着跑重活)不该让子进程被 kill 掉重来。
const mcpPingMissLimit = 2

// mcpMaxReconnectBackoff 重连退避上限(失败越多间隔越久:1m→2m→4m…封顶 10m)。
// 没有退避时,一个连不上的 server 会被每 60s 重新拉起一次子进程 ——
// 表现为控制台黑窗一闪一闪,还白耗 CPU。
const mcpMaxReconnectBackoff = 10 * time.Minute

// mcpReconnectBackoff 按连续失败次数计算下一次重连前的等待时间。
func mcpReconnectBackoff(fails int) time.Duration {
	if fails <= 1 {
		return time.Minute
	}
	d := time.Minute
	for i := 1; i < fails; i++ {
		d *= 2
		if d >= mcpMaxReconnectBackoff {
			return mcpMaxReconnectBackoff
		}
	}
	return d
}

// ensureConnections 后台保活探测:对每个已启用 server,
// 已连接 → Ping 心跳(连续 mcpPingMissLimit 次失败才视为断线);
// 未连接/失败 → 摘除并重连(失败过的 server 按指数退避重试)。
//
// 锁粒度:先在锁内快照待探测的连接,再在**锁外**逐个 Ping。
// 原实现在持 mcp.mu 的情况下做最长 10s/server 的网络 IO,而每轮对话组装工具
// schema 都要取同一把锁 → 心跳窗口内发消息会被卡住(多 server 时最坏 10s×N)。
//
// 这里**不再持 refreshMu**:从前整段心跳(Ping 10s + connect 30s 每台)都占着
// 它,只要有一台 server 不可达,前端在心跳窗口里打开设置页(→ RefreshMCP)
// 就被挂住几十秒到两分钟。现在心跳只在短锁里做簿记,网络 IO 全在锁外;
// 与手动刷新之间按 server 名互斥(connectAndInstall 里抢连接权)。
func (a *App) ensureConnections() {
	// 与 RefreshMCP 同口径:保活/重连也必须覆盖内置 server(它不在 mcpServers 里,
	// 用原始配置遍历会让内置搜索断线后永不恢复)
	servers := a.mcpServers()

	// 快照阶段(短锁):区分「需重连」与「需心跳」两类
	type pingTarget struct {
		sc   MCPServerConfig
		name string
		conn *mcpConn
	}
	type reconnectTask struct {
		sc    MCPServerConfig
		fails int // 此前连续失败次数(用于失败后的退避)
	}
	var targets []pingTarget
	var toReconnect []reconnectTask
	var closing []*mcpConn // 已摘除、待锁外关闭的连接
	a.mcp.mu.Lock()
	gen := a.mcp.refreshGen // 本次心跳的起点代次:期间有手动刷新则在装表前复核(见 connectAndInstall)
	for _, sc := range servers {
		name := strings.TrimSpace(sc.Name)
		if name == "" || !sc.Enabled {
			continue
		}
		conn, ok := a.mcp.conns[name]
		if !ok || conn.status != "connected" {
			// 未连接/连接失败 → 重连;连接失败过的 server 在退避窗口内先跳过
			fails := 0
			if ok {
				if conn.status == "error" && time.Since(conn.lastTryAt) < mcpReconnectBackoff(conn.failCount) {
					continue
				}
				fails = conn.failCount
			}
			closing = append(closing, a.mcp.detachLocked(name))
			toReconnect = append(toReconnect, reconnectTask{sc: sc, fails: fails})
			continue
		}
		targets = append(targets, pingTarget{sc: sc, name: name, conn: conn})
	}
	a.mcp.mu.Unlock()
	for _, c := range closing {
		closeMCPConn(c)
	}

	// 心跳阶段(锁外网络 IO)
	for _, t := range targets {
		pingCtx, cancel := context.WithTimeout(context.Background(), mcpPingTimeout)
		err := t.conn.client.Ping(pingCtx)
		cancel()
		disconnected := false
		var doomed *mcpConn
		a.mcp.mu.Lock()
		// 仅在连接仍是同一条时改动:并发重连可能已经换了新连接
		if cur, ok := a.mcp.conns[t.name]; ok && cur == t.conn {
			if err == nil {
				t.conn.pingMiss = 0
			} else {
				t.conn.pingMiss++
				if t.conn.pingMiss >= mcpPingMissLimit {
					doomed = a.mcp.detachLocked(t.name)
					disconnected = true
				}
			}
		}
		a.mcp.mu.Unlock()
		// 关闭在锁外:stdio Close 会等子进程退出数秒,不能占着每轮都要用的锁
		closeMCPConn(doomed)
		if disconnected {
			toReconnect = append(toReconnect, reconnectTask{sc: t.sc, fails: t.conn.failCount})
		}
	}

	for _, task := range toReconnect {
		name := strings.TrimSpace(task.sc.Name)
		// 快照之后这台 server 可能已被手动刷新连上了 → 不再重复连一遍
		a.mcp.mu.Lock()
		cur, ok := a.mcp.conns[name]
		a.mcp.mu.Unlock()
		if ok && cur.status == "connected" && reflect.DeepEqual(cur.cfg, task.sc) {
			continue
		}
		// 连接全程在锁外(不占 refreshMu / 不占 mcp.mu):与手动刷新按 server 名互斥,
		// 抢不到连接权(刷新正在连它)就跳过,下个 60s 心跳再来
		a.connectAndInstall(context.Background(), task.sc, task.fails, gen)
	}
}

func (m *mcpManager) connStatusLocked(conn *mcpConn) MCPStatus {
	st := MCPStatus{
		Name: conn.cfg.Name, Type: conn.cfg.Type, Enabled: true,
		Status: conn.status, Error: conn.err, ToolCount: len(conn.tools),
	}
	for _, t := range conn.tools {
		st.Tools = append(st.Tools, MCPToolInfo{
			Name:        mcpToolName(conn.cfg.Name, t.Name),
			RawName:     t.Name,
			Description: t.Description,
			ReadOnly:    toolReadOnlyHint(t),
		})
	}
	return st
}

// connectServer 建立并初始化连接(tools/list 收集工具);失败记录错误不中断。
// 不操作 manager 的 map(由调用方在锁外连接后合并),内部自带超时 context。
func (m *mcpManager) connectServer(parent context.Context, sc MCPServerConfig) *mcpConn {
	conn := &mcpConn{cfg: sc, status: "connecting", lastTryAt: time.Now()}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	conn.cancel = cancel

	var c client.MCPClient
	var err error
	switch strings.ToLower(sc.Type) {
	case "images":
		if sc.Name != drawmcp.DrawName || m.draw == nil {
			err = fmt.Errorf("绘图 MCP 不可用")
		} else {
			c, err = client.NewInProcessClient(m.draw())
		}
	case "builtin":
		/* 内置 server:本进程内直接构造 mcp-go server,用 in-process client 连接。
		 * 与外部 server 走同一套握手/工具列表/调用链路,因此权限、状态、工具命名
		 * 全部一致,但无需启动子进程或服务。 */
		var srv *server.MCPServer
		var ok bool
		if m.builtin == nil {
			err = fmt.Errorf("内置 MCP 不可用")
		} else if srv, ok = m.builtin(strings.TrimSpace(sc.Name)); !ok {
			err = fmt.Errorf("未知内置 MCP server: %s", sc.Name)
		} else {
			c, err = client.NewInProcessClient(srv)
		}
	case "http", "streamable-http":
		var opts []transport.StreamableHTTPCOption
		if len(sc.Headers) > 0 {
			opts = append(opts, transport.WithHTTPHeaders(sc.Headers))
		}
		c, err = client.NewStreamableHttpClient(sc.URL, opts...)
	case "sse":
		var opts []transport.ClientOption
		if len(sc.Headers) > 0 {
			opts = append(opts, transport.WithHeaders(sc.Headers))
		}
		c, err = client.NewSSEMCPClient(sc.URL, opts...)
	default: // stdio
		var env []string
		for k, v := range sc.Env {
			env = append(env, k+"="+v)
		}
		/* 子进程静默启动:Felix 是 GUI 程序(没有控制台),直接 spawn node.exe
		 * 这类控制台子进程时系统会新建一个黑色控制台窗口 —— 启动时闪一下,
		 * 连接失败被反复重连时更是一闪一闪。这里用 WithCommandFunc 自己构造
		 * exec.Cmd,只加 CREATE_NO_WINDOW,**不设** HideWindow:server 可能拉起
		 * GUI 子进程(如 playwright 的 msedge),SW_HIDE 会被它继承导致窗口
		 * 起来了却看不见(与 openers.go 的坑同源)。 */
		c, err = client.NewStdioMCPClientWithOptions(sc.Command, env, sc.Args,
			transport.WithCommandFunc(func(ctx context.Context, command string, env []string, args []string) (*exec.Cmd, error) {
				cmd := exec.CommandContext(ctx, command, args...)
				if len(env) > 0 {
					cmd.Env = append(os.Environ(), env...)
				}
				configureShellCommand(cmd)
				return cmd, nil
			}))
	}
	if err == nil {
		_, err = c.Initialize(ctx, mcp.InitializeRequest{
			Params: mcp.InitializeParams{
				ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
				Capabilities:    mcp.ClientCapabilities{},
				ClientInfo:      mcp.Implementation{Name: "felix", Version: "0.1.0"},
			},
		})
	}
	if err == nil {
		listReq := mcp.ListToolsRequest{PaginatedRequest: mcp.PaginatedRequest{Request: mcp.Request{Params: mcp.RequestParams{}}}}
		res, lerr := c.ListTools(ctx, listReq)
		if lerr != nil {
			err = lerr
		} else {
			conn.tools = res.Tools
			conn.schemas = buildMCPToolSchemas(strings.TrimSpace(sc.Name), res.Tools)
		}
	}
	if err != nil {
		conn.status = "error"
		conn.err = truncate(err.Error(), 300)
		/* 释放可能已启动的资源(如 stdio 子进程)后再清理。
		 * 注意:New*MCPClient 失败时返回的是 *Client(nil) 包装进接口,
		 * 接口判空为真但内部指针为 nil,直接 Close 会解引用 nil transport
		 * 导致整个应用崩溃 —— 必须对具体类型做二次判空。 */
		if cc, ok := c.(*client.Client); ok && cc != nil {
			_ = cc.Close()
		}
		if conn.cancel != nil {
			conn.cancel()
			conn.cancel = nil
		}
		return conn
	}
	conn.status = "connected"
	conn.client = c
	return conn
}

// toolReadOnlyHint 解析 MCP 工具的只读提示(Annotations.ReadOnlyHint)
func toolReadOnlyHint(t mcp.Tool) bool {
	if t.Annotations.ReadOnlyHint != nil {
		return *t.Annotations.ReadOnlyHint
	}
	return false
}

/* ---------------- 供 agent 引擎使用 ---------------- */

// buildMCPToolSchemas 把某个 server 的工具列表转成 OpenAI function schema(连接时构建一次)。
func buildMCPToolSchemas(serverName string, tools []mcp.Tool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		var params map[string]any
		if len(t.InputSchema.Properties) > 0 || t.InputSchema.Type != "" {
			b, merr := json.Marshal(t.InputSchema)
			if merr == nil {
				merr = json.Unmarshal(b, &params)
			}
			if merr != nil {
				/* 转换失败不能静默:退回 {"type":"object"} 后模型只看到「无参数」,
				 * 调用永远带不上参数,而现场没有任何线索指向这里。 */
				log.Printf("MCP 工具 %s/%s 的 inputSchema 转换失败,已退回空 schema: %v", serverName, t.Name, merr)
			}
		}
		if params == nil {
			params = map[string]any{"type": "object"}
		}
		desc := t.Description
		if desc == "" {
			desc = "MCP 工具(server: " + serverName + ")"
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        mcpToolName(serverName, t.Name),
				"description": desc,
				"parameters":  params,
			},
		})
	}
	return out
}

// mcpToolSchemas 返回全部已连接 MCP 工具的 OpenAI function schema。
// 锁内只做连接快照(JSON 编解码与排序都在锁外),避免心跳/工具调用持锁时
// 每轮对话都被卡住。
func (a *App) mcpToolSchemas() []map[string]any {
	a.mcp.mu.Lock()
	conns := make([]*mcpConn, 0, len(a.mcp.conns))
	for _, conn := range a.mcp.conns {
		if conn.status == "connected" {
			conns = append(conns, conn)
		}
	}
	a.mcp.mu.Unlock()

	var out []map[string]any
	for _, conn := range conns {
		out = append(out, conn.schemas...)
	}
	// 按工具名排序:工具 schema 顺序固定 → 请求字节稳定 → 供应商 prompt-cache
	// 命中率更高(MCP 工具随连接时序变化会打乱顺序,导致前缀缓存 miss)
	sort.Slice(out, func(i, j int) bool {
		ni, _ := out[i]["function"].(map[string]any)["name"].(string)
		nj, _ := out[j]["function"].(map[string]any)["name"].(string)
		return ni < nj
	})
	return out
}

/* ---------------- MCP 工具命名:OpenAI 工具名仅允许 ^[a-zA-Z0-9_-]{1,64}$ ----------------
 * MCP server 名/工具名可能含中文等非法字符(如 server "搜索"),直接拼进工具名
 * 会导致上游网关 400 拒绝整个请求 → 对话显示"(模型未返回内容)"。
 * 策略:名字全为合法字符 → 原样;否则 base64url 编码加 b64_ 前缀(仍属合法字符集)。
 * 展示层用 decodeMCPName/mcpToolLabel 还原原名。
 */

// sanitizeMCPName 把 MCP server/工具名转成 OpenAI 工具名合法字符集
func sanitizeMCPName(s string) string {
	if s == "" {
		return ""
	}
	ok := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			ok = false
			break
		}
	}
	if ok {
		return s
	}
	return "b64_" + base64.RawURLEncoding.EncodeToString([]byte(s))
}

// decodeMCPName 还原 sanitizeMCPName 编码的名字
func decodeMCPName(s string) string {
	if strings.HasPrefix(s, "b64_") {
		if b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, "b64_")); err == nil {
			return string(b)
		}
	}
	return s
}

// mcpToolName 拼装合法的完整 MCP 工具名
func mcpToolName(server, tool string) string {
	return "mcp__" + sanitizeMCPName(server) + "__" + sanitizeMCPName(tool)
}

// mcpToolLabel 返回 MCP 工具的可读显示名(「服务 / 工具」,内置服务与工具已中文化);非 MCP 工具返回空
func mcpToolLabel(name string) string {
	if !isMCPTool(name) {
		return ""
	}
	parts := strings.SplitN(name, "__", 3)
	if len(parts) != 3 {
		return name
	}
	return mcpServerLabel(decodeMCPName(parts[1])) + " / " + mcpToolLabelOf(decodeMCPName(parts[1]), decodeMCPName(parts[2]))
}

// isMCPTool 判断工具名是否 MCP 工具
func isMCPTool(name string) bool {
	return strings.HasPrefix(name, "mcp__")
}

// isBuiltinMCPTool 判断工具是否来自内置 MCP server。
// 内置工具的输出已是摘要化文本(体积受 server 侧限制),需全文回填给模型,
// 否则会被落盘成预览、模型还得多读一次文件反而更费 token。
func isBuiltinMCPTool(name string) bool {
	return strings.HasPrefix(name, "mcp__"+builtinmcp.DeepSeekName+"__")
}

// mcpToolReadOnly 查询 MCP 工具是否标记只读
func (a *App) mcpToolReadOnly(name string) bool {
	parts := strings.SplitN(name, "__", 3)
	if len(parts) != 3 {
		return false
	}
	server, tool := decodeMCPName(parts[1]), decodeMCPName(parts[2])
	a.mcp.mu.Lock()
	conn, ok := a.mcp.conns[server]
	a.mcp.mu.Unlock()
	if !ok {
		return false
	}
	for _, t := range conn.tools {
		if t.Name == tool {
			return toolReadOnlyHint(t)
		}
	}
	return false
}

// mcpCallTimeout 单次 MCP 工具调用的超时:普通工具 5 分钟;
// 内置绘图(4K 大图 + 多张)慢得多,给 15 分钟,否则请求还在跑就被本地 ctx 取消了。
func mcpCallTimeout(server string) time.Duration {
	if server == drawmcp.DrawName {
		return 15 * time.Minute
	}
	return 5 * time.Minute
}

// callMCPTool 调用 MCP server 上的工具
func (a *App) callMCPTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	parts := strings.SplitN(name, "__", 3)
	if len(parts) != 3 {
		return "", fmt.Errorf("非法 MCP 工具名: %s", name)
	}
	server, tool := decodeMCPName(parts[1]), decodeMCPName(parts[2])

	a.mcp.mu.Lock()
	conn, ok := a.mcp.conns[server]
	a.mcp.mu.Unlock()
	if !ok || conn.status != "connected" {
		return "", fmt.Errorf("MCP server %q 未连接", server)
	}
	var argsMap map[string]any
	if err := json.Unmarshal(args, &argsMap); err != nil {
		argsMap = map[string]any{}
	}
	callCtx, cancel := context.WithTimeout(ctx, mcpCallTimeout(server))
	defer cancel()
	res, err := conn.client.CallTool(callCtx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: tool, Arguments: argsMap},
	})
	if err != nil {
		return "", fmt.Errorf("MCP 调用失败(%s/%s): %v", server, tool, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
			sb.WriteString("\n")
		} else if ic, ok := c.(mcp.ImageContent); ok {
			sb.WriteString(fmt.Sprintf("[图片 %s, %d bytes base64]", ic.MIMEType, len(ic.Data)))
			sb.WriteString("\n")
		}
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		if res.StructuredContent != nil {
			b, _ := json.Marshal(res.StructuredContent)
			text = string(b)
		}
	}
	if res.IsError {
		if text == "" {
			text = "MCP 工具执行失败(无返回内容)"
		}
		return text, fmt.Errorf("%s", truncate(text, 500))
	}
	if text == "" {
		text = "(无内容返回)"
	}
	return truncate(text, 8000), nil
}
