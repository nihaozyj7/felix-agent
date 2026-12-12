# 代码审查复核报告 — Agent 引擎与提示词层

> 复核对象:`docs/review/raw/engine.md`(审查者:协同 agent(引擎与提示词层))
> 复核者:独立复核员(不参与原报告撰写)
> 复核时间:2026-12-12
> 复核方式:**只读**。逐条回源码验证(每条结论都重新读了一遍实现,不采信报告引用的片段);未跑 `go test ./...`,未跑 `wails build`;唯一用到运行时证据的地方是既有测试源码(读断言,不执行)。

## 0. 复核范围与方法

- 完整读:`agent/loop.go`(1-160、220-620、620-1056)、`agent/stream.go`(380-787)、`agent/engine.go`、`agent/guidance.go`、`agent/parallel.go`、`agent/context_pressure.go`、`agent/tool_schema_budget.go`、`host_adapter.go`、`memory.go`(20-70)、`collab_wait.go`(505-600)、`compact_run.go`、`compact_oneshot.go`、`compact_segments.go`、`compact_progress.go`(1-80)、`promptstore.go`(420-560)、`settings.go`(236-380、585-619)、`tool_schema_compact.go`、`context.go`(140-190、320-520)、`agent/context.go`(170-200)、`tools.go`(830-880)、`frontend/src/components/SettingsModal.vue`(1270-1300)
- 片段读:`collab_run.go`(280-330、440-500)、`acp_bridge.go`(280-330)、`agent.go`(30-130)、`stream_truncated_retry_test.go`、`length_finish_test.go`(31 行附近)
- 键集检索:`loadSettings()`(全部非测试调用点)、`pendingImages`、`prefetchResult.ms`、`"length"`、`ToolSchemas(`/`compactToolSchemas`、`agent_wait`
- 结论口径:判定用「确认 / 夸大 / 误判 / 无法验证」,判定只看我自己读到的代码;与报告行号不一致的在表里直接写我的行号,并在第 2 节说明错在哪。

## 1. 复核结论表

| 编号 | 标题(摘要) | 判定 | 我的证据行号(亲自读到) | 严重度建议 |
| --- | --- | --- | --- | --- |
| P1-1 | 压缩阈值没有下限,设 0 后每轮都触发压缩 | **夸大**(机制确认,后果描述错) | `agent/loop.go:497`、`546`、`549`、`553-559`、`563`;`settings.go:271-273`;`SettingsModal.vue:1284`;`host_adapter.go:207-215`;`compact_oneshot.go:67-79`(0 模型调用档)、`94-96`(单次摘要请求);`compact_digest.go:43` | 维持 P1,但**必须改写后果**:不是「每轮一次完整压缩子 agent」,而是「每轮一次压缩调用(多数落在 0 模型调用的确定性瘦身档)+ 反复改写历史前缀 + 卡片/记录噪声 + 历史逐轮衰减」 |
| P2-1 | 并发 agent 共享包级「上下文压力 / 工具描述精简」开关 | **确认** | `agent/context_pressure.go:19`、`agent/tool_schema_budget.go:21`;`agent/loop.go:387-392`、`465`、`589-591`;`context.go:159-163`;`tool_schema_compact.go:40-42`;`collab_run.go:292-294`、`451`、`469`;`host_adapter.go:78`;`context_inspect.go:105` | P2 恰当(报告两处细节需修正,见 2.3) |
| P2-2 | SSE 解析丢弃非 `data:` 行 → 200+错误体被当成断流重试 4 次 | **确认** | `agent/stream.go:609-612`、`660-662`、`742-747`;`agent/loop.go:704-707`、`727-732`、`774-775`;既有测试 `stream_truncated_retry_test.go:133-140` 已断言「4 次请求 + 只有『响应流提前断开』文案」 | P2 恰当 |
| P2-3 | `finish_reason=length` 且带 `tool_calls` 时不按失败处理 | **确认** | `agent/loop.go:816`、`839-847`、`866-876`;`agent/stream.go:753-777`(流层不做任何裁剪);`length_finish_test.go:31` 只覆盖无工具分支 | P2 恰当 |
| P2-4 | 流中途断开但已有正文时按正常 `done` 收尾 | **确认**(报告「位置」行号写错) | `agent/loop.go:704-707`(报告写 695)、`849-864` | P2 恰当 |
| P2-5 | 预取以 `tool_call.id` 作 map 键,不校验空/重复 | **确认** | `agent/parallel.go:65-67`、`76-78`;`agent/loop.go:986-993`;`agent/stream.go:723-739`(尤其 729-731) | **建议降为 P3**:需要上游不合规才触发,且报告自评置信度「中」 |
| P2-6 | `agent_wait` 的 schema 说「0 = 只查一次」,实现是「0 = 默认 120 秒」 | **确认** | `collab_wait.go:526`(schema)、`563-573`(实现)、`567`(`once := sec < 0`);`prompts/default.md` 的 `[tool.agent_wait]` 段写「可传 -1 只查一次当前状态」 | P2 恰当 |
| P2-7 | 记忆/工作区指令注入失败被静默吞掉 | **确认** | `memory.go:31-40`、`48-64`;`host_adapter.go:182-198` | 可保留 P2,但**触发面窄**(仅「文件存在但读失败」;不存在属正常路径),压到 P3 也合理 |
| P2-8 | 工具描述每轮、每工具重读一次用户提示词文件(含 MkdirAll) | **确认** | `promptstore.go:506-524`、`461-478`、`438-448`;`tools.go:856-859`;`host_adapter.go:59` | P2 恰当(且叠加量比报告写的更大,见新增 N5) |
| P3-1 | 点「停止」时正在等确认的工具被记成「用户拒绝」 | **确认** | `agent/loop.go:941-958`;`agent.go:83-90`(`case <-ctx.Done(): return false`) | P3 恰当 |
| P3-2 | `ToolAskConfirmed` 在真实运行路径上恒为 false | **确认** | `agent/loop.go:931-934`(先问后问确认)、`944-946`;`agent.go:52-61`;写入点只有 `agent.go:72`(在 `requestToolAsk` 内部) | P3 恰当 |
| P3-3 | `pendingImages` 是只写不读的死状态 | **确认** | `agent/loop.go:292-308`、`450-453`、`795`、`1034`、`1038`(grep 全包只有赋值与置 nil) | P3 恰当 |
| P3-4 | `Engine.baseCtx` 无锁读取 | **确认** | `agent/engine.go:12`(字段)、`34-38`(写入持锁);`agent/loop.go:335-338`(读取无锁) | P3 恰当 |
| P3-5 | 循环检测只认「连续完全相同」,周期 2 交替与总花费无上限 | **确认** | `agent/loop.go:239-275`、`1041-1049`、`455`(for 无上限) | P3 恰当(在协同 agent 上更严重,见新增 N2) |

抽检的 P3 覆盖 5/7(P3-1…P3-5),均逐项回源码验证。未抽的两条(失败尝试用量、运行中切模型)在核对 N1/N2 时顺带看过一眼,`agent/loop.go:473`、`727-732`、`797-801` 与报告描述一致。

## 2. 逐条详情

### 2.1 P1-1 判为「夸大」:机制成立,但后果不是报告写的那样

**成立的部分**(我逐行读过):

- `agent/loop.go:497` `thresholdTokens := int(float64(ctxLimit) * thresholdPct / 100)`;`546` `estThreshold := resolveEstThreshold(thresholdTokens, ...)`;`547-549` `overThreshold := estInput > estThreshold` 且 `estInput = estMsgs + fixedTokens`。**阈值线没有任何下限**(对比同函数 500-503 行的 `pruneThreshold` 有 `ctxLimit/10` 地板),这是事实。
- 阈值 0 不被校验掉:`settings.go:271-273` 只挡 `<0` 与 `>100`(0 放行);`host_adapter.go:207-215` 的 `ContextOverrides` 在 `th <= 0` 时返回 0,而 `agent/loop.go:492-495` 的 `contextOverrides.apply` 只在 `oTh > 0` 时覆盖,所以 `thresholdPct` 保持 0。前端 `SettingsModal.vue:1284` 确实是 `min="0"`。**触发路径真实存在。**

**夸大的部分**:

1. **不是「每次都进压缩子 agent」**。`host.Compact`(`host_adapter.go:108-172`)在非 overflow 时先走 `a.runCompactAgent`(`compact_run.go:58`)→ 而它的**主路径是 `runCompactOneShot`**(`compact_run.go:64`),子 agent 只是降级路径。`runCompactOneShot` 先做确定性瘦身,`inTokens <= compactDigestDirectMaxTokens`(=6000,见 `compact_digest.go:43`)时**直接返回 digest、0 次模型调用**(`compact_oneshot.go:67-79`);只有瘦身后 >6000 token 才发一次单次摘要请求(`compact_oneshot.go:94-96`,2 分钟上限、关思考);只有「瘦身后仍超模型窗口」(`compact_oneshot.go:58-66`)或「oneshot 失败」才落到子 agent。长工具循环的瘦身结果通常就在几千 token 量级,所以最常见的实际代价是**每轮一次毫秒级的瘦身重写**,不是「几分钟的压缩子 agent」。
2. **「历史变短但 estInput 仍 > 0,下一轮再压」这句是对的**,但它意味着每轮都在改写历史前缀(摘要块 + 一句 ack + 保底保留最近 2 个回合,`context.go:49` `compactKeepTurns=2`),真正的代价是:**①每轮一次 prompt cache 从摘要块处整段失效**(项目自己在 `agent/loop.go:507-513` 与 `memory.go` 里论证过这件事有多贵);**②同一 Run 内历史被反复摘要 → 信息逐轮衰减**(用户原话只逐字保留一次,下一轮连这条保留文本也会被再压);**③每轮一张 `compact_context` 虚拟工具卡**(`compact_progress.go:51-70` 无条件发 `tool_begin`)+ `removed>0` 时一条 `compact_record` 记录。
3. **无法收敛的场景比报告说的更宽,也更窄**。更宽:`overThreshold` 只要「固定开销 + 消息」越线,即使阈值不是 0 也成立(报告在「为什么是问题」里提了一句);更窄:历史很短时 `buildCompactSegments` 返回 0 段(`compact_segments.go:88-105`),`runCompactOneShot` 直接 `compactNothingToDo`,`compactMessages` 也在 `context.go:442-444` 早退 → 此时**既无模型调用也无历史改写**,只剩一张空卡片。

**对报告「复核请求 #1」的修正**:作者建议用 `compact\<convId>\log.jsonl` 是否每轮追加一条来验证。这个信号**不可靠**——`appendCompactRecord` 只在 `runCompactAgent` 返回 `err == nil` 时调用(`host_adapter.go:143-153`),而「无一可压」时它返回 `compactNothingToDo` 错误,此时记录不会写,但卡片仍会出现。更可靠的观测:气泡里每轮是否出现 `compact_context` 卡片 + `logs\ctx-*.jsonl` 的 `compact` 事件计数。

**严重度建议**:维持 P1,但**理由要换**:不是「每轮烧掉一个完整压缩子 agent 的分钟级费用」,而是「每轮改写历史前缀 + 缓存失效 + 历史逐轮衰减 + 卡片/记录噪声」;另需注意「阈值 0 也可能只是用户想关掉自动压缩」这一体验问题(UI 上没有任何「0 = 关闭」的说明,`SettingsModal.vue:1280` 的小字只描述默认行为)。

### 2.2 P2-4 判为「确认」,但报告「位置」行号错误

报告写 `位置:agent/loop.go:695`,并贴出「696 附近」的代码。实际情况:`695` 是 `if err == nil {`,断流判定在 **`agent/loop.go:704-707`**。报告贴的代码片段内容是对的(逐字对得上 704 行),只是行号标在了注释块起点之前。同类小偏差:报告 P1 片段注释写「`agent/loop.go:496 附近`」,实际 `thresholdTokens` 在 497。其余所有引用行号(共 30 余处)我逐条核对**全部准确**,这点很难得。

### 2.3 判为「确认」但表述需要收口的三处

- **P2-1(全局量)**:机制完全成立,但两个后果措辞要改。①「主对话的工具结果按 `previewMinChars` 截短」——实际是**线性插值**(`context.go:159-163`:`defaultPreviewChars - span*p`),只有压力等于 1 才落到最小值;②不是说压力被覆盖就必然错,而是**同一时刻多个对话对「预算松紧」的真实值不同,后写者赢**,主对话被别人的高压误判为紧张。另外补一条报告没写的读数点:`context_inspect.go:105` 也调 `a.ToolSchemas(...)`,于是连「上下文面板」展示的固定开销也会随别人的开关翻面。
- **P2-2(SSE)**:成立。但「每次重试都是一次上游已计费的完整补全」只对**「网关忽略 `stream:true` 直接返回整段 JSON」**这一种情况成立;「200 + `{"error":...}` 错误体」那种没产生补全、不产生费用(只是 4 次空请求)。建议按两种上游行为分别写。
- **P2-5(预取 id)**:机制精确(`parallel.go:67` 直接用 `out[tc.ID]`,主循环 `loop.go:986` 用 `tc.ID` 取;`stream.go:729-731` 只做「非空才覆盖」)。但触发前提是上游**不给 id 或同轮复用同一 id**,今天任何 OpenAI 兼容实现都不会这样;建议降 P3,保留「合成 id 兜底」的建议(它同时能修掉「空 id 写进 messages 被上游拒收」这条更常见的坏味道)。

### 2.4 无法验证:无

报告 9 条 P1/P2 全部可以由源码静态判定,没有一条必须靠运行时行为。作者在「复核请求」里给的两条运行时验证(改 `compressThreshold:0` 看压缩记录;两 agent 并发看 schema 翻面)我都用静态路径走通了,并指出了第一条的观测口径问题(见 2.1)。

## 3. 复核新增问题(报告未覆盖)

### [P2] 压缩「无收益」不熔断:一旦阈值线落在保底保留区之下,每轮都会重试压缩(N1)

- **位置**:`agent/loop.go:544-582`(尤其 546-549、563)、`agent/loop.go:455`(for 循环无轮数上限)、`compact_segments.go:88-105`、`context.go:442-444`
- **分类**:错误处理 / 性能
- **现象**:引擎每轮用 `estInput > estThreshold || estMsgs > msgBudget` 判定是否压缩,**压缩返回 `removed==0` 时不记录任何状态**,下一轮会用同一条件重新尝试。而 `thresholdTokens` 完全不扣固定开销(它按「完整窗口 × 百分比」算,而 `estInput` 含 system + 工具 schema 的 `fixedTokens`),所以当 `fixedTokens` 本身接近或超过阈值线时,`overThreshold` 恒为真而压缩永远清不掉那部分。
- **证据**:
  ```go
  // agent/loop.go:546-549,563
  estThreshold := resolveEstThreshold(thresholdTokens, TokenEstimateBias())
  overThreshold := estInput > estThreshold      // estInput = estMsgs + fixedTokens
  overBudget := estMsgs > msgBudget
  if overThreshold || overBudget {
      ...
      if removed, covered, summary := host.Compact(ctxThreshold, req.ConvId, baseURL, apiKey, &messages, compactTarget); removed > 0 {
          // 只有 removed>0 才做事;removed==0 不留任何记忆
  ```
  ```go
  // compact_segments.go:88-90 —— 待压内容全在保底保留区间时直接没有段
  keepTurns := len(turns) - compactKeepTurns   // compactKeepTurns = 2 (context.go:49)
  ```
- **为什么是问题**:两条可达路径都**不需要改设置**:①一个回合里塞了大量内容(单条超长消息 / 长工具循环早期)且可压部分全落在 `compactKeepTurns` 内时,`buildCompactSegments` 返回 0 段、`compactMessages` 也在 `context.go:442-444` 早退,压缩恒为 0,但每轮仍走一遍「开卡片 → 计算瘦身 → 关卡片(`compact_progress.go:51`/`92`)」;②用户把阈值调低到「低于固定开销」那一档(报告 P1 已提到的 1%~5% 档)时,`compactTarget = estThreshold - fixedTokens` 被 `agent/loop.go:557-559` 钳到 0,压缩**原理上不可能**把占用拉回线下,于是每轮重复。与 P1 同源,但 P1 的表述把根因放在「设置校验允许 0」,漏了「阈值线不含固定开销下限」与「失败无熔断」这两条结构性原因。
- **置信度**:高(判定条件与早退路径都在上述行内)
- **建议**:阈值线加下限(至少 `fixedTokens + ctxLimit/10`,与 `pruneThreshold` 同口径);并在 `runWith` 里记住「上一次压缩的 round 与结果」,`removed==0` 时把下一次尝试推迟到「消息估算再增长 N%」或「换模型之后」,避免原地空转。

### [P2] 无人值守宿主把 `AskLoop` 恒设为 true:循环检测在协同 agent 上等于关闭(N2)

- **位置**:`collab_run.go:282-284`、`agent/loop.go:1041-1049`
- **分类**:错误处理(跨维度:引擎契约 + 协同宿主)
- **现象**:引擎检测到疑似循环时调 `host.AskLoop(...)`,返回 false 才发 `error` 并结束本轮;协同 agent 的宿主实现**无条件返回 true**,引擎随即 `guard.reset()` 继续跑。而协同 agent 既没有轮数上限(`agent/loop.go:455` 的 `for round := 0; ; round++`),也没有墙钟预算。
- **证据**:
  ```go
  // collab_run.go:280-284
  // AskLoop 检测到疑似循环:协同 agent 没有人可以问,继续让它跑,
  // 真正的刹车是 agent_stop / 面板的销毁按钮。
  func (h *collabHost) AskLoop(ctx context.Context, req agent.StreamRequest, detail string) bool {
      return true
  }
  ```
  ```go
  // agent/loop.go:1042-1049
  if detail := guard.observe(resp.ToolCalls, roundResults); detail != "" {
      if !host.AskLoop(ctx, req, detail) {
          host.Emit(StreamEvent{Kind: "error", ... "检测到工具调用循环,已停止"})
          return
      }
      guard.reset() // 用户选择继续:重新积累,真死循环时再提醒一次
  }
  ```
- **为什么是问题**:主对话场景里「恒 true」是可接受的(用户在场,能点停止;报告 P3-5 已讨论过漏报);但协同 agent 是**设计上无人值守**的(`collab_run.go:451` 直接 `go a.collabRun(...)`),它触发循环提示后会被无条件放行并把计数清零,于是「完全重复的工具调用」也永远不会被刹车。用户能看到的只有面板上「跑了 N 分钟 / N 次工具」在涨,唯一的终结点是手动销毁。这一条不在原报告的范围内(`collab*.go` 被作者列为有意跳过),但它的成因在引擎这一侧:**`AskLoop` 的返回值被当成「刹车」而没有任何次数上限或宿主能力约定**。
- **置信度**:高(两处代码都在上面)
- **建议**:引擎侧给「疑似循环被放行」加次数上限(例如同一个 Run 内最多放行 2 次,第 3 次直接 `error`);或把契约写清:`AskLoop` 返回 true 表示「宿主承担继续跑的责任」,协同宿主改成「第一次 true 并记日志,第二次 false」,面板上给出「检测到循环,已停止」的原因。

### [P3] 预取结果的实际耗时字段从未被读取:`roundEnd.toolMs` 在预取轮次失真(N3)

- **位置**:`agent/parallel.go:77`、`agent/loop.go:986-998`
- **分类**:死代码 / 可观测性
- **现象**:预取的 goroutine 把实测耗时写进 `prefetchResult.ms`,但主循环只取 `result` 与 `err`;`execMs` 用的是「从进入主循环到读到 channel」的残余等待时间。
- **证据**:
  ```go
  // agent/parallel.go:76-78
  ch <- prefetchResult{result: res, err: err, ms: time.Since(start).Milliseconds()}
  // agent/loop.go:986-995
  if ch, ok := prefetched[tc.ID]; ok {
      pr := <-ch
      result, err = pr.result, pr.err      // pr.ms 没有任何读取点
  }
  ...
  execMs := time.Since(execStart).Milliseconds()
  roundToolMs += execMs
  ```
- **为什么是问题**:预取的正是「本来最慢的那几个 read/grep」,它们的真实耗时被丢掉了,`ctx-*.jsonl` 里 `roundEnd` 的「工具执行 vs 等确认 vs 模型」分段在预取轮次会给出「工具很快、模型很慢」的错误归因——而这套埋点正是排查「这轮为什么慢」的唯一材料(`grep pr.ms` 全仓库零命中)。
- **置信度**:高
- **建议**:`roundToolMs += pr.ms`(预取路径直接采用实测值),`execMs` 只用于「等待」口径;或把二者分开记成 `prefetchMs` / `waitMs`。

### [P3] 流中断类错误一律丢弃已累积内容:超时/超长行会让这一轮的全部产出消失,且错误是底层英文(N4)

- **位置**:`agent/stream.go:580-581`、`742-747`;`agent/loop.go:774`
- **分类**:错误处理 / 资源浪费
- **现象**:`StreamLLM` 在 `scanner.Err() != nil` 时**返回 `nil, err`**,不携带已经累积的 `fullContent` / `tcMap`;上层据此整轮作废并退避重试。触发源除了真断流,还有两个自身设定的边界:空闲超时(`resp.Body.Close()` 打断 scanner,`stream.go:589-596`)与**单行 4MB 上限**(`scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)`)。
- **证据**:
  ```go
  // agent/stream.go:580-581
  scanner := bufio.NewScanner(resp.Body)
  scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
  // agent/stream.go:742-747
  if err := scanner.Err(); err != nil {
      if idleTimedOut.Load() && ctx.Err() == nil {
          return nil, fmt.Errorf("模型响应空闲超时(%.0fs 无数据到达)", idleTimeout.Seconds())
      }
      return nil, err          // 已累积的 content / tool_calls 全部丢弃
  }
  ```
- **为什么是问题**:①空闲超时最常见的形态是「模型已经吐了 2000 字、然后网关卡住」——此时已赚到的正文被整块丢掉,重试从头再生成,用户白等(`loop.go:624-632` 只闭合段,不保留内容);②若某条 `data:` 行超过 4MB(网关把整文件 `write` 参数或内联 base64 一次吐出),四次重试全部在同一点炸掉,最终用户看到的是 `模型调用失败:bufio.Scanner: token too long` 这种无从下手的英文底层错误。这两条都在报告声称审过的「`stream.go` 边界解析」范围内,但未被提出。
- **置信度**:高(行为确定);触发频率中低
- **建议**:`scanner.Err()` 分支把已累积的 `Content`/`ToolCalls`/`Usage` 一并返回(新增 `Partial bool`),让上层决定「有产出就不重试,按截断收尾并提示」;`bufio.ErrTooLong` 单独识别成中文文案并指出「单行超限」。

### [P3] `loadSettings()` 无缓存:每轮固定 2~3 次全量读 `settings.json` + 4~6 次 DPAPI 解密(N5)

- **位置**:`settings.go:341-367`、`settings.go:316-326`、`settings.go:597-606`、`host_adapter.go:52`、`host_adapter.go:208`
- **分类**:性能
- **现象**:`loadSettings` 每次都走 `os.ReadFile(settings.json)` + `json.Unmarshal` + 两次 `decodeSecret`(命中密文时调 `dpapiDecrypt`,是系统调用)。它在引擎每轮的必经路径上被调用多次:`host.ToolSchemas` → `toolSchemasFor`(`host_adapter.go:52`,开启 schema 精简时一轮调两次)、`host.ContextOverrides`(`host_adapter.go:208`)、`host.SystemContext`(`host_adapter.go:183`,每请求一次)。所有工具 handler 里也有十余处。
- **证据**:
  ```go
  // settings.go:341-350
  func (a *App) loadSettings() Settings {
      cfg := defaultSettings()
      dir, err := settingsDir()
      if err == nil {
          cfg = loadSettingsFromDir(dir, cfg)   // os.ReadFile + json.Unmarshal
      }
      cfg.APIKey = decodeSecret(cfg.APIKey)     // dpapiDecrypt(系统调用)
      cfg.SearchAPIKey = decodeSecret(cfg.SearchAPIKey)
  ```
- **为什么是问题**:它是「每轮固定开销」里除了工具描述(`promptText` 的 ~20 次读文件,P2-8)之外的第二块:一次长工具循环 50 轮就是 100~150 次文件读 + 200~300 次 DPAPI 解密,全部在主循环 goroutine 上同步执行。功能正确(读到最新设置),但与 P2-8 是同一个模式:**把「用户手动改设置」的低频事件按「每个工具、每一轮」的频率重放**。
- **置信度**:高(调用点与实现都在上面;DPAPI 成本未实测)
- **建议**:在 `App` 上缓存解析结果,以 `settings.json` 的 mtime(或 `SaveConfig` 主动失效)为失效条件;`ContextOverrides` 与 `ToolSchemas` 合并成一次「本轮设置快照」传给引擎,别让引擎每轮问三次。

## 4. 一句话总结

**这份报告的可信度很高**:9 条 P1/P2 我全部回源码走通,机制层面**没有一条误判**,30 余处行号只有一处真错(`P2-4` 写成 `loop.go:695`,实际 704)与两处「附近」标注偏移,是一份可以直接进入最终报告的工作底稿。

需要处理的是三件事:①**P1 的后果段必须重写**——「每一轮跑一次完整压缩子 agent、分钟级、真金白银」与代码不符(`compact_oneshot.go:99-117` 的主路径是 0 模型调用的确定性瘦身,子 agent 才是降级),P1 要按「反复改写历史前缀 + 缓存每轮失效 + 历史逐轮衰减 + 每轮一张卡片」重新立论,同时把根因从「设置校验允许 0」扩到「阈值线不含固定开销下限 + 压缩无熔断」(见新增 N1);②**P2-5(预取 id)建议降 P3**,需要上游不合规才触发,**P2-7(记忆读取静默)可降 P3**,触发面只有「文件存在但读失败」;③其余 6 条 P2 与全部抽检 P3 可原样写入最终报告,其中 P2-1 的两处后果措辞(线性插值、补 `context_inspect.go:105` 读数点)按 2.3 节收口。
