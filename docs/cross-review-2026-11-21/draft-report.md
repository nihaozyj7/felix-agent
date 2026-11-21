# 交叉代码审查报告（bee-llm-chat，2026-11-21）

- 面向：项目作者
- 基线：HEAD `e524ff4`，环境与构建基线见「审查方法与基线」
- 数据来源：`backend-perf.md`、`backend-io.md`、`context.md`、`frontend-perf.md`、`frontend-bugs.md`、`ui.md`、`contract.md` 及其 7 份 `.verify.md`、`baseline.md`
- 编号：正文 `R1`–`R48`；每张卡片标「原始编号」，便于回溯分域文件。7 个分域共 51 条原始发现：50 条进入正文（合并为 48 张卡片），1 条 refuted 进附录 A。
- 结论口径：confirmed（真实且描述准确）/ partial（存在但严重度、根因或影响量级有偏差，取验证者修正后口径）/ refuted（不成立或已被机制规避）。严重度一律以验证者为准，与原报告冲突处逐条说明。

## 摘要

### 统计

按章节（卡片数 / 严重度 / 验证结论）：

| 章节 | 卡片 | P1 | P2 | P3 | confirmed | partial |
|---|---|---|---|---|---|---|
| 一、后端性能 | 7 | 0 | 4 | 3 | 4 | 3 |
| 二、前端性能 | 6 | 0 | 2 | 4 | 4 | 2 |
| 三、上下文管理 | 10 | 1 | 9 | 0 | 8 | 2 |
| 四、Bug（后端/安全 5、前端 7、契约 2） | 14 | 2 | 8 | 4 | 14 | 0 |
| 五、UI 建议 | 8 | 0 | 3 | 5 | 7 | 1 |
| 六、前后端契约 | 3 | 0 | 0 | 3 | 2 | 1 |
| **合计** | **48** | **3** | **26** | **19** | **39** | **9** |
| 附录 A（refuted） | 1 | — | — | — | — | — |

按验证结论汇总原始 51 条：confirmed 41、partial 9、refuted 1、unverifiable 0。

未发现 P0。3 条 P1 分别落在安全（R24）、中文输入破坏（R29）、上下文可靠性（R14）。P2 里约一半与「数据不可逆丢失」或「上下文/预算失效」相关，优先于纯性能项处理。

### 建议优先修复的 5 条

1. **R24（原 B1，P1 安全）** yolo 模式下 `call` / `%ComSpec%` / 括号块绕过命令风险分类，高危命令无确认执行，`workdir` 还可指向工作区外。yolo 的唯一安全网失效。
2. **R29（原 E1，P1 输入）** 默认「Enter 发送」未排除 IME 组合态：中文输入按 Enter 选字会被 `preventDefault + submit()` 抢先，把未上屏拼音当消息发出。中文用户每次打字都会遇到。
3. **R14（原 C1，P1 上下文）** 单一用户回合发起的长工具循环，`splitMessageTurns` 只有 1~2 个回合 → 摘要压缩、免费裁剪、超窗自救全部 `removed=0`，任务中途 400 中止且本轮推理作废。
4. **R27（原 B5/B6/G4，P2 数据完整性）** 对话快照与 settings.json 非原子整文件覆写、`SaveConversation` 不取 `lockConvWrite`、解析失败静默当空：断电/并发/磁盘满会造成单对话历史或全部设置不可逆丢失，且没有 `.bak` 回读。
5. **R26（原 B4，P2 功能静默失效）** 默认配置（无任何用户 MCP server）重启后内置 DeepSeek 搜索根本不连接，60s 保活也不覆盖它；只有打开设置页才恢复。默认安装即命中。

紧随其后值得同批处理：R36（startMode 100% 不生效，改动极小）、R37/R28（失败被静默吞掉）、R9（启动重写全部对话，与 R27 同链路）。

### 怎么读

- P1 立即修；P2 排期修；P3 顺手修或在相关模块下次改动时带上。
- 「验证结论」里给出验证者一句话依据；与原报告结论冲突时，以验证者修正后的严重度与影响为准。
- 标「交叉引用」的卡片共享同一条链路，修一处时要检查关联处，避免按旧口径重复施治。

## 审查方法与基线

**环境基线（`baseline.md`）**

- 仓库 bee-llm-chat，HEAD `e524ff4`；工作区仅 `.felix/` 未跟踪（不影响审查）。
- 代码规模：非测试 Go 源文件约 120 个；`frontend/src` 合计约 1.3 万行（`App.vue` 2206 行、`SettingsModal.vue` 1853 行）。
- `go vet ./...`：通过（无输出，exit 0）。
- `go test ./...`：全部通过（`felix` 66.7s、`felix/agent`、`builtinmcp`、`ctxlog`、`perfmon`、`video`、`webdoc` 41.7s 均 ok）。
- `npm run build`（vue-tsc + vite）：通过；产物 `dist/assets/index-*.js` 299.34 KB（gzip 101.34 KB）、`SettingsModal-*.js` 68.92 KB（gzip 21.72 KB，懒加载）、`index-*.css` 124.15 KB（gzip 20.82 KB）。
- 既有审查：`性能审查报告-2026-11-20.md`（后端性能）、`docs/performance-review-2026-11-20.md`（前端性能）。本次各域均核对过不与之重复（历史已修复项：git.commit 长尾、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断）。

**方法**

- 7 个分域各自只读通读代码 + 追调用链，必要时取生产日志（`%AppData%\Felix\logs\ctx-2026-11-*.jsonl`、`perf-*.jsonl`）。
- 每条发现由另一位审查员独立复核：逐条 `read` 引用位置 ±40~60 行、`grep` 追真实调用点排除死代码、对数类结论独立复算（日志分位、WCAG 对比度、go-git/Wails 依赖源码），未修改任何源码。
- 本汇总不新增发现，只合并、改档、重排；所有代码引用均来自分域文件原文并经复核者按 HEAD 行号核对。

**判定口径**

- confirmed：代码事实与描述一致，触发路径真实存在。
- partial：问题存在，但严重度、根因或影响量级有偏差；取验证者修正后的描述（偏差逐条写在卡片「验证结论」）。
- refuted：代码事实可能属实但结论不成立，或已被其他机制规避；全部进附录 A。

**合并与编号**

- 只有一处跨域同根因合并：`B5` + `B6` + `G4` → **R27**（同一份对话快照/settings.json 的写入健壮性；B5 是原子性、B6 是串行化、G4 是契约域对前两者的重复记录，`duplicate_of: B5/B6`）。卡片保留全部原始 ID。
- 其余跨维度关联只做「交叉引用」，不合并（根因不同）。
- 各域原始前缀：`A*`=backend-perf、`B*`=backend-io、`C*`=context（含同域并入的 C6/C10）、`D*`=frontend-perf、`E*`=frontend-bugs、`F*`=ui、`G*`=contract。

---

## 一、后端性能

### R1 摘要压缩在每轮模型调用前同步阻塞 30–65 秒，期间前端零事件

- **原始编号**：backend-perf F1 / verify A1
- **位置**：`context.go:466`；链路 `agent/loop.go:484-501`（每轮估算越线 → `e.host.Compact`）→ `host_adapter.go:84-86` → `compaction_merge.go:57`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	prompt := promptText("compaction", map[string]any{"Conversation": truncate(text, 30000)})
  	// 挂 ctx:用户停止生成时压缩请求一并取消
  	reply, err := callLLMWithCtx(ctx, sharedLLMClient120(), baseURL, apiKey, model, prompt, nil)
  ```
- **触发条件**：长工具循环中每轮 `estInput` 越过压缩阈值即同步压缩（日志样本请求在第 46/98/122 轮触发）。
- **影响**：压缩期间 agent 主循环停摆，前端收不到任何 thinking/text/tool 事件，只有一个压缩后 `context_compacted`。日志复算：4 次 compress `ms`=34317/38118/65231/30899，合计 168565ms，占该请求 912811ms 墙钟的 18.47%；14 分钟内连压 4 次，用户体感是反复无征兆卡住半分钟以上。
- **建议**：压缩前 `Emit` 一个 `compacting` 事件；给摘要调用单独的短超时与输出上限；针对「越线即压 → 继续跑 → 再越线」的循环做一次性压到目标水位以下。不要照抄 `suggest.go` 的 `thinkingParamFor(model, thinkingOff)`——对本机 `mimo-v2.6-pro` 是空操作（见验证结论）。
- **验证结论**：partial — 阻塞时长与占比已用日志独立复算成立；但「未关闭思考导致几十秒」不成立：摘要模型不在 `thinkingStrengthRules` 任何家族内，`ThinkingParamFor` 返回 nil，传与不传完全相同，几十秒主要由 1718–3646 字符的输出量解释。
- **交叉引用**：R15、R16、R21（压缩质量与摘要去向）。

### R2 每次回复收尾都在 `done` 之前同步做一次模型判定（默认开启）

- **原始编号**：backend-perf F3 / verify A3
- **位置**：`agent/loop.go:754-761`；被调方 `agent/judge.go:15`、`:34-41`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  				judge := func() (bool, string) {
  					ok, why, jerr := JudgeAbnormalEnd(ctx, e.host.HTTPClient(), baseURL, apiKey, model, resp.Content, cfg.prompt(PromptJudge, nil))
  ```
  `judgeTimeout = 60 * time.Second`（`agent/judge.go:15`），请求体只含 `model/messages/stream`。
- **触发条件**：默认 `AutoContinue: true`（`settings.go:145`）下，正文 ≥ `autoContinueMinText`（30）的正常回复收尾；硬截断与本地启发式命中时提前返回不走 judge。
- **影响**：用户看完最后一段正文后 `done` 被这次非流式往返推迟，最坏等满 60s 才从「生成中」切到完成态；思考型模型还会多烧一段推理 token。日志侧本机 `autoContinue:false`，121 个请求「最后一条 llm → request_end」p50=0.00s、p90=4.71s，正好反证延迟只在开关开启时出现。
- **建议**：把判定移出关键路径——先发 `done` 再异步判定，结果只用于下一轮续跑决策；确需同步则关思考（对已收录家族有效）并把超时收到数秒级。
- **验证结论**：confirmed — 行号、路径、默认开关、p50=0.00s 全部复现；仅「关思考」这半条对未收录模型无效。

### R3 追问推荐：每条回复结束额外发一次模型请求，且不可取消

- **原始编号**：backend-perf F6 / verify A6
- **位置**：`suggest.go:65`；前端触发 `frontend/src/App.vue:708-728`、`:978`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```go
  	reply, err := callLLMWithParams(context.Background(), sharedLLMClient120(), baseURL, apiKey, model, prompt, nil,
  ```
- **触发条件**：`FollowupSuggest: true`（默认，`settings.go:146`）且本轮正常 `done`；快速连发、切换对话、点停止都不会中断已发出的请求。
- **影响**：每条回复固定多一次非流式调用（输入为最近 5 条用户消息 + 上一条回复）；`context.Background()` 只能等模型返回或客户端 120s 上限，前端丢弃结果但后端请求仍占用上游并发配额，连发时会叠加多条在途请求。
- **建议**：App 级派生出可取消 ctx（新消息/停止/切换对话时 cancel）+ 15–20s 专用超时；可再按回复长度/是否有工具轮次决定是否值得请求。
- **验证结论**：confirmed — 代码、默认开关、前端触发点全部核实；准确口径是「开关开启且正常 done 时」。

### R4 流式 tool_calls 参数用字符串 `+=` 累积，单次大参数呈平方级复制

- **原始编号**：backend-perf F2 / verify A2
- **位置**：`agent/stream.go:680`；累积器结构 `:508-510`
- **严重度**：P3（原报告 P2；验证者按影响下调）
- **证据**：
  ```go
  				acc.Args += tc.Function.Arguments
  ```
  `tcAcc` 为 `*tcAcc`，每次增量把「已累积整串 + 本次分片」重新分配并复制，复杂度 O(L²/c)。
- **触发条件**：单个 tool_call 的 arguments 很长且被上游按 token 级小分片下发，典型是 `write`/`edit` 携带整文件正文（几十~几百 KB）。
- **影响**：L=200KB、c≈30B 时复制总量约 L²/(2c)≈0.67GB，但摊薄在整个生成时长上（L=200KB 需数万 token、几十秒，每个增量只多一次约 20µs 的 memcpy），不构成「卡顿数百毫秒到数秒」；实际收益是分配/GC 次数减少，用户可感知延迟收益小。
- **建议**：`tcAcc.Args` 改 `strings.Builder`（累积器本身是指针），还原 `Resp.ToolCalls` 时取一次 `String()`。低风险、等价行为。
- **验证结论**：partial — 代码属实；复制量量级与影响都需下调（应为 L²/(2c) 且被生成时长摊薄），故 P2→P3。
- **交叉引用**：R46（同类大参数经事件层全量过 IPC）。

### R5 微压缩只按「工具结果长度」决定参数瘦身，write/edit 的整文件正文永不瘦身

- **原始编号**：backend-perf F4 / verify A4
- **位置**：`agent/microcompact.go:89`、`:130-131`、`:71`、`:145-148`
- **严重度**：P3（原报告 P2；验证者按影响下调）
- **证据**：
  ```go
  		if len([]rune(content)) <= microCompactMinRunes {
  ```
  ```go
  				if n > microCompactArgsMinRunes {
  					next[k].Function.Arguments = microCompactArgsEmpty
  ```
- **触发条件**：历史中存在参数超 `microCompactArgsMinRunes=200` 而结果很短的调用（write/edit 的常态）；随后请求继续跑轮次。
- **影响**：参数瘦身嵌在「结果已占位」分支内（结果 >800 字才占位），而日志里 write 结果 p50=33/p99=72/max=92、edit p50=28/p99=91/max=116，永不命中 → 与 `:107-109` 注释及 AGENTS.md「write/edit 正文是历史膨胀的另一半」的承诺相反。修正：参数**不跨请求携带**（`toWailsMsg` 只发正文），只在单次请求的工具循环内重复，且重复前缀基本命中 prompt cache（长请求 cacheRate 0.98–0.99），「30 万 token 级重复计费」显著高估。
- **建议**：参数瘦身与结果长度解耦：对已滑出最近 K 轮窗口的 write/edit 调用按参数长度单独判定并瘦身为 `"{}"`，保留一行「改过哪个文件」摘要；`toolCallLabel` 对超长参数只取前若干字节。
- **验证结论**：partial — 机制核实（结果永远 <800），但影响被拔高，降至 P3；`:107-109` 的取舍是有意设计，只是没覆盖写类工具。
- **交叉引用**：R46（write/edit 正文经 segments 进快照）。

### R6 后台任务行缓冲 `carry` 无上限，无换行输出可把内存撑到与输出同阶

- **原始编号**：B3
- **位置**：`background.go:96-116`（`carry` 定义 `:98`、append `:105`、切行 `:106-114`）；环形上限在 `:37`、`:52-70`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  func (w *bgLineWriter) Write(p []byte) (int, error) {
  	w.mu.Lock()
  	defer w.mu.Unlock()
  	w.carry = append(w.carry, p...)
  ```
- **触发条件**：`run_command background:true` 启动的程序长时间只输出 `\r`/不输出换行——进度条（pip/npm/ffmpeg）、`powershell -NoNewline`、单行 minified JSON/大 base64、被二进制污染的 stdout。
- **影响**：环形缓冲只约束解码后文本，`carry` 只由 `\n` 驱动移交且无上限 → 内存随输出量线性增长（与「固定 200K 字符」设计目标相反）；切行时 `decodeOutput` + `[]rune(string(p))` 二次放大，峰值远超输出体积，大输出可致 OOM。
- **建议**：`carry` 超过阈值（如 1MB）时强制按「超长行」处理：截断并写一条「本行过长已截断，共丢弃 N 字节」占位后清空；`bgOutput.Write` 对大入参先按 rune 上限裁剪。
- **验证结论**：confirmed — `carry` 无任何上限，只由 `\n` 驱动；触发低频但缺陷确定、修复成本极低。

### R7 HTML 预览内联只有单资源上限，没有总量闸

- **原始编号**：B7
- **位置**：`htmlpreview.go:31-34`、`:119-121`、`:141`、`:182-193`、`:195-206`；前端 `Attachments.vue:65-78` → `HtmlPreview.vue:95`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	info, err := os.Stat(full)
  	if err != nil || info.Size() > inlineImgMax {
  		return "", false
  	}
  ```
  ```go
  	html = reImgSrc.ReplaceAllStringFunc(html, func(m string) string {
  ```
- **触发条件**：交付卡片/附件点「预览」打开图片较多的本地 HTML（截图报告、相册页、导出文档）。
- **影响**：`inlineTextMax=1MB`/`inlineImgMax=10MB` 只约束单资源，`<img>` 与 CSS `url()` 逐个无条件内联且 base64 再放大 4/3。20 张 8MB 图 → 约 213MB 字符串，叠加 script/link/img/css 4 趟重建与 Wails JSON 序列化，整串作为 `srcDoc` 进 WebView2 → Go/WebView 侧数百 MB 峰值、界面长时间卡死甚至渲染进程崩溃，无提示与降级。修正：复杂度是 4 趟 O(n) 重建，**不是** O(n²)。
- **建议**：累计内联字节计数（如 32MB 上限），超限停止内联并保留原引用 + 提示；script/css 计入同一预算；用 `strings.Builder` 一次性拼装。
- **验证结论**：confirmed — 仅单资源上限、无累计闸；复杂度描述需修正为 4 趟 O(n)，但数百 MB 峰值与卡死结论成立。

---

## 二、前端性能

### R8 流式期间代码块无行数上限地逐行渲染

- **原始编号**：frontend-perf F1 / verify D1
- **位置**：`frontend/src/components/CodeBlock.vue:39`（配合 `:31`、`:40-41`、`:61-67`、`:111`；调用点 `MdBlocks.vue:58-60`、`FinalAnswer.vue:18`、`:34-35`、`:41-43`）
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```ts
  const collapsible = computed(() => props.expandable && lines.value > MAX_INLINE_LINES);
  ```
  ```ts
  const folded = computed(() => collapsible.value && !props.streaming);
  ```
- **触发条件**：回复体含 >20 行长代码块（200~2000 行的整文件/长 HTML/SQL）且正在流式输出；`MAX_INLINE_LINES=20` 只在生成结束生效，`FOLD_CHARS=20000` 的正文折叠在 `streaming` 期间也不生效（`FinalAnswer.vue:41-43`），没有第二条兜底。
- **影响**：每次 patch（上限 `MAX_BPS=30` 批/秒）都重建 `split('\n')` 数组 + N 个行对象并 keyed diff N 个子节点，DOM 为 3N；N=1000 时单次约 3000 节点 patch + 整块重新布局，30 次/秒；累计 O(N²)。表现为长代码块输出时逐帧掉帧、光标跟随卡顿。
- **建议**：流式期间加硬上限（如只渲染最后 200 行 + 「已省略 N 行」），结束后仍走 20 行折叠；`codeLineViews` 只在行数变化时重建。
- **验证结论**：confirmed — 行号、调用点、折叠语义全部吻合；「流式不折叠」是有意取舍，但缺少行数硬上限。

### R9 启动恢复把每条从磁盘读回的对话整份重写回磁盘

- **原始编号**：frontend-perf F3 / verify D3
- **位置**：`frontend/src/composables/useChatStore.ts:160`（`:124-130`、`:158-170`、`:87-107`）
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```ts
        const prev = lastSavedRef.get(c.id);
        if (prev === c) continue; // 引用未变 → 跳过
  ```
- **触发条件**：启动恢复历史对话后发生任意一次 `chat` 变更并过 400ms debounce（或 `pagehide` → `flushNow`）；`loadOne` 从不登记 `lastSavedRef`，故刚读回的对话全部被判为「需要写盘」。
- **影响**：N 个对话各触发一次 `SaveConversation`：渲染进程逐个 `JSON.stringify` + 跨进程 RPC + Go 侧 `json.MarshalIndent` 写文件，内容与磁盘完全一致。50 条 × 200KB ≈ 10MB 序列化突发落在「刚启动第一次操作」那一帧，磁盘上 N 次无意义写入还污染慢操作统计。
- **建议**：`loadOne` 成功写入 `chat.value` 后把新对象登记进 `lastSavedRef`（语义：磁盘已是这份内容），随后 `pending.delete(id)`。
- **验证结论**：confirmed — 「引用相同才跳过」的兜底对刚读回的对话全部失效；`pending` 守卫只覆盖读回之前的窗口。

### R10 `range` 每次求值返回新对象，使 watch 每帧多触发一次高度测量

- **原始编号**：frontend-perf F2 / verify D2
- **位置**：`frontend/src/components/MessageList.vue:161`（`:140-142`、`:175`、`:453-459`、`:211-232`、`:418-422`、`:451-452` 注释）
- **严重度**：P3（原报告 P2；验证者按影响下调）
- **证据**：
  ```ts
  const range = computed(() => {
  ```
  ```ts
      if (virtual.value) nextTick(scheduleMeasure);
  ```
  watch 的源是 `[range, virtual]`，`{ flush: 'post' }`（`MessageList.vue:453-459`）。
- **触发条件**：`virtual.value === true`（消息数 > 8）且正在流式回复——`patchMsg` 每帧替换 `props.messages` 数组身份，`itemH`/`range` 随之重算为新对象，watch 必然触发。
- **影响**：每帧多一次「遍历渲染窗口 + 读 N 个 `offsetHeight`」的查询与 `heights` 比较，与 ResizeObserver 的 `measure()` 叠加。修正：多出的 `measure()` 被 rAF 合并落到下一帧，读时布局本就要为绘制发生一次，**不是**两次强制重排；量级远小于同帧的 Markdown/代码块重渲染。与 `:451-452` 注释「不必跟着消息数据每帧测量」的实现意图矛盾。
- **建议**：watch 源改为标量 `[() => range.value.start, () => range.value.end, virtual]`，并让 `measure()` 在节点集合与高度未变时短路。
- **验证结论**：partial — 机制属实（新对象 → watch 触发），但「双重强制布局」被拔高，按影响只能定 P3。

### R11 流式播放视图 `view` 写进消息对象，随 debounce 落盘并常驻内存

- **原始编号**：frontend-perf F4 / verify D4
- **位置**：`frontend/src/composables/useStreamPlayer.ts:243`（`:279-287` 收尾；`useChatStore.ts:164`；`git.go:362-379`）
- **严重度**：P3（原报告 P2；验证者按影响下调）
- **证据**：
  ```ts
        opts.patch({
          segments: smodel.segments,
          view: buildPlayViewLocal(),
          streaming: !playCompleted,
        });
  ```
- **触发条件**：流式期间出现 >400ms 到达停顿（模型思考、工具执行、网络抖动）→ debounce 到点，把当前对话这条消息的 `segments + view` 整份写盘。
- **影响**：每次落盘 payload 近乎翻倍（`view` 是已播正文的截断副本），内存里同一条回复同时存在 `segments`/`view`/`text` 三份正文。修正：只在停顿间隙写一次、只写当前一个对话、收尾 `view: undefined` 覆盖回干净版本，属临时冗余而非长期磁盘膨胀（Go 侧 `json.RawMessage` 原样落盘属实）。
- **建议**：落盘前剥掉 `view`/`streaming`，或让播放视图留在 `StreamPlayer` 内部（App 层 `shallowRef` 单独传）。
- **验证结论**：partial — 代码与写入路径属实，但影响被拔高，P2→P3。
- **交叉引用**：R27（同一份快照写入链路）、R46（Args 侧同类膨胀）。

### R12 启动埋点 `perfMark('boot')` 落在 onMounted 内，覆盖不到它所在的那次长任务

- **原始编号**：frontend-perf F5 / verify D5
- **位置**：`frontend/src/App.vue:341`；`utils/perfProbe.ts:113-118`、`:392-407`；`main.ts:13-20`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
  perfMark('boot');
  ```
  ```ts
  function markBefore(t: number): { name: string; agoMs: number } | null {
    for (let i = marks.length - 1; i >= 0; i--) {
      if (marks[i].ts <= t) return { name: marks[i].name, agoMs: Math.round(t - marks[i].ts) };
  ```
  （`markBefore` 只取 `ts <= t` 的 mark，见 `perfProbe.ts:113-118`）
- **触发条件**：冷启动。`bootstrap()` 先 `await initUIStore()` 再 `createApp(App).mount('#root')`，挂载/首屏长任务的 `startTime` 早于 onMounted 内写入的 boot mark → `markBefore(startTime)` 返回 null。
- **影响**：11-20 报告为「227ms 无主长任务」补的 boot mark 对目标任务无效，启动段长任务仍无法归因是首屏渲染、UI 状态 RPC 还是设置序列化。真实日志中 `ui.longtask` 无任何 `nearMark:"boot"`。仅影响诊断，不影响用户可感知性能。
- **建议**：启动第一个 mark 前移到 `main.ts` 模块顶层；`initUIStore` 前后各打 `boot:uistate-start/end`；`App.vue` 的改为 `boot:mounted`。
- **验证结论**：confirmed — 启动顺序与 `markBefore` 实现确认，逐字行号吻合。

### R13 附图缩略图 data URI 的模块级缓存无上限、不随对话切换释放

- **原始编号**：frontend-perf F6 / verify D6
- **位置**：`frontend/src/composables/useImageThumbs.ts:11`（`:15-40`；调用方 `MessageItem.vue:83-85`、`Composer.vue:187-194`）
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
  const cache = new Map<string, string>();
  ```
- **触发条件**：浏览带附图的对话（每张图都走 `ImageThumb` 返回 data URI）；失败也缓存空串；全仓无 `delete`/`clear`/LRU。
- **影响**：内存随「本进程内看过的带图消息数」单调增长且不回落；后端缩略图长边 320 / JPEG q82，webp·bmp 原样透传上限 2MB，单条几十 KB~数 MB，与流式时段 233~335MB 的堆压力叠加放大 GC 停顿。
- **建议**：`cache` 加上限（LRU 64 条或总字节上限），切换对话/批量卸载时按对话清理。
- **验证结论**：confirmed — 只有 `cache.set`，无删除/淘汰。

---

## 三、上下文管理

### R14 单一用户回合的长工具循环既不能摘要压缩、也走不到免费裁剪：唯一缓解是 microcompact

- **原始编号**：context F1 / verify C1
- **位置**：`context.go:219`、`:320-323`；`agent/loop.go:680-689`
- **严重度**：P1（原报告 P1，验证维持）
- **证据**：
  ```go
  	removable := turns[start:]
  	if len(removable) <= compactKeepTurns {
  		return 0, 0, ""
  	}
  ```
  `splitMessageTurns` 只在 `role == "user"` 处切块（`context.go:219`）。
- **触发条件**：单个用户回合发起的长时间 agent 任务（几十轮 read/edit/run_command），对话里只有 1~2 条 user 消息；128K 窗口下 20~30 轮工具往返即可撞上限（工具结果单条回填上限 4000 字符）。
- **影响**：引擎里只有 1 个回合 → `len(removable)=1 <= compactKeepTurns(2)` 在阶段①免费裁剪之前就早退；超窗自救 `Compact` 返回 `removed=0` 时不 `continue`，直接 `Emit` 一个 `Error: "模型调用失败:"+err.Error()` 的事件并结束整个 Run。三条自救路径全失效，任务中途中止且本轮推理作废，重发后模型丢掉已完成的工具证据、重复劳动。前端 `toHistory` 只发 user/assistant 纯文本，工具往返只在本次 Run 内追加——这正是最需要长上下文的场景。
- **建议**：把阶段①（`pruneToolResults`）提到回合早退之前，或按「assistant(tool_calls)+tool」往返组切出可裁剪段；超窗自救 `removed==0` 时退回 microcompact 强制清理（`upto=len(messages)`、`minBatch=1`）并在事件里说明；「无法压缩」落 ctxlog + 用户可见提示。
- **验证结论**：confirmed — 代码路径无其他兜底；本机窗口 380K 未观测到该故障，判定成立（P1 保留，属可靠性缺陷而非普遍故障）。
- **交叉引用**：R15、R19、R20（压缩/估算同链路）。

### R15 摘要生成依赖可选的 TitleModel（默认空）：默认配置压缩退化为直接丢弃

- **原始编号**：context F2 / verify C2
- **位置**：`context.go:364-372`；`settings.go:119-149`（`defaultSettings()` 无该字段）；`frontend/src/composables/useSettings.ts:22`
- **严重度**：P2（原报告 P1；验证者下调）
- **证据**：
  ```go
  	if len(compactedBlocks) > 0 {
  		if titleModel := strings.TrimSpace(cfg.TitleModel); titleModel != "" {
  ```
- **触发条件**：默认设置（从未选过「标题生成模型」）+ 任一越过压缩阈值的多回合对话（≥3 个 user 回合首次压缩）。
- **影响**：摘要整段跳过、`summary` 保持空 → 被压缩的旧回合一次性可达数万 token，全部永久丢失且无摘要替代，system 前缀只剩一行失败提示 + 最多 12 条缓存路径；模型忘记最初的用户要求与已完成结论。修正：只有被删消息含 `[结果已保存]` 路径时，`context.go:380-387` 才会拼出非空 summary，此时 UI 才错误显示「旧对话已摘要化」；否则 `agent/loop.go:505-507` 会正确显示「摘要生成失败」。且「直接丢弃」是 `context_test.go:208/229-231` 显式接受的降级路径。
- **建议**：摘要模型兜底到当前对话模型（`suggest.go:49` 的 `resolveModel` 是现成模式）；无法生成摘要时保持 `summary` 为空并把「未配置标题模型 → 压缩将丢历史」提示到设置页/压缩事件。
- **验证结论**：partial — 默认新装确实「压缩无摘要」，但 UI 误导有条件、丢弃是设计内降级，P1→P2。
- **交叉引用**：R1（压缩耗时）、R16（摘要去向）。

### R16 生成的摘要从不写回 messages：同一次 Run 内压缩等于「只删不摘」

- **原始编号**：context F3 / verify C3
- **位置**：`context.go:389-401`；`agent/loop.go:501-516`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	merged := make([]map[string]any, 0, len(msgs)-len(removedMsgs)+1)
  	for _, t := range turns[:start] {
  		merged = append(merged, t...)
  	}
  ```
- **触发条件**：长任务中途触发一次摘要压缩（`len(compactedBlocks) > 0`）后，同一 Run 还要继续跑若干轮；或一次 Run 内连续压缩。
- **影响**：重组只由旧摘要块（首次压缩时为空）与保留回合组成，新 `summary` 只作为 `context_compacted` 事件字段送前端（`App.vue:1127-1131` 仅在 `coveredCount>0` 时回写会话）。压缩付了一次付费摘要调用，但当前 Run 的剩余轮次拿不到它——模型重新探索、重读文件，收益要等用户下次发消息才兑现。
- **建议**：`compactMessages` 重组时把摘要作为首条 user 消息插回（`SummaryMsgPrefix + "\n" + summary`），`start > 0` 时替换旧摘要块；同步处理 `roundMsgStart`/`lastPromptMsgCount`（见 R18）。
- **验证结论**：confirmed — `*messages` 无插入路径，事件是唯一出口；无历史修复项。

### R17 摘要块被 `MergeAdjacentUsers` 与未覆盖 user 合并：`coveredCount` 与实际覆盖错位

- **原始编号**：context F4 / verify C4
- **位置**：`context.go:366-368`、`:375`；`agent/context.go:77-78`、`:443-447`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  				oldSummary = summaryText(turns[0][0])
  ```
  ```go
  	coveredFront = countFrontMessages(removedMsgs)
  ```
- **触发条件**：对话跨请求压缩 ≥1 次后再次触发压缩（长对话常态）。
- **影响**：下一次压缩时 `turns[0][0]` 是「摘要 + 第一条未覆盖 user 消息」，正文被并入 `oldSummary`；`coveredFront` 只统计被整块删除的条数。以 `[U1,A1,U2,A2,U3,A3,U4,A4]` 推演：`coveredFront=2` → 前端按 count 跳过 U1..A2 → **U3/A3 被重复发送**（已进摘要），**A2 既不进摘要也不再发送**（永久从重建上下文消失）；`oldSummary` 还会随每次压缩吞入 user 正文（可能是最初那段长需求），无谓膨胀并提前触发 `summaryRollupChars` 重写。
- **建议**：摘要块不参与 `MergeAdjacentUsers`（或与首条历史 user 之间用 assistant 占位隔开）；`coveredFront` 计入被摘要块吸收的 user；`oldSummary` 只取摘要块自身段（记录偏移或另存结构化字段）。
- **验证结论**：confirmed — 链路逐段成立，推演已用 `context_test.go:372-382` 的合并断言核对。

### R18 压缩后 `roundMsgStart` 索引未作废：microcompact 边界失效

- **原始编号**：context F5 / verify C5
- **位置**：`agent/loop.go:396`、`:453-454`、`:501-504`、`:680-681`；夹取逻辑 `agent/microcompact.go:57-59`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  		if realInput >= pruneThreshold && len(roundMsgStart) > microCompactKeepRounds {
  			if n, saved := pruneOldToolResults(messages, roundMsgStart[len(roundMsgStart)-microCompactKeepRounds], 1); n > 0 {
  ```
- **触发条件**：一次 Run 内发生压缩（阈值压缩或超窗自救），且之后 15 轮内 `realInput >= pruneThreshold` 再次成立；单次删除条数越多越严重。
- **影响**：`roundMsgStart` 按旧 `len(messages)` 记录，压缩删消息后索引整体偏大 K，`upto` 被放宽甚至夹到末尾（`microcompact.go:57-59`）→ 最近 15 轮（本应完整保留）乃至当前轮刚拿到的工具结果被换成一行占位，模型「刚读过的文件」突然消失。代码只重置了 `pendingVisionIdx` 并注释说明「下标随之失效」，漏掉同样按下标使用的 `roundMsgStart`。
- **建议**：两处 `Compact` 之后统一修正 `roundMsgStart`（减去被删条数或重建为 `[]int{len(messages)}`），与 `pendingVisionIdx` 合并成同一个「messages 重建」收尾函数。
- **验证结论**：confirmed — 时依赖（压缩后水位通常回落），长 Run 可重现。

### R19 microcompact 的滞回假设在「最近 15 轮本身已超阈值」时不成立

- **原始编号**：context 同域并入 C6（verify C6）
- **位置**：`agent/loop.go:453-459`
- **严重度**：P2（验证者 P2，维持）
- **证据**：
  ```go
  		if realInput >= pruneThreshold && len(roundMsgStart) > microCompactKeepRounds {
  			if n, saved := pruneOldToolResults(messages, roundMsgStart[len(roundMsgStart)-microCompactKeepRounds], 1); n > 0 {
  ```
- **触发条件**：最近 15 轮 + 固定开销自身已高于水位（`pruneThreshold = max(阈值%, 窗口 10%)`）。日志样本请求 `threshold=89600`：第 26/40/46/68/76/82/84/91/92 轮共 9 次 prune，第 76/84/91/92 轮 `pruned=3/1/1/1`、`savedRunes=3034/1842/918/3073`，`realTok` 在 89607~100671 间反复越线。
- **影响**：清到底后仍在水位之上 → 每轮只多出一个滑出窗口的候选，形成「微小收益 × 每轮改写历史前缀」：前缀 cache 反复被打穿，microcompact 自身 CPU 与 token 成本变成一个稳态税。修正：实际间隔 1~8 轮，并非严格每轮；成本量级（30 轮≈1M token 当量）是静态估算，本机日志不能直接证实。
- **建议**：引入滞回——清理后设定冷却期或一次性批量清到目标水位以下再停，并让清理目标与水位之间留出余量（避免「清一个、越一次」）。
- **验证结论**：confirmed — 9 次 prune 的实测分布与「清到底仍越线」的定性一致。

### R20 token 估算不计 `reasoning_content`

- **原始编号**：context F6 / verify C7
- **位置**：`agent/context.go:350-395`（`:353`）；`agent/loop.go:812-815`；`agent/token_bias.go:48-69`；`agent/loop.go:83-88`、`:109-118`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  		switch c := m["content"].(type) {
  		case string:
  			total += estimateTextTokens(c)
  ```
  每轮把 `resp.Reasoning` 写回 assistant 消息并随历史回传（`agent_flow_test.go:156` 断言必须回传）。
- **触发条件**：默认思考强度 medium（`settings.go:131`）下的长工具循环。
- **影响**：估算器对每段 thinking 计 0。但 `CalibrateTokenEstimate` 用含 reasoning 的真实 `usage.prompt_tokens` 与整段估算求 ratio、EMA 更新全局 bias，阈值/预算/`SetContextPressure` 分母都用 bias 折算 → 系统性低估被大部分吸收，只剩 3~5 轮 EMA 滞后 + 首轮无样本。真实日志 `llm.ratio` 未出现随轮次单调失控（如 11-21 02:06 一条 56 轮请求 ratio=1.33、cacheHit 97.6%）。原描述「20~60k token 漏计 / 窗口 15%~47% / 正反馈」是按未校准估算推的，量级被放大。
- **建议**：`EstimateMessagesTokens` 增加 `reasoning_content` 分支（与 content 同口径），或按「每轮固定开销 + 长度」计入，减小 EMA 滞后。
- **验证结论**：partial — 代码事实成立，影响被高估，P2 维持（建议值得做）。

### R21 摘要输入被头部截断到 30000 字符：最近、最关键的被压缩内容进不了摘要

- **原始编号**：context F7 / verify C8
- **位置**：`context.go:464`；`app.go:242-247`；拼接逻辑 `context.go:438-459`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	prompt := promptText("compaction", map[string]any{"Conversation": truncate(text, 30000)})
  ```
  `truncate` 只保留开头（`app.go:247`：`return string(r[:n]) + "…"`）。
- **触发条件**：一次压缩删除的消息较多：按每条 800 字符算 30000/800 ≈ 37 条即触顶；含长 user 消息时可能十来条就触顶。
- **影响**：丢掉的是时间上最靠后的被压缩内容——正是紧邻保留上下文的那段状态（刚做完什么、下一步计划、相关文件路径），而 `prompts/compaction.md` 明确要求覆盖「关键文件路径」「待办事项/下一步计划」。摘要只记得很早的旧内容，最容易导致模型「不知道刚才干到哪」；截断静默，无埋点。
- **建议**：改为「头 + 尾」保留（复用 `headTailPreview`/`tailDigest` 思路），或按回合从最新往前填预算；ctxlog 记录 `summaryInputChars` 与实际截断量。
- **验证结论**：confirmed — 代码与拼接顺序确认，user 消息不截断会让触顶更早。
- **交叉引用**：R1、R15。

### R22 AGENTS.md 注入无任何长度上限，MEMORY.md 的 8KB 预算只在工具写入路径生效

- **原始编号**：context F8 / verify C9
- **位置**：`memory.go:62-87`、`:31-40`、`:96-105`；`host_adapter.go:94-117`；后果链 `agent/loop.go:329`、`:114-116`、`:497-499`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	if a := strings.TrimSpace(readWorkspaceFile(ws, agentsFile)); a != "" {
  		sb.WriteString("## 工作区指令(AGENTS.md)\n")
  		sb.WriteString(a)
  ```
- **触发条件**：工作区里存在较大的 AGENTS.md（从别的仓库复制来的 agent 说明、塞进规范文档），或用户/外部程序直接编辑 MEMORY.md 超限（8KB 预算只在 `appendMemoryFile`/`replaceMemoryLine` 强制）。
- **影响**：`fixedTokens` 上冲 → `computeMsgBudget` 被 `ctxLimit/5` 下限夹到窗口 20%、`compactTarget` 被夹到 0 → 压缩只能把消息删空却仍装不下固定开销，每次请求都 400、超窗自救压不出任何东西，用户只看到「模型调用失败」而不知道根源是记忆文件。示例：200KB 中文 AGENTS.md ≈ 20 万估算 token，已超过 128K 窗口本身。
- **建议**：注入前对 AGENTS.md/MEMORY.md/global_memory.md 统一施加上限（如 8KB/4KB，超限截断并追加「完整内容见路径」）；对 AGENTS.md 也定义预算；`fixedTokens > ctxLimit/2` 时输出指名文件的用户可见告警。
- **验证结论**：confirmed — 后果链成立；触发需放入超大文件，属防御缺失。

### R23 运行中切模型把 ctxLimit 重置为 `DefaultContextTokens`，Go 侧没有内置窗口表

- **原始编号**：context 同域并入 C10（verify C10）
- **位置**：`agent/loop.go:401-416`（`:409-411`）；`host_adapter.go:125-141`；前端 `utils/context.ts:17-48`、`:93-95`；`SettingsModal.vue:480-497`；`StatusBar.vue:58-70`
- **严重度**：P2（验证者 P2，维持）
- **证据**：`ctxLimit = DefaultContextTokens`（`agent/loop.go:409-411`），随后 `ContextOverrides` 仅在 `s.ModelContexts[model]` 有配置时覆盖；`host_adapter.go:125-141` 未配置返回 0 → 引擎停在 131072。
- **触发条件**：运行中切换到一个未在 `modelContexts` 配置过窗口的模型（旧配置或手改配置；经 UI「添加模型」的模型一般已写入内置表上限）。
- **影响**：本 Run 内按 131072（而非真实 1M 等）口径做压缩决策 → 过早触发破坏性压缩与预算下调。`active_model_switch_test.go:104-113` 把该回落固化为预期（刻意不沿用旧窗口）；`StatusBar.vue` 的 `budgetStale` 会在下一轮提示「后端口径待下一轮刷新」，前后端不一致可见。
- **建议**：把内置窗口表收敛为 Go 侧单一来源（前端从同一数据生成），或切模型时把前端 `resolveContextLimit` 的起始值随请求传给引擎。
- **验证结论**：confirmed — 触发面比描述窄（未配置模型这一子集），影响真实。

---

## 四、Bug（后端/安全 · 前端 · 契约）

#### 4.1 后端 / 安全

### R24 yolo 模式下命令风险分类可被 cmd 间接调用绕过，高危命令静默执行

- **原始编号**：B1
- **位置**：`command_policy.go:517-519`、`:380-384`、`:549-557`；生产入口 `agent/loop.go:883-887` → `host_adapter.go:173-178`；`command.go:266-293`（workdir 允许绝对路径）
- **严重度**：P1（原报告 P1，验证维持）
- **证据**：
  ```go
  		name := normalizeCmdName(cmdName)
  		if isHighRiskCommand(name) {
  			return CommandRiskHigh
  ```
  ```go
  var shellWrappers = map[string]bool{
  	"cmd": true, "powershell": true, "pwsh": true,
  ```
- **触发条件**：`permissionMode=yolo`（自动批准）+ 模型输出带 cmd 间接调用的命令（`call`/`start`/`%ComSpec%`/括号块），尤其同时传工作区外 workdir。
- **影响**：分类只看每段第一个 token：`call del /q *` → name=`call` 非高危、非包装器、无敏感规则 → Low；`%ComSpec% /c del /q *`、`(del /q *)` 同理。`classifyCommandArgs` 不读 workdir，而 `resolveWorkdir` 允许绝对路径指向工作区外 → `call del /q *` + 工作区外 workdir 在 yolo 下无任何确认即清空该目录。yolo 的唯一安全网（静态分类）被绕过，README:200 与 `agent/loop.go:884` 注释的承诺不成立。auto 模式仍会弹确认，属 yolo 专属风险。
- **建议**：`call` 视为包装器（script=其余全部参数）；`start` 跳过 `/b` 等开关后递归；段首 `(`/`)` 当分隔符剥离；命令名含 `%VAR%` 直接判高危；把 workdir 纳入分类（工作区外即高危或强制一次确认）。
- **验证结论**：confirmed — 逐案推演均为 Low；生产入口是 `host_adapter.go:173-178`（`runCommandYoloSkipConfirm` 只被测试引用，判据相同），`command_policy_test.go:71-148` 未覆盖这三类写法。
- **交叉引用**：无（独立安全项）。

### R25 write/edit 轮的「脏文件快捷路径」绕过全部忽略规则

- **原始编号**：B2
- **位置**：`git.go:456`、`:466-472`、`:487-495`；忽略规则只在 `git_candidates.go:95`/`:101` 的遍历分支构造
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	dirty, unknownChange := takeDirty(convId)
  	var changed, removed []string
  	if len(dirty) > 0 && !unknownChange {
  		changed = dirty
  ```
  ```go
  	for _, p := range changed {
  		if _, err := wt.Add(p); err != nil {
  ```
- **触发条件**：某一轮只调用 write/edit（无 run_command），且写入路径命中用户忽略规则（`dist/`、`*.log`、`.env`、`.vscode/`），或写入 AGENTS.md/MEMORY.md 本体。
- **影响**：go-git v5.19.2 `Worktree.Add(path)` 内部以空 ignore 列表调 `doAdd`，不套用 `wt.Excludes` → 用户 `.gitignore`/`core.excludesFile` 与程序自有的记忆文件/粘贴目录排除在这条路径上全部失效。被忽略的产物/敏感文件进入 `%AppData%\Felix\git\<convId>` 对象库（无 gc/prune、无配额），历史污染与磁盘不可控增长，「回退到此回复」对这些文件的效果偏离设计；违反 `git.go:139-141`「完全沿用用户已有的 git 忽略配置」的承诺。修正：「永久 tracked、后续每轮改动都被提交」不准确——之后若走遍历分支，被忽略路径会进 `removed` 被 `wt.Remove` 提交删除；记忆文件另有 `dropTrackedMemoryFiles` 兜底。
- **建议**：`changed = dirty` 之后仍用 `newWorkspaceIgnore(ws, shadowRepoExcludes())` 的 matcher 过滤一遍（与遍历分支同口径），记忆文件/粘贴目录强制剔除。
- **验证结论**：confirmed — go-git 源码语义已逐段核对（`worktree_status.go` 的 `doAdd`/`excludeIgnoredChanges`/`status.go` 的 `File`），核心影响（历史污染、无 gc）成立。

### R26 默认配置下内置 DeepSeek 搜索 MCP 启动时根本不连接，保活也不覆盖它

- **原始编号**：B4
- **位置**：`app.go:114-123`、`mcp.go:93-109`、`:117`、`:308-346`（`:326`）、`:260-271`、`:540-562`；前端补救 `useSettingsScan.ts:66-69`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  		cfg := a.loadSettings()
  		enabled := 0
  		for _, sc := range cfg.MCPServers {
  			if sc.Enabled {
  				enabled++
  			}
  		}
  		if enabled > 0 {
  			a.RefreshMCP()
  		}
  ```
  ```go
  	for _, sc := range cfg.MCPServers {
  ```
  （`mcp.go:326` 保活探测只遍历用户配置）
- **触发条件**：默认配置（或删光 `mcpServers`）、配置了 `searchApiKey` 且未 `disableBuiltinSearch`，重启应用后不打开设置页。
- **影响**：内置 server 只由 `mergeBuiltinServers` 合并、只有 `RefreshMCP` 会真正连接，而启动路径仅在「用户自己启用了 ≥1 个 MCP server」时调用 → 重启后 `mcp__deepseek__search` 不在工具 schema 里，内置网页搜索整轮不可用，模型也不知道该能力；`ensureConnections` 同样用原始 `cfg.MCPServers`，60s 保活对内置 server 永不 Ping/重连，进程内异常不自愈。只有打开设置页（autoScan 调 `onRefreshMCP`）才恢复。
- **建议**：启动时无条件 `a.RefreshMCP()`（`mergeBuiltinServers` 幂等，连不上也只是一条 error 状态）；`ensureConnections` 改用 `mergeBuiltinServers(cfg)`。
- **验证结论**：confirmed — 三条路径（启动连接、保活、工具 schema）都只覆盖已连接/用户配置项。

### R27 对话快照与 settings.json：非原子整文件覆写、`SaveConversation` 无锁、解析失败静默当空

- **原始编号**：**B5 + B6 + G4（合并；G4 为契约域对 B5/B6 的重复记录，duplicate_of: B5/B6）**
- **位置**：`git.go:362-392`（写 `:375`、读 `:387-390`）、`:410-411`（`lockConvWrite`）、`:429`（CommitWorkspace 写同一文件）；`settings.go:500-509`（`:502-508`，读 `:302-309`）；`file_write.go:21-59`（已有 `atomicWriteFile` 但未使用）；前端 `useChatStore.ts:87-107`、`:124-171`；`App.vue:916-920`
- **严重度**：P2（原报告 P2 ×3，验证一致）
- **证据**：
  ```go
  	if err := os.WriteFile(snapPath, data, 0o644); err != nil {
  ```
  ```go
  	var snap ConvSnapshot
  	if data, err := os.ReadFile(snapPath); err == nil {
  		_ = json.Unmarshal(data, &snap)
  	}
  ```
  设置侧先写 `.bak` 再整文件覆写，但 `loadSettings` 从不回读 `.bak`。
- **触发条件**：（a）写盘瞬间进程被强杀/断电/磁盘满/杀软占用（快照实测 12.4MB 量级，写窗口不是微秒级）；（b）回复结束瞬间 `useChatStore` 400ms 防抖的 `SaveConversation` 与 `App.vue:917-920`（+120ms）的 `CommitWorkspace` 同时落盘；（c）用户在提交进行中切换/编辑对话，触发续存与提交交错。
- **影响**：两个独立句柄 truncate+write 重叠 → 较短那次写完后残留另一次写入的尾部 → 非法 JSON → `LoadConversation` 静默返回空快照，对话打开为空；用户随后发消息时 `persist` 用「空 + 新消息」整份覆盖旧文件，旧历史无备份可恢复。settings.json 截断 → 下次启动解析失败 → 返回默认设置（API 地址、模型列表、密钥、权限模式全部表现为「丢了」），`.bak` 存在但代码不会自动回滚。注意：即使改成原子替换，B6 仍会「旧内容覆盖新内容」，所以原子写与加锁两件都要做。
- **建议**：两处写盘都改用现成的 `atomicWriteFile`（tmp + fsync + rename）；`SaveConversation` 同样 `lockConvWrite(convId)`（或收敛到单一串行 writer）；`loadSettings`/`LoadConversation` 解析失败时回退 `.bak`/上一份有效文件并记日志，绝不静默返回默认值；`CommitWorkspace` 拒绝用空快照覆盖。
- **验证结论**：confirmed — 代码事实全部准确；B5（原子性）与 B6（串行化）根因不同但同文件同链路，G4 明确标注为本组的跨域重复，故合并为一张卡片，原始 ID 全部保留。
- **交叉引用**：R9（启动时全量重写放大同一写链路）、R11/R46（快照体积）、R37（同为「失败静默」家族）。

### R28 提交/快照失败在前端被静默吞掉，版本历史失效无任何可见信号

- **原始编号**：B8
- **位置**：`frontend/src/App.vue:916-935`（`:921-933`）；后端失败返回 `git.go:414-519`（如 `:493`）
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
              if (res.hash) patchMsg(convId, aiMsgId, { headCommit: res.hash });
              if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
  ```
  ```ts
            .catch(() => undefined);
  ```
  ```go
  			return CommitResult{Message: "git add 失败:" + err.Error()}
  ```
- **触发条件**：影子仓库写入失败（磁盘满、`%AppData%` 被同步盘占用、git 目录被删/权限异常、索引损坏），或工作区不可用。
- **影响**：后端失败只回 `Message`、`Ok=false`；前端只消费 `hash`/`committed`/含「自动版本快照」的 message，`.catch` 直接 `undefined` → 版本历史静默停止推进，气泡无异常提示，「回退到此回复」按钮仍在（点下去才报错），用户在需要回退时才发现这段对话没有版本记录。
- **建议**：前端对 `res.ok === false` 或非熔断类 message 做按对话去重的提示（复用 `scaleWarned` 模式）；后端把「可恢复暂态失败」与「该对话版本历史不可用」区分成不同字段。
- **验证结论**：confirmed — 失败面（add/commit/初始化/快照写）与前端丢弃行为逐条核对。

#### 4.2 前端

### R29 Enter 发送未排除输入法组合（IME）状态

- **原始编号**：E1
- **位置**：`frontend/src/components/Composer.vue:675`（`:654-659`、`:964`）
- **严重度**：P1（原报告 P1，验证维持）
- **证据**：
  ```ts
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'Enter' && isSendEnter(e)) {
      e.preventDefault();
      submit();
    }
  };
  ```
- **触发条件**：默认发送模式（`sendShortcut='enter'`，`useSettings.ts:35`）下用微软拼音/搜狗等：输入框打拼音（候选框弹出）→ 按 Enter 选词。Chromium(WebView2) 组合期间会派发 `keydown`（key='Enter'，`isComposing=true`，keyCode 229）。
- **影响**：`preventDefault()` 阻止输入法提交候选，`submit()` 把尚未上屏的拼音字母（如 `nihao`）当消息发出，用户想打的中文丢失。整个前端只有 PromptsPanel 处理了组合事件（`:46`、`:220`），Composer 无任何 `isComposing`/`keyCode===229`/`compositionstart|end` 判断；输入框是手写 `:value + @input`，没有 Vue `v-model` 的 composition 保护。
- **建议**：`onKeyDown` 开头加 `if (e.isComposing || (e as any).keyCode === 229) return;`；textarea 上挂 `@compositionstart/@compositionend` 维护 `composing` 标记；`submit()` 前再兜一道（部分输入法在 `compositionend` 之后才派发 Enter，参考 PromptsPanel）。
- **验证结论**：confirmed — 默认就是裸 Enter 发送，无规避机制；「每次打字都会遇到」偏重，实际是「组合过程中按 Enter」。

### R30 队列/后台对话派发时用「当前激活对话」的模型与上下文上限，并让当前对话跳到底部

- **原始编号**：E2
- **位置**：`frontend/src/App.vue:104-110`（`:731`、`:839`、`:844`、`:848`、`:859`、`:1177-1183`）；`composables/useSendQueue.ts:118-126`、`:124`；`MessageList.vue:292-301`、`:499-509`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```ts
  const model = computed<string>(() => {
    const cur = chat.value.conversations.find((c) => c.id === chat.value.activeId);
  ```
- **触发条件**：在对话 A 发送（流式中）→ 再发一条入队 → 切到对话 B 阅读 → A 本轮结束，队列自动发出；或对 A 的排队项点「发送/引导」时 B 是激活对话。
- **影响**：①A 的请求用 B 的模型名下发（可能完全不同价位/能力）；②`maxContextTokens`/`maxOutputTokens` 按 B 的模型折算，可能超 A 模型窗口被拒或输出被过度限制；③速度样本记到错误模型（影响后续播放节奏）；④`requestAlign` 是全局信号，A 的对齐让**当前正在看的 B** 走 `MessageList` align watch，找不到节点时 `return el.scrollHeight` → 用户正读的 B 被强行滚到底部。跨对话并发流式是设计支持的能力（`streamingConvIds`），不是非法路径。
- **建议**：`sendPrompt` 内部按 `convId` 解析模型（新增 `modelOf(convId)`，与 `App.vue:768` `convTh` 同款），`resolveContextLimit`/`outputLimitFor` 同样按 convId；`requestAlign` 只在 `convId === activeId` 时触发。
- **验证结论**：confirmed — 全部取值点与跨对话派发链路逐段核对。

### R31 切换对话会清空正在填写的 ask_user 表单答案

- **原始编号**：E3
- **位置**：`frontend/src/components/FormPanel.vue:91`（`:65-70`、`:91-119`）；单实例与数据源 `App.vue:256-258`、`:2194`、`:2139-2141`；`ChatPane.vue:291-297`
- **严重度**：P2（原报告 P2，验证维持；修正一条影响）
- **证据**：
  ```ts
  watch(
    () => props.form,
    (f) => {
      for (const k of Object.keys(singleValues)) delete singleValues[k];
  ```
- **触发条件**：某对话正在等待 ask_user 表单，用户填了一部分 → 切到任意其它对话（`props.form` 变 null）→ 切回（变回原对象）。每次引用变化都无条件 reset 并按默认值重填。
- **影响**：已填答案全部丢失，只剩默认值；用户回来看到表单「白填了」。修正：报告称「若开着自动批准，后台 5 分钟倒计时到期还会以空答案自动提交」不成立——用户只要操作过表单（面板根节点 `@pointerdown/@keydown/@input`）就 `stopFormAutoSkip`，倒计时被取消；没操作过的表单本就没有输入可丢，两条件互斥。
- **建议**：答案草稿提升到 App 层按 `callId` 保存（或 FormPanel 加 `:key` + App 保存 `drafts[callId]` 回填），只在 callId 变化时重置。
- **验证结论**：confirmed — 主问题与 P2 成立，影响描述已按复核修正。

### R32 输入框草稿与已附件不跟对话走：切换对话后内容保留，Enter 会发到新对话

- **原始编号**：E4
- **位置**：`frontend/src/components/Composer.vue:106`；`App.vue:127-135`、`:1280-1286`、`:2139-2141`、`:275-278`；`ChatPane.vue:306-335`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```ts
  const text = ref('');
  ```
- **触发条件**：在对话 A 里打了半句并附加图片/文件 → 切到对话 B → 输入框与附件托盘原样还在 → 按 Enter。
- **影响**：半句话与 A 的附件发送到 B（附件路径进 B 的请求与上下文，可能与 B 的工作区无关）；A 的草稿永久丢失。Composer 与 ChatPane 都没有 `:key`、常驻不在 `v-if` 里，切对话只有一个 watch 清 `doneConvIds`/`ctxBudget`，不清草稿/附件。
- **建议**：草稿与附件按 convId 存在 App 层（切换时保存/恢复），或给 Composer 加 `:key="convId"` 并把草稿持久化到 Map。
- **验证结论**：confirmed — 代码层面未看到任何规避机制（无 `watch(activeId)` 保存/恢复）。

### R33 done 已到但仍在播放时，队列按钮语义错位并跳过收尾

- **原始编号**：E5
- **位置**：`frontend/src/components/SendQueue.vue:51`（`:51-52`）；`ChatPane.vue:298-304`；`App.vue:248-250`、`:968`、`:1142-1169`；`composables/useSendQueue.ts:69-74`、`:137-152`；`useStreamPlayer.ts:40`、`:260-307`、`:356-373`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```html
          <span v-if="busy">排队中 {{ queued.length }} 条 · 本轮回复结束后自动发送</span>
          <span v-else>待发送 {{ queued.length }} 条 · 上一轮已结束,可直接发出</span>
  ```
- **触发条件**：流式 `done` 已到、气泡仍在逐批播放（最长约 `CATCHUP_BUDGET_MS=1500`）时，点纯文本排队项的「发送」。
- **影响**：`busy` 只看「接收中」，而 `convBusy` 还包含「消息 streaming」→ 点按钮先 `onGuide`（Go 端已结束 → false），再 `onStop` → `fastFinish`，使 `onPlayComplete` 不再执行 → `finishDone` 不跑：`stats`/耗时定格不写、`recordSpeed` 不记录，且**不调 `CommitWorkspace`**，该回复的 `headCommit` 丢失，「回退到此回复」退化为只截断对话。UI 上还先显示「上一轮已结束」再把它当用户中断处理，语义自相矛盾。
- **建议**：`busy` 改用与 `convBusy` 同口径（接收中 **或** 消息 `streaming` 仍为 true）；或 `guideQueued` 在 `onGuide` 返回 false 时走 `flushQueue` 等播放收尾而不是 `onStop`。
- **验证结论**：confirmed — 链路逐段成立；带附件的排队项会直接 `kept`，故只在纯文本项触发。

### R34 排队消息的持久化有 800ms debounce，关窗会丢最后一次入队

- **原始编号**：E6
- **位置**：`frontend/src/composables/useSendQueue.ts:56`（`:13-14` 文件头承诺）；`useLocalStorage.ts:31-41`；`utils/uiStore.ts:49-80`、`:134-136`、`:152-164`、`:183-189`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
  const [msgQueues, setMsgQueues] = useLocalStorage<Record<string, QueuedSend[]>>('wrc-send-queue', {}, 800);
  ```
- **触发条件**：本轮流式中入队一条消息后 800ms 内关闭窗口/刷新；或入队后很快退出应用。
- **影响**：`useLocalStorage` 是 watch → `setTimeout(setItem, delay)`，组件卸载/关窗无 flush；`flushUIStore()` 只能冲刷已进 `dirty` 的键，`setItem` 还没被调用时它无能为力 → 该条排队消息丢失，与「关闭窗口后未发出的消息仍在」的承诺相反。历史上「uistate 落盘」修复覆盖的是 `useChatStore.flushNow` 链路，不覆盖 useLocalStorage 自身 timer 未触发的键。
- **建议**：`useLocalStorage` 增加 `pagehide`/`onBeforeUnmount` flush（立即执行待写 timer），或 useSendQueue 在 `flushUIStore()` 前先同步 `setItem`。
- **验证结论**：confirmed — 两层 debounce 时序由代码直接给出；触发窗口窄，P3 合理。
- **交叉引用**：R37（uistate 的另一处失败静默）。

### R35 纯文本粘贴会顺带创建一个空对话与工作区

- **原始编号**：E7
- **位置**：`frontend/src/App.vue:1804`（`:1797-1815`、`:1625-1634`）；`Composer.vue:588-610`；`useSettings.ts:32`；`useChatStore.ts:71-75`；Go 侧 `workspace.go:146-163`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
  const res = await go.main.App.PasteClipboardAttachments(ensureActiveConv());
  ```
- **触发条件**：启动后尚未创建对话（`activeId=null`，`startMode='new'` 时首屏即如此）在输入框 Ctrl+V 粘贴普通文字/URL。
- **影响**：`onPaste` 在判断剪贴板内容之前就无条件 `await props.onPasteFiles()`，其第一条 await 就是 `…(ensureActiveConv())` → 侧栏凭空多出「新对话」，`%AppData%\Felix\workspace\<新id>` 创建空目录并登记索引，历史栏/分组出现用户没建过的条目；每次粘贴还多一次宿主剪贴板 RPC。
- **建议**：`pasteClipboardFiles` 改为「已有激活对话才读宿主剪贴板」（`if (!activeId.value) return false;`），或需要落盘附件时才创建对话。
- **验证结论**：confirmed — 默认 startMode 与首帧 activeId=null 确认，链路闭合。

#### 4.3 契约（功能失效类；类型/暴露面类见第六章）

### R36 设置 `startMode` 只存在于前端类型：保存被丢弃，「启动时恢复上次会话」永久失效

- **原始编号**：G1
- **位置**：`frontend/src/types.ts:490`；`composables/useSettings.ts:32`、`:84`、`:167-180`；`settings.go:38-103`（`:97`/`:102`/`:103`）、`:458`、`:500`；消费点 `App.vue:454-467`；UI 入口 `SettingsModal.vue:1039-1055`
- **严重度**：P2（原报告 P1；验证者下调）
- **证据**：
  ```ts
    startMode: 'new' | 'last';
  ```
- **触发条件**：设置面板选「启动时恢复上次会话」，任意改动触发 `props.onSave` → `persistSettings` → `SaveConfig`，随后重启应用。
- **影响**：`SaveConfig(cfg Settings)` 把前端对象反序列化成 Go 结构体（未知键被丢弃），`json.MarshalIndent` 后整文件写回 → settings.json 永远不含 `startMode`；下次启动只能拿到 `normalizeSettings` 的默认 `'new'`，`App.vue` 的恢复分支永不进入。该选项 100% 不生效，且无任何错误提示，也没有 uistate/localStorage 镜像兜底。修正：「同一根因还会把 `codeCollapsed`/`searchBaseURL` 重置」不成立——`normalizeSettings` 是对象展开（`{ ...DEFAULT_SETTINGS, ...(cfg || {}) }`），`SettingsModal` 的每个 `next` 也是展开，正常「GetConfig → 改设置 → SaveConfig」路径会把这两个 Go 侧多余键原样回传；只有 settings 尚未加载完成就保存时才写入默认值。
- **建议**：二选一——Go `Settings` 增加 `StartMode string \`json:"startMode"\`` 并在 normalize 收敛；或明确它是纯前端偏好，改存 uistate（`wrc-start-mode`）。同时给两端字段集加一条对账测试（Go tag 列表 vs TS interface）。
- **验证结论**：confirmed（副结论已纠正）— `grep` 全仓 Go 侧零命中 `startMode`；降为 P2（单选项静默失效，无数据丢失/安全影响）。

### R37 UI 状态存储把「错误字符串」当成功：写盘失败静默丢偏好，读取失败还关掉 localStorage 回退

- **原始编号**：G2
- **位置**：`uistate.go:138-147`、`:175-184`；`frontend/src/utils/uiStore.ts:75-78`、`:120-130`、`:178-179`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```go
  	if err := uiStateWrite(uiStateFilePath(dir, key), data); err != nil {
  		return err.Error()
  	}
  	return ""
  ```
  ```ts
      void Promise.resolve(a.UIStateSave(key, value))
        .then(() => undefined)
        .catch(() => dirty.add(key)); // 失败下次 flush 重试
  ```
- **触发条件**：`%AppData%\Felix\uistate\` 下单键文件被杀软/索引器/别的进程占用导致 `os.Rename`/`os.CreateTemp` 失败（`uistate.go:107-133` 注释自己写明 Windows 独占会失败）、目录不可写、磁盘满；读阶段 `uiStateDir()`/`os.ReadDir` 失败。
- **影响**：失败走 **resolve 一个错误字符串**而非 reject，前端 `.then(() => undefined)` 丢弃返回值；`dirty.delete(key)` 在发请求前已执行（`:75`），所以既不重试也不回写。界面偏好（侧栏宽度、主题镜像、历史栏模式）与**对话索引 `wrc-chat-index-v1`** 会静默写失败 → 重启后侧栏列表为空、偏好回默认（正文仍在 `conversations\`，但索引丢了前端不列出）。读取侧不检查 `snap.error` 仍 `backend = true`，`getItem` 从此不再回退 localStorage，首次启动即表现为「什么偏好都没了」。修正：「永不重试」略绝对——同键之后再次 `setItem` 会重新入队。
- **建议**：`flush()` 里 `const err = await a.UIStateSave(key, value); if (err) dirty.add(key)`（配指数退避）；`initUIStore` 改为检查 `snap?.error`；`removeItem` 同样检查返回值；更彻底的做法是 Go 侧签名返回 `error`，让失败只有 reject 一条通道。
- **验证结论**：confirmed — 双端签名与消费点逐行核对。
- **交叉引用**：R34（同类 debounce/失败静默）、R27（同族「失败静默当默认」）。

---

## 五、UI 建议

### R38 深色主题次要文字对比度不足（2.90:1），说明/占位/时间文字不可读

- **原始编号**：ui F1
- **位置**：`frontend/src/styles/theme.css:11`（深色）、`:50`（浅色）；使用点 `tailwind.css:14`、`:121`、`:176`、`:192`、`:281`；组件层 `TopBar.vue:39`、`SearchOverlay.vue:77`、`StatusBar.vue:94`、`MessageItem.vue:624`、`Composer.vue:912`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```css
    --text-secondary: #666666;
  ```
- **触发条件**：默认深色主题（`useSettings.ts:30`）下任何 10~13px 次要文字：设置项说明、输入框占位、状态栏、消息时间、搜索空态、token 预算；浅色主题在侧栏/输入框底色上同样触发。
- **影响**：#666666 / #1E1E1E = **2.90:1**，/ #252526 = 2.67:1，/ #222933（`--default` 输入框底）= **2.55:1**，低于 3:1 连图形对象阈值都不到；浅色 #717171 在纯白 4.88:1 达标，但在侧栏 #F3F3F3 = 4.40:1、输入底色 #ECECEC = 4.13:1 仍不达 4.5:1。用户看不清「这个开关是干什么的」「输入框该填什么」。验证补充：消息时间与角色标签实际为 10px，问题更重一档。
- **建议**：只改两个 token 全局生效：深色 `--text-secondary` 提到 `#8C8C8C`（/#1E1E1E≈4.96:1、/#252526≈4.5:1），浅色提到 `#6B6B6B`（/#ECECEC≈4.51:1）；`.qs-input::placeholder` 单独降一档不透明度，与正文区分。
- **验证结论**：confirmed — 令牌值、使用点与 WCAG 公式独立重算一致。
- **交叉引用**：R41（同一主题体系里的硬编码色值）。

### R39 弹窗可访问性基座缺失，Esc 行为不统一（有的关不掉、有的误关丢草稿）

- **原始编号**：ui F2
- **位置**：`frontend/src/App.vue:2259-2260`、`:2290`、`:2315`、`:2335`、`:2228`；`SettingsModal.vue:252-269`（`:258-264`）、`:880-881`、`:1874`；`HtmlPreview.vue:82`；`CodeBlock.vue:120`；反例 `TextPreview.vue:55`、`SearchOverlay.vue:31`、`EditMessageModal.vue:40`
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```html
    <div v-if="pendingRevert" class="overlay" @click="pendingRevert = null">
      <div class="dialog w-[440px]" @click.stop>
  ```
- **触发条件**：键盘用户打开任一确认框/预览/设置，Tab 从弹窗内走到被遮住的背景；在设置 →「模型」→ 编辑模型弹层里按 Esc（想取消子层）会关闭整个设置并丢弃未保存编辑。
- **影响**：4 个确认框、HTML 预览、代码查看均无 `role="dialog"`/`aria-modal`/初始焦点/焦点陷阱/Esc；全仓零命中焦点陷阱。`SettingsModal.vue:258-264` 的 Esc 只判 `mcpModalOpen`，`:1874` 的 `modelEditOpen` 子层无分支 → 父层直接 `props.onClose()`，`modelEditDraft`（名称/上下文/输出/图片视频标记）未点「保存」不落盘，稳定可复现地丢草稿。
- **建议**：抽统一 `Modal.vue`（role + aria-modal + 初始焦点 + Tab 循环 + Esc 回调 + 关闭后回焦），App 4 个确认框与 SettingsModal/TextPreview/EditMessage/HtmlPreview/CodeBlock 预览统一换过去；Esc 分支改为「先 modelEditOpen 再 mcpModalOpen 再 onClose」。
- **验证结论**：confirmed — 四处零命中，误关根因与草稿丢失链路确认；仓库当前无 Modal.vue（非已实现项）。

### R40 全局 Toast 一律显示绿色对勾、无 aria-live，失败信息被当成成功且 2.2s 后不可追

- **原始编号**：ui F3
- **位置**：`frontend/src/components/Toast.vue:33`（`:11`、`:17-22`、`:38`）；失败路径 `App.vue:896`、`:1012`、`:1843`、`:1855` 等
- **严重度**：P2（原报告 P2，验证维持）
- **证据**：
  ```html
      <CheckIcon style="color: var(--success)" />
  ```
- **触发条件**：任意失败路径（附件保存失败、打开位置失败、标题生成失败、回退/继续被拒绝、模型调用失败等）；用户在看别处或使用读屏时。
- **影响**：图标恒为成功绿勾，与 message 无关；根节点无 `role`/`aria-live`，读屏完全不播报；2.2s 淡出、2.6s 移除，单条 `state` 新消息直接覆盖上一条 → 失败被「已保存」式观感掩盖，文本不可复制、不可重试。实际失败文案比原报告列举更多。
- **建议**：Toast 增加 `kind: 'success' | 'error' | 'info'`（error 用 `var(--error)` 并延长到 5s 或手动关闭）；根节点 `role="status" aria-live="polite"`（error 用 `role="alert"`）；失败文案保留可选中信息并提供「重试」回调。
- **验证结论**：confirmed — 组件全文核对，失败路径确实复用同一 Toast。

### R41 角色标签/悬停色硬编码绕过主题令牌，10px 标签对比度 3.2~3.7:1 不达标

- **原始编号**：ui F4
- **位置**：`frontend/src/components/SearchOverlay.vue:89`（`:88`）；`ChatPane.vue:281`；`MessageList.vue:558`；`TopBar.vue:63`；`ActButton.vue:21`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```html
                :class="h.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"
  ```
- **触发条件**：打开搜索面板或「对话导航」浮层，每条命中的「我/AI」10px 角色标签；深浅两套主题都触发。
- **影响**：深色 #2484a1 on rgb(30,47,39) = **3.28:1**、浅色 #1E8E5A on rgb(221,238,230) = **3.44:1**、用户标签 #007ACC on 混合底 = 3.25:1，10px 文字需 4.5:1，不达标；`bg-[rgba(30,142,90,0.15)]` 写死的是浅色绿底，而深色 `--success` 是青蓝，两套主题观感不一致且改令牌不跟随；同类硬编码还有 `hover:bg-[#2b8fd6]`、`hover:bg-[rgba(255,0,0,0.8)]` 等。
- **建议**：`theme.css` 加语义令牌（如 `--chip-user-bg`/`--chip-ai-bg`，用 `color-mix`）并在 `@theme inline` 暴露，两处统一引用；标签字号 10px→11px 并加深文字；hover 色改 `color-mix`/令牌。
- **验证结论**：confirmed — 两处角色标签与两处 hover 色逐字属实，对比度独立重算一致。

### R42 「减少动效」覆盖不完整：流式呼吸点/弹窗入场/消息入场仍在动

- **原始编号**：ui F5
- **位置**：`frontend/src/styles/theme.css:216`、`:225`；`tailwind.css:153`、`:158`、`:580`、`:600`、`:1104`；`MessageItem.vue:575`、`:642`；`Toast.vue:35`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```css
    animation: dot-breathe 1.2s ease-in-out infinite;
  ```
- **触发条件**：系统开启「减少动画」后使用应用：每次打开弹窗仍有 0.25s 缩放/淡入；流式回复期间光标小球 1.2s 周期无限缩放闪烁；等待首字时同样无限闪。
- **影响**：前庭功能敏感用户仍被无限呼吸动画持续刺激（系统级承诺部分失效）；全仓 `prefers-reduced-motion` 共 9 处，逐处核对均不覆盖 `.stream-cursor`/`.wait-dot`/`.overlay`/`.dialog`/`msg-in`/`toast-in`，`theme.css` 内没有任何 reduce 规则、无全局兜底。其余动效已逐条处理（`.tool-text-shimmer`、`.composer-busy`、`.round-think > .step`、标题跑马灯），说明是漏覆盖而非设计取向。
- **建议**：`theme.css` 末尾补全局兜底 `@media (prefers-reduced-motion: reduce) { .stream-cursor, .wait-dot { animation: none; } }`；`tailwind.css` 的 reduce 块统一关掉 `.overlay`/`.dialog` 与 `overlay-in`/`dialog-in`/`msg-in`/`toast-in`（或 `animation-duration: 0.01ms`），保留 transition。
- **验证结论**：confirmed — reduce 选择器逐处核对，无覆盖也无兜底。

### R43 不可逆删除的确认策略不一致：会话大多无确认即删，设置里的模型/MCP/技能目录直接删无撤销

- **原始编号**：ui F6
- **位置**：`frontend/src/composables/useConversations.ts:129`（`:106-115`、`:126-135`）；`SidebarConvItem.vue:228-239`；`SettingsModal.vue:1367-1374`、`:499-512`、`:1618`、`:647-654`、`:1674`、`:778-784`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
          if (impact?.managed && !impact.shared && impact.files > 0) {
  ```
- **触发条件**：在历史栏点某条对话右侧悬浮的删除 X（或右键菜单「删除」），只要工作区不是「内置且未被复用且有文件」，消息立即永久删除；在设置里点模型行的删除按钮，该模型的上下文/输出上限/图片视频标记配置立即消失。
- **影响**：同一应用「删除对话」有时确认有时不确认（仅 `managed && !shared && files>0` 才弹），用户学不到稳定规则；设置里删除模型/MCP/技能目录无确认、无撤销、无 toast（只有「● 已保存」状态），误点后只能重新加模型再手填上下文上限（如 1M），成本高。与已有的回退/删除确认弹窗（`App.vue:2290`）体验不一致；置顶按钮与删除 X 在同一悬浮操作组内相邻。
- **建议**：统一「不可逆操作必确认」：会话删除一律弹已有确认浮层（文案按 index 是否为空区分，不必探测工作区）；设置内删除改行内二次确认（按钮变「确认删除?」）或删除后 Toast 带撤销；至少给 `removeModel`/`removeMCPServer`/`removeSkillDir` 加 `toastMsg` 反馈。
- **验证结论**：confirmed — 确认条件、删除入口、无撤销/无 toast 均确认。

### R44 输入区底部工具栏无换行/截断：最小窗口 + 长模型名时最右「思考程度」被推出可视区

- **原始编号**：ui F7
- **位置**：`frontend/src/components/Composer.vue:867`（`:902`、`:906-908`、`:912-914`、`:6`）；`main.go:26`；`App.vue:73-86`；`StatusBar.vue:186`；`utils/context.ts:118-123`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```html
    <div class="flex items-center gap-2 px-0.5 pb-1.5 text-[11px] tracking-[0.02em] text-text-secondary">
  ```
- **触发条件**：窗口拉到最小（`MinWidth: 920`）或侧栏拖宽（`MAX_W=400`，此时输入区仅约 520px，比原报告估算更紧张），同时模型列表里有较长模型 ID（≈25 字符以上）或对话上下文已过 10 万 token。
- **影响**：工具栏无 `flex-wrap`/`overflow-x`，模型 `<select>` 无 max-width/truncate，token 预估条 `whitespace-nowrap` 且直接输出原始数字（`1234567 token`，未用现成的 `fmtTokens`）→ `flex-1` 弹簧压到 0 后，最右「自动批准/对话导航/思考程度」整体右溢出，而 body `overflow: hidden` 不可滚动，用户看不到也点不到思考档位。同一指标在状态栏显示为 `1.2M`，两套写法不易对照。
- **建议**：工具栏加 `flex-wrap`（或 `overflow-x-auto`）；模型下拉 `max-w-[168px] truncate`；token 预估改用 `fmtTokens` 缩写；`<760px` 时把「自动批准」「对话导航」收成纯图标（同状态栏既有做法）。
- **验证结论**：confirmed — 三项缺失机制确认，溢出为静态布局推论（与审查自身 medium 置信度一致，未运行实测）。

### R45 快捷键守卫不一致：Ctrl+B 在输入框内也生效

- **原始编号**：ui F8
- **位置**：`frontend/src/App.vue:2001-2006`（`:2009-2013`、`:2050-2051`）；`ChatPane.vue:176-184`；`SettingsModal.vue:1137-1193`、`:140-148`
- **严重度**：P3（原报告 P3，验证维持；结论 partial）
- **证据**：
  ```ts
  const onKeyB = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
      e.preventDefault(); // 阻止浏览器默认加粗
  ```
- **触发条件**：在 Composer 输入框或搜索框里输入时按 Ctrl+B（习惯性「加粗」或误触）→ 侧栏折叠、输入区宽度突变。
- **影响**：`onKeyB` 没有输入区守卫，而紧随其后的 `onGlobalKey` 有 `t.closest('input, textarea, select, [contenteditable]')` 判断——两套快捷键守卫不一致；输入时界面突然横向跳变，正在敲的字位置移动。**原报告的「Ctrl+N / Ctrl+, 无任何界面提示」「Ctrl+B 是唯一有提示的快捷键」「设置面板无法查看」不成立**：`SettingsModal.vue:1137-1193` 已有独立「快捷键」分区，列出折叠侧栏 Ctrl+B、新建会话 Ctrl+N、打开设置 Ctrl+,；`ChatPane.vue:178` 的 Ctrl+B tooltip 也在（该分区早于本轮审查由 `e2a202e` 引入）。真实残留只有「Ctrl+B 在输入/弹窗态仍生效」，影响是布局位移，不丢草稿。
- **建议**：给 Ctrl+B 补输入区守卫（照抄 `onGlobalKey` 的判断）或改为仅在非输入态生效；可发现性一项已由现有快捷键分区满足，无需新做。
- **验证结论**：partial — 守卫不一致属实；可发现性主张被现有实现推翻，剩余影响有限，维持 P3（下限）。

---

## 六、前后端契约

> 本章只放类型/声明/事件载荷层面的契约问题。契约导致的**功能失效**（startMode、UIState 失败通道）归入 4.3；快照写入问题（G4）已并入 R27。

### R46 工具事件把未限幅的完整参数/结果整包过 IPC，而前端只展示前 3000 字符、Args 却整段持久化

- **原始编号**：G3
- **位置**：`agent/loop.go:910-911`、`:951-961`；`stream.go:21-32`；`tools.go:248`；`frontend/src/streamModel.ts:169-198`、`:209-217`、`:418`、`:180`、`:192`；持久化侧 `useChatStore.ts:158-170`、`git.go:375`
- **严重度**：P3（原报告 P2；验证者下调）
- **证据**：
  ```go
  			e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
  				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
  ```
  ```go
  			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
  				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Result: result, Round: round}
  ```
- **触发条件**：模型 read 接近 200KB 的文本文件（`tools.go:248` 上限 `200 << 10`），或 write/edit 百 KB 级文件，或 run_command 输出很大；一轮里 read/grep/glob/ls 还会被 `parallel.go` 并发预取，事件侧无条数/字节上限。
- **影响**：全量 `Args`/`Result` 过 Wails JSON 序列化 + WebView2 IPC + JS 反序列化（一轮 4 个并行 read ≈0.8MB 载荷）。修正：Result 在入库前已被 `RESULT_KEEP_CHARS=3000` 截断（`streamModel.ts:209-217`），所以「整段持久化」只对 **Args** 成立——`tool_begin` 的 args 全量进 `Seg`，并随 `ChatMessage.segments` 被 `SaveConversation` 整份重写，write/edit 的整文件正文因此进快照，每次 400ms 防抖都重写一遍。IPC 成本无实测，大结果另有 toolcache（`[结果已保存]`）通道，前端展示侧已收敛。
- **建议**：`loop.go` 发事件前对 `Args`/`Result` 统一截断（如各 8~16KB，超限改为 `[已截断,完整内容见 toolcache 路径]` 前缀，复用 `context.go:206` 的既有格式）；前端 `Seg.args` 同样按上限截断后再入 segments。
- **验证结论**：partial — Result 已截 3000 字、只有 Args 进持久化；IPC 影响未实测，P2→P3。
- **交叉引用**：R5（模型消息侧的参数不瘦身）、R11/R27（快照体积）。

### R47 手写 `src/wails.d.ts` 与 Wails 生成的绑定两套并存：内部 Host 方法被绑定并裸露

- **原始编号**：G5
- **位置**：`frontend/wailsjs/go/main/App.d.ts:43`、`:45`；`frontend/wailsjs/go/main/App.js`；`host_adapter.go:15`、`:79`；`main.go:56-58`；`frontend/src/wails.d.ts:286-419`；`frontend/tsconfig.json`（`include: ["src"]`）
- **严重度**：P3（原报告 P2；验证者下调）
- **证据**：
  ```ts
  export function ExecuteTool(arg1:context.Context,arg2:string,arg3:jsontext.Value):Promise<string>;
  ```
  ```go
  var _ agent.Host = (*App)(nil)
  ```
- **触发条件**：任何在 WebView 里执行的脚本（DevTools、将来引入的第三方前端代码、或任何 XSS）可直接调 `window.go.main.App.ExecuteTool(...)`/`RegisterBgTask(...)`/`Emit(...)`；Go 侧修改这些方法签名不会触发 `npm run build` 类型错误。
- **影响**：`Bind: []interface{}{ app }` 把 App 上全部导出方法（含 Host 适配层 AskTool/AskForm/Compact/FeedResult/RegisterBgTask 等）注册到前端；手写声明只覆盖约 60 个 UI 入口，`vue-tsc` 不校验生成的 `wailsjs/**` → 两份真相并存、契约漂移静默。权限确认在工作区约束/引擎循环里（`agent/loop.go:876`、`agent/parallel.go:62`），`ExecuteTool` 是工具执行入口本身，前端直接调用可跳过确认条（但首参是 `context.Context`，缺 ctx 时 workspace/callId 上下文不全，可利用性受限；不带 ctx 的 `Emit`/`RegisterBgTask`/`ToolSchemas` 等才是无门槛暴露）。当前 src 无任何隐藏方法调用，前端是受信代码、`htmlpreview` 预览层未给 `allow-same-origin`，无已存在的外部脚本注入路径 → 属暴露面/维护性问题。
- **建议**：把 Host 适配层从被 `Bind` 的 App 上拆出去（`type appHost struct{ app *App }` 实现 `agent.Host`，`Bind` 仍只传 App）；前端改用/校验生成的 `App.d.ts`（或在 CI 里 diff 手写声明与生成声明）。
- **验证结论**：confirmed — 生成绑定与来源逐条核对；降为 P3（受信前端、无注入路径、当前无调用）。

### R48 `WailsAttachment` 声明缺少 Go 侧实际发送的 `external` 字段，字段级契约已漂移

- **原始编号**：G6
- **位置**：`frontend/src/wails.d.ts:130-136`；`agent/types.go:148-158`（`:157`）；`frontend/src/types.ts:237`；消费方 `components/Attachments.vue:35`、`:199`；透传 `streamModel.ts:227`
- **严重度**：P3（原报告 P3，验证维持）
- **证据**：
  ```ts
  export interface WailsAttachment {
    path: string;
    name: string;
    size: number;
    group?: string;
    intro?: string;
  }
  ```
  ```go
  	External bool `json:"external,omitempty"`
  ```
- **触发条件**：模型调用 show_files 交付工作区外的文件（Go 置 `external=true`），前端若按 `WailsAttachment` 类型逐字段重建附件对象（过滤/映射/序列化白名单），`external` 会被静默丢掉。
- **影响**：当前 `tool_result` 的附件整体透传（`Seg.attachments = ev.attachments`），运行时不丢、无功能故障；但类型上读不到该字段，「打开所在位置」会在按声明重建的改动后退化为「另存为」，对一个本就在磁盘上的文件给出错误的保存语义；也说明 `wails.d.ts` 没有随 Agent 侧结构体更新。
- **建议**：`WailsAttachment` 补 `external?: boolean;`，或直接把 `types.ts` 的 `Attachment` 作为 `tool_result.attachments` 的载荷类型（只保留一处定义）；修完 `npm run build` 让 vue-tsc 覆盖到。
- **验证结论**：confirmed — Go、types.ts 有、wails.d.ts 无；消费方确实按该值分流；当前整体透传，属契约漂移隐患。

---

## 附录 A：验证后不成立 / 已修复（refuted）

本次 51 条原始发现中 1 条判 refuted。

### A-1（原 backend-perf F5 / verify A5，P3）`Engine.Run` 正常结束不调用 `cancel()`，每次请求泄漏 cancelCtx 子树 —— **不成立**

- **位置**：`agent/loop.go:277-297`；`agent/engine.go:41-48`；依赖行为 `wails/v2 v2.15.0` 的 `internal/app/app_production.go:31`
- **代码事实（属实的一半）**：`ctx, cancel := context.WithCancel(parent)` 后 `e.streams[req.RequestId] = cancel`，正常返回走 `defer` 只 `delete` 映射、从不 `cancel()`；`cancel` 只在 `engine.Stop` 里调用。
- **不成立的原因**：`parent` 来自 Wails `startup(ctx)`，而 v2.13/2.14/2.15 三版都是 `ctx := context.Background()` 再叠 `context.WithValue`——**启动 ctx 不可取消**（`Done() == nil`）。标准库 `context.WithCancel` 的 `propagateCancel` 对不可取消父 ctx 直接 return，不会把子 cancelCtx 登记进父 children；`Run` 返回、`e.streams` 条目删除后，cancelCtx 与 `actx` 链没有任何可达引用，会被正常 GC。`actx` 的 7 层 `context.WithValue`（`:301-309`）只是 valueCtx 包装，valueCtx 从不向父登记子节点，不可能被 `baseCtx` 持有。原报告「MB 级/万次请求泄漏」「actx 7 层永久挂在 baseCtx 上」均不成立。残余差异仅：正常返回后 ctx 的 `Err()` 保持 nil、`Done()` 永不闭合，但此时请求内已没有等待该 ctx 的 goroutine（工具同步执行、并行预取会 join），无实际影响。
- **仍需留意的条件**：这是「代码卫生」而非泄漏；若未来把 `baseCtx` 换成可取消的父 ctx，会立刻变成真实泄漏。验证者亦认可「顺手补 `defer cancel()`」是合理的防御性改动，修复成本一行。

**附：分域文件中被复核纠正、但不单独计为 refuted 的子结论**（已按修正口径写入对应卡片，此处仅汇总，便于对照原始文件）

| 位置 | 原始主张 | 复核修正 |
|---|---|---|
| A1 / R1 | 「未关闭思考导致摘要慢 30–65s」 | 摘要模型 `mimo-v2.6-pro` 不在 `thinkingStrengthRules` 任何家族，`thinkingParamFor(model, thinkingOff)` 返回 nil，对本次请求是空操作 |
| A2 / R4 | 「复制总量约 1.3GB」「卡顿数百毫秒到数秒」 | 复制总量约 L²/(2c)（≈0.67GB），且摊薄在整段生成时长上，每秒几 MB |
| A4 / R5 | 「之后每一轮重复计费，30 万 token 级」 | 参数不跨请求携带；重复部分基本命中 prompt cache（0.98–0.99） |
| B1 / R24 | 「`runCommandYoloSkipConfirm` 是生产入口」 | 生产入口是 `host_adapter.go:173-178`，判据相同，结论不变 |
| B2 / R25 | 「永久纳入版本历史，后续每轮继续提交」 | 之后若走遍历分支，被忽略路径会进 `removed` 被提交删除；记忆文件另有 `dropTrackedMemoryFiles` 兜底 |
| B7 / R7 | 「逐个 `ReplaceAll` 的 O(n²) 拷贝」 | 4 趟 O(n) 扫描 + 摊还增长缓冲区；体积与卡死结论不变 |
| C2 / R15 | 「默认压缩必显示『旧对话已摘要化』」 | 仅被删消息含 `[结果已保存]` 路径时 summary 才非空；否则正确显示「摘要生成失败」 |
| C7 / R20 | 「漏计 20~60k token，占窗口 15%~47%，形成正反馈」 | 全局 token_bias 用含 reasoning 的真实 `prompt_tokens` 校准并折算阈值/预算，系统性偏差大部分被吸收，只剩 EMA 滞后 |
| D2 / R10 | 「双重强制布局」 | 多出的 `measure()` 被 rAF 合并到下一帧，非两次重排 |
| D4 / R11 | 「长期磁盘膨胀」 | 只在 >400ms 停顿写一次，收尾 `view: undefined` 覆盖回干净版本 |
| E3 / R31 | 「自动批准 5 分钟倒计时会以空答案提交」 | 用户一操作表单即 `stopFormAutoSkip`，两条件互斥 |
| F8(ui) / R45 | 「Ctrl+N/Ctrl+, 无任何界面提示」 | `SettingsModal.vue:1137-1193` 已有快捷键分区 |
| G1 / R36 | 「同根因重置 codeCollapsed/searchBaseURL」 | 对象展开保留运行时多余键，正常路径原样回传；仅 settings 未加载完成就保存时会写默认值 |

---

## 附录 B：未能验证（unverifiable）

**0 条。** 本次 51 条原始发现全部给出了 confirmed / partial / refuted 之一的判定：所有条目均有可闭合的代码路径（`read` + `grep` 调用点），涉及量级的条目（A2、A4、C7、D2、D4、G3、B7、F7、C1 的频率）由复核者用日志复算或明确标注为静态估算并据此调整严重度，没有一条停留在「证据不足」。

需要说明的两类「未实测」项（不改变判定）：

- **量级为静态估算**：R4（内存拷贝）、R46（IPC 耗时）、R10（每帧布局开销）、R44（布局溢出）、R19（30 轮成本当量）。相关卡片已注明「未实测」，严重度按可达上限压低。
- **触发频率依赖具体环境**：R14/R15/R19 在本机 4 天日志中仅 4 次 compact、9 次 prune、0 次 overflow（窗口 380K、阈值 80%、已配 titleModel），属低概率路径，结论主要基于代码路径自洽性；换小窗口/默认配置环境后触发面会显著变大。

---

## 修复顺序建议

1. **安全与输入破坏（立即，1 天内）**：R24（命令分类绕过，yolo 才触发但后果是工作区内外任意删除）→ R29（IME 直接破坏中文输入）。顺手带上 R26（默认功能静默失效）、R36（100% 失效且改动极小）、R28（失败至少可见）。
2. **数据完整性（高优先，一次改动成组做）**：R27（`atomicWriteFile` + `lockConvWrite` + `.bak` 回读 + 空快照不覆盖）→ R9（同一写链路，`loadOne` 登记 `lastSavedRef`）→ R37（uistate 检查返回错误 + `snap.error`）→ R34（`useLocalStorage` flush）→ R46（事件 Args 限幅，顺带减小快照体积）。
3. **上下文可靠性（P1/P2，按依赖顺序）**：R14（先让单回合长循环可压缩）→ R18（压缩后索引重建，否则 R14 修完会踩 microcompact 边界）→ R19（滞回）→ R15/R16/R17 + R21（摘要能否生成、写回、覆盖口径、截断方向，建议一并重构压缩流水线）→ R20、R22、R23（估算/固定开销/窗口来源）。
4. **性能**：R1（`compacting` 事件 + 摘要独立超时，先让用户知道在等）→ R2（judge 移出 `done` 前）→ R6（carry 上限，防御性）→ R7（内联总量闸）→ R8（流式代码块行数上限）→ R3（推荐请求可取消）。
5. **UI / 契约清理（可与上面并行）**：R38（两个 token 改完全局生效）、R40（Toast kind/aria-live）、R39（统一 Modal）、R41/R42（令牌与 reduce 兜底）、R43/R44/R45（删除确认、工具栏、Ctrl+B 守卫）、R47/R48（Host 适配层拆分、声明补字段）。
6. **随手防御**：附录 A-1 的 `defer cancel()` 一行改动，避免未来 `baseCtx` 变化时变成真泄漏。

建议每批独立提交并按仓库流程走 `dev/<slug>` 分支 + merge commit，便于单独回退；R27（数据写盘）与 R14（上下文压缩）各自牵动多处，务必单独立项。

## 本次审查的边界与未覆盖项

- **只读、无动态复现**：全部分域与复核均为静态代码审查 + 日志取数，未运行应用复现交互问题（E1/E2/E4/E5/E7 的手动复现步骤写在原文件里但未执行）；无压测、无 DevTools Performance 录制、无真机读屏验证。
- **日志样本有限**：`ctx-*.jsonl` 覆盖 4 天、200 次请求、9377 次 LLM 调用；compact 4 次、prune 9 次、overflow 0。上下文域（R14、R15、R19）在本机是低概率路径，结论以代码路径自洽为主，不能据此推断影响量级。
- **结论受本机环境参数影响**：`autoContinue:false`、已配置 `titleModel`、窗口 380K、模型家族（`mimo-v2.6-pro` 不在思考规则表）。换默认配置或小窗口后，R1/R2/R14 的可见影响可能比本报告描述**更明显**；反之，思考类结论在更换模型后需重新评估。
- **未覆盖**：WebView2/Wails 真实 IPC 与序列化耗时（R46、R4）；断电/杀进程/多实例并发下的写盘交错（R27 的实机概率）；超大对话（>10 万条）与 200KB 级工具结果的压测；高 DPI/多显示器与真机无障碍；CI 级的 Go/TS 字段对账与生成绑定校验；`perfmon`/`ctxlog` 自身在生产负载下的额外开销。
- **不在本次范围**：历史报告中已修复项（git.commit 长尾分段、diff/Add 规模上限、perfmon cpuMs、掉帧基线、uistate 落盘、影子仓库熔断等）不再重复；各分域 `.verify.md` 也标注了各自的「未运行实测」限制，与本报告的边界一致。
- **本报告不新增发现**：所有条目均可追溯到 7 个分域文件及其 `.verify.md`；编号对照见每张卡片的「原始编号」。
