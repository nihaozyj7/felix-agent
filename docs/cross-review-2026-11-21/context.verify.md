# 上下文管理 · 独立复核（context.verify）

> 复核对象：`context.md`（F1–F8）与同域并入的 2 条（C6 microcompact 滞回、C10 切模型窗口重置）。
> 基线：HEAD `e524ff4`；复核方式：只读代码 + 只读应用日志（`%AppData%\Felix\logs\ctx-*.jsonl`），未改任何源码。
> 行号以当前 HEAD 的 read 结果为准；结论口径：confirmed / partial / refuted / unverifiable。

## 结论总表

| ID | 结论 | 复核后严重度 | 一句话 |
|----|------|--------------|--------|
| C1 | confirmed | P1 | 单 user 回合的长循环在 `compactMessages` 早退，摘要/免费裁剪/超窗自救全部 removed=0，确实存在 |
| C2 | partial | P2 | TitleModel 默认空为实、压缩退化为丢弃为实；但「已摘要化」文案只在被删消息含落盘路径时错误，且丢弃是既有测试显式接受的降级路径，严重度应降 |
| C3 | confirmed | P2 | 新摘要只经 `context_compacted` 事件送出，`*messages` 不插入，同 Run 拿不到 |
| C4 | confirmed | P2 | 摘要块与下一条未覆盖 user 合并；`summaryText` 吞正文、`coveredFront` 口径错位，静态推演成立 |
| C5 | confirmed | P2 | 两处 Compact 后 `roundMsgStart` 未修正，后续 microcompact 的 upto 偏大，存在时依赖触发（同 Run 再越线） |
| C6 | confirmed | P2 | 滞回假设在「最近 15 轮本身已超阈值」时不成立；应用日志有 9 次 prune 的实测佐证 |
| C7 | partial | P2 | 估算确实不计 `reasoning_content`；但全局 token_bias 用含 reasoning 的真实 prompt_tokens 校准并折算阈值，系统性偏差被大部分吸收，描述的影响被放大 |
| C8 | confirmed | P2 | 摘要输入 `truncate(text, 30000)` 只留头部，最近/最关键的被删尾部进不了摘要 |
| C9 | confirmed | P2 | AGENTS.md 注入无任何上限、`memoryBudget` 只管 MEMORY.md/global，仅 memory 工具写入路径强制 |
| C10 | confirmed | P2 | 运行中切模型把 ctxLimit 重置为 `DefaultContextTokens`，Go 侧没有前端内置窗口表，未配置模型时预算口径骤降；触发面比描述窄 |

日志抽样说明：4 天 `ctx-*.jsonl` 共 59443 行 / 200 次请求、9377 次 LLM 调用，其中 `compact` 仅 4 次、`prune` 仅 9 次，未出现 `context_overflow`；4 次 compact 全部 `summaryOk=true`。这说明 C1/C2 的代码路径真实但触发频率低（该用户窗口 380K、阈值 80%、且已配置 titleModel），不能据此推断影响量级。

---

## C1 单 user 回合长循环无法压缩 —— confirmed / P1

- 代码与描述一致：
  - `context.go:219` `if role == "user" && len(cur) > 0 {`——回合只在 user 处切块；
  - `context.go:320-323` `removable := turns[start:]` / `if len(removable) <= compactKeepTurns { return 0, 0, "" }`（`compactKeepTurns = 2`，context.go:48）；
  - `agent/loop.go:680` 超窗自救 `e.host.Compact(...)`，`removed > 0` 才 `continue`，否则落到 `agent/loop.go:689` 发 `error: 模型调用失败:` 并 return。
- 关键补充：前端 `toHistory`（`frontend/src/composables/useConversations.ts:256-262`）只发送 user/assistant 纯文本，工具往返只在本次 Run 内追加。因此「一条用户消息发起的长工具循环」在引擎里 `splitMessageTurns` 只有 1 个回合，`removable=1 <= 2` 必然早退；阶段① `pruneToolResults`（context.go:330-345）也不可达。描述准确。
- 唯一缓解确实是 microcompact（`agent/loop.go:453-459`）：它只占位 15 轮之外的旧结果，不删结构、不摘要；当「最近 15 轮 + 固定开销」本身仍超窗口时无效，此时超窗自救因 `removed==0` 直接失败。
- 日志侧：该用户窗口 380K，未观测到该故障；但代码路径无其他兜底，判定成立。严重度保留 P1（长任务中途中止且三条自救路径全部失效），但实际触发需 128K 级窗口 + 长回合，属可靠性缺陷而非普遍故障。

## C2 摘要依赖可选 TitleModel 默认空 —— partial / P2

- 属实部分：`context.go:364-372` 只当 `cfg.TitleModel != ""` 才调 `mergeCompactionSummary`；`settings.go:119-149` `defaultSettings()` 不含 TitleModel；`frontend/src/composables/useSettings.ts:22` 默认 `titleModel: ''`；`stream.go:90-93` GenerateMeta 同样依赖它。默认新装确实「压缩无摘要」。
- 需要修正的点：
  1. 文案错误有条件：`context.go:380-387` 只有被删消息里出现 `[结果已保存]` 路径时 summary 才非空；否则 `agent/loop.go:505-507` 会正确显示「摘要生成失败,旧消息已直接丢弃」。不是任何默认压缩都会显示「已摘要化」。
  2. 「压缩退化为直接丢弃」是既有测试显式接受的路径：`context_test.go:208` `cfg := Settings{} // TitleModel 空 → 摘要生成失败,降级为直接丢弃`，`context_test.go:229-231` 断言 summary==""。即这是设计内降级，真正的新问题是「默认设置即落入该降级且无兜底」+「路径索引使其显示已摘要化」。
  3. 建议本身成立：`suggest.go:49` 的 `resolveModel(in.Model, cfg)` 是现成兜底模式，压缩模型可复用。
- 结论：问题真实存在，但 P1 偏高、UI 误导的触发条件比描述窄；降为 P2。

## C3 摘要从不写回 messages —— confirmed / P2

- `context.go:389-401` 重组只拼接 `turns[:start]`（旧摘要块）+ 未删除回合，`summary` 作为返回值；`*messages = agent.MergeAdjacentUsers(merged)` 后不插入新摘要消息。首次压缩 `start==0` 时摘要块为空，本 Run 后续轮次完全看不到本次摘要。
- `agent/loop.go:501-516`：摘要只进 `context_compacted` 事件的 `Summary` 字段，前端 `App.vue:1127-1131` 仅在 `coveredCount>0` 时回写会话 `compacted`，供下一次请求使用。描述与影响（同 Run 内「只删不摘」，下次请求才兑现）准确。
- 无历史修复项，非重复。

## C4 摘要块与未覆盖 user 合并导致口径错位 —— confirmed / P2

- 链路成立：`agent/context.go:77-78` 摘要块作为首条 user 注入 → `mergeAdjacentUsers` 在 `agent/context.go:443-447` 把紧随其后的未覆盖 user 拼成一条（`context_test.go:372-382` 明确断言「摘要块与 q2 合并」、其后是 a2）。
- 于是下一次压缩 `context.go:367-368` 的 `oldSummary = summaryText(turns[0][0])` 取到「旧摘要 + 被吞的 user 正文」；`context.go:375` `coveredFront = countFrontMessages(removedMsgs)` 只算被整块删除的消息，不含被摘要块吸收的 user。
- 推演核对（以 history=[U1,A1,U2,A2,U3,A3,U4,A4]、prompt=U5 为例）：第一次覆盖 U1/A1（count=2）；下次请求摘要块与 U2 合并、`start=1`，可压缩的首个回合是 U3/A3，移除后 `coveredFront=2` → count=4。前端按 count 跳过 U1..A2：**U3/A3 被重复发送**（已进摘要），而 **A2 既不进摘要也不再发送**（它是摘要块所在回合的 assistant，永不参与压缩）；这正是「错位 + 丢一条 assistant」的实证推演。
- oldSummary 吞 user 正文、摘要膨胀与提前触发 rollup 均成立。P2 合理。

## C5 压缩后 roundMsgStart 未作废 —— confirmed / P2（时依赖）

- `agent/loop.go:396` `roundMsgStart = append(roundMsgStart, len(messages))` 记压缩前长度；两处 `Compact` 之后（`agent/loop.go:501-504`、`680-681`）只重置 `pendingVisionIdx`，未修正 `roundMsgStart`；唯一使用点 `agent/loop.go:453-454` 的 `upto` 因此整体偏大。
- `agent/microcompact.go:57-59` `if upto > len(msgs) { upto = len(msgs) }`：当偏移量超过压缩后的实际长度时，边界被夹到末尾，最近 15 轮乃至上一轮刚产生的工具结果都会进入候选（再叠加 `microCompactMinRunes=800` 筛选）。
- 触发条件：同一次 Run 内压缩后再次越过 `pruneThreshold`（`pruneThreshold = max(阈值%, 窗口 10%)`）。压缩后水位通常回落，因此是「时依赖」而非必然；但长 Run 里可重现。描述中的「可能」措辞准确，P2 保留。

## C6 microcompact 滞回假设失效 —— confirmed / P2

- 机制成立：`agent/loop.go:453-459` 每次 `realInput >= pruneThreshold` 且轮数 >15 就调用 `pruneOldToolResults(..., minBatch=1)`；边界 `roundMsgStart[len-15]` 每轮右移，一旦「最近 15 轮 + 固定开销」自身已高于水位，清完仍在水位之上 → 下一轮又只多出一个滑出窗口的候选，形成「每轮改写历史前缀」。
- 实测日志佐证（`ctx-2026-11-19.jsonl`，reqId `id-1795072373854-23`，threshold=89600）：第 26/40/46/68/76/82/84/91/92 轮共 9 次 prune，其中第 76 轮 `pruned=3, savedRunes=3034`、84 轮 `pruned=1, savedRunes=1842`、91 轮 `pruned=1, savedRunes=918`、92 轮 `pruned=1, savedRunes=3073`，`realTok` 在 89607~100671 间反复越线——正是「清到底后水位不再回落、每轮啃一个小候选、持续改写前缀」的表现，注释承诺的滞回在此场景不成立。
- 修正：并非严格「每轮」，两次 prune 之间有 1~8 轮间隔（水位需重新越过阈值），但 90 轮内 9 次改写的频次与「微小收益 × 前缀失效」的定性成立。成本量级（30 轮≈1M token 当量）是静态估算、不能由本机日志直接证实，故保留 P2 而非更高。

## C7 估算不计 reasoning_content —— partial / P2

- 事实成立：`agent/context.go:350-395` 的 `EstimateMessagesTokens` 只遍历 `content` 与 `tool_calls`，无 `reasoning_content` 分支；`agent/loop.go:812-815` 每轮把 `resp.Reasoning` 写回 assistant 消息并随历史回传（`agent_flow_test.go:156` 断言必须回传）。所以估算器对每段 thinking 计 0。
- 影响被高估：`agent/token_bias.go:48-69` 的 `CalibrateTokenEstimate` 用真实 `usage.prompt_tokens`（含 reasoning）与整段估算求 ratio，EMA 更新全局 bias；`resolveEstThreshold`（loop.go:83-88）与 `computeMsgBudget`（loop.go:109-118）都用 bias 折算阈值/预算，`SetContextPressure` 的分母 msgBudget 同样被 bias 缩小。因此「reasoning 越来越长」造成的系统性低估会被 bias 吸收并表现为更早触发压缩，只剩 3~5 轮的 EMA 滞后 + 首轮无样本。真实日志中 `llm.ratio`（promptTok/estSent）未出现随轮次单调攀升到失控的形态（如 11-21 02:06 一条 56 轮请求 ratio=1.33、cacheHit 97.6%）。
- 结论：代码事实确认，但「20~60k token 漏计 / 窗口 15%~47% / 形成正反馈」是按未校准估算推的，严重度与量级描述偏差明显，降为 partial（仍值 P2：增加 reasoning 单项计入可减小 EMA 滞后）。

## C8 摘要输入头部截断 —— confirmed / P2

- `context.go:464` `truncate(text, 30000)`；`app.go:242-247` `truncate` 只保开头（`string(r[:n]) + "…"`）；`text` 由被删回合按时间正序拼接（context.go:438-459，tool/assistant 各 800 字、user 全量）。一旦触顶，丢掉的正是紧邻保留上下文的尾部（最近状态/待办/路径），与 `prompts/compaction.md` 要求相反。
- 现有 `buildCompactionSummary` 里 user 消息不截断，长 user 正文会让触顶更早，描述成立。无历史修复项。

## C9 AGENTS.md 注入无上限 —— confirmed / P2

- `memory.go:62-87` `workspaceMemory` 原样拼接 `readWorkspaceFile(ws, agentsFile)`（`memory.go:31-40` 无长度限制）；`memory.go:96-105` `memoryBudget` 仅对 `MEMORY.md`/`global_memory.md` 返回预算，AGENTS.md 返回 0；预算只在 `appendMemoryFile`（memory.go:131-133）与 `replaceMemoryLine`（memory.go:255-257）强制，直接编辑文件可绕过。`host_adapter.go:94-117` 把这段原样并入 system prompt。
- 后果链成立：`agent/loop.go:329` fixedTokens 上冲 → `computeMsgBudget` 有 20% 窗口下限（loop.go:114-116）、`compactTarget` 被夹到 0（loop.go:497-499），固定开销过大时压缩无法把请求压进窗口，最终表现为请求 400 / 「模型调用失败」。
- 触发需用户放入超大 AGENTS.md（200KB 例子极端，但 30~60KB 已显著侵蚀 128K 窗口），属防御缺失而非日常缺陷；P2 合理。

## C10 运行中切模型重置窗口 —— confirmed / P2（触发面偏窄）

- `agent/loop.go:401-416`：`ctxLimit = DefaultContextTokens`（409-411），随后 `ContextOverrides` 仅在 `s.ModelContexts[model]` 有配置时覆盖；`host_adapter.go:125-141` 未配置返回 0 → 引擎停在 131072。Go 侧确实没有内置窗口表（全仓 grep 仅 `frontend/src/utils/context.ts:17-48` 有 `MODEL_CONTEXT_TABLE`），前端请求起始值来自 `resolveContextLimit`（context.ts:93-95），切模型后不会回传。
- 测试把该行为固化为预期：`active_model_switch_test.go:104-113` 断言新模型未配置时 `ctx_budget` 回落到 `131072`——说明是刻意「不沿用旧窗口」，但对内置表可识别的 1M 模型就是低估。
- 触发面修正：`SettingsModal.vue:480-497` 在 UI「添加模型」时会把内置表的输入上限写进 `modelContexts`，因此经界面新增的模型一般有配置；未配置主要是旧配置/手改配置模型。加上 `StatusBar.vue:58-70` 的 `budgetStale` 会在下一轮提示「后端口径待下一轮刷新」，前后端不一致是可见的。影响（本 Run 内按 91.7K 线做破坏性压缩）真实但触发窄，P2 保留，建议把内置表收敛为 Go 侧单一来源。

---

## 复核备注

1. 未修改任何源码，只新增本文件；`git status` 仅 `.felix/` 与 `docs/cross-review-2026-11-21/` 未跟踪。
2. 未发现与基线列出的历史已修复项（git.commit 长尾分段、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断）重复；C5/C6 涉及近期微压缩改动（97d8f69/19474ed/b37f7c3），但那些改动处理的是别的失效模式，不是本条的替代修复。
3. 日志仅作频次/现象佐证：4 天 200 次请求只有 4 次 compact、9 次 prune、0 次 overflow，C1/C2 在本机是低概率路径，结论主要基于代码路径自洽性。
