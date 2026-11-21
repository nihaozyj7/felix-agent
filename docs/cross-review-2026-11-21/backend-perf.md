# 后端性能审查发现

审查范围:`agent/stream.go`、`agent/loop.go`、`agent/parallel.go`、`agent/engine.go`、`agent/toolcontext.go`、`app.go`、`host_adapter.go`、`suggest.go`、`perf_setup.go`、`perfmon/`、`ctxlog/`、`agent/ctxlog_hooks.go`,并按调用链追读 `agent/judge.go`、`agent/truncate.go`、`agent/microcompact.go`、`context.go`、`compaction_merge.go`、`settings.go`、`agent/token_bias.go`。

方法:通读全部必需文件 + 生产日志取数(`%AppData%\Felix\logs\ctx-2026-11-*.jsonl`,18 份,600 请求 / 33544 轮;`perf-2026-11-*.jsonl`)。已用日志实测排除的项(不报):单轮请求前组装开销(round→att 前置耗时 p50 1ms / p90 2ms / p99 7ms,含每轮 `loadSettings`+DPAPI 解密),perfmon/ctxlog 写入(异步队列 + 非阻塞投递,热路径无锁等待),`emitStream` 的事件发送(不持 `seqMu`,Wails `Invoke` 为异步投递,不阻塞流 goroutine),事件载荷(只带增量 `Delta`,无累计重复)。2026-11-20 报告已覆盖或已修复项(git.commit 长尾、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断)不再重复。

## F1 摘要压缩同步阻塞 30–65 秒:压缩摘要请求未关闭思考,且压缩位于每轮模型调用之前

- 位置: `context.go:466`(`buildCompactionSummary`);调用链 `agent/loop.go` 每轮 `e.host.Compact` → `host_adapter.go` 的 `Compact` → `context.go:303` `compactMessages` → `compaction_merge.go:57` `mergeCompactionSummary`
- 类别: backend-perf
- 严重度: P2;置信度: high
- 证据:
  ```
  context.go:464-466
  	prompt := promptText("compaction", map[string]any{"Conversation": truncate(text, 30000)})
  	// 挂 ctx:用户停止生成时压缩请求一并取消
  	reply, err := callLLMWithCtx(ctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil)
  ```
  同一仓库里等价的「小任务模型调用」在 `suggest.go:65` 显式传了思考关闭参数,而这里的 extra 参数是 `nil`(请求体不带任何 thinking 字段,思考型模型按服务端默认开启思考):
  ```
  suggest.go:65
  	reply, err := callLLMWithParams(context.Background(), sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
  ```
  日志实证(`ctx-2026-11-19.jsonl`,同一请求 `id-1795072373854-23`,前一轮 `request` 记录显示 `threshold:70`、`ctxLimit` 走压缩):4 次 `compact` 记录 `ms` = 34317 / 38118 / 65231 / 30899,`before` = 120525 / 64746 / 60117 / 41297,`removed` = 98 / 30 / 167 / 102,`summaryOk` 全为 true。摘要输入已被 `truncate(..., 30000)` 截断,几十秒不可能是预填充,主要耗时在生成(默认思考)。
- 触发条件: 长工具循环中每轮判定 `estInput` 越压缩阈值即同步压缩(上述请求分别在第 46、98、122 轮触发)。凡跨多轮、上下文增长到阈值的长任务都会命中;按 `request_end.rounds` 的 p90=145 轮,长任务很常见。
- 影响: 压缩期间 agent 主循环停摆,前端收不到任何增量事件(无 thinking/text/tool 事件,只有一个压缩后才发的 `round`/`ctx_budget`)。该请求 `request_end.ms` = 912811,4 次压缩合计 168565ms ≈ 全部墙钟时间的 18.5% 是纯等待;而且压缩是「越线即压 → 继续跑 → 再越线」的模式,同一请求 14 分钟内连压 4 次(15:13:28、15:17:38、15:23:53、15:27:13),用户体感是任务反复无征兆卡住半分钟以上。压缩摘要用的是 `cfg.TitleModel`(本机为 `mimo-v2.6-pro` 这类可思考模型),但调用方没有关思考。
- 建议: 在 `buildCompactionSummary` 的调用里显式关闭思考(传 `thinkingParamFor(model, thinkingOff)`,与 `suggest.go` 同一写法),并给摘要调用单独设一个较短超时/输出上限;压缩开始前先 `Emit` 一个 `compacting` 事件,让前端提示「正在压缩上下文」,避免用户以为卡死。
- 验证方法: 读 `ctx-2026-11-*.jsonl` 中 `kind=compact` 的 `ms` 分布(上述 4 条可直接复现);或对比 `suggest.go:65` 与 `context.go:466` 两个调用的参数差异(前者带 thinkingOff,后者 nil);改完后对比同一对话压缩耗时。

## F2 流式 tool_calls 参数用字符串 `+=` 累积:单个大参数调用是平方级复制

- 位置: `agent/stream.go:680`(累积器结构见 `agent/stream.go:508-510`)
- 类别: backend-perf
- 严重度: P2;置信度: high
- 证据:
  ```
  agent/stream.go:680
  				acc.Args += tc.Function.Arguments
  ```
  ```
  agent/stream.go:508-510
  	type tcAcc struct {
  		ID, Name, Args string
  	}
  ```
  `acc` 是 `*tcAcc`(见 `tcMap[tc.Index]`),每次增量都把「已累积的整串 + 本次分片」重新分配并复制一次,复杂度 O(L²/c)(L=参数总长,c=单增量长度)。
- 触发条件: 单个 tool_call 的 arguments 很长且被上游拆成很多小增量下发。典型是 `write`/`edit` 携带整文件正文(几十~几百 KB 的参数),上游按 token 级分片(每片几十字节)推 `tool_calls[].function.arguments`。
- 影响: L=200KB、c≈30B 时,复制总量约 (200000)²/30 ≈ 1.3GB,且发生在流读取循环里——期间不读 socket、不 emit 事件,表现为流式输出卡顿数百毫秒到数秒并伴随 GC 抖动;参数越长越差(平方)。属静态推断:日志只记录 `tool_call.argHash`,没有参数分片大小,无运行时耗时证据。
- 建议: `tcAcc.Args` 改为 `strings.Builder`(累积器本身是指针,可原地改),在按 index 还原 `Resp.ToolCalls` 时取一次 `String()`;拼接逻辑与现有行为等价。
- 验证方法: 用 `httptest` 模拟 SSE,构造 200KB 的 arguments 按 30B 分片喂 `StreamLLM`,`-benchmem` 对比改动前后分配字节数与耗时;或直接对改动前后跑同一用例看总分配量。

## F3 每次回复收尾都在 `done` 之前同步做一次模型判定(默认开启),且未关闭思考

- 位置: `agent/loop.go:754-761`;被调方 `agent/judge.go:25-41`、超时常量 `agent/judge.go:15`
- 类别: backend-perf
- 严重度: P2;置信度: high
- 证据:
  ```
  agent/loop.go:754-755
  				judge := func() (bool, string) {
  					ok, why, jerr := JudgeAbnormalEnd(ctx, e.host.HTTPClient(), baseURL, apiKey, model, resp.Content, cfg.prompt(PromptJudge, nil))
  ```
  ```
  agent/loop.go:761
  				reason := abnormalEndReason(resp, cfg.AutoContinue, judge)
  ```
  `JudgeAbnormalEnd` 是同步非流式请求,超时 60s(`judgeTimeout = 60 * time.Second`),其请求体只含 `model`/`messages`/`stream`,没有关闭思考的参数:
  ```
  agent/judge.go:34-41
  	body := map[string]any{
  		"model": model,
  		"messages": []map[string]any{
  			{"role": "system", "content": sysPrompt},
  			{"role": "user", "content": "以下是助手回复的最后部分,请判断结尾是否被异常中断:\n\n" + truncate(lastText, 2000)},
  		},
  		"stream": false,
  	}
  ```
  开关默认开启:`settings.go:145` `AutoContinue: true`;判定门槛见 `agent/truncate.go:47`(`!autoContinue || judge == nil || len([]rune(resp.Content)) < autoContinueMinText` 时跳过)。
- 触发条件: 默认配置(autocontinue 开)下,正文长度达到 `autoContinueMinText` 的每一次正常回复收尾都会发生一次;硬截断与本地启发式规则命中时不会走到 judge(`truncate.go:38-49` 提前返回)。
- 影响: 用户看完最后一段正文后,`done` 事件被这次模型往返推迟:尾部延迟 = 一次完整非流式模型调用(实测同机 `mimo-v2.6-pro` 的普通非流式调用为秒级),最坏情况等满 60s 才收到 `done`(界面才从「生成中」切到完成态);对思考型模型还会额外产生一段推理 token,推高每次回复的成本。本机当前设置 `autoContinue:false`,因此日志里「最后一条 llm 记录 → request_end」的差值 p50=0.00s、>1s 的次数为 0——这正好反证该延迟只在开关开启时出现,不是测量噪声。
- 建议: 把判定移出关键路径——先发 `done`,再异步判定,结果只用于下一轮的续跑决策(或作为提示事件下发);确需同步时至少显式关思考(与 `suggest.go` 相同的 `thinkingParamFor(model, thinkingOff)`)并把 `judgeTimeout` 收到数秒级。
- 验证方法: 打开 `autoContinue` 后,对比最后一条 `think_end`/`text_delta` 事件与 `done` 事件的时间差(或用 `ctxlog` 里最后一条 `llm` 的 `t` 与 `request_end` 的 `t` 求差,当前关闭状态下该差值为 0.00s)。

## F4 微压缩只按「工具结果长度」决定参数瘦身,导致 write/edit 的整文件正文永不瘦身

- 位置: `agent/microcompact.go:89`(瘦身触发的门槛)、`agent/microcompact.go:130-131`(参数瘦身只在该分支内)、`agent/microcompact.go:71`(每轮重建 labels)
- 类别: backend-perf
- 严重度: P2;置信度: medium
- 证据:
  ```
  agent/microcompact.go:89
  		if len([]rune(content)) <= microCompactMinRunes {
  ```
  ```
  agent/microcompact.go:130-131
  				if n > microCompactArgsMinRunes {
  					next[k].Function.Arguments = microCompactArgsEmpty
  ```
  参数瘦身嵌在「该调用结果已被占位化」的分支里(结果长度 > `microCompactMinRunes=800` 才占位),因此结果很短的调用参数永远不会被瘦身。代码注释本身承诺覆盖写类工具(同文件 52-53 行:结果已占位的旧调用参数一并瘦身成 `"{}"`;AGENTS.md 也写了「write/edit 的整文件正文是历史膨胀的另一半」)——该承诺对 write/edit 并不成立。
  日志实证(`ctx-2026-11-*.jsonl` 全部 `tool_result` 记录):`write` 的 `rawChars` p50=33 / p99=101 / max=127;`edit` p50=25 / p99=119 / max=169。均远小于 800,永远不会进入占位分支 → 其参数(整文件正文)永不瘦身。
- 触发条件: 历史中存在参数超 `microCompactArgsMinRunes=200` 而结果很短的调用(write/edit 的常态);随后请求继续跑轮次(最近 K 轮之外的旧调用本应被微压缩,但实际只瘦身了结果长的 read/grep/run_command)。
- 影响: 每次 write/edit 的正文在之后的每一轮里都留在 `messages` 中:每轮至少被 `EstimateMessagesTokens` 扫 3 次(`agent/loop.go` 的 `estMsgs`/`estForCall`、`agent/ctxlog_hooks.go:303` 的 `round_end`),还要参与每轮 `json.Marshal` 组装请求体,并作为 prompt token 每轮向上游重复计费——一次 10KB 的 write ≈ 3k tokens,若写在请求中途且之后还跑 100 轮,就是 30 万 token 级的重复计费与重复序列化(与剩余轮数线性)。同一份未瘦身参数还会在每轮 `microcompact.go:71` 的 labels 重建里被 `toolCallLabel`(`microcompact.go:146-148` 的 `strings.Fields` + `[]rune(args)`)完整扫一遍并切一次 rune 切片。
- 建议: 把参数瘦身与结果长度解耦——对「已滑出最近 K 轮窗口」的 write/edit 调用,按参数长度(`microCompactArgsMinRunes`)单独判定并瘦身为 `"{}"`,同时保留一行「改过哪个文件」的摘要(文件名/首行)以免模型完全丢失线索;`toolCallLabel` 对超长参数只取前若干字节,避免整串 `strings.Fields` + `[]rune`。
- 验证方法: 读 `microcompact.go:85-135` 的条件嵌套即可确认参数瘦身只在结果占位分支内;结合日志 `tool_result` 的 `rawChars` 分布(写类工具结果 p99<200)可确认写类调用永不命中;或单测构造「write 参数 10KB + 结果 30 字符」的历史跑 `pruneOldToolResults`,断言参数未被改成 `"{}"`。

## F5 `Engine.Run` 正常结束时不调用 `cancel()`,每次请求泄漏一个 cancelCtx 子树

- 位置: `agent/loop.go:277-288`
- 类别: backend-perf
- 严重度: P3;置信度: high
- 证据:
  ```
  agent/loop.go:277-282
  	ctx, cancel := context.WithCancel(parent)
  	e.mu.Lock()
  	e.streams[req.RequestId] = cancel
  ```
  ```
  agent/loop.go:283-288
  	defer func() {
  		e.mu.Lock()
  		delete(e.streams, req.RequestId)
  		if e.convStream[req.ConvId] == req.RequestId {
  			delete(e.convStream, req.ConvId)
  		}
  ```
  `cancel` 只在 `engine.Stop` 里被调用(`agent/engine.go` 停止表取出后执行);请求正常返回(成功结束、报错退出、上下文超限退出)走 defer,只从映射里删掉 cancel,从不调用它。
- 触发条件: 每一次正常结束的请求(绝大多数请求都从此路径返回)。
- 影响: `context.WithCancel(parent)` 创建的子 context 一直挂在 App 生命周期的 `baseCtx` 上(见 `app.go` 的 `startup` 把 `baseCtx` 设为应用级 base),直到进程退出才被取消;`actx` 链在其上还叠了 7 层 `context.WithValue`(`agent/loop.go:301-309`、`916-931`),这些节点在请求结束后都无法被 GC 回收。量级为每次请求数十~数百字节,按每天数百次请求估算约 MB 级/万次请求,不会立刻爆但属于稳定泄漏;同时请求内派生的 ctx 生命周期被错误延长到进程结束,任何仍持有它的 goroutine 不会随请求结束收到取消信号。
- 建议: `defer` 里第一行补 `cancel()`(幂等,`Stop` 已调用过也无副作用),再删映射。
- 验证方法: 单测:让 `Run` 正常返回后检查其 `ctx.Err()` 是否非 nil(当前为 nil);或多次发起/结束请求后 `pprof` 对比 context 相关对象数/堆增长。

## F6 追问推荐:每条回复结束都额外发一次模型请求,且用 `context.Background()` 不可取消

- 位置: `suggest.go:65`;前端触发点 `frontend/src/App.vue:711-720`(`requestFollowups`,每次回复结束调用)
- 类别: backend-perf
- 严重度: P3;置信度: high
- 证据:
  ```
  suggest.go:65
  	reply, err := callLLMWithParams(context.Background(), sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
  ```
  默认开启:`settings.go:146` `FollowupSuggest: true`;前端在每条回复结束后调用绑定方法 `go.main.App.GenerateSuggestions(...)`(`App.vue:711` 起 `requestFollowups`),结果只按 token 决定是否采用。
- 触发条件: `followupSuggest` 开启(默认)时,每一条助手回复正常结束都会触发一次;快速连发消息、切换对话、点停止都不会中断已发出的那次请求。
- 影响: 用户每收到一条回复,后端就多一次完整非流式模型调用(与下一条消息的请求可并发),属于固定成本(输入为最近 5 条用户消息 + 上一条回复,输出几条短句);由于 context 是 `context.Background()`,只能等模型返回或客户端 120s 超时,前端丢弃结果但后端请求仍在跑并占用上游并发配额;连续快速对话时会叠加多条在途请求。
- 建议: 给 `GenerateSuggestions` 加一个可取消的 context(App 级 ctx 派生,新消息/停止/切换对话时 cancel),并给该调用单独设短超时(如 15–20s);输入侧已有 `slice(-5)`,可再按回复长度/是否有工具轮次决定是否值得请求。
- 验证方法: 读 `suggest.go:65` 与 `App.vue:711-720` 的调用时机;开启 followupSuggest 后连发两条消息,观察后端是否同时存在两个未完成的推荐请求(或用 `perfmon`/日志在调用前后打点),并验证停止生成后请求仍继续。
