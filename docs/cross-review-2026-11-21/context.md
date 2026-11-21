# 上下文管理审查发现

> 审查范围：token 估算与校准、预算口径、microcompact、truncate/overflow、摘要压缩、system prompt 稳定前缀、记忆注入、前后端预算字段。
> 只读审查，未改动任何源码。历史已修复项（git.commit 长尾分段、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断）与已实测排除项（长对话无虚拟滚动、SettingsModal 体积、markdown 每帧全量重解析、逐 token 整树重排、backdrop-filter、埋点自身开销）不重复。
> 行号以 read 工具返回为准。按协调要求收敛为 8 条，只保留代码证据自洽的发现。

## F1 单用户回合的长工具循环既不能摘要压缩、也走不到免费裁剪：唯一缓解是 microcompact

- 位置: context.go:314-323（配合 context.go:219、agent/loop.go:680-689）
- 类别: bug
- 严重度: P1；置信度: high
- 证据:
  ```go
  	turns := splitMessageTurns(msgs)
  	// 摘要块(最早,由上次压缩生成)永不压缩:从其后开始找可压缩回合
  	start := 0
  	if len(turns) > 0 && isSummaryMessage(turns[0][0]) {
  		start = 1
  	}
  	removable := turns[start:]
  	if len(removable) <= compactKeepTurns {
  		return 0, 0, ""
  	}
  ```
  `splitMessageTurns` 只在 role=="user" 处切块（`if role == "user" && len(cur) > 0 {`，context.go:219），而一次 agent 任务的全部工具往返都挂在同一条 user 消息之后，所以「首个（或前两个）用户消息发起的任务」整段历史只有 1~2 个回合。`compactKeepTurns = 2`，于是 `len(removable) <= 2` 在**阶段①免费裁剪之前**就 return：既不做 tool 结果占位化，也不调模型摘要。引擎侧的兜底同样落空——`agent/loop.go:680` 超窗自救调用 `e.host.Compact(...)`，`removed == 0` 时不 `continue`，直接走 `agent/loop.go:689` 的 `e.host.Emit(... Error: "模型调用失败:"+err.Error())` 结束整个 Run。
- 触发条件: 单个用户回合发起的长时间 agent 任务（例如「把这个前端项目改完」之后连做几十轮 read/edit/run_command），对话里只有 1~2 条 user 消息；上下文最终撞上窗口上限（128K 窗口下 20~30 轮工具往返即可，工具结果单条回填上限 4000 字符）。
- 影响: 任务中途中止且**没有任何压缩路径可用**：摘要压缩返回 0、免费裁剪返回 0、超窗自救再压一次仍返回 0，用户只看到「模型调用失败:HTTP 400 ... context_length_exceeded」，本轮已完成的推理过程全部作废，只能重发导致模型丢掉已完成的工具证据、重复劳动。这是最需要长上下文的场景，恰好是压缩功能完全失效的场景。
- 建议: 不要以「user 回合」作为唯一的可压缩单元。(1) 把阶段①（`pruneToolResults`）提到 `len(removable) <= compactKeepTurns` 早退之前，或在回合内部按「assistant(tool_calls)+tool」往返组切出可裁剪段；(2) 超窗自救时若 `removed == 0`，退回 microcompact 的强制清理（传 `upto = len(messages)`、`minBatch = 1`）并在事件里说明；(3) 至少把「无法压缩」作为可诊断事件（ctxlog + 用户可见提示）落下来。
- 验证方法: `go test ./...` 后读 `context_test.go:274`（用 3 回合构造才触发压缩）；或在 `TestCompactSkipsSummaryBlock` 里把 `recent` 去掉，观察 `compactMessages` 返回 `(0,0,"")`。也可在引擎里构造 `messages = [user, assistant(tool_calls), tool, ... 20 轮]` 调用 `(*App).compactMessages`，断言 removed==0。

## F2 摘要生成依赖可选的 TitleModel（默认空）：默认配置下压缩退化为「直接丢弃」且 UI 显示「已摘要化」

- 位置: context.go:364-372（配合 agent/loop.go:505-510、settings.go:42、frontend/src/composables/useSettings.ts:22）
- 类别: bug
- 严重度: P1；置信度: high
- 证据:
  ```go
  	if len(compactedBlocks) > 0 {
  		if titleModel := strings.TrimSpace(cfg.TitleModel); titleModel != "" {
  			oldSummary := ""
  			if start > 0 {
  				oldSummary = summaryText(turns[0][0])
  			}
  			summary = a.mergeCompactionSummary(ctx, baseURL, apiKey, titleModel, oldSummary, compactedBlocks)
  		}
  	}
  ```
  `TitleModel` 没有默认值（`defaultSettings()` 不含该字段，前端 `useSettings.ts:22` 为 `titleModel: ''`），只在用户手动选过「标题生成模型」后才非空。为空时摘要整段跳过，`summary` 保持 ""；随后 context.go:381-386 只要被删消息里有 `[结果已保存]` 路径，就会把 `head = "(旧对话摘要生成失败,以下为被清理的工具结果缓存,需要细节请按路径 read)"` 拼成非空 summary。回到引擎，`agent/loop.go:505-507` 的判断是 `note := ",旧对话已摘要化"`，只有 `summary == ""` 才改成「摘要生成失败」——于是**明明没有摘要**，用户看到的是「上下文已压缩:清理 N 条旧消息,旧对话已摘要化」。
- 触发条件: 默认设置（从未选过「标题生成模型」）+ 任一超过压缩阈值的多回合对话（≥3 个 user 回合后首次压缩）。
- 影响: 被压缩的旧回合（一次压缩可达数万 token）**全部永久丢失且没有摘要替代**，system 前缀里只剩一行失败提示 + 最多 12 条缓存路径；模型忘记最初的用户要求、约束与已完成结论，后续回复出现重复劳动/答非所问；同时 UI 用「旧对话已摘要化」掩盖了这一点，用户无从判断上下文已实际丢失。
- 建议: 摘要模型增加兜底：`titleModel == ""` 时退回当前对话模型（`resolveModel` 已有此逻辑，suggest.go:49 即这么用），或至少在压缩前用 `DefaultModel` 生成；若确实无法生成摘要，必须让 `summary` 保持为空以便 `agent/loop.go` 打出「摘要生成失败」，并把「未配置标题模型 → 压缩将丢失历史」提示到设置页/压缩事件上。
- 验证方法: 在 `context_test.go` 现有用例（`cfg := Settings{}`，context_test.go:208）里给被删回合加一条含 `[结果已保存]` 的 tool 消息，断言返回的 summary 以「摘要生成失败」开头；再读 `agent/loop.go:505-510` 确认事件文案会变成「旧对话已摘要化」。

## F3 生成的摘要从不写回 messages：同一次 Run 内压缩等于"只删不摘"

- 位置: context.go:389-401（配合 agent/loop.go:512-515）
- 类别: bug
- 严重度: P2；置信度: high
- 证据:
  ```go
  	// 重组:摘要块(若有)+ 保留回合(含阶段①裁剪结果)
  	merged := make([]map[string]any, 0, len(msgs)-len(removedMsgs)+1)
  	for _, t := range turns[:start] {
  		merged = append(merged, t...)
  	}
  	for i, t := range removable {
  ```
  重组只由 `turns[:start]`（旧的摘要块，首次压缩时为空）与保留回合组成；`summary`（本次新生成或旧摘要+追加段）只作为返回值交给 `agent/loop.go:512-515` 的 `context_compacted` 事件，`*messages` 里没有插入摘要消息。文件头注释与 `SummaryMsgPrefix` 的语义（agent/context.go:13-14）是「压缩为摘要替换」，但本 Run 的后续轮次里被删内容没有任何替代物。
- 触发条件: 长任务中途触发一次摘要压缩（`len(compactedBlocks) > 0`），之后同一 Run 还要继续跑若干轮工具循环；或一次 Run 内连续压缩两次（第二次 `oldSummary` 读的是上次请求注入的旧摘要，本次生成的段同样只用事件送出）。
- 影响: 压缩花掉一次付费摘要调用（数秒 + 摘要模型 token），但**当前 Run 的剩余轮次完全拿不到这份摘要**：模型失去「已完成的文件路径/结论/待办」，只能重新探索（重读文件、重跑命令），压缩的收益要等到用户下一次发消息才兑现；若一次 Run 内多次压缩，摘要只在前端累积，模型视野内永远是更旧的一份甚至没有。
- 建议: `compactMessages` 在重组时把摘要作为首条 user 消息插回（`SummaryMsgPrefix + "\n" + summary`，`start > 0` 时替换旧摘要块而不是追加），保证 Run 内与跨请求两个口径一致；或在引擎内向 `*messages` 前插入摘要并同步 `roundMsgStart`/`lastPromptMsgCount`。
- 验证方法: 读 context.go:389-401 确认无插入路径；现有 `context_test.go:296-326`（`TestCompactSkipsSummaryBlock`）只断言摘要块仍在首位、未断言新摘要写入；可加断言 `strings.Contains(messages[0].content, summary)`，当前会失败。

## F4 摘要块被 `MergeAdjacentUsers` 与未覆盖 user 消息合并：`coveredCount` 与摘要实际覆盖错位（漏一条 assistant 回复、重发已压缩回合）

- 位置: context.go:366-368、context.go:375（配合 agent/context.go:77-78、agent/context.go:436-455）
- 类别: bug
- 严重度: P2；置信度: medium
- 证据:
  ```go
  		if start > 0 {
  				oldSummary = summaryText(turns[0][0])
  			}
  ...
  	coveredFront = countFrontMessages(removedMsgs)
  ```
  `BuildAgentMessages` 把摘要块作为首条 user 消息塞在历史之前（`agent/context.go:78`），`MergeAdjacentUsers` 再把它与下一条未被覆盖的 user 消息拼成一条（`last["content"] = lc + "\n\n" + cc`，agent/context.go:446），因此 `turns[0][0]` 的正文是「摘要 + 第一条未覆盖 user 消息」。下次压缩时 `summaryText` 只去掉固定前缀，于是这条 user 消息正文被并入 `oldSummary`；而 `coveredFront` 只统计**被整块删除**的消息条数，这条被吞进摘要的边界 user 消息不计入。
- 触发条件: 对话跨请求压缩 ≥1 次后再次触发压缩（需要 ≥4 个 user 回合才会进入压缩，属长对话常态）。
- 影响: 以 6 条历史 + 压缩掉 1 个回合为例静态推演：`coveredCount` 只 +2（跳过 U3、A3），而摘要实际覆盖到 U4、A4——**下一条请求把刚压缩掉的 U4/A4 原样重新发送**（与摘要内容重复，压缩收益被吃掉），同时 A3 既不在摘要里也不再随历史发送（该条 assistant 回复从重建上下文里永久消失）。`oldSummary` 还会随每次压缩吞入一条 user 消息正文（可能是最初那段很长的需求描述），摘要无谓膨胀并更快触发 `summaryRollupChars` 的整体重写付费调用。
- 建议: (1) 摘要块不要和普通 user 消息合并——`MergeAdjacentUsers` 对 `isSummaryMessage` 的项特殊处理（保持独立），或在 `buildAgentMessages` 里把摘要块与首条历史 user 消息之间用 assistant 占位隔开；(2) `coveredFront` 统计时把被摘要块吸收的那条 user 消息计入（`countFrontMessages(removedMsgs)` 之外补 1，或改为「摘要覆盖到的前端条目下标」而不是删除条数）；(3) `oldSummary` 只取摘要块自身的段（记录 start 偏移或另存结构化字段），不要用 `summaryText` 直接从可能被合并的 content 上取。
- 验证方法: 用 `agent.BuildAgentMessages(history, "早期摘要", 2, "q3")` + 一次 `compactMessages` 复现 `turns[0][0]` 含 q2（现有 `context_test.go:373-380` 已断言合并行为）；再对比 `coveredFront` 与被删回合的前端条数。

## F5 压缩后 `roundMsgStart` 索引未作废：microcompact 边界失效，可能把最近/当前轮的工具结果一起占位化

- 位置: agent/loop.go:396、agent/loop.go:453-454、agent/loop.go:502-504
- 类别: bug
- 严重度: P2；置信度: high
- 证据:
  ```go
  		roundMsgStart = append(roundMsgStart, len(messages))
  ...
  		if realInput >= pruneThreshold && len(roundMsgStart) > microCompactKeepRounds {
  			if n, saved := pruneOldToolResults(messages, roundMsgStart[len(roundMsgStart)-microCompactKeepRounds], 1); n > 0 {
  ```
  `roundMsgStart` 记录的是每轮开始时 `len(messages)`；压缩会删掉旧消息重建 `messages`（agent/loop.go:501 之后），代码只把 `pendingVisionIdx` 作废并注释「此前记下的附图下标随之失效（指向别的消息）」（agent/loop.go:502-504），却漏掉了同样按下标使用的 `roundMsgStart`。压缩后这些历史条目比新 `len(messages)` 大 `K`（被删条数），边界 `roundMsgStart[len-15]` 因此指向比「15 轮前」更靠后的位置，`pruneOldToolResults` 的 `upto` 被放宽；超过 `len(messages)` 时还会被函数内 `if upto > len(msgs) { upto = len(msgs) }` 夹到末尾。
- 触发条件: 一次 Run 内发生压缩（阈值压缩或超窗自救），且之后 15 轮内 `realInput >= pruneThreshold` 再次成立（长任务里非常常见）；单次压缩删除的消息越多（`K` 越大）越严重。
- 影响: 最近 15 轮（本应完整保留）乃至当前轮刚拿到的工具结果被换成一行占位，模型「刚读过的文件」突然消失，只能按占位文本重跑工具或 read 缓存文件——正是 microcompact 注释里要避免的「重复读同一文件」成本；单次 30 轮任务里可造成每轮数千 token 的重复工具调用。
- 建议: 任何改写 `messages` 长度的地方（两处 `Compact` 调用）都同步修正 `roundMsgStart`（统一减去被删条数，或直接把 `roundMsgStart` 重建为 `[]int{len(messages)}`），与 `pendingVisionIdx` 的处理合并成同一个「messages 重建」收尾函数，避免下次再漏。
- 验证方法: 读 agent/loop.go:501-517 与 680-687 两处 `Compact` 调用处，确认没有调整 `roundMsgStart`；写一个 Host mock 让 `Compact` 删除若干条消息后断言下一轮 `pruneOldToolResults` 的 `upto` 仍等于预期的「15 轮前」。

## F6 token 估算不计 `reasoning_content`：思考模型的长工具循环被系统性低估，且随轮次增长

- 位置: agent/context.go:350-395（配合 agent/loop.go:811-815）
- 类别: context
- 严重度: P2；置信度: high
- 证据:
  ```go
  		switch c := m["content"].(type) {
  		case string:
  			total += estimateTextTokens(c)
  ```
  `EstimateMessagesTokens` 只统计 `content` 与 `tool_calls` 参数，完全不看 `reasoning_content`；而引擎每轮都会把整段思考回传给模型：
  ```go
  		assistantMsg := map[string]any{"role": "assistant", "content": resp.Content}
  		if resp.Reasoning != "" {
  			assistantMsg["reasoning_content"] = resp.Reasoning
  		}
  ```
  （agent/loop.go:812-815，`agent_flow_test.go:156` 还专门断言它必须回传。）`token_bias` 用 EMA 校准的是「真实/估算」比值，可吸收稳定的字符比例偏差，但这里的漏项是**随轮次线性累加的绝对量**：第 N 轮的历史里有 N 段 reasoning，估算器对其计 0，比值的漂移方向单一且持续，EMA（α=0.3）滞后约 3~5 轮，且被各对话共享的单一 bias 无法跟上这种随时间变化的低估。
- 触发条件: 默认思考强度 medium（settings.go:131）下的长工具循环；每轮 reasoning 1~3k token、20 轮即 20~60k token 未被估算。
- 影响: (1) `overThreshold` 判定（loop.go:484-487）偏晚，真实输入已越过阈值仍继续跑，直到上游 400 才走超窗自救（一次压缩可能压掉更多历史）；(2) `SetContextPressure(estMsgs/msgBudget)`（loop.go:519-524）偏低 → 根包 `dynamicPreviewChars` 认为「宽松」，工具结果继续按 4000 字符满额回填（context.go:131-135），形成正反馈。128K 窗口下 20 轮、每轮 2k token 的思考即漏计约 40k token（≈31% 窗口）。
- 建议: `EstimateMessagesTokens` 增加 `reasoning_content` 的处理（与 content 同口径加权），或至少按「每轮固定开销 + 长度」计入；校准侧可把 reasoning 单独计数后参与 ratio，而不是依赖单一全局 bias。
- 验证方法: 读 agent/context.go:350-395 与 agent/loop.go:812-815；用 `agent.EstimateMessagesTokens([]map[string]any{{"role":"assistant","content":"","reasoning_content":strings.Repeat("想",2000)}})` 断言返回 0（当前行为），再与实际 `usage.prompt_tokens` 对照。

## F7 摘要输入被头部截断到 30000 字符：被压缩内容里"最近、最关键"的部分反而进不了摘要

- 位置: context.go:464（配合 app.go:242-247、context.go:438-459）
- 类别: context
- 严重度: P2；置信度: high
- 证据:
  ```go
  	prompt := promptText("compaction", map[string]any{"Conversation": truncate(text, 30000)})
  ```
  `text` 按消息顺序拼接（tool/assistant 各截 800 字符，user 消息原文全量，context.go:440-459），`truncate` 只保留**开头**：
  ```go
  	return string(r[:n]) + "…"
  ```
  （app.go:247）。
- 触发条件: 一次压缩删除的消息较多：按每条 800 字符算 30000/800 ≈ 37 条即触顶；若其中有长 user 消息（原始需求常见几千到上万字符），可能十来条就触顶。长对话首次压缩往往一次删掉几十条。
- 影响: 摘要输入丢掉的是**时间上最靠后的被压缩内容**——正是紧邻保留上下文的那段状态（刚做完什么、下一步计划、相关文件路径），而 `prompts/compaction.md` 明确要求覆盖「关键文件路径」「待办事项/下一步计划」。结果摘要只记得很早的旧内容，最容易导致模型「不知道刚才干到哪」而重复劳动；且截断是静默的，没有「摘要输入被截断」的埋点/提示。
- 建议: 改为「头 + 尾」保留（复用 `headTailPreview`/`tailDigest` 思路），或按回合从**最新**往前填充预算；同时在 ctxlog 里记录 `summaryInputChars` 与实际截断量，便于验证摘要质量。
- 验证方法: 构造 40 条以上 tool 消息（各 800 字符，最后几条内容标记为「待办：…」）调用 `(*App).compactMessages`，在 `buildCompactionSummary` 处断点或 mock `promptText` 检查送入模型的 `Conversation` 已不含最后几条；读 context.go:464 与 app.go:242-247。

## F8 AGENTS.md 注入无任何长度上限/截断，MEMORY.md 的 8KB 预算只在工具写入路径生效

- 位置: memory.go:62-87、memory.go:96-105、host_adapter.go:94-117
- 类别: context
- 严重度: P2；置信度: high
- 证据:
  ```go
  	if a := strings.TrimSpace(readWorkspaceFile(ws, agentsFile)); a != "" {
  		sb.WriteString("## 工作区指令(AGENTS.md)\n")
  		sb.WriteString(a)
  ```
  `readWorkspaceFile` 无长度限制、`workspaceMemory` 不做截断，`SystemContext` 原样拼进 system prompt；`memoryBudget` 只覆盖 MEMORY.md/global（`case memoryFile: return memoryBudgetProject` 等，memory.go:97-105），AGENTS.md 显式返回 0，而 MEMORY.md 的 8KB 上限只由 `memory` 工具的 add/replace 路径强制，用户/外部程序直接写文件即可绕过。
- 触发条件: 工作区里存在较大的 AGENTS.md（常见来源：从别的仓库复制过来的 agent 说明、把规范文档塞进去、用户直接编辑 MEMORY.md 超限）。
- 影响: `fixedTokens = estimateTextTokens(system) + EstimateToolSchemasTokens(tools)`（agent/loop.go:329）随之上冲；`computeMsgBudget` 被 `if floor := ctxLimit / 5; budget < floor` 夹到窗口 20%（agent/loop.go:114-116），`compactTarget` 被夹到 0（agent/loop.go:497-499），压缩只能把消息删空却仍装不下固定开销 → 每次请求都 400，超窗自救压不出任何东西，最终只能看到「模型调用失败」而完全不知道根源是记忆文件。例如 200KB 中文 AGENTS.md ≈ 20 万估算 token，已超过 128K 窗口本身。
- 建议: 注入前对 AGENTS.md/MEMORY.md/global_memory.md 统一施加上限（如各 8KB/4KB，超限截断并追加「已截断，完整内容见 路径」）；对 AGENTS.md 也定义预算并复用 `memoryBudget`；当 `fixedTokens > ctxLimit/2` 时输出一条明确的用户可见告警（指名是哪个文件超限）。
- 验证方法: 在工作区写一个 200KB 的 AGENTS.md，调用 `(*App).SystemContext(ws)` 观察长度；再走 `Agent.Run` 看 `ctxLogRequest` 的 `fixed` 字段（%AppData%\Felix\logs\ctx-*.jsonl 的 `event=request`）是否超过 `ctxLimit`；读 memory.go:62-105 与 host_adapter.go:102-105。
