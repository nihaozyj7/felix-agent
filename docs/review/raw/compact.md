# 代码审查报告 — 上下文压缩子系统

> 审查范围:`compact/`(agent.go、estimate.go、sandbox.go、tools.go);根包 compact_api.go、compact_digest.go、compact_oneshot.go、compact_llm.go、compact_segments.go、compact_chapter.go、compact_run.go、compact_record.go、compact_progress.go、compaction_merge.go、context_inspect.go、agent/microcompact.go、agent/overflow.go、agent/context_pressure.go;前端 CompactProgress.vue、CompactLog.vue、App.vue(compactRuns / compact:progress);连带读了 host_adapter.go 的 Compact、context.go 的 compactMessages、agent/loop.go 的压缩触发点
> 审查者:compact-reviewer(协同 agent)
> 审查时间:2026-12-12

## 0. 范围与方法

读取情况:

| 文件 | 是否读完 | 备注 |
| --- | --- | --- |
| `compact/agent.go` | 读完(451 行) | 子 agent 循环全文 |
| `compact/sandbox.go` | 读完(全部) | 四区解析 + 防穿越 |
| `compact/tools.go` | 读完(520 行) | ls/read/grep/write/edit + Coverage |
| `compact/estimate.go` | 读完(全部) | |
| `compact_api.go` | 读完 | 手动压缩入口 |
| `compact_run.go` | 读完 | 编排 + applyCompactSummary |
| `compact_oneshot.go` / `compact_digest.go` / `compact_llm.go` | 读完 | |
| `compact_segments.go` / `compact_chapter.go` | 读完 | 切段 + 产物校验/渲染 |
| `compact_record.go` / `compact_progress.go` | 读完 | 记录 + 事件/会话 |
| `compaction_merge.go` | 读完 | 旧摘要拼接路径(仅 overflow/降级路径在用) |
| `context_inspect.go` | 读完 | |
| `agent/microcompact.go` / `agent/overflow.go` / `agent/context_pressure.go` | 读完 | |
| `host_adapter.go`(Compact/ContextOverrides) | 读完 60-230 | 自动压缩入口 |
| `context.go`(compactMessages/collectToolCachePaths/modelCtxLimit/resolveCompactionModel) | 读完 300-685 | |
| `agent/loop.go`(触发点 340-640、700-800;resolveEstThreshold/computeMsgBudget) | 读完相关段 | |
| `agent/context.go`(SummaryBlock/EnsureSummaryAck/MergeAdjacentUsers/EstimateMessagesTokens) | 读完 1-140、340-506 | |
| `agent/stream.go`(thinkingStrengthRules/ThinkingParamFor) | 读完 1-140、380-470 | |
| `frontend/src/components/CompactProgress.vue`、`CompactLog.vue` | 读完 | |
| `frontend/src/App.vue`(compactRuns 120-170、compact:progress 493-540、卡片事件 1076-1131、context_compacted 1315-1330、compressContext 1394-1492) | 读完相关段 | |
| `frontend/src/components/ContextPanel.vue`(压缩相关 180-360) | 读完相关段 | |
| `frontend/src/composables/useConversations.ts`(toHistory/toWailsMsg/resumeHistory) | 读完 150-300 | 校验 coveredCount 口径用 |

有意跳过:`compactlab_test.go`(24KB 对照实验脚本,与运行时逻辑无关)、`scripts/e2e-compact-*.mjs`(端到端脚本本身不是被测代码)、`agent/ctxlog_hooks.go`(埋点)、`agent/parallel.go` 细节。

方法:全文阅读 + 数据流追踪(引擎触发 → Compact → oneshot/digest/subagent → 校验 → applyCompactSummary → 回滚 → 记录/事件)+ 逐条对照 AGENTS.md「`compact/`」与「压缩过程可见性」两段既定契约 + 前端消费端交叉验证(事件字段与状态回写)。未执行 `wails build`、未跑 `go test ./...`。

## 1. 结论摘要

整体设计是清醒的:多层降级、内容哈希段 ID、读完即占位、摘要可回查、压后变大回滚,这些都踩在正确的方向上。但**两条「保证质量」的核心闸门实际上没有接线**:①产物校验只查「ID 是否列全」,从不查「段是否真被读过」(`Coverage`/`ReadFiles` 只当进度分母用),模型第一轮直接写 `out/chapter.json` 就能通过;②单次摘要那条 2 分钟超时被当成「用户取消」处理,于是既不降级到子 agent,界面上还报「已取消压缩」——一次真正的压缩根本没发生。第三个问题是切段策略在「已有旧摘要 + 单回合长循环」下退化成「只重写摘要块」:主循环以为压成功了,实际上下文一点没降,而且每轮都把历史纪要截到 4000 字——这是最可能被用户感知成「压完就忘事」的一条。另外「停滞检测关闭 + 校验依赖磁盘产物」在某些路径下会让子 agent 无限请求,唯一刹车是用户手动取消。

## 2. 问题清单

### [P1] 单次摘要 2 分钟超时被当成「用户取消」:既不降级到子 agent,界面还谎报「已取消压缩」

- **位置**:`compact_oneshot.go:94`、`compact_run.go:64-70`、`host_adapter.go:159-162`、`compact_api.go:100-105`
- **分类**:错误处理
- **现象**:`runCompactOneShot` 给单次摘要调用套了 `context.WithTimeout(ctx, 2*time.Minute)`;超时后返回的错误经 `http.Client.Do` 包装成 `*url.Error`,其 `errors.Is(err, context.DeadlineExceeded)` 为真。`runCompactAgent` 把「Canceled 或 DeadlineExceeded」一律视为「不该降级」直接返回,`Compact` / `CompressContext` 再把同一个 `DeadlineExceeded` 判成「用户取消」。
- **证据**:
  ```go
  // compact_oneshot.go:94
  callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
  defer cancel()
  resp, err := llm.Chat(callCtx, system, nil, nil, 0)
  if err != nil { ... return "", nil, "", err }

  // compact_run.go:62-70
  // 主路径:短历史一次调用直接出自由纪要(关思考)。原文塞不进窗口、或模型失败时
  // 才落到下面的子 agent(它拆段落盘、多次读取,绕过窗口限制)。取消不降级。
  if summary, segs, mode, err := a.runCompactOneShot(ctx, opt); err == nil {
      return withArchiveIndex(opt.ConvId, summary, segs), segs, mode, nil
  } else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
      return "", nil, "", err          // ← 超时也走这里:子 agent 降级被跳过

  // host_adapter.go:159-162
  } else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
      canceled = "已取消压缩"           // ← 用户没点过任何按钮
      return 0, 0, ""
  ```
- **为什么是问题**:上游慢一次(网关排队/长上下文)就让整次压缩变成空操作且**不降级**,而子 agent 路径存在的意义正是「oneshot 不可用时兜住」。用户看到的是气泡卡片写着「已取消压缩」,状态栏写「压缩已取消」,手动压缩面板还会收到 `canceled=true` 的终态 —— 三种说法都指向「你自己取消的」,实际根因是超时。同一对话随后每轮都会再次超阈值,于是反复走同一条超时路径。
- **置信度**:高(三条链路的代码都读到了;`errors.Is` 对 `*url.Error` 的解包是标准库行为)。
- **建议**:把「调用方主动取消」与「本函数自己的短超时」区分开:超时返回一个可识别的包装错误(如 `fmt.Errorf("单次摘要超时: %w", err)` 且用独立 sentinel,不包 `context.DeadlineExceeded`),`runCompactAgent` 只在 `ctx.Err() != nil` 时才判断为取消;`Compact`/`CompressContext` 同理改用 `ctx.Err() != nil` 判取消,其余一律走错误/降级文案。

### [P1] 产物校验不检查「段是否真被读过」:`Coverage` / `ReadFiles` 只是进度分母,模型可不读任何原文直接产出

- **位置**:`compact/tools.go:39-46`、`compact/agent.go:91-92`、`compact_run.go:127-140`、`compact_chapter.go:62-76`
- **分类**:数据一致性(契约未落地)
- **现象**:`Coverage` 的注释说「它是产物校验的依据」,`Config.ReadFiles` 的注释说「用于停滞判定与覆盖校验」;但真正传给 `Validate` 的只有 `validateCompactChapter`,它检查的是产物 `segments` 数组里**有没有列出全部段 ID**,以及可选 `verbatim` 是否逐字出现。`Coverage.Missing` 在生产代码里零调用(只有 `compact/sandbox_test.go:160` 用过),`res.Reads`/`res.Coverage` 返回后也无人使用。
- **证据**:
  ```go
  // compact/tools.go:39-43
  // Coverage 记录「哪些输入段的原文被读到过结尾」。
  //
  // 它是产物校验的依据:区间内有回合从未被读到结尾,就说明子 agent 跳着看完了
  // 整段历史、只凭首尾编摘要——那正是这套机制要避免的老毛病。

  // compact_run.go:138-140
  Validate: func(raw string) error {
      return validateCompactChapter(raw, segs, archiveDir)   // 只传 segs / archive,没有 cov
  },

  // compact_chapter.go:62-72
  // ① 覆盖:每个输入段都必须出现在 segments 里
  have := make(map[string]bool, len(ch.Segments))
  for _, id := range ch.Segments { have[strings.TrimSpace(id)] = true }
  var missing []string
  for _, s := range segs {
      if !have[s.ID] { missing = append(missing, s.ID+"("+s.Rel()+")") }
  }
  ```
- **为什么是问题**:一条最省力的路径完全合法且能一次通过:第 1 轮直接 `write out/chapter.json`,内容 `{"segments":["全部 ID"],"goal":"未确认","state":["未确认"]}`(verbatim 可省略)→ `isChapterWrite` 命中 → `tryFinish` → 校验通过 → `done`。压缩完成,摘要里除了一句「未确认」什么都没有,而原消息已被删掉。整条链路上没有任何一处能发现「它一个段都没读」。这正是 `compact/tools.go:41-42` 与 `compact_chapter.go:5-7` 自己写下的那个失败模式(「区间内有回合从未被读到结尾,就说明子 agent 跳着看完了整段历史、只凭首尾编摘要——那正是这套机制要避免的老毛病」),而 AGENTS.md 把「段全覆盖」列为产物校验必备的一件。现在这条防线只能靠提示词自律(`prompts/default.md` 的 `[compact]` 段「直接按清单逐段 read」)。附带影响:进度条 `done/total` 也因此可以一路 0/12 就结束。
- **置信度**:高(生产代码里对 `Coverage` 的引用只有 `Mark` 与 `Snapshot` 用于进度;`Missing` 除测试外无调用点)。
- **建议**:在 `Config.Validate` 的宿主实现里补一道 `cov.Missing(segmentRels(segs))`:非空就返回「这些段还没读到结尾:<清单>」让子 agent 继续。若要给「例外」留口(例如超大段),可允许 `chapter.segments` 里对某段标注 `未读` 并计入产物(而不是让它静默通过)。

### [P1] 停滞检测关闭 + 校验依赖磁盘产物:校验一旦不可能通过,子 agent 会一直请求下去

- **位置**:`compact_run.go:141-143`、`compact/agent.go:196-222`(无工具调用分支)、`compact_chapter.go:87-94`、`compact/tools.go:304`(read 带行号前缀)
- **分类**:资源泄漏 / 死循环
- **现象**:`StallRounds: -1` 关掉了停滞判定(`stallOff`),`Run` 的退出条件只剩「产物校验通过」和「ctx 取消」。校验失败时两条失败分支都只是回填错误并继续:有工具调用时把错误并进 `write` 的 tool 结果,无工具调用时追加一条「还没有合格的产物」的 user 消息然后 `continue`。
- **证据**:
  ```go
  // compact/agent.go:206-221(无工具调用分支)
  emitLog(cfg, "产物不合格,已催促继续:"+shortText(cerr.Error(), 160))
  msgs = append(msgs, map[string]any{"role": "user",
      "content": "还没有合格的 " + AreaOut + "/" + chapterFileName + "(" + cerr.Error() +
          ")。请继续:先把还没读完的段读完并写 notes/,然后按要求的 JSON 结构写出产物文件。"})
  stall++
  if !stallOff && stall >= stallLimit { ... return res, ErrStalled }   // stallOff → 永不触发
  continue
  ```
- **为什么是问题**:有两条**可复现**的「校验永远不可能通过」路径,都不是模型不听话:①`validateCompactChapter` 每次校验都重新 `os.ReadFile(archive/<ID>.md)`,而 `clearCompactDir`(对话被删除时由 `workspace.go:309` 调用)会把整个 `compact/<convId>/` 删掉 —— 压缩进行中用户删掉这个对话,此后每次校验都返回「回查段失败:no such file」,循环请求模型直到用户去点「停止压缩」;②`read` 返回的每行带 `   12: ` 行号前缀(`compact/tools.go:304` 的 `fmt.Sprintf("%5d: %s\n", ...)`),而 verbatim 回查是拿**不带前缀**的段原文做 `strings.Contains`。模型「照抄自己看到的那一行」= 必然失败,提示词里也没有任何一句提示行号前缀不属于原文,弱模型可能反复用同一句 quote 重试。
- **置信度**:中高(两条路径的机制都能从代码直接确认;是否必然用户可见取决于模型反应,因此不判 P0)。
- **建议**:不要加上限(用户明确要求)。可做非上限的收口:①校验连续失败且失败原因**完全相同**时,把该原因作为终态返回(「产物校验无法通过:<原因>」),让上层降级,而不是无限重试;②校验失败文案里点明「read 输出左侧的行号不是原文」;③归档目录被删/不可写是宿主环境问题,`validateCompactChapter` 遇到 `os.ReadFile` 失败应返回一个不可重试的 sentinel,直接结束本次压缩。

### [P1] 已有旧摘要 + 单回合长循环:切段退化成「只重写摘要块」,每轮压一次、上下文不降、摘要被反复截断到 4000 字

- **位置**:`compact_segments.go:97-110`、`compact_digest.go:76-79`、`agent/loop.go:549-581`
- **分类**:数据一致性 / 性能
- **现象**:「单回合长循环」的兜底切段被 `len(segs) == 0` 这个条件门死。只要 `msgs[0]` 是旧摘要块(`prior-summary` 段已占一个 seg),当前那个巨大的回合就**永远不会**被切段;`keepTurns` 又因为「只有一个回合」算出 0,于是 `segs` 只含 `prior-summary(0..1)`、`keepFrom = 2`。写回时只删掉旧摘要块 + 固定确认(2 条),`coveredFront = 0`,那个超阈值的大回合原封不动。
- **证据**:
  ```go
  // compact_segments.go:97-110
  keepFrom := len(msgs)
  if keepTurns < len(turns) { keepFrom = offsets[keepTurns] }
  // 单回合长循环:把当前回合的前半段切出来(尾部 compactIntraTurnKeepMsgs 条保留原文)
  if len(segs) == 0 && len(turns) > 0 {        // ← 有旧摘要块时 segs 非空,整段被跳过
      cur := turns[len(turns)-1]
      if len(cur) > compactIntraTurnKeepMsgs+1 { ... }
  }
  ```
- **为什么是问题**:推演一遍「已压缩过一次的长任务对话」:round N 触发压缩 → 段只有 `prior-summary` → 摘要模型把旧摘要重新写一遍 → `removed=2`(摘要块 + 确认)、`covered=0`。主循环只判 `removed > 0`(`agent/loop.go:563`),于是认为「压缩成功」并继续;`estMsgs` 几乎没变 → round N+1 再次超阈值 → 再压一次。因为旧摘要此时 ≤4000 字,后续每轮都命中「确定性瘦身直接当 checkpoint」的 0 调用路径,代价从「贵」变成「隐蔽」:每轮都把摘要块重写一遍(整段历史 cache 前缀每轮失效),并且 `digestMessage` 对旧摘要用的是 `truncMiddle(content, 4000)` —— **每轮把历史纪要截到首 3000 + 尾 1000 字**,几轮之后早期历史只剩一个开头和一个结尾。
- **置信度**:中高(切段与判定的代码路径确定;`removed>0` 即视为成功也是确定的。需复核的是「单回合超阈值」在真实对话里的出现频率 —— 长工具循环正是本项目的主场景)。
- **建议**:①把兜底切段的门槛从 `len(segs) == 0` 改成「除了 prior-summary 之外没有任何 turn 段」(`len(turns) <= compactKeepTurns`),让「旧摘要 + 单回合」也能切当前回合;②主循环判定改成 `covered > 0 || 摘要文本变化 || 估算真的下降`,避免「只换了一段摘要」被当成压缩成功;③瘦身路径对旧摘要块不要用 `digestUserMaxRunes` 截断(见 P2「跨两轮压缩的两处信息丢失」)。

### [P2] 回滚是「浅回滚」:`MergeAdjacentUsers` 已就地改写共享消息,回滚不会撤销

- **位置**:`compact_run.go:209-231`
- **分类**:数据一致性
- **现象**:`out` 里的消息对象是 `*messages` 里同一批 map 指针;`agent.MergeAdjacentUsers` 合并相邻 user 时是**原地写** `last["content"] = lc + "\n\n" + cc`。这一步发生在「压后变大则回滚」的判断之前。回滚只把 `*messages = orig`(切片换回原的),被合并过的那条消息的 `content` 已经是「A + B」。
- **证据**:
  ```go
  // compact_run.go:209-231
  out := make([]map[string]any, 0, len(kept)+2)
  out = append(out, agent.SummaryBlock(text))
  for _, m := range kept { ...; out = append(out, m) }     // ← 与 orig 共享同一批 map
  next := agent.EnsureSummaryAck(agent.MergeAdjacentUsers(out))   // ← 原地合并相邻 user
  if after := agent.EstimateMessagesTokens(next); after > before {
      *messages = orig        // 只换回切片;被合并的消息 content 已改
      res.AfterTokens = before
      res.Inflated = true
      return 0, 0, res
  }
  ```
  复现数值:`msgs = [u1,a1,u2,a2,u3,u4,a4]`(u3/u4 由引导注入或协同信箱前置产生,允许相邻 user)→ `turns = [u1,a1],[u2,a2],[u3],[u4,a4]`,`keepTurns=1` → 段覆盖 0..3,`kept = [u3,u4,a4]`;`MergeAdjacentUsers` 把 `u3.content` 改成 `"u3\n\nu4"`;若此时触发回滚,`messages` 里 u3 与 u4 都还在,模型看到的是 u4 的内容出现两次。
- **为什么是问题**:回滚的语义是「历史保持原样」(`compact_run_test`/`compact_segments_test.go:246` 的断言只覆盖 `msgs[0]`,覆盖不到 kept 区)。一旦在保留区发生相邻 user 合并,回滚后历史被静默复制一份,而且下一轮压缩会把这份重复当原文再压一次。
- **置信度**:中高(机制确定;触发需要「保留区有相邻 user」+「摘要反而更长」同时成立)。
- **建议**:回滚判定提前到任何就地改写之前:先用 `EstimateMessagesTokens` 估一遍「新增摘要块 + kept(按 EnsureSummaryAck/Merge 的增量估算)」,超了就根本不构造 `out`;或让 `MergeAdjacentUsers` 返回新 map(`{...last, content: ...}`)而不是原地改。

### [P2] 「一条也没删掉」时压缩记录写成 `afterTokens=0`,面板显示「省 100%」

- **位置**:`compact_run.go:196-199`、`compact_api.go:113-119`、`host_adapter.go:141-149`、`frontend/src/components/ContextPanel.vue:216-219`
- **分类**:数据一致性
- **现象**:`applyCompactSummary` 在 `len(removedMsgs)==0` 时提前返回,此时 `res.BeforeTokens` 已赋值、`res.AfterTokens` 仍是零值。调用方**先**写记录、**后**判 `removed==0`,于是记录里 `beforeTokens=12000, afterTokens=0`。前端 `savedPct` 只在 `afterTokens >= beforeTokens` 时返回 0%,`0 < before` 会算出 `100%`。
- **证据**:
  ```go
  // compact_run.go:196-199
  if len(removedMsgs) == 0 {
      return 0, 0, res        // BeforeTokens 有值,AfterTokens = 0
  }

  // compact_api.go:111-119
  removed, covered, applied := applyCompactSummary(ctx, &msgs, segs, summary)
  appendCompactRecord(convId, CompactRecord{ ... AfterTokens: applied.AfterTokens ... })
  if removed == 0 { ... return ContextCompressResult{}, err }   // ← 记录已经落盘了

  // ContextPanel.vue:216-219
  const savedPct = (r) => {
    if (!r.beforeTokens || r.afterTokens >= r.beforeTokens) return '0%';
    return `${Math.round((1 - r.afterTokens / r.beforeTokens) * 100)}%`;
  };
  ```
- **为什么是问题**:「最近压缩」这块正是用户拿来判断「压缩有没有用」的地方。一次什么都没压成的运行会显示成「前 12k → 后 0 · 省 100%」,把「没效果」显示成「效果最好」,直接误导用户对压缩收益的判断。
- **置信度**:高(两侧代码都确认)。
- **建议**:`applyCompactSummary` 在 `removedMsgs==0` 分支里把 `res.AfterTokens = before`(与回滚分支一致);或在 `appendCompactRecord` 前判断 `applied.AfterTokens <= 0` 时按 `BeforeTokens` 写入;前端再加一条 `afterTokens <= 0` 视为无效记录。

### [P2] 并发互斥只覆盖「手动压缩之间」:自动压缩与手动压缩可在同一对话同时跑

- **位置**:`compact_progress.go:164-177`、`compact_api.go:73-75`、`host_adapter.go:128-140`
- **分类**:并发安全
- **现象**:`beginCompactSession` 用 `compactMu` + `compactRuns[convId]` 互斥,但它只在 `CompressContext`(手动)里被调用。引擎侧自动压缩走 `App.Compact`,完全不看 `compactRuns`,于是「主对话正在跑长任务(会自动压缩)+ 用户在上下文面板点『保留质量』」可以并行进入两套沙箱。前端也没有挡:`compressBusy` 只看 `compactRun`,不看 `streamingConvIds`。
- **证据**:
  ```go
  // compact_progress.go:164-171
  func (a *App) beginCompactSession(convId string, cancel context.CancelFunc) (int64, bool) {
      a.compactMu.Lock()
      defer a.compactMu.Unlock()
      if _, busy := a.compactRuns[convId]; busy { return 0, false }
      ...
  // host_adapter.go:128(自动路径:没有 beginCompactSession)
  if agent.CompactReason(ctx) != "overflow" {
      cfg := a.loadSettings()
      opt := compactRunOptions{ ... }
  ```
- **为什么是问题**:两条运行共享同一个 `%AppData%\Felix\compact\<convId>\` 目录,后果是具体的:①`writeCompactArchive` 对 `segments.json` 是无锁的整份覆盖写,两次运行互相把对方的段清单冲掉;②先结束的那次 `pruneCompactNotes(root, segs)` 会删掉**只被另一次运行引用**的 notes(它只保留自己 segs 里的 ID),后者若依赖笔记复用就会读不到;③`log.jsonl` 两条记录交错,面板「最近压缩」出现两条同时刻记录;④用户判不出哪张卡片的进度是哪次运行的。
- **置信度**:高(互斥只在手动路径是代码事实);后果的严重度中(不损坏对话历史,只损坏压缩中间产物与记录)。
- **建议**:把 `beginCompactSession/endCompactSession` 提成「每对话一把压缩锁」,自动路径也先尝试加锁(拿不到就跳过本轮压缩,下一轮再来,反正阈值还在);或在归档/笔记/记录层加一把按 convId 的 `sync.Mutex`。

### [P2] 跨两轮压缩的两处信息丢失:「工具结果缓存路径」在第二次压缩后消失,用户原话被瘦身截断

- **位置**:`context.go:547-575`(collectToolCachePaths)、`compact_run.go:200-207`、`compact_digest.go:38`、`compact_digest.go:76-79`
- **分类**:数据一致性
- **现象**:①`collectToolCachePaths` 只认消息正文里的 `[结果已保存] ` 前缀,而索引写回摘要时是 `- <路径>` 形式(`context.go:568`)。第二次压缩时旧摘要块作为 `prior-summary` 段被整体移除,里面的 `- <路径>` 行不匹配前缀 → 不会重新收集 → 新的摘要块不再带这些路径。②`preserveUserVerbatim` 明确跳过摘要块(`agent.IsSummaryBlock`),所以「用户原话逐字保留」只在**一轮**压缩内成立;第二轮里旧摘要被 `digestMessage` 用 `truncMiddle(content, 4000)` 保首尾,中段的原话直接丢,而且不会被补回。
- **证据**:
  ```go
  // context.go:547-549 / 568
  func collectToolCachePaths(msgs []map[string]any) []string {
      const prefix = "[结果已保存] "
      ...
          out = append(out, "- "+path)        // 写回是这个形状,下次收不回来

  // compact_digest.go:76-79(旧摘要也是 user 角色,走同一分支)
  case "user":
      if agent.IsSummaryBlock(m) {
          return "### 旧摘要(需要吸收并改写)\n" + truncMiddle(content, digestUserMaxRunes) + "\n\n"
  ```
- **为什么是问题**:AGENTS.md 把「保留工具结果缓存路径」与「用户原话逐字并入摘要」列为写回必做三件事中的两件,而这两件都只保一代:多轮压缩后,压缩从「有损可回查」退回「有损且不可回查」——摘要里既没有 toolcache 路径,原始用户约束也可能被 4000 字截断吞掉。用户「压完就忘事」的抱怨会随压缩次数单调恶化。
- **置信度**:中高(截断与跳过都确定;实际损失量取决于摘要长度,第一次压缩后老摘要通常还没过 4000 字)。
- **建议**:①`collectToolCachePaths` 同时识别 `- ` 开头的绝对路径行(或在摘要尾部用与收集器一致的格式写),让索引能代际传递;②`preserveUserVerbatim` 允许从被移除的旧摘要块里把既有 `[被压缩区间的用户原话 · 逐字保留]` 块原样搬进新摘要(它是宿主生成的确定性文本,不是模型改写);③瘦身路径对旧摘要块不要按 4000 字保首尾,至少保留原话块。

### [P2] 上下文面板的「占用 / 触发线」与引擎判定不同口径,面板说「没到线」时引擎已经在压了

- **位置**:`context_inspect.go`(InspectContext:TotalTokens/TriggerTokens)、`frontend/src/components/ContextPanel.vue:221-232`、对照 `agent/loop.go:544-548` 与 `agent/token_bias.go`(resolveEstThreshold)
- **分类**:文档不符 / 数据一致性
- **现象**:面板 `TotalTokens` 是纯估算(字符加权),`TriggerTokens = limit × thresholdPct / 100` 是真实口径;前端 `overThreshold` 直接拿两者比较并注释「与引擎的判定同口径」。引擎真正的判定是 `estInput > resolveEstThreshold(thresholdTokens, bias)`,即估算值对 `阈值线 / bias`(实测 bias p50 ≈ 1.5~1.8)。状态栏另有一套:它用 `usage.lastInputTokens`(真实 prompt_tokens)对 `limit`,刻度落在 `compressThreshold%`。
- **证据**:
  ```ts
  // ContextPanel.vue:221-232
  const usedPct = computed(() => { ... (v.totalTokens / v.limit) ... });
  /** 已到压缩触发线(与引擎的判定同口径) */
  const overThreshold = computed(() => {
    const v = inspect.value;
    return !!v && v.triggerTokens > 0 && v.totalTokens >= v.triggerTokens;
  });
  ```
  ```go
  // agent/loop.go:101-106
  func resolveEstThreshold(thresholdTokens int, bias float64) int {
      if bias > 1 { return int(float64(thresholdTokens) / bias) }
      return thresholdTokens
  }
  ```
- **为什么是问题**:同一时刻三个界面给出三个说法。典型数值:窗口 1M、阈值 80% → 面板 `TriggerTokens=800k`;估算 500k(真实约 800k)时引擎**已经**触发压缩,而面板算 `50% < 80%` 认为没到线,状态栏算 `80% = 80%` 到线。用户从面板得到的结论是「还能再装一倍」,于是继续塞大文件,下一轮被上游 400。
- **置信度**:中(引擎与面板口径的分歧是确定事实;「用户看到哪个更强」需要复核面板与状态栏同屏时的实际显示)。
- **建议**:面板的 `TriggerTokens` 也按 `TokenEstimateBias()` 折算(把 bias 一起返回给前端,或后端直接给出「估算口径的触发线」),并把这句错误的注释改掉;或干脆在面板里显示两行(「估算」与「按上一轮真实输入折算」),不要混比。

### [P2] 「读完即占位」只覆盖 `read`;`grep` / `ls` 的大结果既不被占位也不算进展

- **位置**:`compact/agent.go:246-251`、`compact/agent.go:168-180`、`compact/tools.go:330-390`(grep 上限)
- **分类**:性能 / 契约不符
- **现象**:占位只在 `tc.Name == "read" && CountRunes(out) > placeholderMinRunes` 时登记;`grep`(最多 200 行 × 300 字 ≈ 6 万字符)与 `ls`(最多 500 条)的结果既不占位,也把 `progress` 留在 false。AGENTS.md 的表述是「读完即占位」覆盖「读工具」。
- **证据**:
  ```go
  // compact/agent.go:246-251
  idx := len(msgs) - 1
  // read 把某段读到了结尾 → 该结果下一轮占位化(读完即占位)
  if tc.Name == "read" && CountRunes(out) > placeholderMinRunes {
      pendingPlaceholder = append(pendingPlaceholder, idx)
      progress = true
  }
  ```
- **为什么是问题**:一个「先 grep 全库再读命中」的子 agent,会把十几条 6 万字符的 grep 结果全留在上下文里,只能靠 ②阈值兜底清理;而阈值兜底又依赖 `ThresholdPct > 0`(见下一条),且清理时还会跳过所有 `[` 开头的结果。占位机制声称的「子 agent 常驻占用与历史总长无关」因此只在「老实逐段 read」的行为下成立。
- **置信度**:高(代码事实);造成的后果是窗口压力,不是错误结论。
- **建议**:把占位规则按工具类型扩展:`grep` 结果只留命中行数与「按 pattern 重跑」提示(命中内容本身可由 `read` 精确取回);`ls` 结果保留条数即可。同时把「产出了有效的 grep/ls」算作进展(在停滞检测恢复时会用得上)。

### [P2] `read` 单页没有「单行」上限:一行几十万字符的段会一次灌满窗口

- **位置**:`compact/tools.go:299-315`
- **分类**:输入校验 / 性能
- **现象**:分页按「累加 `len(row)` 是否超 `readPageChars`(32000)」截断,但条件带 `&& i > start`,第一行永远整行进输出。若某个段的首行是压缩过的 JSON / minified 内容(工具结果原样落盘,`renderCompactSegment` 不截断),一行可以是几十万字符。
- **证据**:
  ```go
  for i := start; i <= end; i++ {
      row := fmt.Sprintf("%5d: %s\n", i, lines[i-1])
      if used+len([]rune(row)) > readPageChars && i > start {
          break
      }
      b.WriteString(row)
      used += len([]rune(row))
      last = i
  }
  ```
- **为什么是问题**:一次 `read` 就能把子 agent 的窗口顶到超限 → 上游 400 → 子 agent 路径整体失败(且按 P1 第一条之外的路径降级到 `compactMessages`,等于放弃了分段压缩)。触发条件很现实:本项目自己的工具结果就常含长单行 JSON。
- **置信度**:中高(机制确定;需要「段内出现超长单行」这一条件)。
- **建议**:对单行再套一层字符上限(超长行按 `truncRunes` 截断并标注「该行原文 <N> 字符,已截断」),或对整页总字符设硬上限而不仅是逐行累加。

### [P2] 压缩阈值设为 0(设置滑杆最左端)会把语义变成「每轮都压缩」,同时让子 agent 失去窗口兜底

- **位置**:`frontend/src/components/SettingsModal.vue:1283-1286`、`agent/loop.go:496-563`、`compact/agent.go:143-145`、`compact_run.go:134-137`
- **分类**:输入校验
- **现象**:设置项是 `type="range" min="0" max="100"`,保存校验只在 `<0 || >100` 时回落 70(`settings.go:271-273`),所以 0 是合法值。`thresholdPct=0` → `thresholdTokens=0` → `estThreshold=resolveEstThreshold(0,bias)=0` → `overThreshold = estMsgs+fixed > 0` 恒为真 → **每一轮都触发摘要压缩**;同时 `compactTarget` 被夹到 0,`host.Compact(..., ctxLimit=0)` 让 `compactMessages` 回落到 `DefaultContextTokens`(131072)再取 60%,于是每轮都会「压到约 78k 以下」。子 agent 侧 `threshold = CtxLimit × 0 / 100 = 0` → 阈值兜底清理整段跳过。
- **证据**:
  ```go
  // compact/agent.go:142-145
  threshold := 0
  if cfg.CtxLimit > 0 && cfg.ThresholdPct > 0 {
      threshold = int(float64(cfg.CtxLimit) * cfg.ThresholdPct / 100)
  }
  ...
  if threshold > 0 { /* ② 阈值兜底:整个块被跳过 */ }
  ```
- **为什么是问题**:「0%」在用户心里最可能是「关闭自动压缩」,实际效果是「最激进地压缩」:每轮改写历史前缀(每次都吃一次 cache miss)+ 历史被迅速啃到只剩两个回合。这既是成本事故也是数据事故,而且用户完全无从预期。
- **置信度**:高(触发链路完全由代码确定;是否真有人把滑杆拖到 0 无法确认)。
- **建议**:明确 0 的语义(要么禁用该值,滑杆 `min` 提到 20~30;要么把 0 解释为「关闭自动压缩」并在 `loop.go` 里 `thresholdPct<=0` 时跳过阈值判定);子 agent 的兜底阈值不要跟这个用户设置绑死,至少给一个下限(如 50%)。

### [P2] 手动压缩 RPC 没有 defer/recover 收口:一次 panic 会让该对话永久「已有压缩在进行中」

- **位置**:`compact_api.go:70-99`、`compact_progress.go:164-177`
- **分类**:资源泄漏
- **现象**:`beginCompactSession` 之后,`endCompactSession` 只在三个正常返回分支里被调用,没有 `defer`。而 `openpath`/`json`/`regexp` 之外,压缩链路上有大量「模型给的字符串」参与处理(`json.Unmarshal`、`filepath`、`slices` 下标等)。`panic_guard.go` 存在,但它的 recover 边界不在这个函数里。
- **证据**:
  ```go
  // compact_api.go:71-75
  ctx, cancel := context.WithCancel(parent)
  defer cancel()                                   // ← 只取消了 ctx
  if _, ok := a.beginCompactSession(convId, cancel); !ok {
      return ContextCompressResult{}, errors.New("该对话已有压缩在进行中,请等它完成或先取消")
  }
  // 之后每个 return 前都手写 endCompactSession(...),没有 defer
  ```
- **为什么是问题**:panic 后 `compactRuns[convId]` 永久占位 → 该对话的手动压缩永久报「已有压缩在进行中」,状态栏浮层永远停在「压缩中」,只能重启应用。同时 `compactSession.logs` 400 行也一直挂在内存里。
- **置信度**:中(panic 是否真会发生取决于未知输入,但「无 defer 收口」本身是确定的资源管理缺陷)。
- **建议**:`defer` 一个幂等的收口(用 `sync.Once` 或先删表再判):`defer func(){ if !ended { a.endCompactSession(...) } }()`,并在 `recover` 里把 panic 文案作为 `Error` 推出。

### [P3] `CompactStatus` 是死接口,而注释与前端注释都说它负责「面板重开补历史」

- **位置**:`compact_progress.go:253-262`、`frontend/src/App.vue:498-499`、`frontend/wailsjs/go/main/App.d.ts:45`
- **分类**:死代码 / 文档不符
- **现象**:后端实现了 `CompactStatus(convId) CompactProgressEvent`(含整份日志),只有测试调用;前端 `compactRuns` 完全靠事件流累积,从未调用过 `CompactStatus`。App.vue 的注释写「整份快照由阶段事件与 CompactStatus 负责」。
- **证据**:
  ```go
  // compact_progress.go:253-262
  // CompactStatus 返回指定对话当前的手动压缩状态(面板打开时同步一次,
  // 避免「压缩已开始、事件早已推送过」时面板拿不到进行中的状态)。
  func (a *App) CompactStatus(convId string) CompactProgressEvent { ... }
  ```
- **为什么是问题**:真正的「事件已推送但状态丢了」场景(前端 `compactRuns` 被清空 / 面板首次挂载时压缩已在跑)没有任何补偿路径,却让读者以为有。要么接线,要么删掉。
- **置信度**:高(grep 全仓只有测试与 `wails.d.ts` 引用)。
- **建议**:在 `ContextPanel` 打开时(`loadInspect` 里)拉一次 `CompactStatus` 合并进 `compactRuns`;否则删除该 API 与相关注释,并把「全量快照」的说法改成「阶段事件带整份日志」。

### [P3] 阈值兜底把「以 `[` 开头的工具结果」当成已清理:JSON 数组型结果永远不会被清理

- **位置**:`compact/agent.go:176-186`
- **分类**:输入校验
- **现象**:清理条件里有 `strings.HasPrefix(c, "[")` 就跳过,用来识别自己写的占位文本(`[该段原文已移出上下文…]`、`[旧工具结果已清理…]`),但 `read` 一个 `.json` 文件、或工具输出以 `[` 开头时也会被跳过。
- **证据**:
  ```go
  c := contentString(msgs[i])
  if CountRunes(c) <= placeholderMinRunes || strings.HasPrefix(c, "[") {
      continue
  }
  ```
- **为什么是问题**:这类结果会一直驻留在子 agent 上下文里,且因为 `used` 不下降,循环会继续把别的结果也清掉却仍然超阈值——清理效果取决于内容长相。
- **置信度**:高(逻辑直接可见)。
- **建议**:用与占位文本完全一致的常量前缀判定(如 `strings.HasPrefix(c, "[该段原文已移出上下文") || strings.HasPrefix(c, "[旧工具结果已清理")`)。

### [P3] `isChapterWrite` 用后缀匹配:`notes/x/out/chapter.json` 也会触发产物校验

- **位置**:`compact/agent.go:376-386`(isChapterWrite)、`compact/agent.go:353-361`(executeTool 里的校验分支)
- **分类**:输入校验
- **现象**:判定是 `strings.HasSuffix(norm, AreaOut+"/"+chapterFileName)`,即任何路径尾部是 `out/chapter.json` 都算「写了产物」。`notes/out/chapter.json`、`scratch/out/chapter.json` 同样命中,随后去读真正的 `out/chapter.json`(可能还不存在)。
- **证据**:
  ```go
  norm := strings.ReplaceAll(strings.TrimSpace(p.Path), "\\", "/")
  return strings.HasSuffix(norm, AreaOut+"/"+chapterFileName)
  ```
- **为什么是问题**:模型把草稿写到 `notes/out/chapter.json` 时,会收到一条误导性的「产物校验未通过: 尚未写出产物(需要 write 到 out/chapter.json)」,而它的写入其实成功了。
- **置信度**:高。
- **建议**:改成「首段 = `out` 且余下路径恰为 `chapter.json`」的严格判定(复用 `AreaOf` + 剩余段比较)。

### [P3] 确定性瘦身把「原文见 archive/<ID>.md」写成相对路径,与实际沙箱路径不一致

- **位置**:`compact_digest.go:98-99`、`compact_segments.go:262-300`(withArchiveIndex)
- **分类**:可维护性
- **现象**:digest 文本里每个工具结果写 `原文见 archive/%s.md`;真实位置是 `%AppData%\Felix\compact\<convId>\archive\<ID>.md`,而模型的内存工具 `read` 解析相对路径是相对**对话工作区**。绝对路径只出现在摘要尾部索引里,且最多 20 段。
- **证据**:
  ```go
  return fmt.Sprintf("### 工具结果(正文省略,原文见 archive/%s.md)\n%s · %d 字符\n\n",
      segID, head, len([]rune(content)))
  ```
- **为什么是问题**:模型按这个提示 `read archive/xxxx.md` 必然失败,浪费一次工具往返;超过 20 段时尾部索引也不给绝对路径,回查能力对后半段直接消失。
- **置信度**:中高(路径语义确定;模型是否真的去读取决于行为)。
- **建议**:digest 里直接写绝对路径(与 `withArchiveIndex` 同源),或统一改成「见摘要末尾的存档清单」。

### [P3] 压缩中间产物只增不删:`runs/` 崩溃残留,`archive/` 从不回收

- **位置**:`compact_segments.go:299-333`、`compact_record.go`
- **分类**:资源泄漏
- **现象**:`newCompactSandbox` 的 `cleanup` 只 `RemoveAll(runDir)`,且靠 `defer` 在正常/panic 返回时执行;进程崩溃/强杀则残留。`archive/` 与 `notes/` 只在对话被删除时整目录清掉,单次压缩从不清任何 archive 文件(设计上要保回查能力)。`log.jsonl` 也无限追加(读取侧只取最近 20 条)。
- **证据**:
  ```go
  // compact_segments.go:316-324
  func clearCompactDir(convId string) {
      base, err := appDataDir()
      if err != nil { return }
      _ = os.RemoveAll(filepath.Join(base, "compact", safeConvID(convId)))
  }
  ```
- **为什么是问题**:`archive/` 的体积≈历史上所有被压缩内容的原文总和,长期对话会累积到几百 MB 而不自知;崩溃残留的 `runs/<nano>/` 再无任何代码引用。这些都在 `%AppData%` 里,用户看不到也没有入口。
- **置信度**:高(机制确定);影响是磁盘占用。
- **建议**:启动时扫一遍 `compact/*/runs/*` 做一次清理(比现在「永不清理」安全且不需要新策略);archive 可给一个「保留最近 N 次压缩的段」上限,或在上下文面板里给出目录入口(用户已知无入口)。

### [P3] 阶段事件每次都携带整份 400 行日志

- **位置**:`compact_progress.go:205-215`、`frontend/src/App.vue:527-539`
- **分类**:性能
- **现象**:日志增量事件只带一行(`LogAppend`),但**所有**阶段事件(`round` / `read`)都带 `Logs: s.logs`(最多 400 行)整份快照;前端对快照是整体 replace。一次子 agent 压缩有几百个 `round`/`read` 事件。
- **证据**:
  ```go
  ev := CompactProgressEvent{
      ConvId: convId, Phase: p.Phase, Text: p.Text,
      Done: p.Done, Total: p.Total, StartedAt: s.startedAt,
      Logs: append([]CompactLogLine(nil), s.logs...),   // 每个阶段事件一份全量
  }
  ```
- **为什么是问题**:几百个事件 × 400 行 × 尽量长的一行,IPC 与 Vue 重渲染都白做;而「面板重开补历史」的需求本来就没人消费(见 `CompactStatus` 那条)。日志不长时无感,长压缩时正是界面最需要流畅的时候。
- **置信度**:高(代码确定);实际影响取决于压缩规模。
- **建议**:快照只在 `prepare` 与「面板显式索取」时给,其余阶段事件带空 `Logs`;或按需(前端请求)再取。

### [P3] `coveredFront` 口径假设前端历史不含 `tool_calls`,但 `resumeHistory` 会物化工具调用

- **位置**:`context.go:275-299`(countFrontMessages 注释)、`frontend/src/composables/useConversations.ts:274-300`(resumeHistory)
- **分类**:文档不符 / 数据一致性
- **现象**:`countFrontMessages` 的注释基于「原生 assistant-with-tool_calls 与 tool 消息在前端历史里没有对应条目」。对常规路径成立(`toWailsMsg` 只产出 role+content);但「继续」用的 `resumeHistory` 会把已完成工具轮次物化成 `assistant(toolCalls)` + `tool` 消息放进历史。若一次压缩正好覆盖到这条气泡,`coveredFront` 会**少算**这条 assistant。
- **证据**:
  ```go
  // context.go:292-296
  case "assistant":
      if _, has := m["tool_calls"]; !has {
          n++
      }
  ```
  ```ts
  // useConversations.ts:293-299
  out.push({ role: 'assistant', content: ..., toolCalls: g.tools.map(...) });
  ```
- **为什么是问题**:少算 → 前端 `compactedCount` 前进不足 → 下次请求把已经压进摘要的那条（带工具往返的）历史又发一遍,压缩等于白做一部分,并发给上游一份「重复的旧往返」。
- **置信度**:中(需要「继续」+ 压缩覆盖该气泡两个条件同时成立)。
- **建议**:把覆盖统计改成「按后端消息反查前端条目」不可行时,至少让 `resumeHistory` 物化出的 assistant 带上一个可识别标记,`countFrontMessages` 遇到该标记也计入。

### [P3] `preserveUserVerbatim` 用 `continue` 跳过超预算原话,保留条目会出现「空洞」

- **位置**:`compact_run.go:296-320`
- **分类**:可维护性
- **现象**:从最新往前遍历,超出预算的条目用 `continue`(而不是 `break`)——于是可以跳过一条新的超长原话,继续收更早的短原话。写回的文案是「逐字保留,共 N 条」,但顺序与完整性上都有洞。
- **证据**:
  ```go
  cost := agent.EstimateMessagesTokens([]map[string]any{{"role": "user", "content": body}})
  if used+cost > budgetTokens {
      continue
  }
  ```
- **为什么是问题**:注释写的是「从最新往前挑到预算为止」,行为是「尽量塞满预算」。对「最近的约束最重要」这一前提来说,`continue` 会把**更旧**的约束保留下来而丢掉更新的,与设计意图相反。
- **置信度**:中(需要复核是否有意为之)。
- **建议**:改成 `break`(严格「从新到旧,塞不下就停」),或按大小排序策略显式写清;文案里带上「因预算略过 K 条」。

## 2.5 必答问题逐条回答

### Q1 索引与范围:段 ID、From/To 绝对下标、覆盖判定是否可能错位

**结论:下标的绝对性是对的,不会错位;「覆盖判定」不看下标,所以也不会错位 —— 但它也不看「有没有读过」。**

`buildCompactSegments` 里 `offsets` 是相对**整段 msgs** 的(`compact_segments.go:71-100`),`prior-summary` 段固定是 0..(0|1),其余段从 `start=end+1` 起算;`compact_segments.go:93-94` 的注释与 `compact_segments_test.go:34` 的用例都钉住了这一点。

自己推演的例子(有旧摘要块 + 新轮次),数值逐个核对过:

```
msgs:  0 user(旧摘要块)      1 assistant(固定确认)      ← prior-summary 段 0..1
       2 user "回合A"         3 assistant(tool_calls)
       4 tool                 5 assistant "回合A 结论"    ← turn 段 2..5
       6 user "回合B"         7 assistant "回合B 结论"
       8 user "回合C"(当前)
```
- `isSummaryMessage(msgs[0])` 真、`IsSummaryAck(msgs[1])` 真 → `end=1`,`start=2`。
- `rest = msgs[2:]`(7 条)→ `turns = [[2,3,4,5],[6,7],[8]]`,`offsets=[2,6,8]`。
- `keepTurns = 3-2 = 1` → 只有 `i=0` 成段:`turn 2..5`;`keepFrom = offsets[1] = 6`。
- `segs = [prior-summary(0,1), turn(2,5)]`,共 2 段 → 产物 `segments` 必须列全这 2 个 ID。
- `applyCompactSummary`:`drop = {0,1,2,3,4,5}` → `removedMsgs` 6 条;`coveredFront = countFrontMessages = 2`(idx2 的 user + idx5 的无 tool_calls assistant)。
- 重组:`out = [新摘要块, msgs[6], msgs[7], msgs[8]]` → `EnsureSummaryAck` 见 `out[1]` 是 user → 插入固定确认 → 5 条。

变体 A(`keepTurns == 0`,只有两个回合):`segs` 只含 `prior-summary`,`keepFrom = offsets[0] = 2`,`coveredFront = 0`。写回的下标仍然正确(新摘要替换旧摘要)。

变体 B(**值得单独记住**):`msgs = [旧摘要块, 确认, user "长任务", assistant(tool_calls), tool, … 共 43 条]` → `turns = [[2..42]]`、`keepTurns = max(0, 1-2) = 0` → 没有 turn 段;而 `len(segs) == 0` 为假(已有 `prior-summary`)→ 单回合兜底切段被跳过 → `segs = [prior-summary(0,1)]`、`keepFrom = offsets[0] = 2`、`removed = 2`、`covered = 0`。写回「成功」,上下文规模不变。见 P1「已有旧摘要 + 单回合长循环」。

两个真实存在的粗糙点(不影响错位,影响「段」的语义):
- **同内容段 ID 相同**:ID 是 `sha256(body)[:8]`,若同一区间里出现两段内容完全一样的回合,`segs` 会有两个同 ID 的段;`validateCompactChapter` 的 `have[id]` 只需一个 ID 就同时满足两段(不会报缺),`archive/<id>.md` 也只留一份,`renderSegmentList` 却会列出两行相同 ID。删消息仍按 From/To,所以写回正确,只是「段数」与「覆盖」显示会不一致。32 位碰撞概率本身可忽略,同内容才是现实来源。
- **`InspectContext` 的 `Compactable` 把摘要块+确认也算进「可压缩条数」**(`context_inspect.go` 里 `res.Compactable = keepFrom`),面板上的「可压缩 N 条」因此比用户理解的「消息条数」多 1~2 条,属于显示口径问题。

### Q2 写回正确性:三条必做是否完备,回滚是否真的完整恢复

- **用户原话逐字并入**:单代成立(`preserveUserVerbatim` 只从 `removedMsgs` 的 user 消息取,摘要块被显式跳过),但**跨两代不成立**——上一代已经并入旧摘要的原话,在本次瘦身里被 `truncMiddle(…, 4000)` 截断后丢掉,也不会被补回。见 P2「跨两轮压缩的两处信息丢失」。
- **保留工具缓存路径**:同样只保一代。`collectToolCachePaths` 只认 `[结果已保存] ` 前缀,而索引写回是 `- <路径>`,下次收不回来。
- **压后变大回滚**:判定用同一估算器对同一批消息前后比较,偏差抵消,方向正确;但它是**浅回滚**(P2):`MergeAdjacentUsers` 已经就地改写了共享 map,回滚后历史可能重复。
- **回滚的其它副作用**:`archive/` 已落盘(设计上可接受,是回查入口);`compact/<convId>/log.jsonl` 会写一条 `inflated=true` 记录(面板显示「已回滚」,正确);`pruneCompactNotes` 在 `applyCompactSummary` **之前**执行(`compact_run.go:167`),所以回滚时笔记已按「本次要压的段」清过一遍 —— 对仍留在历史里的段来说,笔记被误删(只会导致下次重读,不丢信息);已发出的 `tool_result` 在两条路径上都是终态文案「历史保持不变」,与回滚一致。真正缺的是「一条也没删掉但没回滚」那条记录(`afterTokens=0`,见 P2)。

### Q3 子 agent 沙箱

- **四区解析 / 路径穿越**:`Sandbox.Resolve` 逐条做了「非绝对、无盘符、无 `..`、首段必须是四区之一、`within` 词法校验、`checkNoEscape` 逐段 `EvalSymlinks` 与真实根比对」(fail-closed)。子 agent 没有命令工具,自己造不出符号链接;工作区在 `%AppData%` 下。**没有找到可用的穿越路径**。仅存两个理论边界:Windows 设备名(`input/NUL`、`input/CON`)不被拦,`CON` 上的读可能阻塞(低概率、需要模型主动取这个名字);`0o644` 与 `0o600` 混用只是权限风格不一致。
- **「读完即占位」是否覆盖所有读工具**:不是,只覆盖 `read`(见 P2)。`grep`/`ls` 的大结果留在上下文里,只能靠阈值兜底,而阈值兜底又会跳过 `[` 开头的结果(P3)。
- **笔记跨次复用的键是否串味**:不会跨对话(`notes/` 在 `compact/<convId>/` 下),同对话内键 = 段内容哈希前 8 位,同内容即同键 —— 这正是复用意图。真正的问题是**同对话并发**:另一路压缩的 `pruneCompactNotes` 会删掉本路仍在用的笔记(P2 并发那条)。
- **产物校验是否可被伪造**:**可以,而且门槛极低**。①`segments` 只是 ID 清单,抄一遍清单即可「全覆盖」(P1);②`verbatim` 是可选字段,不写就不校验;写了也只要求「是段原文的子串」,一个字的 quote 就能通过;③`read` 返回带行号前缀而回查用无前缀原文,「照抄」反而失败。这三条合起来意味着这套校验目前只防「JSON 写歪」,不防「编造」。

### Q4 事件与状态机

- **`tool_begin/progress/result` 是否在每条返回路径收口**:自动路径是(`host_adapter.go:113-126` 的 `defer` 覆盖成功/取消/失败/无内容;panic 也会经过 `defer`,但命名返回值全零 → 卡片会以「空文案、无错误」的终态收口,显示成「完成」而不是「崩溃」)。**手动路径不是**:没有 `defer endCompactSession`(P2),panic 会让运行态永久残留。
- **`RequestIdKey` 导致的丢事件**:当前唯一入口 `agent/loop.go:364-370` 同时注入 `HostKey`/`ConvIdKey`/`RequestIdKey`,自动压缩卡片与压缩期间的 `context_compacted` 都能落到前端;`agent/parallel.go:73`、`agent/loop.go:972` 也带。**没有发现缺失路径**,这条历史坑已经修好。一个副作用是:协同 agent 的压缩卡片会以 `tool_begin(tool=compact_context)` 进 `collab:progress`(那边不认识这个 kind),不算错,但协同面板里会出现一条无意义的工具事件。
- **日志增量 vs 全量快照**:增量只发新增行(`LogAppend`),全量在**每个阶段事件**里重发(见 P3),两者不重复、不丢失(环形 400 行的截断由前后端各自兜:后端 `compactLogCap=400`、前端 `.slice(-400)`)。真正没有实现的是「重开面板补历史」的入口(`CompactStatus` 未接线)。
- **400 行环形截断的影响**:长压缩的中前段日志会被挤掉,而**失败运行**的日志是唯一诊断材料(面板只在失败时保留过程视图)——一次跑 200 轮的失败压缩,只能看到最后 400 行,前面的请求细节没了。
- **并发压缩互斥是否只是每对话**:是,而且只覆盖「手动 vs 手动」(P2)。

### Q5 一致性

- `log.jsonl` 写入:`O_APPEND` 单次 `Write` 一行,单进程内基本原子;但两条路径可并发写(见 P2),且没有锁保护「写记录」与「写 segments.json」这一组操作。
- `archive` 清理:只有删除对话时整目录清,单次压缩从不回收(P3)。
- 取消后残留:`runs/<nano>/` 由 `defer cleanup()` 清掉 ✓;`compactRuns` 会话在取消时正确注销 ✓;取消不写压缩记录(设计如此)。
- 压缩中对话被删除 / 切工作区:压缩继续在 `%AppData%` 里跑,`clearCompactDir` 会把归档目录从磁盘抹掉 → 校验从此永远失败 → 配合「停滞检测关闭」形成无限请求(P1 第三条);对话删除后前端 `compactRuns` 也不清理(只增不减,量级小)。

### Q6 估算

- 写回自检的前后比较用同一估算器,可靠(相对比较,偏差抵消)。
- **子 agent 自己的估算漏了工具 schema**:`EstimateMessagesTokens(msgs) + estimateTextTokens(cfg.System) + EstimateMessagesTokens(schemas)`,而 `compact/estimate.go` 的 `EstimateMessagesTokens` 只统计 `content` 与 `tool_calls` —— schema 是 `{"type":"function","function":{...}}` 结构,恒返回 0。所以「子 agent 占用」系统性少算一份 schema(本项目 ~10 个工具,量级 1~2k token),阈值兜底会比预期晚一点触发。
- **oneshot 的窗口判定不套 bias**:`compact_oneshot.go:62-66` 用裸估算对 `window*compactOneShotHeadroom(0.8)`,而主循环用 `resolveEstThreshold(…, bias)`。估算实测偏低 1.5~1.8 倍,于是「判为塞得下」的输入真实可能超窗 → 400 → 只能靠降级到子 agent 兜(能兜住,但白付一次调用)。
- 多字节:按 rune 计(CJK 1 字≈1 token),没有 UTF-16 陷阱;图片在 root 包 `EstimateMessagesTokens` 里按 `EstimateImageTokens=1024` 固定计,但 **compact 包自己的估算完全不看 vision 数组**(`compact/estimate.go` 只取 `string` 型 content),子 agent 上下文里若出现 vision 数组会被算成 0。

### Q7 降级决策

- 顺序:实现是 `oneshot 内先做 digest 瘦身 → 判窗口(超窗才降级)→ 判「瘦身后 ≤6000 就 0 调用」→ 否则单次摘要`;失败再进子 agent;`CompactReason=="overflow"` 直接走 `compactMessages`(单次快速摘要)。与 AGENTS.md 的描述一致(window 判定被前置,是文档里的 ③ 提前执行,代码注释解释了原因,不算偏差)。
- `resolveCompactionModel` 的窗口硬回退:`cfg.CompactModel` 只有在 `modelCtxLimit(compact) >= modelCtxLimit(cur)` 时才用,否则退回当前对话模型,再退 `TitleModel` ✓。`runCompactAgent` 里还有一层「拿不到模型名 → 用 `DefaultModel`」的兜底 ✓。
- `thinkingOff` **不覆盖所有家族**:`thinkingParamFor` 对 Claude、Gemini、Grok 4.5+、Kimi K3、GLM-5.3+、纯推理模型(`reasoner`/`thinking`)返回 `nil`,注解是「这些家族无法关闭」。因此在那些模型上「压缩调用关思考」这条契约不成立,压缩会带着思考跑(慢一倍、输出 token 翻倍),这是家族能力限制而非 bug,但文档把它写成了无条件事实。

### Q8 可测性与失控点

无测试覆盖(或有测试但测不到)的路径:`CompactStatus`(只测了状态返回,没测「面板重连」)、自动压缩与手动压缩并发、`removed==0` 的压缩记录、回滚后 `MergeAdjacentUsers` 的就地改写、`clearCompactDir` 与运行中的压缩、`compact/estimate.go`(没有 `estimate_test.go`)、**「旧摘要 + 单回合长循环」的切段结果**(`compact_segments_test.go` 的 `TestBuildCompactSegmentsSingleTurn` 用的是不含摘要块的输入,恰好绕过了那个退化条件)。

**「永远跑不完」的真实风险**(不建议加上限,只列机制):唯一刹车是 ctx 取消,而是否取消只有用户点「停止压缩」这一条路(自动路径还要用户先想到停本轮回复)。会真的不收敛的,不是「慢」,而是**校验不可能通过**:①归档目录被删/不可写(对话被删、磁盘满、权限);②verbatim 引用了带行号前缀的原文;③模型持续写出「ID 列不全」的产物(每条都会得到同一条错误,循环请求)。这三条都不会自己结束,一起构成长尾成本事故的入口。

## 3. 值得肯定的设计

1. **降级链与「取消不降级」的意图都很清楚**:`digest(0 调用) → oneshot → subagent → compactMessages`,每一层都写了「为什么需要这一层」,而且专门区分了「取消」与「失败」两种返回(问题只在于把超时也算进了取消)。
2. **沙箱的四区 + 逐段 `EvalSymlinks` 校验**是这套代码里质量最高的一块:fail-closed、拒绝绝对路径/盘符/`..`、注释里连「Windows Temp 自身是 junction,所以要逐段而不是只看最近祖先」这种踩坑经验都留下了。
3. **摘要可回查**(`archive/<内容哈希>.md` + 摘要尾部绝对路径索引 + 内容哈希让笔记可跨次复用)把压缩从「不可逆」变成「可逆」,这是很关键的一个设计选择,而且 `writeCompactArchive` 会跳过内容一致的文件,不重复写盘。
4. **压后变大就整体回滚**(参考 gemini-cli 的 INFLATED_TOKEN_COUNT),并且把这个结果写进记录里让面板显示「已回滚」,没有把失败伪装成成功。
5. **可见性做成了两路同构**:自动压缩用虚拟工具卡片、手动压缩用独立 topic,前端汇成同一份按对话保存的 `CompactRunState`;`virtual: true` 在 `streamModel.ts` 三个事件分支上都打了(`286/312/369`),`resumeHistory` 也显式跳过虚拟段 —— 「不存在的工具调用发给模型」这个坑确实被堵住了。

## 4. 复核请求(给二次校验者)

1. **P1 超时被当取消**:验证 `errors.Is((*url.Error)(context.DeadlineExceeded 包装), context.DeadlineExceeded)` 在本项目 `compactModelLLM.Chat` 的实际错误链上为真;最快办法:把 `compact_oneshot.go:94` 的超时临时改成 `1*time.Nanosecond`,跑一个 oneshot 用例,看卡片终态是不是「已取消压缩」。
2. **P1 覆盖未接线**:请独立确认「第 1 轮直接写 chapter.json 即可通过」——最快办法:仿 `compact/agent_test.go` 的 `TestRunAgentHappyPath`,把第一个 turn 换成 `writeChapter`(segments 列全 `ReadFiles` 的 ID),断言 `Run` 返回 nil error 且 `res.Reads` 为空。
3. **P2 回滚浅拷贝**:确认 `agent.MergeAdjacentUsers` 确实是对 `*messages` 内 map 的原地写;构造「保留区含相邻 user + 摘要超长」的 `applyCompactSummary` 用例,断言回滚后相邻 user 的 content 是否被合并。
4. **P2 记录 after=0**:确认前端 `savedPct` 对 `beforeTokens>0, afterTokens=0` 返回 100%;以及 `appendCompactRecord` 在 `removed==0` 分支确实已执行。
5. **P2 并发**:确认 `App.Compact`(自动)与 `CompressContext`(手动)之间没有任何共享锁;并确认 `pruneCompactNotes` 会删掉「只被另一次运行引用」的笔记。
6. **P2 面板口径**:对照 `InspectContext` 返回的 `TriggerTokens` 与引擎 `resolveEstThreshold` 的实际阈值,给出一个具体窗口/阈值下的数值差距(尤其 bias 已被校准过的对话)。
7. **P1 无限循环**:确认对话删除路径(`workspace.go:309` → `clearCompactDir`)不会取消正在运行的压缩;确认 `validateCompactChapter` 的 `os.ReadFile` 失败是作为「可重试的校验失败」回填给子 agent 的(而不是终止)。
8. **P3 `CompactStatus` 死接口**:全仓(含 `frontend/wailsjs`)确认无运行时调用点。
9. **P1 切段退化**:构造 `msgs = [SummaryBlock, SummaryAck, user, 40×(assistant(tool_calls), tool)]`,断言 `buildCompactSegments` 只返回 1 个段(`prior-summary` 0..1)且 `keepFrom == 2`;再断言 `applyCompactSummary` 的返回是 `removed=2, covered=0`。这一条决定 P1 第三项成立与否,也是最容易验证的。
10. **P1 切段的后果**:接上一条,把 `agent.EstimateMessagesTokens` 前后打印出来,确认「压缩成功但占用不降」;并确认主循环 `agent/loop.go:563` 只判 `removed > 0`。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 4 |
| P2 | 9 |
| P3 | 8 |
