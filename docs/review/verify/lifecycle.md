# 二次复核报告 — 并发 / 资源生命周期 / 后台任务

> 复核对象:`docs/review/raw/lifecycle.md`(审查者 lifecycle,4×P1 / 6×P2 / 6×P3 + §0 十七项 goroutine 退出路径表)
> 复核者:独立复核员(verify-lifecycle)
> 复核时间:2026-12-12
> 硬约束遵守:全程只读;未改任何源码或他人报告;未跑 `wails build`、未跑全量测试、**没有真的启动后台进程去验证泄漏**(全部静态分析 + 读现有测试 + 读三方库源码)。本文是唯一写入的文件。

## 0. 复核方法与额外取证

- **4 条 P1 全部逐行走到黑**:报告里的代码片段一律不采信,自己打开源码重读;行号以我自己读到的为准(与报告不一致处在表里标出)。
- **6 条 P2 全部验证**,6 条 P3 抽验 5 条(P3-1/2/3/5/6 读源码,P3-4 读发送与返回文案)。
- **另查了三处报告没查或结论存疑的外部依赖**:
  - `github.com/mark3labs/mcp-go@v0.57.0`:stdio 传输的 `Start/Close` 真实时序(见 P1-4 与新增 N1);
  - `github.com/wailsapp/wails/v2@v2.15.0`:`runtime.Quit` 是否重走 `OnBeforeClose`、`OnStartup` 拿到的 ctx 是否会被取消(直接决定 P2-5 与新增 N3 的成立方式);
  - 报告 §4 第 4 条怀疑的「stdio 子进程拿的是 30s ctx」——**结论是否定的**,见 P1-4。
- **未能做的**:报告 §4 建议的 8 条动态验证(并发调 `CollabStart`、最小化→还原观察 streaming、长会话量内存、退出后查残留进程)全部需要真实运行/新增测试文件,与本次硬约束冲突,一律标注「静态确认,未实机」。

## 1. 复核结论表

| 编号 | 原文标题(简) | 判定 | 我读到的证据(文件:行号) | 严重度建议 |
| --- | --- | --- | --- | --- |
| P1-1 | `guidance_lost` 永远晚于 `done`,前端已先取消订阅 | **确认(核心结论成立),后果需修正** | `agent/loop.go:345-359`(收尾 defer)、`loop.go:480-485`(drain + 发 `guidance`)、`loop.go:821-830`(hasGuidance 守卫)、`loop.go:858-864`(done 后立刻 return)、`frontend/src/App.vue:1069-1070`(唯一监听 + requestId 过滤)、`App.vue:1150-1151 / 1172-1173 / 1339-1343`(三处 unsub)、`agent/guidance.go:24-41` | **P1 维持**,但必须改掉「正常结束也丢」这一层(正常 `done` 被 `loop.go:821` 兜住了);剩「恢复分支是死代码」+「error 收尾真丢」 |
| P1-2 | 协同「即时送达」注入成功即 `markRead`,丢信不可恢复 | **确认(机制),触发窗口被夸大→降级** | `collab.go:410-438`(锁内 deliver → 锁外 inject → 成功即 markRead)、`collab.go:441-455`、`collab.go:474-505`、`collab_run.go:169-174`(只留痕)、`collab_run.go:471-499`(hasUnread 只看未读)、`agent/guidance.go:14-31` | **P2**(同源问题由 P1-1 的引擎侧修法一并解决) |
| P1-3 | `collabStart` check-then-act,并发唤起起两个 Run | **机制确认 / 触发条件误判** | `collab_run.go:399-453`(get 404 → switch 408 → loadSettings 416 → workspaceFor 429 → unreadFor 434 → setStatus 443 → addTurn 450 → go 451)、`collab.go:541-558`(addTurn 从不被清空)、`collab.go:721-740`(retry 不重置 Turns)、`collab_tools.go:107-112/155-168`、`collab_api.go:38-68` | **P3**(「刚重试也会双跑」不成立:首轮之后 `Turns` 永不为空,只有 spawn 那一瞬的毫秒窗口可触发);修法(锁内抢占)仍值得做 |
| P1-4 | MCP stdio 子进程退出时不回收 | **确认(事实),报告 §4-4 的怀疑被否证** | `main.go:52-64`(退出只 killAllBackground + stopAutoReconnect)、`acp_bridge.go:728-730`(同)、`mcp.go:285-295`(closeLocked 唯一释放口)、`mcp.go:202/211/217/414/436`(只有刷新/重连调它)、`mcp.go:522-530`(stdio 构造)、`proc_windows.go:42-44`(只 CREATE_NO_WINDOW)、`webdoc/proc_windows.go:25-72`(对照:webdoc 有 Job) | **P2**(「没有任何主动关闭」确定;「留下孤儿」取决于子进程实现。30s 假说否定:`mcp-go` 的 `NewStdioMCPClientWithOptions` 用 `context.Background()` 启动,不会被 30s ctx 杀掉) |
| P2-1 | 持 `m.mu` 做 fsync + 锁内 `logHook` | **确认**;但报告暗示的「写盘放大」不成立 | `collab.go:288-298`(MarshalIndent + atomicWriteFile)、`file_write.go:21-64`(`tmp.Sync()` 确认有 fsync)、`collab.go:394-396`(锁内 logHook)、`collab.go:783-786`(stop 在锁外,口径不一致)、`collab.go:563-579`(logLine **不落盘**)、`collab.go:525-538`(noteActivity 不落盘) | P2 维持 |
| P2-2 | 协同名下的后台进程挂在 `cl-*`,不可见不可杀 | **确认** | `background.go:343-361`(`convId: ctxConvId(ctx)`)、`background.go:189`、`background.go:232-244`、`background.go:277-311`、`background.go:313-337`、`background.go:246-262`(退出全杀)、`collab_run.go:352`(协同宿主直通 App)、`collab.go:752-791`(stop 只取消模型循环)、`frontend/src/composables/useBgTasks.ts:27-32` | P2 维持 |
| P2-3 | 删除对话不回收协同数据/内存镜像/读取去重表 | **确认,且比报告更严重**(见新增 N2) | `workspace.go:286-310`(六项清理缺 collab)、`collab.go:251-284`、`collab.go:961-969`(每次 StartStream 全量复制)、`stream.go:78`(调用点)、`readcache.go:36-39` | P2 维持 |
| P2-4 | 长跑 goroutine 缺 panic 兜底 | **确认** | `collab_run.go:451`、`agent/parallel.go:88-99`(裸 go,无 recover)、`agent/stream.go:589-596`、`webdoc/browser.go:294`、`selftest.go:30-33`、对照 `panic_guard.go:24-30` | P2 维持(单次触发概率低,但后果是整进程消失) |
| P2-5 | 关闭流程不收敛在跑的任务 | **确认,并找到更硬的证据** | `main.go:52-64`、`closeguard.go:30-56`(只数 streams+bgTasks)、`agent/engine.go:41-55`、`compact_progress.go:163-177`(压缩不在检查范围)、见新增 N3 | P2 维持 |
| P2-6 | `chat:stream` 没有终态快照/重放 | **结构确认,后果被夸大** | `stream.go:21-33`、`agent/engine.go:51-63`(无绑定暴露)、`useStreamPlayer.ts:271-293`(rAF 合批)、`useStreamPlayer.ts:446-477`(onPlayComplete 只在 playTick / ensurePlay 里)、`useStreamPlayer.ts:482-499`(fastFinish 是唯一非 rAF 收尾)、`App.vue:1070` | **P3**(最小化期间 rAF 停摆只造成「还原后补播」,不是永久卡死;「期间事件被丢」与可见性无关,是 unsub 本身的结果) |
| P3-1 | perfmon 采样器无停止路径、退出不 Flush | **确认(严重度如报告)** | `perfmon/sampler.go:41-53`、`perf_setup.go:49-50`、`main.go:62`(只 Flush ctxlog) | P3 维持 |
| P3-2 | CDP 请求超时后 `pending` 泄漏 | **确认**(且 `WriteMessage` 失败分支同样漏) | `webdoc/browser.go:359-385` | P3 维持 |
| P3-3 | `readSeenCache` 无上限 | **确认**(量级很小:命中即删) | `readcache.go:47-82`、`readcache.go:84-99`(forgetReads) | P3 维持 |
| P3-4 | 给已 `done` 的 agent 发消息静默堆积 | **确认,文案描述需修正** | `collab.go:412-421`(只拒 stopped)、`collab_tools.go:163-168`(返回里**带了**「当前状态:已完成」) | P3 维持 |
| P3-5 | 提前返回不 `Stop` 的长计时器 | **确认** | `agent.go:83-90 / 135-144 / 216-223`、`background.go:541-552` | P3 维持 |
| P3-6 | 一次性收尾 goroutine 无 recover/无取消点 | **确认** | `webdoc/browser_close.go:161-170`、`selftest.go:21-33` | P3 维持 |

**准确率小结**:16 条**没有一条是凭空误判**,代码事实全部成立。偏差点是 **3 条定级过高**(P1-2、P1-3、P2-6)、**4 处后果描述需要改写**(P1-1 的「正常 done 也丢」、P1-2 的「丢信窗口=最后一次请求之后」、P1-3 的「刚重试也会双跑」、P2-1 的写盘放大)、**3 处行号轻微偏移**(`main.go` 40/44→52、`collab.go` 405-439→405-438、`collab_run.go` 399-451→399-453)。报告 §4-4 提出的「30s ctx 会不会 30 秒杀进程」是**好问题,答案是否**——这一点必须写进最终报告,否则修法容易走偏。

## 2. 逐条详情(只展开夸大 / 误判 / 无法验证)

### P1-1 —— 结论完全成立,但「正常结束也会丢引导」这一层不成立

**逐行时序(后端 `agent/loop.go` 一次 `Run`)**

| 步 | 位置 | 发生什么 |
| --- | --- | --- |
| 1 | `loop.go:345-359` | 注册收尾 defer(此时还没发任何终态事件,defer 一定最后跑) |
| 2 | `loop.go:455` → `480-485` | 每轮开头 `takeGuidance` **取走并删表**,把引导 append 进 `messages` 并发 `guidance` 事件 |
| 3 | `loop.go:~700` | 发 LLM 请求(此时引导已在这份请求里) |
| 4 | `loop.go:816-830` | 本轮无工具调用 → `hasGuidance` 为真就 `continue` **再跑一轮、不结束** |
| 5 | `loop.go:858-864` | 发 `done` → 立刻 `return` |
| 6 | `loop.go:345-359` | defer 跑:删 `streams`/`convStream`(347-350)、取走剩余 guidance 并删表(353-354)、逐条 `Emit guide_lost`(357) |

**前端(`App.vue`)**:`1069` 只有**一个** `chat:stream` 监听器(我 grep 过全 `frontend/src`,`EventsOn('chat:stream')` 仅此一处),`1070` 按 requestId 过滤;`1150-1151` 收到 `done` **同步** `unsub()`;`1172-1173` 收到 `error` 同步 `unsub()`;`1339-1343` 用户点停止 → `markFinished()` + `unsub()`。

**「是否必然丢失」——是,而且是互斥的两个集合,不是竞态:**

1. `guidance_lost` 能发出的**前提**是「本轮即将结束」;而「本轮即将结束」必然先发 `done`(858)或 `error`(772/776/841/1044),这两个事件由**同一个 handler** 处理,处理完就在同一函数里 `unsub` 了(1151/1173)。Go 侧 defer 在 `return` 之后才跑,事件顺序固定 `done|error → guidance_lost`。
2. 用户停止路径更早:`doStop` 先 `unsub`(1343)再 `StopStream`(1345)。
3. 还有一条常被忽略的:**`done` 之后根本产生不出新的待投引导**——`InjectGuidance` 依赖 `e.convStream[convId]`(`agent/guidance.go:24-28`),而 defer 的 348-350 已经在发 `guidance_lost` 之前把这个映射删掉了;此时注入返回 `false`,前端退回普通发送(`App.vue:1507-1522` → `onGuide` 返回 null → `useSendQueue.ts:151-154` 走 `onDispatch`)。

所以「发出 `guidance_lost` 的请求」∩「前端 handler 还挂着」= 空集。`App.vue:1271-1300` 那一整套「撤气泡 + 取回附件快照 + 退回排队」逻辑**是死代码**,不是偶发竞态。报告的判定我完全同意,这一条是本次审查里最值钱的发现之一。

**第二重根因(独立判断):部分成立,但报告写错了一处。** `takeGuidance`(480)取走后,后续 `return` 路径分两类:

- `887-889`(用户停止)、`1041-1047`(循环检测结束):引导**已经随该轮请求发出并进入模型上下文**,只是本轮被中断。这不是「没送达」,报告把它列为丢失路径不准确。
- `770-772`(超窗且无可压缩内容)、`774-776`(模型三次失败后仍失败)、`839-846`(`finish_reason=length`):引导随这次**失败的请求**发出,模型没吃进去,而条目已从 `e.guidance` 删除 → 既不会补发也不会 `guidance_lost`。这一部分成立,而且 `finish_reason=length` 在本项目里是高频失败(AGENTS.md 明写按失败处理),不是边缘路径。

**结论与建议修正**:
- 「正常 `done` 结束会丢引导」→ **删掉**。`loop.go:821` 的 `hasGuidance` 守卫就是为这件事加的,能覆盖「最后一次请求期间投递」这种最常见情况。
- 应改成:「**恢复分支不可达(死代码)+ error 收尾时引导静默消失**」。用户可见后果也要改:引导不是独立气泡,而是挂在 AI 消息上的一行 `GuideNote`(`App.vue:1526-1554`),残留表现是「气泡里那行『引导』一直在,但模型从未据此行动」,以及 `guidedItems` 备份表项永不释放(`useSendQueue.ts:147` 只在 `dropGuided`/`takeGuided` 释放,而这两个调用点一个在 `guidance` 事件、一个在死掉的 `guidance_lost` 分支)。
- 修法仍是报告那三条(锁内 `finishing` 标记 + `done` 前最后一次 drain + `InjectGuidance` 在窗口内返回 false),我认可;补充一点:第 ③ 条「把 `takeGuidance` 后的残留塞回 pending」要注意**不要**在「引导已进 messages 且请求成功」的轮次里塞回(否则重复发送),判据应该是「本次请求是否真的成功返回过」。

### P1-2 —— 机制成立,「丢失窗口」被写大了

- `markRead` 时机确认:`collab.go:425-436` 在**锁外**调 `injectHook`,返回 true 立即 `markRead`(434);`markRead`(441-455)写盘后**没有任何补偿路径**。`collab_run.go:169-174` 收到 `guidance_lost` 只 `h.log(...)`,注释明写「不重投」。收尾的 `hasUnread`(`collab_run.go:497`)读的是 `!msg.Read`(`collab.go:495-505`),邮件已读 → 不会触发再唤起。报告的这条链路我逐行走通了,**确认**。
- 但触发条件要收紧:协同 agent 的一轮里,引导被投递后**绝大多数情况都会送达**——本轮再跑一轮会在 `loop.go:480` drain,本轮无工具调用时 `loop.go:821` 的守卫会 `continue`。真正丢的只有「本轮以 error 收尾」(模型失败 / `finish=length` / 超窗自救失败 / 循环检测停止 / 用户销毁)。所以报告的「丢失窗口 = 本轮最后一次模型请求已发出之后」不准确,应改为「本轮以 error 收尾时」。
- 后果也要降一格:内容并没有真的消失——它还在信箱(`collab.json`)与面板「往来」页里,用户能看见并再发一次;真正的问题是 **`agent_send` 返回了「已送达…并已唤起它继续处理」的成功文案**(`collab_tools.go:163-165`),属于「静默降级成没送到且不告诉你」。
- 结论:**降为 P2**,但它和 P1-1 是同一个引擎缺陷的两个用户,报告里应当**合并成一条**(引擎侧加 `finishing` 窗口,两处一起好),而不是两条独立的 P1。

### P1-3 —— 机制真实,但报告给的第二个触发条件不成立,实际几乎不可触发

- check-then-act 属实:`collab_run.go:404` 取快照 → `408-415` 判状态 → `416` `loadSettings()`(读 settings.json)、`429` `workspaceFor()`(MkdirAll + 写 `workspace/index.json`)→ `443` 才 `setStatus(running)`。中间确有毫秒级磁盘 I/O,**没有任何锁覆盖这一段**(`collab.go` 的各方法各自加锁,没有跨方法的运行权抢占),所以「报告说的锁反证」不成立——这是真 race。
- 但「同一 agent 起两个 Run」需要的条件比报告写的窄得多:后到者要走 `prompt = v.Task` 分支(`436-442`),必须同时满足「`unreadFor` 取不到信」+「**快照里 `len(v.Turns)==0`**」。而 `Turns` 自首次 `addTurn`(`collab_run.go:450`)之后**永不为空**:`collab.go:541-558` 只截到 60 条不置空,`retry`(`collab.go:721-740`)只往信箱投引导、不碰 `Turns`。所以报告写的「首轮 / **刚重试**」里的「刚重试」是错的。
- 于是唯一触发窗口是 **spawn 之后那一瞬**:`agent_spawn`(`collab_tools.go:103-112`)内联调 `CollabStart`;要在 `get`(404)到 `addTurn`(450)之间挤进第二个调用方。可用调用方就四个:`agent_spawn`/`agent_send`/`agent_retry` 工具(**同一条工具循环线程,串行**;`agent_send` 也不是 `ReadOnly`,不进 `parallel.go` 的预取)、`CollabSendUser`/`CollabRetryAgent`(前端面板按钮,`frontend/src/components/CollabPanel.vue:124-148`;而 `CollabPanel` 要靠 `CollabList` 快照才能看到这个新 agent)、`collabRun` 收尾的 `hasUnread`(那时 `Turns` 已非空)。`CollabStart` 虽然作为 App 方法会暴露给前端,但前端没有直接调它(grep 过 `frontend/src`)。
- 结论:**机制确认,定级从 P1 降到 P3**(该 agent id 在毫秒窗口内根本还没被 UI 认知)。报告描述的后果(两套写入、`Usage`/`Rounds` 双计、`bindRun` 后写覆盖 → `agent_stop` 只能停一个)是准确的,只是概率极低。修法(锁内 `claimRun` 抢占 + 失败回滚)仍建议做,成本约 20 行。

### P1-4 —— 事实成立;报告 §4-4 的「30 秒被杀的更严重可能」是否

- **退出路径做了什么**:`main.go:52-64` 只有 `saveWindowState` / `killAllBackground` / `stopAutoReconnect` / `ctxlog.Flush`;ACP 路径 `acp_bridge.go:728-730` 完全同构。全仓 `closeLocked` 的调用点只有 `mcp.go:202/211/217`(RefreshMCP)与 `414/436`(ensureConnections)。→ **退出时确实一次都不关**,确认。
- **是否在 Job 里**:`mcp.go:522-530` 用 `configureShellCommand(cmd)`(`proc_windows.go:42-44`)只设 `CREATE_NO_WINDOW`;Job 只存在于 `proc_windows.go:159-183`(命令/后台任务用)与 `webdoc/proc_windows.go:32-72`(无头浏览器用,句柄故意不关)。MCP 这一路**既不在 Job 里也没有主动 Close**,确认。
- **30s ctx 假说(报告 §4-4 提出,必须回答)**:`mcp.go:480` 的 `ctx, cancel := context.WithTimeout(parent, 30*time.Second)` 被存成 `conn.cancel`,**但它不是 spawn 用的 ctx**。`mcp-go@v0.57.0` 的 `client.NewStdioMCPClientWithOptions` 内部是 `stdioTransport.Start(context.Background())`(`client/stdio.go:48`),`Start` 再把该 ctx 传给 `spawnCommand` → `cmdFunc(ctx,...)`(`client/transport/stdio.go:207-224`)。所以我们的 `exec.CommandContext` 拿到的是 `context.Background()`,**不会 30 秒后杀子进程**。报告 §4-4 的担心可以关闭。
- **会不会变孤儿(我的判断依据)**:父进程退出后 OS 关闭 stdin 管道,子进程 `readResponses` 会拿到 EOF → 多数 node/python MCP server 的主循环随之退出;但 `mcp-go` 这一侧**没有任何 kill 兜底**,所以:①自己起心跳/忽略 stdin EOF 的 server 会留;②server 拉起的孙进程(uvx → python、npx → node 子进程)在父 server 退出后是否跟着退,取决于它自己。这与 webdoc 的 9 个 swiftshader Edge 属同一类风险,只是**尚未有事故记录**。
- **结论**:定级 **P2**(「没有任何主动关闭」这部分是硬事实,修法便宜;「留下孤儿」需要一次 `tasklist` 实测才能升到 P1)。修法我认可报告的两条,并建议顺序:先加 `shutdownMCP`(遍历 conns 摘除 + 锁外 Close),再考虑纳入 webdoc 那套「句柄不关的 Job」。

### P2-1 —— 锁内 fsync 确认,但报告暗示的「写盘放大」不存在

- `saveLocked`(`collab.go:288-298`)= `MarshalIndent` + `atomicWriteFile`(`file_write.go:31-52` 确认有 `tmp.Sync()`)→ fsync 确实在 `m.mu` 里。
- 报告 §4-5 让我复核「一次工具调用是否触发多次 save」:**不会**。最频繁的 `logLine`(`collab.go:562-579`)与 `noteActivity`(`525-538`)都**刻意不落盘**,注释也写明了;真正落盘的只有 `send`/`deliverLocked`(423-424)、`markRead`(451)、`unreadFor`(488-490)、`setStatus`(521)、`addTurn`(557)、`spawn`(338)、`stop`(777)。所以 fsync 频次是「每个状态变更一次」量级,不是「每行日志一次」。
- 体积上限:`collabMaxAgents=5`(`collab.go:36`)× `collabLogKeep=400`(`:44`)+ `collabMsgKeep=300`(`:40`)+ `collabTurnKeep=60`(`:42`),而 `Turns` 存的是**整篇回答** → 单份 state 可达数百 KB。锁内对数百 KB 做 `MarshalIndent` + fsync,在 OneDrive/杀软目录下确实能到几十毫秒级,而同一把锁是所有协同读接口的必经之路。
- 结论:**P2 维持**,报告结论方向正确,只需把「放大路径」这句删掉(不存在),并把「卡 UI」的措辞从「每次快照都可能被挡住」收窄为「每次状态变更(一次 fsync)都可能挡住一次快照」。

### P2-6 —— 结构缺口确认,但「永久卡在 streaming」被夸大

- `onPlayComplete` 只在 `playTick`(rAF 链)或 `ensurePlay` 里「`finished && 无 pending`」时触发(`useStreamPlayer.ts:446-477`),`fastFinish`(482-499)是唯一非 rAF 收尾 —— 确认。
- 但窗口最小化/遮挡时 rAF 停摆的后果是**暂停**,不是**卡死**:`done` 已经执行了非 rAF 部分(`App.vue:1151/1155-1165`,`markConvStreaming(false)` 已生效,`convBusy` 已解除),剩下的只是播放进度;还原窗口后 rAF 恢复,`playTick` 继续跑完并收尾。所以「已结束但界面仍显示 streaming、停止句柄没释放」只发生在**看不见的时候**,且**自愈**。
- 报告 ③ 的「期间后端再发任何事件一律被丢弃**(P1-1 叠加)**」也不准确:那是 `unsub` 造成的,与可见性无关;同一个 handler 在 `done` 就走了,窗口可见时也一样丢。
- 真正成立且值得留的是**架构缺口**:Go 侧有 `Engine.Active/RunningCount`(`agent/engine.go:51-63`)但**没有任何 App 绑定暴露**(我 grep 过 `func (a *App) Stream*/Active*`,无),所以渲染进程重载(renderer 崩溃恢复、`wails dev` 热重载)后前端无法核对终态。这条按 **P3** 记,建议仍是加一个只读 `StreamActive(requestId)`。

### P3-4 的小修正

`send` 只拒 `stopped`(`collab.go:418-421`),`done` 的消息确实进信箱且永不消费 —— 成立。但返回文案并非完全不提:走到 `done` 时 `collabStart` 返回错误(`collab_run.go:411-412`),`agent_send` 落到 `collab_tools.go:166-168` 的「已投进「X」的信箱(**当前状态:已完成**),它下次运行时就会看到」。前半句已经告知状态了,误导性比报告写的小。

## 3. 复核新增问题(原文未覆盖)

### N1 [P2] `mcp.mu` 锁内做「进程回收」:一次 MCP 断线/禁用会让所有对话的请求卡住数秒

- 位置:`mcp.go:189-220`(`RefreshMCP` 在 `a.mcp.mu` 内调 202/211/217)、`mcp.go:398-420` 与 `428-441`(`ensureConnections` 在锁内调 414/436)、`mcp.go:285-295`(`closeLocked` → `conn.client.Close()`)。
- 我的证据:`client.Client.Close()`(`mcp-go@v0.57.0/client/client.go:130-132`)直接落到传输层 `Stdio.Close()`(`client/transport/stdio.go:262-320`):先 `stdin.Close()` 等 **2s** → `Signal(SIGTERM)`(Windows 上 Go 只支持 Kill,这一步立即失败)→ 再等 **3s** → `Process.Kill()` → 再等 **3s**。也就是说,一个不理 stdin EOF 的 stdio server,`Close()` 会在**持锁状态**下阻塞约 **5~8 秒**。
- 为什么严重:同一把 `a.mcp.mu` 是 `mcpToolSchemas()`(`mcp.go:620-628`)**每一轮 LLM 请求**组装工具 schema 的必经之路,也是 `mcpServers()`(`:128`)、`MCPStatusList`、`callMCPTool`(`:737`)、`mcpToolReadOnly`(`:715`)的必经之路。于是「某个 stdio server 掉线 → 心跳判定断线并重连(435-436)」与「用户正在其它对话发消息」这两件事一撞,后者会静默卡住数秒。代码自己在 `mcp.go:376-378` 与 `618-619` 两处注释里都强调过「不能在持锁时做网络/慢 IO」——**`closeLocked` 是漏网的那一处**。
- 建议:`closeLocked` 只从 map 摘除并返回 `*mcpConn`,由调用方在锁外 `Close()`(`collab.go` 的 `stop` 已经是这个写法,`collab.go:781-789`,照抄即可)。

### N2 [P2] 删除对话不会停掉它的协同 agent:对话没了,`cl-*` 还在跑

- 位置:`frontend/src/composables/useConversations.ts:107-116`(`doDeleteConv`)、`frontend/src/App.vue:759-766`(`onBeforeDelete`:只 `stopConvStream` + `clearQueue` + `dropAttachDraft`)、`workspace.go:247-264`(`DeleteWorkspace` 只删磁盘、`go deleteWorkspaceData`)、`collab.go:752-791`(`stop` 是唯一取消入口,但没人调)。
- 我 grep 过全仓:`stopAll`/`forget`/`clearCollab` 均不存在。删除一个「派过协同 agent 且它正在跑」的对话后:①`cl-*` 的 `engine.Run` 继续跑(它挂在同一个 `Engine.streams` 上,`agent/engine.go:14`);②它继续写工作区、写 `toolcache\cl-*\`、写 `collab/<convId>/collab.json`;③前端所有入口(面板按 `convId` 拉 `CollabList`、状态栏指示器)都随着对话消失而无从触达;④下次启动 `collab.load` 会把它的 running 改成 stopped(`collab.go:262-284`),但**正在跑的那一轮已经白烧了 token**。
- 这比报告的 P2-3(数据不回收)更进一层:那条是「留垃圾」,这条是「留活人」。建议:`doDeleteConv` 之后(或 `DeleteWorkspace` 里)对 `convId` 做 `collabManager.stopAll(convId)`,并把 `forget(convId)` 一并做了(同时解决 P2-3)。

### N3 [P2] `Engine.baseCtx` 的「退出时取消全部流」是假的(GUI 下永不取消)

- 位置:`agent/engine.go:11-12` 与 `33-38`(注释写「应用退出时取消全部流」)、`app.go:109-111`(`a.engine.SetBaseContext(ctx)`)、对照 wails `internal/app/app_production.go:31`(`ctx := context.Background()`,之后只有 `WithValue`)、`internal/frontend/desktop/windows/frontend.go:230`(`OnStartup(f.ctx)`)。
- 我确认了 Wails v2.15.0 在 GUI 模式下**没有任何地方 cancel 这个 ctx**(`grep WithCancel|cancel()` 在 `internal/app` 下无命中),所以 `RunWith` 用的 `parent`(`agent/loop.go:335-338`)是一条永不取消的 Background 链 —— 窗口关闭时**不存在任何优雅取消通道**,流是随进程退出被腰斩的。这给 P2-5 提供了比报告更硬的证据(不是「忘了收尾」,而是「压根没有取消通道」)。
- 附带一个反向事实(报告的 ACP 部分没提):ACP 模式反而**有**取消 —— `acp_bridge.go:703-706` 用 `context.WithCancel` 且 `728` 显式 `cancel()`,所以 ACP 退出时在跑的流会被优雅中断,GUI 不会。
- 建议:要么在 `OnBeforeClose` 里主动 `cancel`(需要 App 自己持有 cancel,别指望 Wails),要么把 `engine.go:33` 的注释改成事实,否则下一次改这段代码的人会以为兜底已经存在。

### N4 [P3] 协同 agent 的 `toolcache\cl-*\` 目录没有任何回收路径

- 位置:`toolcache.go:24-38`(`%AppData%\Felix\toolcache\<safeConvID>`)、`toolcache.go:87-90`(`clearToolCache` 只从 `deleteWorkspaceData` 调)、`workspace.go:286-310`、`tempfiles.go:56-90`(启动清扫**只扫** `%AppData%\Felix\temp`,不含 toolcache)。
- 证据(可自证):我这次复核用 pwsh 工具时的输出就被落到了 `%AppData%\Roaming\Felix\toolcache\cl-1797026289759151500\pwsh-*.txt` —— 我本身就是一个协同 agent(`cl-*`),而这个目录**永远不会被删**:对话删除只按主对话 id 清,`cl-*` 既不在对话列表里也没有别的清理点。工具结果缓存里可能是整份文件内容/命令输出,长期只增不减。
- 建议:与 N2 一并处理(销毁 agent 时 `clearToolCache(agentID)`),或给 toolcache 加一个启动时的年龄清扫(与 `temp` 同款,`tempImageMaxAge` 可以复用)。

### N5 [P3] 「启动 MCP 连接」与 `stopAutoReconnect` 的启动/退出竞态;§0 表还漏了两个常驻 writer

- 位置:`app.go:120-131`(`startAutoReconnect` 在**一个 goroutine 里**),`mcp.go:302-312`(`autoOnce` + `autoStop = stop`),`main.go:61`(`stopAutoReconnect`),`mcp.go:326-337`(60s ticker)。
- 竞态:如果窗口在启动后极短时间内被关(或用户在首个 MCP 连接卡住时关窗),`stopAutoReconnect` 可能先跑到(`autoStop == nil` → 什么都不做),随后那个 goroutine 才把 ticker 起来 → 保活循环在「已经准备退出」的阶段继续活着,并且**有能力在 `killAllBackground` 之后重新拉起 MCP 子进程**(`ensureConnections` → `connectServer`)。概率低,但它与 P1-4 叠加会放大「退出后留孤儿」。
- 顺带补全 §0:报告声称是「全仓库常驻 goroutine/ticker 清单」,但漏了两个真正永生的 writer —— `ctxlog/ctxlog.go:65-66/103-104` 与 `perfmon/perfmon.go:78-79/155-157`(`for rec := range queue`,`queue` 从不 close)。两者都靠进程退出消失,不影响正确性,但既然清单是要给后来人当索引用的,应当补上(否则下一个人会以为「已经全列了」)。

## 4. 一句话总结

**可直接进最终报告**:P1-1(按上表改写后果与修法)、P1-4(定级改 P2 + 写明「30s ctx 假说已否证」)、P2-1~P2-5、P3 全部,以及新增 N1/N2(两条都比现有的若干 P2 更值得修)、N3/N4。
**必须降级**:P1-2 → P2 并与 P1-1 合并成「引擎引导收尾窗口」一条;P1-3 → P3(删掉「刚重试也会双跑」);P2-6 → P3。
**4 条 P1 里最该优先修的是 P1-1**:`guidance_lost` 恢复分支是**结构性死代码**(不是竞态、不是概率),只要引擎侧加一个 `finishing` 窗口 + `done` 前最后一次 drain,就能同时修好 P1-1 与 P1-2(协同侧那个 `markRead` 丢信),改动集中在一个文件,而且它现在让「用户以为引导已投递、模型永远不知道」这件事**没有任何界面提醒**。
