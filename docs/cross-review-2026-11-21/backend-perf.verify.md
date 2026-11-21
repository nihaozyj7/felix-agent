# 后端性能分域 · 独立验证报告

- 验证者：独立复核（agent-8），非原审查员
- 仓库：bee-llm-chat，2026-11-21
- 验证方式：逐条 `read` 引用位置 ±60 行核对代码；`grep` 追调用点确认在生效路径；用 `%AppData%\Felix\logs\ctx-2026-11-19/20/21.jsonl` 独立取数复算（只读）；核对 Wails v2.15.0 依赖源码判断 context 行为；未修改任何源码。
- 判定口径：confirmed＝真实存在且描述准确；partial＝存在但严重度/根因/触发条件有偏差或影响远小于描述；refuted＝不存在/被其他机制规避（须写明实际实现）；unverifiable＝证据不足。

## 结论总表

| ID | 标题摘要 | 判定 | 修正后严重度 | 关键偏差 |
|---|---|---|---|---|
| A1 | 摘要压缩同步阻塞 30–65s；压缩在每轮模型调用前 | partial | P2 | 阻塞与耗时数据全部核实；但「耗时主要在默认开启的思考」不成立——本机摘要模型 `mimo-v2.6-pro` 不在任何 thinking 规则家族内，建议的 `thinkingParamFor(model, thinkingOff)` 对该请求是空操作 |
| A2 | 流式 tool_calls 参数用 `+=` 累积，O(L²) 复制 | partial | P3 | 代码属实；复制成本被摊薄在整个流式生成时长上，端到端影响远小于「卡顿数百毫秒到数秒」；复制总量亦应为 L²/(2c)（≈0.67GB 而非 1.3GB） |
| A3 | 每次回复收尾在 done 之前同步做一次模型判定 | confirmed | P2 | 行号、路径、默认开关、日志 p50=0.00s 全部复现；仅「关思考」这半条对未收录模型无效 |
| A4 | 微压缩按结果长度决定参数瘦身 → write/edit 正文永不瘦身 | partial | P3 | 机制核实（日志 write/edit 结果 p99 均 < 120 < 800，永不进占位分支）；但影响被拔高：参数不跨请求携带，且重复部分基本落在 prompt cache 命中前缀 |
| A5 | Run 正常结束不调 cancel()，每次请求泄漏 cancelCtx 子树 | refuted | none | 「不调 cancel()」属实，但**没有泄漏**：Wails 启动 ctx 是 `context.Background()` 派生、不可取消，Go 的 `propagateCancel` 对不可取消父 ctx 不做子登记，cancelCtx 与 actx 链在 Run 返回后不可达、被 GC；actx 的 valueCtx 层也从不挂在父 ctx 上 |
| A6 | 追问推荐每条回复多一次模型调用，且 `context.Background()` 不可取消 | confirmed | P3 | 代码、默认开关、前端触发点全部核实；「每条回复固定多一次」仅在开关开启且正常结束（done）时成立（默认开启） |

## 逐条证据

### A1 · partial（P2，位置核实为 `context.go:466`）

代码核实（全部吻合）：

- `context.go:438` `buildCompactionSummary` 定义；`:464` `prompt := promptText("compaction", ...truncate(text, 30000))`；`:466` `reply, err := callLLMWithCtx(ctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil)` —— `extra=nil`，请求体只有 model/messages/stream（`app.go:190-199`）。
- 对比 `suggest.go:65-66`：`callLLMWithParams(..., nil, thinkingParamFor(model, thinkingOff))`。
- 调用点在生效路径上且位于每轮模型调用之前：`agent/loop.go:484-501` 每轮估算 `estMsgs/estInput`，越阈值即 `e.host.Compact(ctxThreshold, ...)`（`:501`），随后才发本轮模型请求（`:552` 起）；压缩完成后才 `Emit` `context_compacted`（`:512`），压缩期间确实无任何事件。
- 链路 `host_adapter.go:84-86` `Compact → compactMessages`；`compaction_merge.go:57` 调 `buildCompactionSummary`。
- 摘要模型取 `cfg.TitleModel`（`context.go:365`；本机 `settings.json` 为 `mimo-v2.6-pro`）。

日志复算（`ctx-2026-11-19.jsonl`，请求 `reqId=id-1795072373854-23`，model=`mimo-v2.6-pro-ultraspeed`）：

```
{"kind":"compact","ms":34317,"before":120525,"removed":98,"summaryOk":true,"t":"2026-11-19T15:13:28.19"}
{"kind":"compact","ms":38118,"before":64746,"removed":30,...,"t":"2026-11-19T15:17:38.38"}
{"kind":"compact","ms":65231,"before":60117,"removed":167,...,"t":"2026-11-19T15:23:53.91"}
{"kind":"compact","ms":30899,"before":41297,"removed":102,...,"t":"2026-11-19T15:27:13.63"}
request_end: ms=912811, rounds=128
```

合计 168565ms / 912811ms = **18.47%** 墙钟；4 次跨度 13m45s —— 与发现描述逐字一致。**阻塞 30–65 秒的结论成立。**

偏差（根因/建议不成立的那一半）：

- `agent/stream.go:108-239` 的 `thinkingStrengthRules` 只收录 gpt/o3/o4/codex、deepseek、qwen、kimi/moonshot、glm/zhipu、doubao/seed、gemini、grok、claude 等家族；`ThinkingParamFor`（`:355-372`）对未匹配模型**返回 nil**。`mimo-v2.6-pro` 不含 `reasoner/thinking` 也不匹配任何 Key → 无论传 `thinkingOff` 还是传 nil，请求体完全相同。
- 因此「未关闭思考导致 30–65s」在**本机实际配置下无法成立**：摘要生成用不了关闭参数（代码层没有 mimo 规则），建议里的修法对该模型是空操作；`sumChars` 1718–3646 的输出量本身也足以解释数十秒生成耗时。
- 阻塞机制本身仍应修：`compacting` 事件提示、给摘要调用独立短超时/输出上限、以及避免「压缩完立刻再越线再压」的循环（本请求 14 分钟连压 4 次）。

### A2 · partial（P3，位置核实为 `agent/stream.go:680`，结构体 `:508-510`）

代码核实：`:508-510` `type tcAcc struct { ID, Name, Args string }`；`:511` `tcMap := map[int]*tcAcc{}`；`:680` `acc.Args += tc.Function.Arguments`。`+=` 每次重新分配并复制已累积整串，复杂度 O(L²/c) 属实。

偏差（影响量级）：

- 复制确实发生在读取循环内，但它是**摊薄在整段生成时间上**的：流式工具参数由模型按 token 逐步生成，L=200KB 约需数万 token、几十秒以上；每个增量只多做一次「拷贝当前长度」的 memcpy（L=200KB 时约 20µs），远小于增量到达间隔（毫秒级）。总复制量 ≈ L²/(2c)（L=200KB、c=30B 时约 0.67GB），全程摊到几十秒即每秒几 MB —— 不构成「流式输出卡顿数百毫秒到数秒」的量级。
- 原报告自己标注「属静态推断，无运行时耗时证据」，日志只有 `tool_call.argHash` 无法复核；按上述摊薄模型，实际收益主要是分配/gc 次数减少，用户可感知延迟收益很小。
- 改 `strings.Builder` 仍是正确且低风险的小优化，但按影响只值 P3。

### A3 · confirmed（P2，行号全部准确：`agent/loop.go:754-761`、`agent/judge.go:15/34-41`）

代码核实：

- `agent/loop.go:731` 无工具调用分支 → `:753` `if ctx.Err() == nil && autoContinues < autoContinueMax` → `:754-760` 构造 `judge` 同步调 `JudgeAbnormalEnd` → `:761` `abnormalEndReason(resp, cfg.AutoContinue, judge)`；`done` 事件在 `:800-805`，即判定完整跑完才发 done。
- `agent/judge.go:15` `judgeTimeout = 60 * time.Second`；`:34-41` 请求体仅 `model/messages/stream`，无 thinking 参数；非流式同步请求。
- 触发门槛：`agent/truncate.go:38-49`——硬截断与本地启发式优先返回（不调 judge），随后 `!autoContinue || judge == nil || len([]rune(resp.Content)) < autoContinueMinText(30)` 才跳过 judge。默认 `AutoContinue: true`（`settings.go:145`），故默认配置下「正常结束且正文 ≥30 字」的回复都会命中一次同步判定。

日志复算（`ctx-2026-11-19/20/21`，按 reqId 取最后一条 `kind=llm` 与 `kind=request_end` 的 `t` 差值，121 个请求）：**p50=0.00s、p90=4.71s**，与本机 `autoContinue:false`（`settings.json`）一致，反证「延迟只在开关开启时出现」成立。

偏差/备注：`JudgeAbnormalEnd` 同样拿不到 mimo 的关思考参数（同 A1 机制），但判定走的是当前对话主模型，对 deepseek/qwen 等已收录家族「不关思考会多烧推理 token」成立；核心问题（同步占关键路径、最坏 60s 才发 done）成立，维持 P2。

### A4 · partial（P3，行号全部准确：`microcompact.go:89/130-131/71/145-148`）

代码核实：

- `:89` `if len([]rune(content)) <= microCompactMinRunes { continue }`——只有 tool 结果正文 >800 字才进入占位候选；
- `:110-115` `prunedIDs` 只包含「本次结果被占位」的调用 id；`:126-134` 参数瘦身只对 `prunedIDs` 命中的调用执行（`:130-131`）→ 结果短的调用参数永不瘦身；
- `:71` 建 `labels` 时对前缀所有 tool_calls 调 `toolCallLabel`；`:145-148` 其中 `strings.Fields(args)` + `[]rune` 扫全串。机制描述属实。

日志复算（3 天 `tool_result` 记录，write+edit 共 1495 条）：

```
write: n=1239 p50=33 p99=72  max=92   count>800=0
edit : n=256  p50=28 p99=91  max=116  count>800=0
```

与发现给出的量级一致（原报告 p99=101/119 略高，可能是 18 天全量口径，结论不变）：write/edit 结果永远 <800，故其（可能几十 KB 的）调用参数**永不进入占位/瘦身分支**，「与注释 52-53 行承诺相反」的结论成立。

偏差（影响被拔高）：

1. **不跨请求携带**：`frontend/src/composables/useConversations.ts:226-232` 的 `toWailsMsg` 只发正文（`content`），普通请求的 history 不含 tool_calls/arguments；write 参数只在**单次请求的工具循环内**留在 `messages` 里（另见 `resumeHistory` 仅在「继续」续跑时物化已完成的工具轮次）。所以「写入后跑到会话结束都重复计费」不成立，只影响写之后、压缩之前的那一段轮次。
2. **重复部分基本在 cache 命中前缀**：日志长请求 `cacheRate` 0.98–0.99，重复发送同一前缀按缓存价计费，「30 万 token 级重复计费」按全价算显著高估。
3. `EstimateMessagesTokens` 对 10KB 级字符串的扫描是微秒级，`json.Marshal` 无论如何都要做，CPU 影响可忽略；`toolCallLabel` 的全串扫描也只在微压缩真正触发时发生。
4. 代码注释 `:107-109` 明确写了「只清结果本次被占位の调用——结果仍完整保留时清掉参数会让原文无从追溯」，属有意取舍而非单纯疏漏；发现指出的「write/edit 是历史膨胀的另一半」（AGENTS.md）确实未被该取舍覆盖，值得按 P3 修。

### A5 · refuted（verified_severity = none；位置 `agent/loop.go:277-297` 代码属实，结论不成立）

实际实现（逐段引用）：

- `agent/loop.go:277` `ctx, cancel := context.WithCancel(parent)`；`:279` `e.streams[req.RequestId] = cancel`；`:283-297` 的 defer 只做 `delete(e.streams,...)`、`delete(e.convStream,...)`、投递 `guidance_lost`，确实**没有** `cancel()`。
- `cancel` 只在 `agent/engine.go:41-48` 的 `Stop` 里被调用。全文件 grep 确认 `agent/loop.go` 只有 `:916` 的 `toolCtx, tCancel = context.WithTimeout(...)` 另一处 cancel 语义。

为什么「泄漏 cancelCtx 子树」不成立：

- `parent` 来自 `engine.SetBaseContext(ctx)`（`app.go:95-97`，Wails `startup(ctx)`）。当前依赖 **wails/v2 v2.15.0**（go.mod:10）的 `internal/app/app_production.go:31` 为 `ctx := context.Background()`，之后只叠 `context.WithValue`（同文件 38-89 行；v2.13.0/v2.14.0 同为 `context.Background()`）——**启动 ctx 不可取消**（`Done() == nil`）。
- 标准库 `context.WithCancel` 在 `propagateCancel` 中对 `parent.Done() == nil` 直接 return，**不会把子 cancelCtx 登记到父 ctx 的 children**。因此 `Run` 返回、`e.streams` 条目删除后，该 cancelCtx 及 `actx` 链没有任何可达引用，会被正常 GC。
- `actx` 的 7 层 `context.WithValue`（`:301-309`）只是 valueCtx 包装，valueCtx 从不向父 ctx 登记子节点，不可能被 `baseCtx` 持有——发现中「actx 7 层 valueCtx 永久挂在 baseCtx 上」不成立。
- 残余差异仅：`Run` 正常结束后其 ctx 的 `Err()` 保持 nil、`Done()` 永不闭合。但正常返回意味着请求内已没有等待该 ctx 的 goroutine（工具均同步执行、并行预取会 join），没有实际影响。

结论：这是一处「可以补 `cancel()` 的代码卫生问题」，但**不是泄漏**；按发现描述的机制（挂载在 App 级 baseCtx、无法 GC、MB 级/万次请求）判定 refuted。若未来给 `baseCtx` 换成一个可取消的父 ctx，该问题会立刻变成真实泄漏，建议顺手补 `defer cancel()` 仍合理。

### A6 · confirmed（P3，位置 `suggest.go:65`、`frontend/src/App.vue:711-720`/`:978`）

代码核实：

- `suggest.go:65` `callLLMWithParams(context.Background(), sharedLLMClient120(), ...)`——不可取消；客户端上限 120s（`app.go:163-168`）；`GenerateSuggestions` 内部只读 `cfg.FollowupSuggest`/apiKey/model（`suggest.go:40-56`），默认 `true`（`settings.go:146`）。
- 前端 `App.vue:708-728` `requestFollowups`：`clearFollowups` → `:711` 开关判断 → `:720` 调 `go.main.App.GenerateSuggestions(...)`，结果按 `followupTokens` 令牌决定是否采用（`:721-727`，仅丢弃结果，不中断后端请求）；触发点 `:978` 在 `case 'done'` 内每条回复正常结束时调用。
- 因此「每条回复结束多一次完整非流式调用、停止/新消息/切换对话都不会取消、快速连发会叠加在途请求」均属实；「每条回复固定多一次」的准确口径是「开关开启（默认）且正常 done 时」。

## 验证方法与可复现命令

- 代码：`read` 引用区间（`agent/loop.go:250-370/440-570/690-820`、`context.go:270-471`、`agent/stream.go:340-449/480-720`、`agent/microcompact.go` 全文、`agent/judge.go` 全文、`agent/truncate.go` 全文、`prune.go`、`compaction_merge.go`、`suggest.go`、`App.vue:676-745/958-982`、`useConversations.ts:150-262`）。
- 日志：`Select-String`/`ConvertFrom-Json` 读 `%AppData%\Felix\logs\ctx-2026-11-{19,20,21}.jsonl`，复算 compact `ms`、request_end 差值 p50、write/edit `tool_result.rawChars` 分位。
- Wails context 行为：读 `C:\Users\Easecat\go\pkg\mod\github.com\wailsapp\wails\v2@v2.{13,14,15}.0\internal\app\app_production.go`，三版均为 `context.Background()`。

## 对根目录历史报告的重复性说明

`性能审查报告-2026-11-20.md` 已覆盖项（git.commit 长尾、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断）与本次 A1–A6 无重叠；未发现「历史已修复项被当新问题」的情况（`duplicate_of` 均为空）。
