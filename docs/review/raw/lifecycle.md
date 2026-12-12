# 代码审查报告 — 并发、资源生命周期与后台任务

> 审查范围:协同 agent(`collab*.go`)、后台进程(`background.go`、`proc_*.go`)、进程/端口/MCP 生命周期(`mcp.go`、`builtinmcp/`、`webdoc/browser*.go`、`webdoc/sweep*.go`、`webdoc/owner.go`、`webdoc/proc_*.go`)、关闭与保护(`main.go`、`app.go`、`closeguard.go`、`panic_guard.go`、`perf_setup.go`、`perfmon/`、`window_state.go`、`selftest.go`)、临时文件与缓存(`tempfiles.go`、`prune.go`、`toolcache.go`、`readcache.go`、`git_scale.go`、`appdir.go`),以及作为交叉证据的 `agent/loop.go`、`agent/parallel.go`、`agent/stream.go`、`agent/guidance.go`、`frontend/src/App.vue`
> 审查者:lifecycle(协同 agent)
> 审查时间:2026-12-12

## 0. 范围与方法

**读完的文件**(全文通读):`collab.go`、`collab_run.go`、`collab_wait.go`、`collab_tools.go`、`collab_api.go`、`background.go`、`proc_windows.go`、`proc_other.go`、`main.go`、`app.go`、`closeguard.go`、`panic_guard.go`、`perf_setup.go`、`perfmon/perfmon.go`、`perfmon/sampler.go`、`window_state.go`、`selftest.go`、`tempfiles.go`、`prune.go`、`toolcache.go`、`readcache.go`、`git_scale.go`、`appdir.go`、`builtinmcp/builtinmcp.go`、`webdoc/browser.go`、`webdoc/browser_slot.go`、`webdoc/browser_close.go`、`webdoc/sweep.go`、`webdoc/sweep_windows.go`、`webdoc/owner.go`、`webdoc/proc_windows.go`、`agent/engine.go`、`agent/guidance.go`、`agent/parallel.go`、`stream.go`、`stream_model.go`、`guidance.go`、`compact_api.go`、`compact_progress.go`、`file_write.go`、`mcp.go`。

**读了指定段落的文件**:`agent/loop.go`(341–365、480–500、780–880、全文关键路径)、`agent/stream.go`(530–620)、`command.go`(430–547)、`workspace.go`(230–360)、`host_adapter.go`(全文)、`agent.go`(1–247)、`frontend/src/App.vue`(400–500、1060–1400)、`frontend/src/composables/useStreamPlayer.ts`(240–300、470–500)、Wails v2.15.0 源码(`internal/frontend/runtime/events.go`、`internal/frontend/desktop/windows/frontend.go:615-635`、`winc/controlbase.go:423-436`,用于确认 `EventsEmit` 是否阻塞)。

**未覆盖**:`webdoc/webdoc.go`/`markdown.go`/`html.go`(纯转换,无生命周期语义)、`perfmon/proc_windows.go`(采样读数,无持有资源)、`acp/`+`acp_bridge.go`(ACP 模式仅按其退出路径核对 `killAllBackground`/`stopAutoReconnect` 两行)、`compact/`(压缩子 agent 的资源边界归 compact 维度)、前端除引用点外的其余逻辑(归 frontend 维度)。

**方法**:逐文件阅读 + 四条退出路径(上游不响应 / 用户停止 / 窗口关闭 / 对话删除)数据流追踪 + 全仓库 goroutine/ticker 清单 + 对照 AGENTS.md 的 background / collab 契约。

**全仓库常驻 goroutine / ticker 清单与退出路径**(非测试):

| 位置 | 形态 | 退出路径 | 结论 |
| --- | --- | --- | --- |
| `app.go:120` 启动 MCP 连接 | `go func`+recover | 一次性,连接完成即退 | OK |
| `mcp.go:310` + `327` 保活 | `safeGo`+`Ticker(60s)` | `stopAutoReconnect` 关 `stop` → 退出 | OK(退出流程会调) |
| `app.go:114` 落地内置技能 | `safeGo` | 一次性 | OK |
| `collab_run.go:451` 协同一轮 | 裸 `go`(**无 recover**) | `engine.RunWith` 返回即退;取消经 `engine.Stop` | 见 P2-4(panic 无兜底) |
| `collabWait`(`collab_wait.go:344`) | 在工具 handler 内阻塞 | ctx 取消/超时/命中/目标终结 | OK(P3 无) |
| `background.go:381` 后台任务收尸 | 裸 `go`+手动 recover | `cmd.Wait` 返回 → 关 `done` | OK |
| `proc_windows.go:153` 进程树快照 | `safeGo`+`Ticker(600ms)` | `processTree.Close()` 关 `stop` | OK(`background.go:401`、`command.go:502` 都 defer Close) |
| `agent/stream.go:589` 流空闲看门狗 | 裸 `go` | `close(idleDone)` 或计时器触发 | OK(无 recover,但只做 Close+Store) |
| `agent/parallel.go:68` 同轮预取 | 裸 `go` × 最多 4 | 执行完即退(结果通道带缓冲 1) | 见 P2-4 |
| `webdoc/browser.go:294` CDP 读循环 | `go c.readLoop()` | `shutdown` 关 `closed`;`conn.Close()` 兜底 | OK |
| `webdoc/browser_close.go:50` 浏览器收尸 | `go cmd.Wait` | 进程退出 | OK |
| `webdoc/browser_close.go:165` 删配置目录重试 | 裸 `go`(无 recover、无跟踪) | 序列结束(约 2.4s) | 见 P3-6 |
| `webdoc/sweep.go:42`、`tempfiles.go:30` | `go func`+recover | 一次性 | OK |
| `perfmon/sampler.go:42` 资源采样 | `go func`+`Ticker(1min)` | **没有任何停止路径** | 见 P3-1 |
| `workspace.go:263` 删除工作区磁盘数据 | 裸 `go` | 一次性 | OK |
| `selftest.go:31` 自检注入 | 裸 `go` | `Sleep(3s)` 后一次性 | 见 P3-6 |
| `acp/rpc.go:125,147`、`acp_bridge.go:345,713` | 各自带 recover | — | 范围外,抽检无隐患 |

## 1. 结论摘要

这个维度的整体骨架是**健康**的:永久性资源(后台进程、无头浏览器)都进了 Job Object,阻塞点几乎都带 ctx/超时/缓冲通道,safeGo 与 `executeTool` 的 recover 让 panic 不会掀翻进程,`collab` 的等待器用「关 channel 唤醒 + 判定点唯一」的做法避免了大半经典问题;我在 5 个协作文件里没有找到死锁或双重 close。

最要紧的 3 件事:

1. **引导丢失的恢复机制从设计上不可能生效**(P1-1):后端 `guidance_lost` 一律在 `done`/`error` 之后才发,而前端在收到 `done`/`error`/点停止的同一函数里就 `unsub()` 掉 `chat:stream`。协同侧的后果更硬(P1-2):「即时送达」成功即 `markRead`,那条指引永远不会在下一轮被重新取到。
2. **协同 agent 的启动是 check-then-act**(P1-3):`collabStart` 从「读状态」到「置 running」之间夹着 `loadSettings` 与 `workspaceFor`(磁盘 I/O),两条并发路径(工具 `agent_send`/`agent_retry`、前端按钮、本轮收尾的 `hasUnread` 再唤起)可以同时判空并各起一个 `engine.Run`,烧两份钱、把同一份 `Turns`/`Rounds` 写两遍。
3. **MCP stdio 子进程完全没有退出收口**(P1-4):`closeLocked` 只在刷新/重连时被调用,`OnBeforeClose` 只停了心跳;这些 node/uvx 子进程既不在 Job 里也没有被 `Close()`,属于「webdoc 那 9 个残留 Edge」同一类风险。

两个交叉点问题的独立结论(详见 §2 的 P1-1 与「`chat:stream` 没有终态快照/重放」条):

- **引导丢失有明确的后端根因**,不是纯前端问题:`agent/loop.go:345-359` 的收尾 defer 一定在 `done`(858)之后运行,事件顺序不可调和;且 `takeGuidance`(480)取走引导后,后面任何一个 `return`(用户停止、模型三次失败、`finish_reason=length`、循环检测停止)都会让它**无声消失**——那条路径连 `guidance_lost` 都不会发(条目已被删除)。后端可以做两件事:发 `done` 之前先把「引导之门」关掉并做最后一次 drain(有引导就再跑一轮,不结束),以及给引擎加 `finishing` 标记让 `InjectGuidance` 在这个窗口返回 false(调用方自然退回普通发送 / 协同信箱保持未读)。
- **rAF 收口问题后端没有兜底**:`chat:stream` 没有快照/重放接口,前端只能靠「事件到齐 + 播放完成」判终态;`Engine.Active(requestId)`(`agent/engine.go:58`)已经有,但没有任何绑定暴露给前端。窗口最小化期间到达的 `done` 会立刻执行(不是 rAF 门控),但 `useStreamPlayer` 的 `onPlayComplete` 卡在 `requestAnimationFrame` 上,于是「已结束但界面仍显示 streaming、停止句柄没释放」。建议补一个只读 `StreamActive(requestId) bool` / `ActiveStreams() []string`,让前端在 `visibilitychange` 恢复时核对一次终态,而不是无限依赖帧回调。

## 2. 问题清单

### [P1] `guidance_lost` 永远晚于 `done`,前端已先取消订阅:引导丢失的恢复分支不可达

- **位置**:`agent/loop.go:345-359`、`agent/loop.go:480`、`agent/loop.go:821`、`agent/loop.go:858-864`、`frontend/src/App.vue:1150-1151`、`frontend/src/App.vue:1172-1173`、`frontend/src/App.vue:1339-1345`、`frontend/src/App.vue:1266-1299`
- **分类**:并发安全 / 事件时序 / 功能失效
- **现象**:引导(guidance)只在每轮循环开头被消费;`Run` 的收尾 defer 把没消费掉的引导发成 `guidance_lost`。`done`/`error` 事件在循环体内先发,defer 后跑,顺序固定为 `done → guidance_lost`。前端在 `done`、`error` 与用户点停止这三个分支里都同步 `unsub?.()`。
- **证据**:
  ```go
  // agent/loop.go:345  收尾 defer(在 Run 返回后才执行)
  defer func() {
      e.mu.Lock()
      delete(e.streams, req.RequestId)
      if e.convStream[req.ConvId] == req.RequestId {
          delete(e.convStream, req.ConvId)
      }
      left := e.guidance[req.RequestId]
      delete(e.guidance, req.RequestId)
      e.mu.Unlock()
      for _, g := range left {
          host.Emit(StreamEvent{Kind: "guidance_lost", ConvId: req.ConvId, RequestId: req.RequestId, Content: g})
      }
  }()
  // agent/loop.go:858  同一次 Run 内部,更早发出
  host.Emit(StreamEvent{Kind: "done", ConvId: req.ConvId, RequestId: req.RequestId, ...})
  return
  ```
  ```ts
  // frontend/src/App.vue:1150
  case 'done': {
    unsub?.();
  // frontend/src/App.vue:1172
  case 'error': {
    unsub?.();
  // frontend/src/App.vue:1339
  const doStop = () => {
    if (!player.isFinished()) {
      player.markFinished();
      unsub?.();
      go.main.App.StopStream(requestId);
  ```
- **为什么是问题**:三条退出路径(正常结束、出错、用户停止)里,前端都在后端发出 `guidance_lost` 之前就把 `chat:stream` 的监听器摘掉,所以 `App.vue:1271-1299` 那段「撤掉气泡 + 退回排队」的恢复逻辑在真机上永远跑不到。用户投递的引导会成为一条**永久悬空的气泡**(界面显示已注入,模型从未看到),附件的备份表项(`dropGuided`)也永远不会被清。该 bug 的触发面不限于微小窗口:`error` 分支(模型三次失败、`finish_reason=length`、循环检测停止、超窗无法自救)与用户停止都会留下未消费的引导。另有第二重后端根因:`takeGuidance`(`agent/loop.go:480`)是「先取走后用」,取走之后若在同一个 `Run` 里走到任一 `return`(用户停止、模型失败、超窗),引导既不进模型也不进 `left`,连 `guidance_lost` 都不会发。
- **置信度**:高(后端顺序与前端 `unsub` 位置都已核对;`agent/guidance.go` 的语义也确认了「只有下一轮开头才消费」)
- **建议**:①在发 `done`/`error` 之前做最后一次决策:锁内置 `e.finishing[requestId]=true`,drain 一次引导,有内容就 `continue`(再跑一轮、不结束),把兜底 defer 变成「只处理真正来不及的残留」并**在 `done` 之前**发出;②`InjectGuidance` 在 `finishing` 时返回 false,让调用方自然回退(前端走普通发送、协同信箱保持未读由 `hasUnread` 再唤起);③`takeGuidance` 后不要在「未发出请求」的 `return` 路径上丢弃,改为把未消费的引导塞回 pending 列表由 defer 统一发 `guidance_lost`。

### [P1] 协同「即时送达」把注入成功当已送达并 `markRead`,丢信不可恢复

- **位置**:`collab.go:405-439`(`send` 与 `inject`/`markRead`)、`collab_run.go:169-173`(`guidance_lost` 只记日志)、`collab_run.go:497-499`(`hasUnread` 再唤起)、`agent/guidance.go:14-31`
- **分类**:数据一致性 / 资源生命周期(消息不可回收)
- **现象**:`send` 在锁外调用 `injectHook`(即 `engine.InjectGuidance`),返回 true 就 `markRead`。`InjectGuidance` 只判断「该对话有没有活跃 requestId」,不判断「这次注入还能不能被下一次请求消费」。收尾时未消费的来信由引擎发成 `guidance_lost`,协同宿主只写一行过程日志,明确不重投。
- **证据**:
  ```go
  // collab.go:428-437
  inject := m.injectHook
  m.mu.Unlock()
  if inject != nil {
      convId := to
      if to == collabMain {
          convId = mainConv
      }
      if inject(convId, collabIncomingText(m, mainConv, msg)) {
          m.markRead(mainConv, msg.ID)   // 注入成功即销账
      }
  }
  ```
  ```go
  // collab_run.go:169-173 —— 收到 guidance_lost 只留痕,不重投
  case "guidance_lost":
      h.log(collabLogMsg, "有一条来信未送达(本轮已结束):"+collabClip(ev.Content, 120), ev.Round)
  ```
- **为什么是问题**:邮件已被标为已读,`unreadFor` 不会在下一轮再取它,`collabRun` 收尾的 `hasUnread`(`collab_run.go:497`)也就不会触发再唤起。结果:主对话发给协同 agent 的一条指引/回答永久丢失,唯一痕迹是协同面板「过程」页里的那一行;C 端用户看到的是「已投进信箱」的成功提示(`collab_tools.go` 的 `agent_send` 返回值)。这条路径与 P1-1 同源,但**协同侧没有前端兜底**(不存在「退回排队」这一层)。
- **置信度**:高(代码路径完整可追;丢失窗口 = 本轮最后一次模型请求已发出之后)
- **建议**:`injectHook` 改为三态(`notrunning` / `accepted` / `notconsumable`),只有 `accepted` 才 `markRead`;`notconsumable` 时保留未读,`collabRun` 收尾的 `hasUnread` 会立刻再唤起一轮(与现有「收尾时又有新来信 → 立刻再跑一轮」完全同构)。或者按 P1-1 的建议让引擎在 `finishing` 窗口直接返回 false。

### [P1] `collabStart` 是 check-then-act,并发唤起会为同一 agent 起两个 Run

- **位置**:`collab_run.go:399-451`(`collabStart`)、`collab_run.go:456-500`(`collabRun`)、`collab_tools.go:120-170`(`agent_send` 后唤起)、`collab_api.go:31-68`(前端按钮)
- **分类**:并发安全
- **现象**:`collabStart` 先在 `m.get` 里读状态并检查 `Status == running`、`done`、`stopped`,然后做一串**慢操作**(`loadSettings()` 读盘、`workspaceFor()` 建目录 + 写 `workspace/index.json`),最后才 `m.setStatus(... running)` 并 `go a.collabRun(...)`。整个过程没有「抢占运行权」的原子步。
- **证据**:
  ```go
  // collab_run.go:404-451(节选)
  v, ok := m.get(mainConv, agentId)
  ...
  switch v.Status {
  case collabStatusStopped: ...
  case collabStatusDone: ...
  case collabStatusRunning:
      return true, nil          // ← 只挡住了「已经置 running」的情况
  }
  cfg := a.loadSettings()        // 磁盘 I/O
  ...
  ws, err := workspaceFor(mainConv)   // MkdirAll + index.json 写盘
  ...
  msgs := m.unreadFor(mainConv, agentId)      // 取走未读(只有一方能取到)
  prompt := renderCollabInbox(m, mainConv, msgs)
  if prompt == "" {
      if len(v.Turns) == 0 { prompt = v.Task } else { return false, nil }
  }
  m.setStatus(mainConv, agentId, collabStatusRunning, "开始分析")   // ← 太晚
  m.beginRun(...); m.addRound(...); m.addTurn(...)
  go a.collabRun(mainConv, v, prompt, cfg, ws, baseURL, apiKey, model)
  ```
- **为什么是问题**:至少三条路径会并发调它——主对话工具 `agent_send`/`agent_retry`(工具循环 goroutine)、`CollabSendUser`/`CollabRetryAgent`(前端绑定 goroutine)、以及 `collabRun` 收尾时的 `hasUnread` 再唤起。后到的调用方 `unreadFor` 取不到信、但 `v` 快照里 `Turns` 仍为空(首轮 / 刚重试),于是走 `prompt = v.Task` 分支 → 同一 agent 两个 `engine.Run` 并发:同一工作区两套写入、`Usage`/`Rounds`/`Turns` 双计、`bindRun` 被后写覆盖导致 `agent_stop`/面板销毁只能取消其中一个(另一个活到自然结束)。`engine.convStream[convId]` 也只会指向后一个,引导注入行为随之不确定。
- **置信度**:中高(机制确定;触发需要两条路径落在 `get` 与 `setStatus` 之间,窗口含磁盘 I/O,毫秒~几十毫秒级,面板连点「重试」或 `agent_send` 与本轮收尾撞车即可)
- **建议**:新增 `collabManager.claimRun(mainConv, agentId) (collabAgentView, error)`,在**同一次持锁**内完成「读状态 → 校验 → 置 running → beginRun/addRound」,返回「本次是否抢到」;抢不到就按「已在运行」返回。把 `loadSettings`/`workspaceFor`/`unreadFor` 移到抢到之后(或抢到后失败要回滚状态)。附带:`addRound` 也应当只在真正起跑后 +1。

### [P1] MCP stdio 子进程退出时不回收:不在 Job 里,也没有任何 shutdown 调用

- **位置**:`main.go:40-63`(`OnBeforeClose`)、`acp_bridge.go:728-730`、`mcp.go:285-295`(`closeLocked`)、`mcp.go:522-530`(stdio 子进程构造)、`mcp.go:302-323`(心跳启动/停止)
- **分类**:资源泄漏
- **现象**:stdio MCP server 用 `client.NewStdioMCPClientWithOptions` 拉起子进程(node/uvx/python 之类),`configureShellCommand` 只设 `CREATE_NO_WINDOW`,**没有**纳入 Job Object;`mcpManager` 只有一个关闭入口 `closeLocked`,它只在 `RefreshMCP`(202/211/217)与 `ensureConnections`(414/436)里被调用。退出流程只有 `stopAutoReconnect()`。
- **证据**:
  ```go
  // main.go:57-63(关闭保护放行后)
  saveWindowState()             // 记录关闭时的窗口位置/尺寸
  app.killAllBackground()       // 应用退出时终止全部运行中的后台任务,防止进程残留
  app.mcp.stopAutoReconnect()   // 停止 MCP 后台保活
  ctxlog.Flush(2 * time.Second)
  return false
  ```
  ```go
  // mcp.go:285-295  唯一释放路径,靠调用方触发
  func (m *mcpManager) closeLocked(name string) {
      if conn, ok := m.conns[name]; ok {
          if conn.client != nil {
              _ = conn.client.Close() // 释放 stdio 子进程/SSE 读取 goroutine
          }
          if conn.cancel != nil { conn.cancel() }
          delete(m.conns, name)
      }
  }
  ```
- **为什么是问题**:持有者 = `mcpManager.conns[name]`(进程内)与操作系统里的子进程。正常路径靠「刷新/重连/禁用」释放;异常路径是**应用退出**(含任务管理器强杀)时:子进程的 stdin 管道随父进程关闭而消失,但 MCP server 不一定在 EOF 上退出(带心跳定时器、忽略 stdin EOF、自己又拉起了孙进程的实现都会留下来)。对照同项目已经踩过的坑(webdoc 用 `KILL_ON_JOB_CLOSE` 的 Job 兜底、后台进程用 Job + `killAllBackground`),MCP 这一路是**唯一没有任何兜底**的子进程来源,且它天然会拉起孙子进程。
- **置信度**:中高(「留下孤儿」取决于子进程实现;但「没有任何主动关闭」是确定的)
- **建议**:加 `func (a *App) shutdownMCP()`,遍历 `conns` 调 `closeLocked`(锁内只摘除、锁外 Close,避免持锁做进程回收),在 `main.go` 的 `OnBeforeClose` 与 `runACPAgent` 的退出处一并调用;更彻底的做法是把 stdio 子进程也放进一个「句柄不关闭」的 Job(与 `webdoc/proc_windows.go:23-70` 完全同构),这样崩溃/强杀也能兜住。

### [P2] 协同管理器在持有 `m.mu` 时写盘并调回调:慢盘会卡住 UI 快照,回调在锁内是重入隐患

- **位置**:`collab.go:288-300`(`saveLocked`)、`collab.go:372-397`(`deliverLocked` 尾部)、`collab.go:405-427`(`send`)、`collab.go:508-523`(`setStatus`)、`collab.go:541-558`(`addTurn`)、`collab.go:441-452`(`markRead`)、`collab.go:474-490`(`unreadFor`)、对比 `collab.go:775-789`(`stop` 是先在锁内收尾、解锁后才调 `logHook`)
- **分类**:并发安全 / 性能
- **现象**:`saveLocked` 把整份 `collabState`(最多 5 个 agent × 400 行日志 + 300 条信箱 + 60 条 turns)`json.MarshalIndent` 后 `atomicWriteFile`(CreateTemp + write + **Sync** + rename),全程持 `m.mu`。`deliverLocked` 在锁内直接调 `m.logHook`(`stop` 与 `setWait`/`clearWait` 则是解锁后调,口径不一致)。
- **证据**:
  ```go
  // collab.go:288-300
  func (m *collabManager) saveLocked(mainConv string, st *collabState) {
      path, err := collabStateFile(mainConv)   // 内含 MkdirAll
      if err != nil { return }
      data, err := json.MarshalIndent(st, "", "  ")
      if err != nil { return }
      _ = atomicWriteFile(path, data, 0o644)   // fsync,持锁
  }
  // collab.go:391-397  锁内回调
  m.signalWaitersLocked()
  if m.logHook != nil {
      m.logHook(mainConv, CollabEvent{ConvId: mainConv, Kind: "message", ...})
  }
  return msg
  ```
- **为什么是问题**:①持锁做 fsync:同一把锁是所有协同读接口(`CollabList`/`CollabGet`/`agent_inbox`/`agent_wait` 的每一轮判定)的必经之路,`%AppData%` 落在 OneDrive 同步目录或被杀软扫描时,前端每次快照都可能被一次 fsync 挡住;写盘频次也不低(`setStatus`/`addTurn`/`markRead`/`deliverLocked` 每次都全量重写)。②锁内回调:当前 `logHook` 只会走到 `runtime.EventsEmit`(经 Wails `Notify→ExecJS→Invoke→PostMessage`,**不阻塞 UI 线程**,已核对 v2.15.0 源码),所以现在没有死锁;但它是「锁内调用外部代码」的形状——只要有人让 hook 同步回到管理器(测试注入的 `collabEmitHook`、或将来把徽标刷新改成同步),立刻自死锁;`stop` 已经刻意把 `logHook` 放到锁外,说明作者意识到了这点,只是 `deliverLocked` 漏了。
- **置信度**:高(锁与 I/O 范围确定);「卡 UI」的严重程度取决于磁盘,置信度中
- **建议**:状态变更只在锁内改内存,把「落盘」与「发事件」收集到一个待办切片,解锁后统一执行(可参考 `compact_progress.go` 的 `progressCompactSession`:锁内改、解锁后 emit);`deliverLocked` 里的 `logHook` 移到调用方解锁之后。

### [P2] 协同 agent 起的后台进程挂在 `cl-*` 名下:agent 一销毁就没人看得见、也没人杀得掉

- **位置**:`background.go:355-361`(`convId: ctxConvId(ctx)`)、`background.go:233-244`(`getBgTask` 的对话隔离)、`background.go:280-310`(`ListBackgroundTasks` 按 convId 过滤)、`background.go:315-345`(`KillBackgroundTask` 校验 convId)、`collab.go:753-790`(`stop` 只取消模型循环)
- **分类**:资源泄漏 / 生命周期一致性
- **现象**:协同 agent 的 `convId` 是 `cl-<unixnano>`(经 `collabOwnerConv` 映射回主对话才用于工作区),它调用命令工具 `background:true` 时,任务登记的 `convId` 就是 `cl-*`。前端「后台」面板与 `KillBackgroundTask` 都按当前(主)对话 id 过滤/校验。
- **证据**:
  ```go
  // background.go:355-361
  t := &bgTask{
      id:      fmt.Sprintf("bg-%d", time.Now().UnixNano()),
      convId:  ctxConvId(ctx),     // 协同 agent 下就是 cl-*
      ...
  }
  // background.go:238-242
  if convId := ctxConvId(ctx); convId != "" && t.convId != convId {
      return nil, fmt.Errorf("拒绝:后台任务 %s 不属于当前对话", id)
  }
  ```
- **为什么是问题**:持有者 = `App.bgTasks`(进程内 map)+ OS 进程 + Job。正常路径:用户停止对话**故意不杀**(按设计),靠 `background(action=kill)` 或应用退出时 `killAllBackground`。异常路径:协同 agent 被 `agent_stop` / 面板销毁 / 上报 done 之后,它的 `cl-*` 不再出现在任何界面,主对话按自己的 convId 查询既看不到(`ListBackgroundTasks(主对话)` 过滤掉)也杀不掉(`KillBackgroundTask` 校验 convId 会拒绝),`getBgTask` 同样拒绝。于是这些进程静默活到应用退出——正是 AGENTS.md 里「9 个 swiftshader Edge 活到强制关机」的同一形状。
- **置信度**:高
- **建议**:①`collabManager.stop` / 协同 agent 收尾时,把它名下的后台任务一并枚举出来(按 `convId == cl-*`)、先记进主对话可见的清单再 kill;②或让 `ctxConvId` 在工具上下文里返回 `collabOwnerConv(convId)` 映射后的主对话 id(任务归属主对话,和个人对话同权),同时保留 `cl-*` 作为附加字段用于面板区分;③前端「后台」指示器至少显示**全部**运行中的任务数,而不是只统计当前对话。

### [P2] 删除对话不回收协同数据、内存镜像与读取去重表

- **位置**:`workspace.go:286-310`(`deleteWorkspaceData`)、`collab.go:222-237`(`collabOwners`)、`collab.go:262-284`(`load` 建 `states` 条目)、`collab.go:961-969`(`snapshotMainHistory`)、`readcache.go:36-39`(`readSeenCache`)
- **分类**:资源泄漏 / 数据一致性
- **现象**:删对话时清理了工作区目录、`git/<convId>`、快照文件、`toolcache`、`attachments`、`compact` 六类,但**没有**碰 `%AppData%\Felix\collab\<convId>\collab.json`;内存侧 `collabManager.states`/`mainHistory`/`mainPrompt`、`collabOwners` 的 `cl-* → 主对话` 映射、以及 `readSeenCache` 也都没有按对话回收。
- **证据**:
  ```go
  // workspace.go:296-310(六项清理,缺 collab)
  if gitDir, err := gitDirFor(convId); err == nil { _ = os.RemoveAll(gitDir) }
  if snapPath, err := convSnapshotPath(convId); err == nil { _ = os.Remove(snapPath) }
  clearToolCache(convId)
  clearAttachments(convId)
  clearCompactDir(convId)
  ```
  ```go
  // collab.go:965-968 —— 每次 StartStream 全量拷贝一份历史,永久保留
  m.mu.Lock()
  defer m.mu.Unlock()
  m.mainHistory[mainConv] = append([]agent.ChatMsg(nil), history...)
  m.mainPrompt[mainConv] = prompt
  ```

- **为什么是问题**:①磁盘:`collab.json` 属主是「对话」,对话删除后无任何路径再引用它,只能靠人工清 `%AppData%`。②内存:长对话每发一条消息就整体复制一遍 `History` 存在 `mainHistory` 里,**所有**历史对话各留一份(含已被压缩掉的原始文本),进程生命周期内不释放;`states` 里每个对话的 agent 日志(每 agent 400 行)同样常驻。③`collabOwners` 每 spawn 一个 agent 加一条,销毁后不删(重启读盘时还会补 `Store`),而 `isCollabConv` 会据此把 `cl-*` 误判为「协同对话」——目前无害,但它是无界增长且语义会随时间腐坏。④`readSeenCache` 每 `(conv,path,range)` 一条,写操作才清,对话删了也不清。
- **置信度**:高
- **建议**:`deleteWorkspaceData` 里补 `clearCollabData(convId)`(删目录 + `collabManager.forget(convId)`:删 `states`/`mainHistory`/`mainPrompt`、删该主对话下全部 agent 的 `collabOwners` 条目);`mainHistory` 改为**只在存在未销毁协同 agent 时才保留**(没有协同时直接跳过快照,省掉每轮一次全量拷贝);`readSeenCache` 增加按对话清理(与 `forgetReads` 同处调用)。

### [P2] 长跑 goroutine 缺 panic 兜底,而 `safeGo` 就在旁边

- **位置**:`collab_run.go:451`、`agent/parallel.go:66-79`、`agent/stream.go:589-596`、`webdoc/browser.go:294`、`selftest.go:27-31`、对比 `panic_guard.go:24-30`
- **分类**:并发安全 / 资源泄漏(进程级)
- **现象**:项目专门提供了 `safeGo`,后台任务等待(`background.go:381-391`)、命令退出等待(`command.go:507`)、MCP 初始化(`app.go:120`)、进程树快照(`proc_windows.go:153`)、启动清扫(`tempfiles.go:30`/`webdoc/sweep.go:42`)都用了;但**最长命、跑最多代码的协同一轮**仍是裸 `go a.collabRun(...)`,`agent/parallel.go` 的预取与 CDP 读循环同样是裸 `go`。
- **证据**:
  ```go
  // collab_run.go:451 —— 一轮协同会调引擎、跑任意工具、跑压缩子 agent
  go a.collabRun(mainConv, v, prompt, cfg, ws, baseURL, apiKey, model)
  // 对比 background.go:381 的写法
  go func() {
      defer func() {
          if r := recover(); r != nil { ...; t.exited = true; t.exitCode = -1 }
          close(t.done)
      }()
      ...
  ```
- **为什么是问题**:协同 agent 的一轮会执行任意工具、任意命令、可能触发上下文压缩(再起子 agent);任何未捕获 panic 都会**直接终止整个桌面进程**(用户视角是「应用闪退,没有错误提示」),而且此时既没有 `close(t.done)` 式的收尾也没有 `setStatus(error)`,面板会留一个永远 running 的条目。`agent/parallel.go` 的预取还额外有一个已知限制:预取 goroutine 在 `host.ExecuteTool` panic 时同样掀翻进程(`executeTool` 的 recover 只覆盖工具 handler 本身,不覆盖 `host.ExecuteTool` 之外的东西——目前恰好覆盖住了,但宿主实现换了就漏)。
- **置信度**:高(缺 recover 是确定的;发生概率取决于工具实现)
- **建议**:`go a.collabRun` 改为 `safeGo("协同 agent 一轮", func(){ ... })`,并在 recover 后补 `m.setStatus(error)` + `card.finish`/`endRun` 的收尾;`agent/parallel.go` 的预取体首行加 `defer recoverPanic("只读工具预取")`(需把 `recoverPanic` 下沉到 `agent` 包或在包内等价实现);`webdoc/browser.go` 的 `readLoop` 同理。

### [P2] 关闭流程不收敛在跑的任务:确认关闭后既不 Stop 流也不取消协同 agent

- **位置**:`main.go:44-63`、`closeguard.go:46-56`、`agent/engine.go:41-62`(`Stop`/`RunningCount`)、`compact_progress.go:242-252`(`CancelCompact`)
- **分类**:资源泄漏 / 生命周期一致性
- **现象**:`shouldBlockClose` 用 `engine.RunningCount()` 判定「有任务在跑」并让前端弹确认;用户点「仍然关闭」后 `OnBeforeClose` 只做四件事:存窗口状态、`killAllBackground`、`stopAutoReconnect`、`ctxlog.Flush`。**没有任何** `StopStream`/取消协同/取消压缩的动作。
- **证据**:
  ```go
  // main.go:44-63
  OnBeforeClose: func(ctx context.Context) bool {
      if block, streams, bgTasks := app.shouldBlockClose(); block {
          app.emitCloseConfirm(streams, bgTasks)
          return true
      }
      saveWindowState()
      app.killAllBackground()
      app.mcp.stopAutoReconnect()
      ctxlog.Flush(2 * time.Second)
      return false
  },
  ```
- **为什么是问题**:①数据安全:靠 `atomicWriteFile`(fsync + rename)兜住了所有落盘,不会出现半截 JSON,这一点做得好;但仍在跑的流会在 `wails.Run` 返回后被直接腰斩——`agent/loop.go` 的 `request_end` 埋点、压缩记录(`appendCompactRecord`)、`collab.json` 的最后一次状态都写不进去,下次启动看到的是「上次停在运行中」(协同侧还会被 `load` 改写为 stopped)。②语义:`emitCloseConfirm` 告诉用户的是「N 个对话正在生成回复」,而协同 agent 的一轮也走同一个 `engine.streams`,用户会以为是自己没关掉的对话在跑。③`compactRuns`(手动压缩)完全不在关闭检查范围内,压缩跑到一半关窗不会有任何提示。
- **置信度**:高
- **建议**:放行关闭时按顺序收口:先 `CancelCompact` 所有在跑的压缩 + 取消所有协同 agent(`collabManager.stopAll`)+ 对所有 `streams` 调 `Stop`,等一个很短的上限(如 1.5s,复用 `ctxlog.Flush` 的口径)再 `killAllBackground`;`CloseConfirmEvent` 增加 `collabs`/`compacts` 两个字段,让确认框说清「还有 2 个协同 agent 在跑」。

### [P2] `chat:stream` 没有终态快照/重放:前端 rAF 停摆或宿主重载后无法自愈

- **位置**:`stream.go:21-33`(`emitStream`,事件只做单向推送)、`agent/engine.go:51-62`(`RunningCount`/`Active`,无绑定暴露)、`frontend/src/composables/useStreamPlayer.ts:271-293`(`scheduleRender` 走 rAF)、`useStreamPlayer.ts:475-478`(`onPlayComplete` 只在 `playTick` 里被调用)、`useStreamPlayer.ts:482-499`(`fastFinish` 是唯一的非 rAF 收尾)
- **分类**:性能 / 生命周期一致性(容错缺失)
- **现象**:一轮回复的终态完全由前端「事件到齐 + 播放完成」推导:最后一个 patch / 停止句柄释放发生在 `onPlayComplete`,而它只由 `requestAnimationFrame` 驱动的 `playTick` 触发;Go 侧只有「发出去」没有「查回来」——没有任何接口能回答「这个 requestId 还在跑吗 / 它最后一条终态是什么」。
- **证据**:
  ```ts
  // frontend/src/composables/useStreamPlayer.ts:470-477
  if (!playRaf) {
    lastReveal = 0;
    lastTickTs = 0;
    playRaf = requestAnimationFrame(playTick);
  }
  } else if (finished) {
    onPlayComplete();          // ← 只在 rAF 回调链里发生
  }
  ```
  ```go
  // agent/engine.go:51-62 —— 能力已有,但没有对外绑定
  func (e *Engine) RunningCount() int { ... }
  func (e *Engine) Active(requestId string) bool { ... }
  ```
- **为什么是问题**:①窗口最小化/被遮挡时 WebView2 暂停 rAF,`done` 照常到达并执行非 rAF 部分(`markConvStreaming(false)`、`unsub`),但 `playCompleted` 永远为 false、`clearStopHandle` 不执行、`streaming` 视图态不落盘——回到前台才恢复;期间后端如果再发任何事件(如 `guidance_lost`、迟到的 `tool_result`)一律被丢弃(P1-1 叠加)。②WebView2 宿主重载(`wails dev` 热重载、渲染进程崩溃恢复)后,前端从零订阅,后端**没有重放**:正在跑的流变成「界面无消息、后端在烧 token」,只能等用户点停止或它自己结束。③同一缺口也意味着「事件推送量」完全没有 Go 侧节流:`emitStream` 每个 SSE 增量一次 `EventsEmit`,每次都会 `json.Marshal` + `JSEscapeString` + 排进 UI 线程的 dispatch 队列(`winc/controlbase.go:427-436` 是无界切片 + PostMessage),UI 线程被长任务卡住时这条队列只增不减。
- **置信度**:中高(①②是代码结构决定的;③的实际影响取决于 UI 线程是否被卡,需 perf 日志佐证)
- **建议**:①暴露只读快照:`StreamActive(requestId) bool` 与 `StreamState(requestId)`(带终态 kind + 最后一条事件序号);②前端在 `visibilitychange`/`focus` 恢复时先查一次 `StreamActive`,不在跑就立刻 `fastFinish` 收尾,而不是等下一帧;③长期做法是把 `emitStream` 的 `text_delta` 按 16~33ms 合并一次再 `EventsEmit`(参考 `collab_run.go:86-88` 的 `collabLivePushMs` 400ms 节流思路),减少 dispatch 队列压力。

## 3. 值得肯定的设计

1. **进程树治理是这套代码里最硬的部分**:`proc_windows.go` 用 Job Object 兜住「中间层退出后孙进程脱离父子链」,还额外用 600ms 的后代快照把 pid+创建时间记下来(`seen`,`Kill` 时按创建时间复核防 pid 复用误杀),`Residue` 把「命令结束了但还有人活着」直接写回工具结果——这是从真实事故里长出来的设计,不要为了简洁去掉任何一层。
2. **永久资源的「句柄不关闭」兜底**:`webdoc/proc_windows.go:23-70` 的 `browserJobH` 故意不 Close(崩溃/任务管理器强杀也能连带结束),配合 `owner.go` 的 `felix-owner.pid` 属主标记,让启动清扫不会误杀另一个正在抓取的实例。这套模式值得直接复制给 MCP stdio。
3. **阻塞通道的口径统一且正确**:`toolAskEntry`/`formEntry`/`loopAskMap` 的等待通道全部 `make(chan …, 1)`、`Answer*` 先摘表再发(`agent.go:94-104`),`prefetchReadOnly` 的结果通道也是缓冲 1(`agent/parallel.go:65`)——所以「消费者先走了」不会造成永久阻塞;`collabWaiter` 用 `close(ch)` 唤醒 + 信号后立即从注册表摘除、`dropWaiter` 再判存在才 close(`collab_wait.go:134-163`),没有双重 close。
4. **等待与判定分离**:`agent_wait` 的四个信号点(`deliverLocked`/`setStatus`/`addRound`/`endRun`/`stop`)只负责「戳一下」,`collabHitReason` 只在等待方一处判定事件语义,并用「消息时间戳 > 基线」而不是「未读」判定——这是避开「即时送达已标已读导致漏事件」的关键,注释也写清了为什么。
5. **panic 隔离与终态收口**:`safeGo`/`recoverPanic` 统一兜底,`executeTool` 的 recover 保证「工具 panic 也一定发 `tool_result`」(否则气泡永远转圈),压缩卡片用 defer 收口终态——这几处都是被具体故障逼出来的正确做法。

## 4. 复核请求(给二次校验者)

1. **P1-1(引导丢失时序)**:请独立确认「后端 `guidance_lost` 一定在 `done` 之后」与「前端在 `done` 分支同步 `unsub`」。最快验证:`rg -n "guidance_lost" agent/loop.go frontend/src/App.vue`,看 `agent/loop.go:357` 处在 defer 内、`App.vue:1151` 在同一 switch 分支;再用 `scripts` 风格的假 LLM 跑一条「最后一轮请求期间投递引导 + 让模型失败」的用例,断言前端从未收到 `guidance_lost`。
2. **P1-2(协同 markRead 丢信)**:确认 `send` 的「注入成功 → markRead」没有其它补偿路径(比如 `hasUnread` 会因别的信号重新命中)。最快验证:构造「协同 agent 已发最后一次请求 → 主对话 `agent_send`」的时序单测,断言邮件 `Read=true` 且下一轮 `unreadFor` 为空。
3. **P1-3(collabStart 竞态)**:请复核「两条并发路径确实存在」以及「后到者会用 `v.Task` 起第二轮」。最快验证:并发调 `app.CollabStart(conv, id)` 两次(在测试里把 `workspaceFor` 放慢),断言 `engine.RunningCount()` 是否等于 2、`Rounds` 是否 +2。
4. **P1-4(MCP 退出不回收)**:请确认 mcp-go v0.x 的 stdio 传输在父进程正常退出时不会自杀式清理子进程,且 `NewStdioMCPClientWithOptions` 的 `exec.CommandContext` 拿到的是长命 ctx(不是 `connectServer` 里那个 30s ctx)——若拿的是 30s ctx,问题性质会变成「连接 30 秒后被杀」,更严重。验证方法:`grep -n "func (t \*Stdio) Start" $(go env GOMODCACHE)/github.com/mark3labs/mcp-go*/client/transport/stdio.go`。
5. **P2-1(持锁 I/O)**:请复核 `saveLocked` 的调用频次与 state 体积(5 agent × 400 日志行的 `MarshalIndent` 有多大),以及是否存在「一次工具调用触发多次 save」的放大路径。
6. **P2-2(协同名下后台任务不可见)**:请复核前端「后台」面板取数口径(`ListBackgroundTasks` 传的是当前对话 id),确认页面上确实看不到 `cl-*` 的任务;并确认 `KillBackgroundTask` 的 convId 校验会拒绝主对话去杀它。
7. **「关闭流程不收敛」与「无终态快照」两条(P2)**:前者请核实 Wails v2.15.0 在 `OnBeforeClose` 返回 false 之后是否等待 Go goroutine(答案应是不等),以确定「在跑的流被腰斩」为真;后者请实测「最小化 → 等回复结束 → 还原」时前端是否停在 streaming 态、`streamStops` 是否残留,以及 `visibilitychange` 上有没有任何主动核对。
8. **P2-3 / P3-3(内存镜像与 states 无界)**:请用一次长会话(50+ 轮、10+ 对话)实测 `mainHistory` 的驻留量(`PerfDump` 的 `goHeapMB` 前后对比),确认这是否值得立项。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 4 |
| P2 | 6 |
| P3 | 6 |

### 附:P3 明细(为节省篇幅合并陈述,均附位置与改法)

- **[P3] `perfmon` 采样器没有停止路径,退出也不 Flush**:`perfmon/sampler.go:41-53` 的 `for range t.C` 永不到期,`SetDir("")` 只让采样空转;`perfmon.Flush` 只在测试里被调用(`main.go` 只 Flush 了 `ctxlog`),退出时队列里最后几条 `ui.*`/`proc` 事件会丢。改法:给 sampler 一个 `stop chan` 并在 `OnBeforeClose` 里 `Flush(200ms)`。
- **[P3] CDP 请求超时后 `pending` 条目泄漏**:`webdoc/browser.go:360-385` 在 `ctx.Done()` 分支直接 return,没有 `delete(c.pending, id)`;每次超时的 `Runtime.evaluate` 都留一个 map 项 + channel 直到连接关闭(`shutdown` 才清)。改法:三个分支都 `defer` 清理一次。
- **[P3] `readSeenCache` 无上限**:`readcache.go:36-39` 的 map 只增不减(写操作才按对话清),键是 `(conv,path,range)`。改法:按 LRU 或按对话生命周期回收(与 P2-3 一并处理)。
- **[P3] 给已 `done` 的协同 agent 发消息会静默堆积**:`collab.go:405-427` 的 `send` 只拒 `stopped`,`done` 的消息会进信箱且永不消费;`agent_send` 的返回文案还说「它下次运行时就会看到」(`collab_tools.go:158-170`)。改法:`done` 时要么直接拒绝,要么把状态改成 `idle` 并唤起。
- **[P3] 提前返回时不 `Stop` 的长计时器**:`agent.go:88/142/221` 的 `time.After(userAnswerTimeout)`(1 小时)与 `background.go:547` 的 `time.After(timeout)`(最多 600s)在 `ctx.Done()` 抢先命中时不会被停止,计时器会一直挂在 runtime 里到点。数量很少,但改法极便宜:`timer := time.NewTimer(...)`,在另外两个分支 `timer.Stop()`。
- **[P3] 退出时仍在跑的「一次性收尾 goroutine」**:`webdoc/browser_close.go:165` 的配置目录退避重试、`selftest.go:27-31` 的 3s 注入都没有 `recover` 也没有取消点(前者 `os.RemoveAll` 不会 panic,后者在窗口已销毁时调 `WindowExecJS` 会静默失败)。当前无害,但两处都该加 `defer recoverPanic(...)`,selftest 还应在 `Sleep` 前判一次 `ctx.Err()`。
