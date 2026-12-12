# 代码审查报告 — Agent 引擎与提示词层

> 审查范围:`agent/` 包全部非测试文件(engine.go、loop.go、stream.go、host.go、context.go、context_pressure.go、prompt.go、parallel.go、microcompact.go、overflow.go、token_bias.go、tool_schema_budget.go、toolcontext.go、types.go、config.go、ctxlog_hooks.go、guidance.go);根包 agent.go、host_adapter.go、stream.go、stream_model.go、thinking_caps.go、context.go(注:`CompressContext` 一侧留给 compact 维度)、guidance.go、promptstore.go、prompts_api.go、prompts_vars.go、prompts/default.md
> 审查者:协同 agent(引擎与提示词层)
> 审查时间:2026-12-12

## 0. 范围与方法

**读完全文的文件**

- `agent/engine.go`、`agent/host.go`、`agent/config.go`、`agent/types.go`、`agent/guidance.go`、`agent/overflow.go`、`agent/parallel.go`、`agent/microcompact.go`、`agent/prompt.go`、`agent/token_bias.go`、`agent/tool_schema_budget.go`、`agent/context_pressure.go`、`agent/toolcontext.go`、`agent/ctxlog_hooks.go`(以上均全文读完)
- `agent/loop.go`(1056 行,分段读完,主循环 312-1055 逐行过)、`agent/stream.go`(787 行,重点是 `StreamLLM` 的 400-780)、`agent/context.go`(消息组装、估算与图片降级部分全文)
- 根包:`host_adapter.go`、`stream.go`、`stream_model.go`、`thinking_caps.go`、`guidance.go`、`agent.go`、`promptstore.go`、`prompts_api.go`、`prompts_vars.go`、`prompts/default.md`(全文逐段)、`readcache.go`、`workspace_dirty.go`(后两个用于判断并发预取是否与其共享状态冲突)

**读了相关片段但未读完的文件**

- `tools.go`(1-620 行 + `builtinToolSchemasFor` 附近)、`tools_extra.go`(全 700 行)、`memory.go`(1-160、230-327)、`web_fetch.go`、`background.go`(415-470)、`collab_wait.go`(500-601)、`collab_tools.go`(grep 参数 schema)、`settings.go`(只查 `CompressThreshold` 校验)、`command.go`(只查 timeout/workdir)
- 前端只看了与本维度耦合的三处:`frontend/src/composables/useConversations.ts` 的 `toHistory`/`resumeHistory`(判断「继续」的历史重建)、`frontend/src/App.vue` 的 `continueReply`、`frontend/src/components/SettingsModal.vue` 的压缩阈值滑块(用于验证 P1 的触发路径)

**有意跳过**

- `compact/`、`compact_run.go`、`compact_api.go` 内部逻辑(压缩实现细节属 compact 维度;本文只审「引擎什么时候、以什么参数调用 `host.Compact`」)
- `collab*.go` 的业务逻辑(协同维度),只核对了「协同 agent 复用同一个 Engine → 与主对话并发」这一点对包级全局量的影响
- 前端渲染/样式/事件消费逻辑(前端维度)

**方法**:逐行阅读 + 数据流追踪(loop → StreamLLM → tool 执行 → FeedResult → messages 回填)+ 提示词文件与实现逐条对照(每个 `tool.*` 段的参数名/枚举/默认值/上限都回到 schema 与 handler 核对)+ 键集检索(`ContextPressure()`/`CompactToolSchemas()`/`prefetch`/`ToolAskConfirmed`/`pendingImages` 等)+ 读测试判断约束是否被兜住。**未运行任何构建或测试命令**(按派单要求只做只读审查),所有结论来自源码与测试源码的静态阅读。

## 1. 结论摘要

引擎层整体是**高水位实现**:循环检测、token 估算在线校准、流完整性三态、消息序列不变式(摘要块 + 固定 ack + tool_calls 配对)、图片「只活一轮」+ 请求体护栏,这些容易被踩烂的地方都做对了,而且注释里写清了「为什么」,多数坑有测试兜住。提示词与实现的对照结论也偏正面:`tool.*` 段的参数名、枚举、默认值与上限基本逐条对得上,「每个内置工具有段」「无幽灵段」「tool.shell 不随 shell 名漂移」都有测试守着。

最要紧的三件事:**①压缩阈值没有下限**——前端滑块 `min=0`、后端校验只拦 `<0`,阈值落到 0(或低于固定开销的百分比)后 `estInput > 0` 恒真,**每轮工具调用都会跑一次完整的压缩子 agent**(分钟级 + 真金白银),这是唯一一条我认为够 P1 的问题;**②包级可变状态被并发 agent 共享**(`contextPressureBits`/`schemaCompactBits`)——协同 agent 是设计上并行跑同一个 `Engine`,主对话的工具结果预览长度与工具描述精简档位会被别的 agent 覆盖,后果是上下文里的工具描述来回翻面(每次翻面都让 prompt cache 整段失配);**③SSE 解析把非 `data:` 行整行丢弃**,上游 200 + JSON 错误体(或干脆不支持 `stream:true` 的网关)会被降级成「响应流提前断开」重试 4 次,真实错误信息一个字都到不了用户手里,且每次重试都是一次上游已计费的完整补全。

## 2. 问题清单

### [P1] 压缩阈值没有下限:设成 0 后每一轮工具调用都会触发一次完整压缩

- **位置**:`agent/loop.go:497`、`agent/loop.go:546`、`agent/loop.go:549`、`settings.go:271`、`frontend/src/components/SettingsModal.vue:1284`
- **分类**:输入校验
- **现象**:压缩阈值来自设置 `CompressThreshold`,后端只拒绝 `<0` 或 `>100` 的值(0 放行),前端滑块 `min="0"`。引擎每轮把阈值换算成 token 线 `thresholdTokens = ctxLimit * thresholdPct / 100`,判定条件只有 `estInput > estThreshold` 与 `estMsgs > msgBudget` 两条,没有任何下限保护(`msgBudget` 有 20% 窗口的兜底地板,阈值线没有)。
- **证据**:
  ```go
  // agent/loop.go:496 附近
  thresholdTokens := int(float64(ctxLimit) * thresholdPct / 100)
  ...
  estMsgs := EstimateMessagesTokens(messages)
  estInput := estMsgs + fixedTokens
  estThreshold := resolveEstThreshold(thresholdTokens, TokenEstimateBias())
  overThreshold := estInput > estThreshold
  overBudget := estMsgs > msgBudget
  if overThreshold || overBudget {
      ...
      if removed, covered, summary := host.Compact(ctxThreshold, req.ConvId, baseURL, apiKey, &messages, compactTarget); removed > 0 {
  ```
  ```go
  // settings.go:271
  if cfg.CompressThreshold < 0 || cfg.CompressThreshold > 100 {
      cfg.CompressThreshold = 70
  }
  ```
- **为什么是问题**:阈值 0 → `thresholdTokens=0` → `estThreshold=0` → 只要有 system prompt 与工具 schema,`estInput` 恒大于 0 → `overThreshold` 恒真 → **每一轮进模型之前都调一次 `host.Compact`**。根包 `Compact` 的常规路径是「压缩子 agent」(自己的工具循环、自己读段写产物,AGENTS.md 写明不设轮数/token/墙钟上限),也就是每轮多花几分钟与一次完整的模型会话;压缩完历史变短但 `estInput` 仍 > 0,下一轮再压,永不收敛。触发路径完全可达:用户在设置里把滑块拖到最左(很自然会理解成「关闭自动压缩」)即进入该状态,且没有任何提示。即便不设为 0,只要**阈值百分比 × 窗口 < 固定开销**(例如 1M 窗口配 1%、或 AGENTS.md 特别大的工作区配 5%),同样常真。
- **置信度**:高(判定条件与设置校验都在上面的行内;根包 `Compact` 走子 agent 路径见 `host_adapter.go:108-140`)
- **建议**:在引擎侧给阈值线加下限,和 `pruneThreshold` 一样兜底,例如 `if floor := fixedTokens + ctxLimit/10; thresholdTokens < floor { thresholdTokens = floor }`;同时在 `ContextOverrides`/设置校验里把 0 解释成「关闭自动压缩」并在状态栏明示,而不是当成「一直压」。

### [P2] 并发 agent 共享包级「上下文压力 / 工具描述精简」开关,主对话与协同 agent 互相覆盖

- **位置**:`agent/context_pressure.go:19`、`agent/tool_schema_budget.go:21`、`agent/loop.go:388`、`agent/loop.go:391`、`agent/loop.go:590`、`context.go:159`、`tool_schema_compact.go:41`、`collab_run.go:469`
- **分类**:并发安全
- **现象**:引擎把「当前上下文压力」与「工具描述要不要精简」做成 `agent` 包的原子全局量,`runWith` 每轮 `SetContextPressure(...)`,请求开始时 `SetCompactToolSchemas(...)`;根包在**所有**对话的工具结果回填与工具 schema 组装里读这两个全局量。协同 agent 复用同一个 `Engine.runWith`(只换宿主),因此它与主对话、以及同进程的其它对话都在写同一对全局量。
- **证据**:
  ```go
  // agent/context_pressure.go:19
  var contextPressureBits atomic.Uint64
  // agent/tool_schema_budget.go:21
  var schemaCompactBits atomic.Bool
  ```
  ```go
  // agent/loop.go:387 附近
  if schemaNeedsCompact(tools, ctxLimit) {
      SetCompactToolSchemas(true)
      tools = host.ToolSchemas(disabled, model)
  } else {
      SetCompactToolSchemas(false)
  }
  ...
  // agent/loop.go:589 附近
  if msgBudget > 0 {
      SetContextPressure(float64(estForCall-fixedTokens) / float64(msgBudget))
  }
  ```
  ```go
  // context.go:159 (宿主侧读)
  func dynamicPreviewChars() int {
      p := agent.ContextPressure()
  ```
- **为什么是问题**:后写者赢。具体两个后果:①主对话上下文只用了 20%,一个跑到 95% 的协同 agent 把自己那轮的压力写成 1,主对话这一轮的工具结果按 `previewMinChars` 截短(模型拿不到细节,只能重跑工具);②`schemaCompactBits` 在请求开始设一次,但 **运行中切模型**(`agent/loop.go:465` 重新 `host.ToolSchemas`)与其它对话的 `host.ToolSchemas` 都读当时全局值 —— 工具描述整段翻面等于改了 system 之后的稳定前缀,按 `token_bias.go` 与 memory.go 里自己写的缓存论证,该轮 prompt cache 从工具区之后整段按未命中价重算。协同 agent 与主对话并行是本项目**设计上必然**的用法(不是边角场景)。
- **置信度**:高(代码路径明确;后果的量化程度属估计)
- **建议**:把这两个量挪进 `runWith` 的局部:`Host` 增加 `ToolSchemas(disabled, model, opts)` 一类的参数把「精简档位」显式传下去;压力则改为随 `actx` 传递(例如 `agent.ContextPressureOf(ctx)`),`FeedResult` 已经能拿到工具 ctx,读 ctx 值即可,不必用包级原子量。

### [P2] SSE 解析丢弃非 `data:` 行:200 + JSON 错误体/非流式网关被当成「流提前断开」重试 4 次,真实错误丢失

- **位置**:`agent/stream.go:610`、`agent/stream.go:660`、`agent/loop.go:704`、`agent/loop.go:774`
- **分类**:错误处理
- **现象**:`StreamLLM` 逐行扫描,凡是不以 `data:` 开头的行直接 `continue`(既不记录也不报错);`data:` 行 JSON 解析失败同样静默跳过。整条流因此可以「干净地结束」而 `StreamDone=false`、`FinishReason=""`、内容为空。上层把这种组合判成「响应流提前断开(未收到结束标记,且本轮没有任何正文)」,按可重试错误处理。
- **证据**:
  ```go
  // agent/stream.go:609
  line := strings.TrimSpace(scanner.Text())
  if !strings.HasPrefix(line, "data:") {
      continue
  }
  ...
  if err := json.Unmarshal([]byte(data), &chunk); err != nil {
      continue
  }
  ```
  ```go
  // agent/loop.go:704
  if !resp.StreamDone && resp.FinishReason == "" && len(resp.ToolCalls) == 0 &&
      strings.TrimSpace(resp.Content) == "" {
      err = fmt.Errorf("响应流提前断开(未收到结束标记,且本轮没有任何正文)")
  }
  ```
- **为什么是问题**:OpenAI 兼容生态里两种很常见的行为会撞上:①错误以 `{"error":{...}}` + HTTP 200 返回(部分网关/代理这么做),正文没有 `data:` 前缀,整段被丢掉,用户最终看到的是「模型调用失败:响应流提前断开…」,**原始错误(余额不足、模型名不存在、内容审核)一个字的线索都没有**;②网关忽略 `stream:true`,直接返回一条完整 JSON 补全,同样被当成断流。而 `agent/loop.go:619-733` 会把这条错误重试 `modelRetryMax=3` 次(共 4 次请求、退避 1+2+4 秒),每次请求在上游都是**一次已计费的完整补全**,用户等十几秒后仍只拿到无信息量的错误。
- **置信度**:高(行为确定);上游按 200 返错误体的比例属经验判断,故定 P2 而非 P1
- **建议**:保留非 `data:` 行(以及 JSON 解析失败的行)的前若干 KB,流结束且无任何内容时把它塞进返回的 error(例如 `fmt.Errorf("响应流无有效数据,上游返回:%s", snippet)`);另外把非 `data:` 行的前若干字符也写进 `ctxLogModelAttempt` 的 `err` 字段,这类问题在日志里现在同样只有「提前断开」四个字。

### [P2] `finish_reason=length` 且本轮带 tool_calls 时完全不按失败处理

- **位置**:`agent/loop.go:816`、`agent/loop.go:839`
- **分类**:错误处理
- **现象**:输出预算耗尽的判定被放在「本轮没有工具调用」的分支里;本轮若既有 `tool_calls` 又有 `finish_reason=length`,代码直接进入工具执行流程。
- **证据**:
  ```go
  // agent/loop.go:815 附近
  // 无工具调用 → 可能结束
  if len(resp.ToolCalls) == 0 {
      closeTextSeg()
      ...
      if resp.FinishReason == "length" {
          msg := outputLengthMessage(resp, req.MaxOutputTokens)
          host.Emit(StreamEvent{Kind: "error", ...})
          return
      }
  ```
- **为什么是问题**:`length` 表示上游是「max_tokens 用完才停」,此刻 `tool_calls` 的 `arguments` 可能是**半截 JSON**。当前实现会拿着截断的参数去执行工具:多数情况 `json.Unmarshal` 失败、回给模型一条「unexpected end of JSON input」,模型再重试一轮(通常又被截断),表现为「write 大文件时反复失败、原因不明」;更糟的是错误信息指向参数格式,用户与模型都不会想到去调高输出上限。同一份代码在无工具调用时已经做对了(`outputLengthMessage` 明确指向「调高输出上限/点继续」),这里是漏了一条对称分支。
- **置信度**:高(代码分支确定)
- **建议**:把 `finish_reason=="length"` 的判定提到 `if len(resp.ToolCalls)==0` 之前;带工具调用时同样发 `error`(文案说明「工具参数可能被截断,请调高输出上限后点继续」),不要执行截断的调用。

### [P2] 流中途断开但已有正文时按正常 `done` 收尾,用户看到半截回答且无任何提示

- **位置**:`agent/loop.go:695`
- **分类**:错误处理
- **现象**:「提前断开」只在「本轮零正文、零工具调用」时成立;一旦已经收到过正文,断流被当作正常结束,发 `done`。
- **证据**:
  ```go
  // agent/loop.go:696 附近
  /* 流「干净地」提前断开(上游/网关把连接关了,既没有 [DONE] 也没有
   * finish_reason)且这一轮什么也没产出时,当作传输层失败重试:
   * ...只在这一轮没有任何正文/工具调用时重试,已有内容的截断不在这里处理。
   */
  if !resp.StreamDone && resp.FinishReason == "" && len(resp.ToolCalls) == 0 &&
      strings.TrimSpace(resp.Content) == "" {
  ```
- **为什么是问题**:`!StreamDone && FinishReason==""` 同时出现,现实中几乎只有一种解释:连接被上游/网关掐断。此时前端收到的是普通 `done`,气泡显示为「回答完成」,用户不会知道答案被砍了一半(典型表现:结论/代码尾部缺失,用户拿它当完整结论用)。作者为了不误伤「不给 [DONE] 但给 finish_reason」的兼容实现才收窄条件,方向是对的,但**收窄的是「要不要重试」,顺手把「要不要告诉用户」也收掉了**。
- **置信度**:中(行为确定;是否算「常见路径」取决于该用户网关的稳定性)
- **建议**:保留不重试的取舍,但在这条路径上把「被截断」事实传下去:给 `done` 事件加一个 `Truncated bool`(或直接发一条 `error` 之外的 `notice`),前端在气泡上挂「响应流提前断开,内容可能不完整」,并保留「继续」按钮。

### [P2] 只读工具并发预取以 `tool_call.id` 作 map 键,不校验 id 为空或重复

- **位置**:`agent/parallel.go:67`、`agent/loop.go:986`
- **分类**:数据一致性
- **现象**:预取结果按 `tc.ID` 存进 map,主循环按 `tc.ID` 取;`StreamLLM` 组装 `ToolCall` 时对 `id` 只做「非空才覆盖」(`agent/stream.go:729`),没有任何「缺失/重复则合成唯一 id」的兜底。
- **证据**:
  ```go
  // agent/parallel.go:66 附近
  callId := fmt.Sprintf("stream-%d-%d", round, idx)
  ch := make(chan prefetchResult, 1)
  out[tc.ID] = ch
  ```
  ```go
  // agent/loop.go:986
  if ch, ok := prefetched[tc.ID]; ok {
      pr := <-ch
      result, err = pr.result, pr.err
  } else {
      result, err = host.ExecuteTool(toolCtx, toolName, argsRaw)
  }
  ```
- **为什么是问题**:若上游不下发 `tool_calls[].id`(或同一条响应里复用同一个 id),同一轮的两个只读调用会共用一个 map 键:第二个覆盖第一个 → 第一个调用拿到**别人的结果**(被记到错误的工具名下回填给模型),第二个从已关闭的 channel 读到零值 → `result=""`、`err=nil`,即「工具成功但输出为空」。全程无日志、无事件异常,模型据此继续推理。注意这两个 id 还会作为 `tool_call_id` 写进 messages,重复/空 id 本身也会让上游拒收,所以这类上游本来就「坏」——但它坏的方式应该是收到一条明确错误,而不是静默错配结果。
- **置信度**:中(需要上游不给/重发 id;正常 OpenAI 兼容实现不受影响)
- **建议**:`StreamLLM` 结束时校验 `acc.ID` 唯一且非空,缺失则合成 `call_<round>_<idx>`(保证与 messages 里的 `tool_call_id` 一致);`prefetchReadOnly` 里加 `if tc.ID == "" { continue }` 并顺带断言 `out[tc.ID]` 尚未存在。

### [P2] `agent_wait` 的 schema 说「0 = 只查一次」,实现是「0 = 默认 120 秒阻塞等待」

- **位置**:`collab_wait.go:526`、`collab_wait.go:563`、`prompts/default.md`(片段 `[tool.agent_wait]`)
- **分类**:文档不符
- **现象**:参数 schema 里写 `timeout_sec`「0 = 只查一次立即返回」,提示词片段里写「可传 -1 只查一次当前状态」。实现是 `sec==0 → collabWaitDefaultSec(120)`,`sec<0 → once`。
- **证据**:
  ```go
  // collab_wait.go:526
  "timeout_sec": { "type": "number", "description": "最多等多少秒(默认 120,上限 900;0 = 只查一次立即返回)" }
  ```
  ```go
  // collab_wait.go:563
  sec := p.TimeoutSec
  if sec == 0 {
      sec = collabWaitDefaultSec   // 120
  }
  if sec > collabWaitMaxSec {
      sec = collabWaitMaxSec
  }
  once := sec < 0
  if once {
      sec = 0
  }
  ```
- **为什么是问题**:模型读 schema 决定参数。它想「先看一眼有没有新消息、不等」时传 `0`,实际会阻塞 120 秒:主对话白等两分钟、面板上闪出「主对话正在等待 120s」、状态栏脉冲点亮起,而模型的本意是零等待。这是 schema(模型的直接输入)与实现相反,提示词文件里的 `-1` 才是对的——两处说法互相矛盾,模型按 schema 走就错。
- **置信度**:高(逐字可对照)
- **建议**:把 schema 描述改成与实现一致(`负数 = 只查一次立即返回;0/缺省 = 默认 120`),或实现改成 `sec==0 → once` 并把提示词里的 `-1` 同步掉;两处必须同一口径。

### [P2] 记忆/工作区指令注入失败被静默吞掉

- **位置**:`memory.go:31`、`memory.go:48`、`host_adapter.go:182`
- **分类**:错误处理
- **现象**:`readWorkspaceFile` 把 `os.ReadFile` 的所有错误都压成空串;`workspaceMemory`/`globalMemoryText` 据此直接少拼一段内容,`SystemContext` 照常返回,`BuildAgentSystem` 也照常组装。全链路无日志、无事件。
- **证据**:
  ```go
  // memory.go:31
  func readWorkspaceFile(ws, name string) string {
      if ws == "" {
          return ""
      }
      data, err := os.ReadFile(filepath.Join(ws, name))
      if err != nil {
          return ""
      }
      return string(data)
  }
  ```
- **为什么是问题**:AGENTS.md 是项目规范(工作区登记错、文件被占用/权限异常、路径被误建成目录都会命中),它静默缺席时模型会「不知道有这个项目的约定」——用户看到的是模型忽然不守规矩(不跑构建、不按目录分层),而日志里一个字都没有。这类问题已有先例(AGENTS.md 里记着「工作区索引镜像丢失导致状态栏显示无工作区」)。触发不频繁,故定 P2 而非 P1。
- **置信度**:高(行为确定)
- **建议**:区分「不存在」与「读取失败」:`errors.Is(err, fs.ErrNotExist)` 才静默;其它错误 `log.Printf` 一次(按工作区去抖),并在 `SystemContext` 里拼一句「(工作区指令读取失败:原因)」——让模型和用户都知道这条信息缺失,而不是当成没有。

### [P2] 工具描述渲染每轮、每工具重读一次用户提示词文件(含 MkdirAll)

- **位置**:`promptstore.go:506`、`promptstore.go:461`、`tools.go:856`
- **分类**:性能
- **现象**:`builtinToolSchemasFor` 对每个内置工具调 `toolDescription` → `promptText` → `readPromptOverrideDocs` → `promptOverridePath` → `promptOverrideDir`(`os.MkdirAll`)+ `os.ReadFile`。工具数约 20,`ToolSchemas` 每轮调用一次,加上运行中切模型再调一次;`BuildAgentSystem` 里的 base 片段也走同一条路。
- **证据**:
  ```go
  // promptstore.go:506
  func promptText(key string, vars map[string]any) string {
      if override, err := readPromptOverrideDocs(); err != nil {
          log.Printf("读取自定义提示词失败(本次使用内置默认): %v", err)
      } else if tpl, ok := override[key]; ok && strings.TrimSpace(tpl) != "" {
  ```
  ```go
  // tools.go:856 附近
  for _, t := range builtinTools {
      desc := toolDescription(t.Name, view)
  ```
- **为什么是问题**:每个模型请求前面固定多出 ~20 次 `MkdirAll + ReadFile`(全在主循环同步执行),长工具循环里按轮数放大;而 `promptText` 的读失败分支在「用户提示词文件写坏」时会**每工具每轮打一条日志**,几百轮下来日志文件被同一条警告刷满,真正的诊断信息被淹没。功能上没错(读到最新自定义),但代价与写法不匹配:文件内容在一次请求内的有效期远长于微秒级。
- **置信度**:高(调用链与次数确定)
- **建议**:在 `runWith` 开头一次性解析用户覆盖文件并在本次请求内复用(把 `map[string]string` + 错误一起传下去),或在 `App` 上按文件 mtime 缓存解析结果;错误日志按「文件 mtime 变化」去抖。

### [P3] 用户点「停止」时,正在等确认的工具被记成「用户拒绝」

- **位置**:`agent/loop.go:944`、`agent/loop.go:948`
- **分类**:错误处理
- **现象**:`AskTool` 在 `ctx.Done()` 时返回 false,与「用户点了拒绝」同一条路径,于是发 `tool_result{Error:"用户拒绝"}` 并往 messages 里追加一条「错误:用户拒绝了该工具调用」。
- **证据**:
  ```go
  // agent/loop.go:941 附近
  if !allowed && (why == "ask" || why == "always" || why == "outside") {
      host.Emit(StreamEvent{Kind: "tool_begin", ...})
      allowed = host.AskTool(ctx, StreamEvent{
          Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId, CallId: callId,
      }, toolName, tc.Function.Arguments)
  }
  if !allowed {
      host.Emit(StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
          CallId: callId, Tool: toolName, Error: "用户拒绝"})
      messages = append(messages, map[string]any{
          "role": "tool", "tool_call_id": tc.ID, "content": "错误:用户拒绝了该工具调用",
      })
  ```
- **为什么是问题**:用户其实是按了停止,气泡里却出现「用户拒绝」的工具卡;整轮随即被 `ctx.Err()` 收尾,影响仅限误导。但同一条路径在「继续」时会把这条 tool 消息物化进历史(`resumeHistory` 把 status=denied 的段当已完成工具往返),模型会看到「用户拒绝了 X」这条它从未真的拒绝过的结论。
- **置信度**:高
- **建议**:`if ctx.Err() != nil` 时用「已取消」文案(或不发 `tool_result`,交给停止收尾路径),不要复用「用户拒绝」。

### [P3] `ToolAskConfirmed` 在真实运行路径上恒为 false

- **位置**:`agent/loop.go:933`、`agent.go:52`、`agent/host.go:56`
- **分类**:死代码
- **现象**:`toolAskConfirmed` 只有在 `toolAskMap[callId]` 里已有条目时才返回 true 并「消费」它;而该 map 只由 `requestToolAsk` 在**发起询问时**写入、由 `AnswerToolAsk` 删除。引擎在**发起询问之前**调用 `ToolAskConfirmed`,此刻 map 必然为空。测试里是手工预置 map 才能测到这个分支。
- **证据**:
  ```go
  // agent/loop.go:931 附近
  // 权限(confirmed 由 ToolAskConfirmed 消费一次,后续判断复用同一结果)
  confirmed := host.ToolAskConfirmed(callId)
  allowed, why := DecidePermissionArgs(tool, argsRaw, cfg, confirmed)
  ```
  ```go
  // agent.go:52
  func (a *App) toolAskConfirmed(callId string) bool {
      a.toolAskMu.Lock()
      defer a.toolAskMu.Unlock()
      if e, ok := a.toolAskMap[callId]; ok { ... }
      return false
  }
  ```
- **为什么是问题**:不产生错误行为(等价于「每次都问」,与现在期望的行为一致),但注释与 `Host` 接口把它描述成「用户已确认则复查放行」的机制,读代码的人会以为存在一条「同一调用不重复询问」的路径 —— 实际不存在。后续有人把它接进真正的「本会话内允许」特性时会踩空。
- **置信度**:高(调用顺序确定)
- **建议**:要么删掉该接口与注释,要么改成显式的「已授权集合」(`ApproveToolCall(callId)` 由前端/ACP 权限应答写入),让语义名副其实。

### [P3] `pendingImages` 是只写不读的死状态

- **位置**:`agent/loop.go:452`、`agent/loop.go:1038`、`agent/loop.go:795`
- **分类**:死代码
- **现象**:`pendingImages` 被赋值、被清零、被传进 `resetIndexesAfterCompact` 清零,但没有任何读取点(降级用的 `visionImagePlaceholder()` 不依赖它)。
- **证据**:
  ```go
  // agent/loop.go:450 附近
  var (
      pendingVisionIdx = -1
      pendingImages    []VisionImage
  )
  ...
  messages = append(messages, mediaAttachMessage(roundImages))
  pendingVisionIdx = len(messages) - 1
  pendingImages = roundImages
  ```
- **为什么是问题**:无害但会误导:它看起来像「记住待降级的图片以便重放/恢复」,而实际语义是「图片只活一轮、降级即丢」。留着它容易让后续改动误以为图片内容可恢复。
- **置信度**:高(全包检索只找到赋值与清零)
- **建议**:删掉 `pendingImages`(连同 `resetIndexesAfterCompact` 的对应参数),只留 `pendingVisionIdx`。

### [P3] `Engine.baseCtx` 无锁读取

- **位置**:`agent/engine.go:34`、`agent/loop.go:335`
- **分类**:并发安全
- **现象**:`SetBaseContext` 在 `e.mu` 下写 `baseCtx`,`runWith` 直接读 `e.baseCtx` 未加锁。
- **证据**:
  ```go
  // agent/loop.go:334 附近
  parent := e.baseCtx
  if parent == nil {
      parent = context.Background()
  }
  ```
- **为什么是问题**:当前只在启动时写一次,实际上不会并发;但 ACP 模式(`acp_bridge.go:706`)也会 `SetBaseContext`,若将来在运行期重建 app 上下文就是一次真实的 race。属「约定俗成靠时序」而非靠结构。
- **置信度**:高(代码事实);影响低
- **建议**:读写都放同一把锁,或改成 `atomic.Value` / 在 `NewEngine` 时注入不可变。

### [P3] 循环检测只认「连续完全相同」,周期 2 的交替死循环与总花费都没有上限

- **位置**:`agent/loop.go:239`、`agent/loop.go:268`
- **分类**:可维护性
- **现象**:`loopGuard` 在「签名(或签名+结果)与上一轮相同」时才累计,任何一次不同的调用都把计数归零;轮数不设上限是明确的产品选择。
- **证据**:
  ```go
  // agent/loop.go:254 附近
  sameSig := sig == g.prevSig
  sameRes := sameSig && res == g.prevRes
  if sameSig {
      g.sigStreak++
  } else {
      g.sigStreak = 1
  }
  ```
- **为什么是问题**:A→B→A→B 的交替(改一处→构建失败→改回去→再构建)永远不会命中检测,只能靠用户点停止;而这类死循环是最常见的真实形态。设计上「宁可漏报不要误报」是对的,但漏报的兜底只剩用户。
- **置信度**:高(逻辑确定)
- **建议**:补一层「最近 N 轮签名多重集重复度」检测(例如窗口 6 内出现 ≥3 次相同签名+相同结果),或给单次 Run 加一个「累计工具轮数/累计 token」软上限,超过后弹一次与 `AskLoop` 同款确认(用户点继续即重置)。

### [P3] 失败尝试的 token 不计入用量;重试不区分可重试错误

- **位置**:`agent/loop.go:730`、`agent/loop.go:797`
- **分类**:错误处理
- **现象**:`totalUsage` 只在成功尝试后累加;`modelRetryMax` 的重试对任何非超窗错误都生效(包括 401/403/404 这类确定不可重试的)。
- **证据**:
  ```go
  // agent/loop.go:730 附近
  if IsContextOverflowError(err) {
      break
  }
  if attempt >= modelRetryMax {
      break
  }
  ```
- **为什么是问题**:①断流重试时上游已经按整段补全计费,但会话累计用量里看不到,用户对账会对不上;②密钥失效这类错误要白等 1+2+4 秒才报,报的还是「模型调用失败 + 原文」之外没有任何分类。
- **置信度**:高
- **建议**:对 `HTTP 4xx`(除 408/429)直接 `break`;失败尝试若能拿到 `usage` 就计入一个单独的 `FailedUsage` 并展示在上下文/用量面板。

### [P3] 运行中切换模型时输出预留被清零、工具描述精简档位不重算

- **位置**:`agent/loop.go:472`、`agent/loop.go:465`
- **分类**:可维护性
- **现象**:切模型分支用 `ResolveContextLimit(model)` 重算窗口、`resolveOutputReserve(0)` 重算输出预留(结果恒为 0),`SetCompactToolSchemas` 不重新评估。
- **证据**:
  ```go
  // agent/loop.go:472 附近
  ctxLimit = ResolveContextLimit(model)
  reservedOutput = resolveOutputReserve(0)
  msgBudget = computeMsgBudget(ctxLimit, fixedTokens, reservedOutput, TokenEstimateBias())
  ```
- **为什么是问题**:从「配了 32k 输出上限的模型」切到「未配输出上限的模型」时预留归零,`msgBudget` 变大(方向偏乐观);若新模型窗口小得多(需要精简工具描述)也不会重新打开精简,`fixedTokens` 按完整 schema 计,阈值判定偏晚。两处都有下一轮的 `ContextOverrides` 部分纠偏(配了输出上限时会补回),所以影响有限。
- **置信度**:高
- **建议**:切模型后重跑一遍请求开始时的 schema 精简判定;`reservedOutput` 在 `oOut<=0` 时沿用切模型前的值(或按新模型未配置输出上限的语义显式取 `DefaultOutputReserveTokens`)。

## 3. 值得肯定的设计

1. **循环检测的双阈值 + 连续语义**(`agent/loop.go:239-275`):「参数与结果都完全相同 4 次」才算铁证、「参数相同但结果在变 8 次」才兜底,且任何一次不同调用即归零 —— 这正好避开了「反复 edit / 反复 read 校验」这类正常开发节奏的误报,`loop_test.go` 逐条覆盖了这些反例。改这个阈值前必须先看那组用例。
2. **估算器的在线校准与「真实水位」双口径**(`agent/token_bias.go`、`agent/loop.go:486-548`):用真实 `usage.prompt_tokens` 做 EMA 偏置,阈值线按 bias 折算(`resolveEstThreshold`),微压缩水位线用「上一轮真实 prompt_tokens + 新增消息估算」(`RealInputTokens`),并把 system + 工具 schema 计入固定开销。这三件事一起解决了「估算偏低 → 阈值永远等不到 → 突然超窗」的经典坑,且带图/缓存样本被显式排除,考虑得很干净。
3. **流完整性三态 + 空闲超时的计时口径**(`agent/stream.go:576-606`、`agent/loop.go:696`):用 `StreamDone`(收到 `[DONE]`)、`FinishReason`、内容三者组合判断断流,而不是只看 scanner 是否有错(网关写完后关连接时 scanner 是无错的);空闲超时从「最后一次收到数据」起算,长思考不断流,且定时器 goroutine 只 `Body.Close()`、不引入第二个 reader —— 这是这套代码里最容易写出 goroutine 泄漏的地方,这里没有。
4. **消息序列不变式守得很细**:摘要块用固定前缀 + 固定 `SummaryAckPrompt` 隔开(`agent/context.go:17-100`)而不是靠 `MergeAdjacentUsers` 拼接(后者会把真实用户消息的正文变成以摘要前缀开头、进而被下次压缩吸进摘要区);`EnsureSummaryAck` 幂等且考虑「历史首条是 assistant」时不插;前端 `resumeHistory` 只物化 status=done/error/denied 的工具往返并重造唯一 `tool_call_id`,保证「继续」时 tool_calls 与 tool 消息严格成对。这套不变式值得原样保留。
5. **图片与请求体体积的双重护栏**、**下标类跨轮状态统一 reset**(`resetIndexesAfterCompact`,`agent/loop.go:292`)把「压缩后旧下标失效」这件事收在一处处理:微压缩轮次边界、真实水位校准基准、待降级附图下标一起作废。这是踩过坑之后留下的正确形状,不要拆散。

## 4. 复核请求(给二次校验者)

1. **P1 压缩阈值无下限**:复核「阈值 0 → 每轮都调 `host.Compact`」是否真的每次都进压缩子 agent(而不是在根包 `Compact` 里因为 `removed==0` 快速返回)。最快验证:临时把 `settings.json` 的 `compressThreshold` 写成 0,建一条空对话发一句会触发工具的消息,看 `%AppData%\Felix\compact\<convId>\log.jsonl` 是否每轮追加一条记录(或看 `logs\ctx-*.jsonl` 里 `round` 之后紧跟压缩事件)。注意这会真的跑压缩子 agent,建议指向假 OpenAI 服务。
2. **P2 包级全局量串味**:复核「协同 agent 与主对话并发时 `schemaCompactBits` 会互相覆盖」是否真能观察到。最快验证:在 `toolSchemasFor` 里临时打印 `agent.CompactToolSchemas()`,主对话发一条大工具循环、同时 `agent_spawn` 一个协同 agent,看主对话第二轮 `fixed` 是否变小(schema 被精简)。也可以纯逻辑验证:两个 `runWith` 交错写同一原子的最坏顺序。
3. **P2 非 `data:` 行被丢弃**:复核「上游 200 + `{"error":...}` 体」的最终用户可见错误是「响应流提前断开」且请求发了 4 次。最快验证:`httptest` 里返回 200 且 body 为 `{"error":{"message":"insufficient balance"}}`,数一下服务端收到几次请求(应为 4),并看 `error` 事件文案里是否完全没有 `insufficient` 字样。
4. **P2 `length` + tool_calls**:复核「带 tool_calls 时 `length` 不被处理」。最快验证:模仿 `length_finish_test.go` 的 mock,额外下发一个完整 `tool_calls` delta + `finish_reason:"length"`,断言当前实现会执行工具且不发 `error`。
5. **P2 `agent_wait` 的 0 语义**:复核实现与 schema 相反。最快验证:`grep -n "0 = 只查一次" collab_wait.go` 与 `grep -n "if sec == 0" collab_wait.go` 两处对照;或在面板里让模型传 `timeout_sec:0`,看是否出现「主对话正在等待 120s」。
6. **P2 预取 id 冲突**:复核「空/重复 `tool_call.id` 会导致预取结果错配、静默空结果」。最快验证:给 `agent/parallel_test.go` 加一个 `makeCalls` 变体,让两个调用的 ID 都为空,断言第二个调用拿到的 `result` 为空且 `err` 为 nil。
7. **P2/P3 记忆注入静默失败**:复核 `readWorkspaceFile` 吞错是否真的不落任何日志。最快验证:把 `AGENTS.md` 改成同名目录,看启动后对话的 system prompt(`InspectContext` 的固定开销里)是否少了「工作区指令」段、且日志无任何记录。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 1 |
| P2 | 8 |
| P3 | 7 |

> P0 为 0 是本维度的结论而非漏查:引擎侧没有找到能导致文件/历史损坏、密钥泄露或任意代码执行的路径 —— 写操作一律经宿主 `resolveWritePath`/`secureWriteTarget`,工具结果只回填文本,压缩写回有「压后变大即回滚」兜底(细节属 compact 维度)。最接近 P0 的是 P1 那条(阈值 0 时每轮跑压缩子 agent),但后果是时间与费用而非数据损坏。
