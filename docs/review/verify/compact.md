# 代码审查复核报告 — 上下文压缩子系统

> 复核对象:`docs/review/raw/compact.md`(审查者:compact-reviewer 协同 agent)
> 复核者:独立复核员(未参与原报告撰写)
> 复核时间:2026-12-12
> 复核方式:**只读**。4 条 P1 全部回源码逐行重验 + 逐条数据流推演;9 条 P2 抽验 9/9(重点 4 条);P3 抽验 4 条。未跑 `wails build`、未跑 `go test ./...`、未写任何临时测试文件(全部靠静态推演 + 既有测试源码作为旁证)。唯一写入的文件就是本报告。

## 0. 复核范围与方法

完整重读:`compact/agent.go`(1-451)、`compact/tools.go`(1-520)、`compact/sandbox.go`、`compact/estimate.go`、`compact_run.go`、`compact_oneshot.go`、`compact_segments.go`、`compact_digest.go`、`compact_chapter.go`、`compact_record.go`、`compact_api.go`、`compact_progress.go`、`compaction_merge.go`、`context_inspect.go`、`host_adapter.go`(40-240)、`context.go`(240-600)、`agent/context.go`(30-120、400-506)、`agent/loop.go`(480-600)、`agent/token_bias.go`、`prune.go`(60-111)、`workspace.go`(285-330)、`frontend/src/App.vue`(490-545、1076-1135)、`frontend/src/components/ContextPanel.vue`(180-270)、`frontend/src/components/SettingsModal.vue`(1275-1295)、`prompts/default.md`(verbatim 相关行)。

键集检索:`Coverage.Missing` / `ReadFiles` / `res.Reads` 全部调用点、`beginCompactSession|endCompactSession`、`applyCompactSummary(` 全部调用点、`CompactStatus`(含 `frontend/wailsjs`)、`DeadlineExceeded`、`compressThreshold` 两端校验。

判定口径与 `verify/engine.md` 一致:确认 / 夸大 / 误判 / 无法验证。凡是行号与报告不一致的,在表里直接写我读到的行号。

## 1. 复核结论表

| 原文编号 | 标题(摘要) | 判定 | 我的证据行号(亲自读到) | 严重度建议 |
| --- | --- | --- | --- | --- |
| P1-1 | 单次摘要 2 分钟超时被当成「用户取消」,既不降级到子 agent,界面还谎报「已取消压缩」 | **确认** | `compact_oneshot.go:94`(2 分钟 ctx)、`101`;`compact_llm.go:93`(`client.Do`);`compact_run.go:66-67`;`host_adapter.go:159-162`(**含 `return`,不是降级**);`compact_api.go:101-104`;`App.vue:510`、`1123`;`StatusBar.vue:151`;`CompactProgress.vue:68`;`ContextPanel.vue:666` | 维持 P1(后果需补强:「当轮连 `compactMessages` 都不走 + 白等满 2 分钟」) |
| P1-2 | 产物校验不检查「段是否真被读过」 | **确认** | `compact/tools.go:39-47`(注释)、`75-83`(`Missing` 除测试外零调用);`compact/agent.go:91-92`(ReadFiles 只有 `155/236/269/270/425` 进度用);`compact_run.go:137-141`(Validate 只传 segs/archiveDir);`compact_chapter.go:62-76`(只查 ID 清单)、`77-95`(verbatim 可选) | 维持 P1,并**建议列为修复第一位**(见 §4) |
| P1-3 | 停滞检测关闭 + 校验依赖磁盘产物 → 校验一旦不可能通过就无限请求 | **确认**(机制全对,但 ① 的触发条件要收窄、报告漏了唯一的自然刹车) | `compact_run.go:141-143`(`StallRounds:-1`);`compact/agent.go:195-222`(无工具分支 + `stallOff` 下永不触发);`compact_chapter.go:77-95`(**只在 verbatim 非空时读盘**);`compact/tools.go:304`(行号前缀) vs `compact_chapter.go:91-94`(拿无前缀原文比较);`workspace.go:309`(`clearCompactDir` 不取消运行);`prompts/default.md:134/138`(verbatim 是**硬要求**) | 维持 P1,证据按 §2.3 改写 |
| P1-4 | 已有旧摘要 + 单回合长循环:切段退化成「只重写摘要块」,上下文不降、摘要被反复截到 4000 字 | **夸大(机制确认,后果链错误)** | 退化机制:`compact_segments.go:88`、`97-110`(尤其 `102` 的 `len(segs)==0`);写回:`compact_run.go:197`、`209-231`(尤其 `223` 回滚判定);降级:`host_adapter.go:150-168`;`agent/loop.go:547`、`563` | **降为 P2**,后果按 §2.4 重写 |
| P2-1 | 回滚是「浅回滚」:`MergeAdjacentUsers` 就地改写共享消息 | **确认** | `compact_run.go:209`、`218`、`223-231`;`agent/context.go:487-505`(**497 行 `last["content"] = lc+"\n\n"+cc` 就地写**) | P2 恰当(触发需「保留区有相邻 user」+「摘要反而更长」) |
| P2-2 | 「一条也没删掉」时记录写成 `afterTokens=0`,面板显示「省 100%」 | **误判(该分支不可达)** | `compact_run.go:175-176`(segs 空早退)、`197-198`;两个生产调用点 `compact_api.go:111`、`host_adapter.go:142` 的 segs 均由**同一个** `messages` 指针切出 | **降 P3**(仅作防御性一行修复) |
| P2-3 | 并发互斥只覆盖「手动 vs 手动」,自动压缩与手动压缩可同时跑 | **确认** | `compact_progress.go:164-176`(锁只在这);`compact_api.go:73`;`host_adapter.go:128-140`(自动路径无锁);`compact_segments.go:328`(`pruneCompactNotes` 只留自己的 segs) | P2 恰当 |
| P2-4 | 跨两轮压缩的两处信息丢失(toolcache 路径 / 用户原话) | **确认** | `context.go:547-575`(只认 `[结果已保存] ` 前缀,写回却是 `"- "+path` 于 `568`);`compact_run.go:275-296`(`preserveUserVerbatim` 跳过摘要块);`compact_digest.go:76-79`(`truncMiddle(content, digestUserMaxRunes)`) | P2 恰当 |
| P2-5 | 面板「占用 / 触发线」与引擎判定不同口径 | **确认** | `context_inspect.go:138`(`TotalTokens` 纯估算)、`144`(`TriggerTokens = limit×pct/100`,**不折 bias**);`ContextPanel.vue:222-232`(注释写「与引擎的判定同口径」);`agent/loop.go:546-547` + `agent/token_bias.go:35-42` | P2 恰当 |
| P2-6 | 「读完即占位」只覆盖 `read`;`grep`/`ls` 大结果既不占位也不算进展 | **确认** | `compact/agent.go:246-251`(只有 `tc.Name=="read"`);`compact/tools.go:324-395`(grep 200 行 × 300 字上限) | P2 恰当(倾向 P3:只影响窗口压力,不产生错误结论) |
| P2-7 | `read` 单页没有单行上限 | **确认** | `compact/tools.go:300-317`(`304-305`:`used+len(row)>readPageChars && i>start`,首行永远整行) | P2 可保(建议写清「后果是子 agent 整条路径 400 后降级」) |
| P2-8 | 压缩阈值设 0 → 每轮都压缩,子 agent 失去窗口兜底 | **确认** | `SettingsModal.vue:1283-1286`(`min="0"`);`settings.go:271-272`(只挡 <0/>100);`compact/agent.go:142-144`、`169` | P2 恰当,**但与本轮 engine.md 的 P1-1 同源,建议合并成一条** |
| P2-9 | 手动压缩 RPC 没有 defer/recover 收口 | **确认** | `compact_api.go:71-75`(只有 `defer cancel()`),`103/107/127/141` 四处手写 `endCompactSession` | P2 恰当(后果「永久卡住」明确) |
| P3-① | `CompactStatus` 是死接口 | **确认** | 全仓只有 `wails.d.ts:661`、`wailsjs/go/main/App.{js,d.ts}` 与 `App.vue:499` 的注释;无运行时调用 | P3 恰当 |
| P3-② | 阈值兜底把 `[` 开头的工具结果当成已清理 | **确认** | `compact/agent.go:180` | P3 恰当 |
| P3-③ | `isChapterWrite` 用后缀匹配 | **确认** | `compact/agent.go:377-385` | P3 恰当 |
| P3-⑥ | 阶段事件每次携带整份 400 行日志 | **确认** | `compact_progress.go:205-209`(阶段事件 `Logs: append(...)` 全量)vs `188-203`(日志增量只发一行) | P3 恰当 |
| P3-④/⑤/⑦/⑧ | digest 相对路径 / 归档只增不删 / `coveredFront` 与 resumeHistory / `preserveUserVerbatim` 用 continue | **未抽验**(超出抽取额度,§2 未展开;按原报告 P3 顺序编号) | — | 无意见 |

**行号核对结果**:报告引用的 40 余处行号,我逐条比对**没有一处实质错误**(`compact_run.go:196-199` 实为 `197-198`、`agent.go:196-222` 实为 `195-222` 这种 ±1 偏移不算错)。这一点和 engine.md 复核的结论一致:这份底稿的行号可信度高。

## 2. 逐条详情(只展开「夸大 / 误判 / 无法验证」与后果修正)

### 2.1 P1-1 确认,但报告漏了一个更重的后果:超时那一路连 `compactMessages` 都不走

报告的三条链路我逐行验过,成立:

1. `compact_oneshot.go:94` `callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)`;
2. 2 分钟没回 → `compact_llm.go:93` `client.Do(req)` 返回 `*url.Error`,其 `Unwrap()` 交回请求 ctx 的错误 → `errors.Is(err, context.DeadlineExceeded)` 为真(net/http 对**请求 ctx** 取消的标准行为;`sharedCompactClient` 的 15 分钟 `Timeout` 在这里不会先触发);
3. `compact_run.go:66` 把 `DeadlineExceeded` 与 `Canceled` 并列 → 直接 `return err`,**跳过其后的子 agent 降级**(`compact_run.go:70-160`);
4. `host_adapter.go:159-162` → `canceled = "已取消压缩"` 后 **`return 0, 0, ""`**;
5. 前端四处把它显示成用户主动取消:`App.vue:510`(手动终态)、`App.vue:1123`(`(ev.error||'').includes('取消')`)、`StatusBar.vue:151`、`CompactProgress.vue:68`、`ContextPanel.vue:666`。

**后果修正(报告低估的部分)**:`host_adapter.go:162` 是 `return`,而正常降级的 `a.compactMessages(...)` 在 `168` 行——也就是说这一次压缩**什么都不做**(既不摘要、也不占位化、也不丢消息),而这一轮请求要**白等满 2 分钟**才继续。因为 `agent/loop.go:547` 的 `overThreshold` 条件没变,下一轮会原样重来。若网关对长上下文请求稳定超过 2 分钟,该对话就永久停在「每轮空转 2 分钟 + 一次压缩都不发生」,直到用户手动压缩——而手动路径(`compact_api.go:101-104`)同样超时、同样报「已取消压缩」。

**建议实现口径**:区分「调用方取消」与「本层短超时」。`runCompactAgent` 只有在 `ctx.Err() != nil` 时才算取消(此时才 `return err` 不降级),自身超时用独立 sentinel 包一层,让 `runCompactOneShot` 的失败落进「降级到子 agent / 快速摘要」的正常分支。

### 2.2 P1-2 确认,且比我预想的更彻底:连 `res.Reads` 都没人接

- `compact/tools.go:75-83` 的 `Coverage.Missing` 全仓只被 `compact/sandbox_test.go:160` 调用;
- `Config.ReadFiles`(`compact/agent.go:91-92`)只出现在 `155/236/269/270`(4 处都是 `emit` 的 `Total`)与 `425`(`coveredOf` 遍历);
- `res.Reads = coveredOf(cfg)`(`compact/agent.go:199-200`、`255`)只在 `compact/agent_test.go:142` 被断言,宿主 `compact_run.go:162-168` 只取 `res.Chapter`;
- `compact_run.go:138-141` 的 `Validate` 闭包签名里根本没有 coverage。

所以「第一轮直接 `write out/chapter.json` → 命中 `isChapterWrite`(`compact/agent.go:377`)→ `tryFinish` → `validateCompactChapter` 只要 `segments` 列全 ID 就通过 → `done`」这条路径成立,`parseAndRenderChapter` 只要求渲染结果非空(`compact_chapter.go:153-165`),写 `{"segments":[...],"goal":"未确认"}` 也能过。

**后果修正(报告低估的部分)**:这不只是「防不住偷懒」,而是**唯一能阻止「凭首尾编摘要」的闸门被拆了,而拆掉之后没有任何观测信号**:进度条 `done/total`(`compact/agent.go:269-270`)照样走,过程日志(`emitLog`)不报异常,`res.Reads` 停在进程内存里。压缩成功后原消息即被删除(可从 `archive/` 回查,但模型不知道要去回查)。这是整个子系统里唯一一条「静默产生不可信摘要」的路径,修复成本却只有一行(`Validate` 里加 `cov.Missing(segmentRels(segs))`)。

### 2.3 P1-3 确认(机制全对),但两条证据都要收窄/补一条刹车

**报告 ① 的表述不准确**:`validateCompactChapter` 的覆盖率检查(`compact_chapter.go:62-76`)是**纯内存**的,只有 `verbatim` 非空时才会 `os.ReadFile(archive/<ID>.md)`(`compact_chapter.go:77-95`,ReadFile 在 `87`)。所以「压缩中删掉对话 → 归档目录被 `clearCompactDir`(`workspace.go:309`)抹掉 → 校验从此永远失败」需要**同时**满足「产物里有 verbatim 引用」+「被引用的段文件已删」。原话「每次校验都重新 `os.ReadFile`」不成立。

**报告 ② 完全成立、而且是主路径**:`read` 输出每行带 `%5d: ` 前缀(`compact/tools.go:304`),verbatim 回查拿的是**无前缀**的段原文(`compact_chapter.go:91-94`),模型「照抄看到的那一行」必然失败。而 `prompts/default.md:134/138` 把 verbatim 写成硬要求(「宿主会回查原文,改写或缩写都会校验失败」)——**每次子 agent 压缩都会被尝试**,不是偶发。回填的文案「必须与原文逐字一致,不要改写」(`compact_chapter.go:92`)也没有点明「左侧行号不是原文」,弱模型会反复用同一句重试。

**报告漏掉的一条自然刹车(影响严重度判读)**:每次「无工具调用 + 产物不合格」都会给 `msgs` 追加一条催促 user 消息(`compact/agent.go:213-215`),上下文单调增长;阈值兜底(`169-187`)只清 `role=="tool"` 的消息,清不到这些催促。所以循环最终会撞上游窗口 → `compact/agent.go:189-193` 返回 error → 降级到 `compactMessages`。也就是说「无限」不是字面意义的永久,而是「1M 窗口下数千轮 / 数小时 / 大量 token」——仍然是一次实打实的成本事故,判 P1 站得住,但描述要按这个写。

### 2.4 P1-4 判「夸大」:切段退化是真的,但它导致的写回结果是**回滚**,不是「反复截断摘要」

**成立的部分**(逐行读过):`compact_segments.go:102` 的 `if len(segs) == 0 && len(turns) > 0` 是唯一的单回合兜底入口;存在 `prior-summary` 段时 `segs` 非空 → 兜底被跳过;`keepTurns = len(turns) - 2`(`88`),`len(turns) ≤ 2` 时 `keepTurns = 0` → 没有 turn 段;`keepFrom = offsets[0] = 2`。即 `msgs = [摘要块, 确认, 单回合 43 条]` → `segs = [prior-summary(0..1)]`。**这条结论我完全同意。**

**不成立的部分(后果链 3 步错了 2 步)**:

推演报告说的写回,取 `S` = 旧摘要正文、`L = len(SummaryMsgPrefix+"\n"+S)`:

- 第 1 步:`runCompactOneShot` 拿 `segs` 做 digest,`digestMessage` 对摘要块返回 `"### 旧摘要(需要吸收并改写)\n" + truncMiddle(C, 4000)`(`compact_digest.go:76-79`)。**当 `L ≤ 4000` 时 `truncMiddle` 原样返回**(`compact_digest.go:187-195`),而 `digestUserMaxRunes=4000` 恰好等于报告自己说的「旧摘要此时 ≤4000 字」——所以**根本没有截断**。
- 第 2 步:digest 出来后还要 `withArchiveIndex`(`compact_run.go:65` → `compact_segments.go:268-300`)追加「[被压缩的原文存档]」+ 绝对路径行。于是新摘要正文 = 旧正文 **加上** `"===== 段 X =====" + "### 旧摘要…"` 标题 + 整个存档索引。
- 第 3 步:`applyCompactSummary` 的 `before/after` 是**同一个估算器**对 `[摘要块, 确认, kept…]` 前后各算一次(`compact_run.go:179`、`223`)。因为新摘要严格更长,`after > before` → 命中回滚 → `*messages = orig`,`res.Inflated = true`,`removed=0, covered=0`(`compact_run.go:223-231`)。
- 第 4 步:`host_adapter.go:150-158` 因此走 `applied.Inflated` 分支设 `note`,**继续往下落到 `168` 的 `compactMessages`**——真正降占用的是 `context.go:396-439` 的免费裁剪(把老工具结果就地占位化),这一步不需要摘要、也确实能把占用压下来。

所以报告写的「`removed=2`、主循环判 `removed>0` 认为成功、上下文一点没降、每轮把纪要截到 3000+1000」在常见情形(旧摘要 ≤4000 字)下**是反的**:结果是 `removed=0`(回滚)→ `agent/loop.go:563` 的 `removed > 0` 不成立 → 引擎走免费裁剪那条路。而「截到首 3000 + 尾 1000」只可能在「旧摘要 > 4000 字」时发生**一次**(之后内容已 ≈4000,再压只会变长 → 回滚),并且被截掉的中段原文正好在刚写出的 `archive/<prior-summary ID>.md` 与摘要尾部索引里,**是可回查的**。

**真实的残留问题(改写后的 P2 理由)**:
1. 「旧摘要 + 单回合长循环」形态下,oneshot/digest 这条主路径每轮都是空转:0 模型调用,但**每轮**仍会 `writeCompactArchive` 落盘一次(`compact_run.go:83` / `compact_segments.go:276`)、写一条 `inflated=true` 记录(`host_adapter.go:143-149`)、发一张卡片;
2. **当前回合的正文永远进不了摘要**——容量够大时(旧摘要 > 4000 字)才会压一次,且压的也只是旧摘要本身;
3. 当 `compactMessages` 的免费裁剪也无从下手(回合短于 `compactIntraTurnKeepMsgs+1=31` 条,或旧工具结果都已是短预览)时,压缩**彻底无效**而引擎每轮重试(`agent/loop.go:547`);
4. 附带一个用户可见的错误文案:此时卡片会在 `removed>0 && summary==""` 时写「摘要生成失败,旧消息已直接丢弃」(`host_adapter.go:119-121`),而同轮 loop 发出的 `context_compacted` 写的是「(仅清理旧工具结果,完整输出可按路径 read 取回)」(`agent/loop.go:572-574`)——**两个界面说法互相矛盾**(见新增 N1)。

**建议保留的修法**:报告的第 ① 条(`len(segs) == 0` 改成「除了 prior-summary 之外没有 turn 段」)是对的,值得做——它让当前回合能真正进摘要;第 ② 条(`covered > 0 || 摘要变化 || 估算下降` 才算成功)也有价值,但要注意「免费裁剪」本来就是合法成功路径,别把它判成失败;第 ③ 条(旧摘要不做 4000 字截断)在 digest 路径上代价很小,可以做。

## 3. 复核新增问题(原报告未覆盖)

### N1 [P2] 自动压缩卡片在「仅免费裁剪」时谎报「摘要生成失败,旧消息已直接丢弃」,并丢掉 `note` 里的真实原因

- **位置**:`host_adapter.go:113-126`(尤其 `117-121`)、`agent/loop.go:569-575`
- **现象**:卡片终态的 `defer` 只按 `removed > 0` 分档;当 `runCompactAgent` 返回 0(回滚/无可压缩/子 agent 失败)后由 `compactMessages` 的免费裁剪返回 `removed>0, summary==""` 时,卡片打印「已压缩:清理 N 条旧消息(摘要生成失败,旧消息已直接丢弃)」。而实际情况是消息一条没丢、只把老工具结果换了占位(`prune.go:83-111`,`toolResultPlaceholder` 还保留了缓存路径行)。上一段设好的 `note`(「子 agent 路径未完成(xxx),已改用快速摘要」/「压缩后占用没有下降…」)在这个分支被直接丢弃。
- **为什么是问题**:这是用户判断「压缩有没有吃掉我的历史」的唯一界面依据,而它在最常见的免费裁剪路径上给出最坏的说法(「旧消息已直接丢弃」),与同一轮 loop 发出的「(仅清理旧工具结果,完整输出可按路径 read 取回)」矛盾。用户在气泡里看到的和状态栏提示的是两件事。
- **置信度**:高(两处文案与分档逻辑都在上面)
- **建议**:卡片需要区分三种终态:有摘要 / 仅免费裁剪(`covered==0 && summary==""`)/ 摘要失败(`summary==""` 且确有整块回合被丢)。`compactMessages` 已经用 `coveredFront`、`compactedBlocks` 区分开了(`context.go:489-506`),把这几个字段一起回给卡片即可;`note` 在有 `removed>0` 时不要丢。

### N2 [P2] 子 agent 的「窗口兜底」回收不到 `tool_calls` 参数,且扣减用字符数当 token

- **位置**:`compact/agent.go:169-187`(尤其 `176`、`183`)、`compact/estimate.go:24-45`
- **现象**:阈值兜底只 `continue` 非 `role=="tool"` 的消息(`176`),而 `EstimateMessagesTokens` 是**会计入** assistant 的 `tool_calls` 参数(`compact/estimate.go:31-42`;`compactModelLLM` 把响应构造成 `[]map[string]any`,类型分支对得上)。子 agent 每写一次 `notes/`/`out/chapter.json`,`write` 的 `content` 参数就永久留在上下文里。第二处:`used` 的单位是 token(`170` 三处都是 `Estimate…Tokens`),扣减却写 `used -= CountRunes(c) - 20`(`183`)——对 ASCII 为主的工具结果(JSON 日志)会**多扣约 4 倍**,清理提前 break,实际占用仍在阈值之上。
- **为什么是问题**:这两点合起来正好拆掉了「子 agent 常驻占用与历史总长无关」这条契约的另一半(前一半「读完即占位」只覆盖 `read`,是原报告 P2-6)。模型写得多、写得长时,子 agent 的 `used` 会单调增长,而兜底清不掉 → 最终上游 400 → `compact/agent.go:189-193` 返回 error → 整条子 agent 路径作废、退回 `compactMessages`(等于放弃了分段压缩)。
- **置信度**:中高(机制确定;是否撞窗取决于模型写笔记的体量)
- **建议**:兜底时把「已过时的 assistant tool_calls 参数」也纳入回收范围(例如保留 `name` + 参数首尾各 N 字符);扣减改用 `estimateTextTokens(contentString(...))` 保持单位一致。

### N3 [P3] 同一段原话可能在摘要里出现两次:digest 路径下 `preserveUserVerbatim` 的去重失效

- **位置**:`compact_run.go:275-296`(尤其 `293` 的 `strings.Contains(existing, body)`)、`compact_digest.go:72-80`
- **现象**:`preserveUserVerbatim` 用「摘要正文里是否已逐字包含这条原话」做去重。但 digest 路径对用户消息做的是 `truncMiddle(content, 4000)`(`compact_digest.go:80`),超过 4000 字的长原话在 `existing` 里只剩首尾,`Contains` 判否 → 整条原话又被追加到摘要尾部。结果同一段内容的「截断版 + 全文版」同时进入摘要块。
- **为什么是问题**:①摘要块凭空变长,抬高 `compact_run.go:223` 触发回滚的概率(回滚本身无害,但这次压缩就白做了);②模型会在摘要里看到两段高度相似的文本,容易把「重复」当成两次不同的需求。
- **置信度**:中(需要「被压区间里有超过 4000 字的用户原话」)
- **建议**:去重判据改成与截断一致(先对 `body` 做一次同样的 `truncMiddle` 再 `Contains`),或在 digest 文本里为原话保留可识别标记。

### N4 [P3] 子 agent 路径把 `archive/` 落了两遍;失败/取消的运行从不剪 `notes/`

- **位置**:`compact_run.go:83`(`writeCompactArchive`)与 `compact_run.go:65`/`compact_segments.go:268-300`(`withArchiveIndex` 内部 `276` 行又调一次 `writeCompactArchive`)、`compact_run.go:167`(`pruneCompactNotes` 只在成功路径)
- **现象**:子 agent 成功时 `writeCompactArchive` 被调用两次:第一次是显式落盘(建沙箱前必须的),第二次在 `withArchiveIndex` 里。第二次会把每个段文件重新 `os.ReadFile` 比对一遍并重写 `segments.json`(`compact_segments.go:224-260`)。另外 `pruneCompactNotes`(`compact_segments.go:328`)只在成功返回前执行,取消/失败的运行留在 `notes/` 里的半成品笔记永远不会被清理——而笔记按内容哈希跨次复用,下次压缩会复用一份「上次没读完就中断」的笔记。
- **为什么是问题**:前一半是纯浪费(段多、段大时是几十 MB 的重读);后一半是「不可信的中间产物被当成可信输入」,与「读完即占位 + 笔记复用」的设计前提相冲突。
- **置信度**:高(代码路径确定)
- **建议**:`withArchiveIndex` 增加「archive 已写过」参数或复用返回的 `dir`;取消/失败路径也调一次 `pruneCompactNotes`(它本来就幂等)。

### N5 [P3] digest 路径把 vision 数组型 content 渲染成空,图在摘要里蒸发

- **位置**:`compact_digest.go:71-90`(只 `m["content"].(string)`)、`compact/estimate.go:25-41`(同样只认 `string`)
- **现象**:一条带图消息(`content` 是 `[]map[string]any` 的 text/image_url part 数组)在 `digestMessage` 里取出的 content 是空串,渲染成 `### 用户\n\n\n`;在 `compact/estimate.go` 里计 0 token。而 digest 的产物**可能就是最终摘要**(`compact_oneshot.go:67-78` 的 0 调用档)。
- **为什么是问题**:压缩后模型完全看不出「这段历史里有过一张图/一次看图结论」,而原消息此时已被删除。属于「压缩把一类内容静默吃掉」,与本子系统其它地方(preserve 原话、保留缓存路径)的设计取向相反。
- **置信度**:中高(机制确定;图片本就只活一轮,进入被压区间的概率不高)
- **建议**:digest 对数组型 content 至少输出「[附图 N 张]」占位,并在 `compact/estimate.go` 里按 part 计入(与 `agent.EstimateMessagesTokens` 对齐)。

## 4. 一句话总结

**这 4 条 P1 里,3 条可以直接进最终报告、1 条必须降级:P1-2(覆盖未接线)与 P1-1(超时被当取消)是「一字不改就能写进报告」的硬问题;P1-3(无上限重试)机制成立但证据要按 §2.3 收窄(读盘只在 verbatim 非空时发生、且存在「撞窗 400」这条自然刹车);P1-4(切段退化)的机制是真的、后果链是错的——常见情形下写回结果是 `inflated` 回滚 + 降级到免费裁剪,不是「反复把摘要截到 4000 字」,必须降为 P2 并按 §2.4 重写。P2 里 1 条要降级:P2-2(`afterTokens=0` 显示省 100%)的分支在生产调用点上不可达(segs 与 messages 始终同源),只需留一行防御性赋值;P2-6/P2-7 可降 P3,其余维持。**

**4 条 P1 的修复顺序:P1-2 排第一,P1-1 第二,P1-3 第三,P1-4(现 P2)第四。**

理由:P1-2 是唯一一条「静默产生不可信摘要 + 随后删除原消息」的路径,而它的补丁是一行(在 `compact_run.go:138-141` 的 `Validate` 闭包里加 `cov.Missing(segmentRels(segs))`),收益/成本比最高;P1-1 影响面同样大(压缩根本不发生、界面谎报)但根因单点、修法明确;P1-3 是成本事故入口,修法需要设计判断(「同因连续失败即终止」不与用户「不设上限」的要求冲突),因此排在需要拍板的第三位;P1-4 在后果被修正后属于「空转 + 文案错」,收益明显低于前三条。
