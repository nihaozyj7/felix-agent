# 前端性能分域 · 独立验证报告

- 验证者：独立复核（agent-14），非原审查员
- 仓库：bee-llm-chat，2026-11-21
- 验证方式：逐条 `read` 引用位置（前后 40~60 行）核对代码；`grep` / `git grep` 追调用点确认在生效路径；只读查看 `%AppData%\Felix\logs\perf-*.jsonl` 真实埋点日志与 `git.go` / `message_image.go` 两侧契约；未修改任何源码（只新增本文件）。
- 判定口径：confirmed＝真实存在且描述准确；partial＝存在但严重度/根因/触发条件有偏差，或影响远小于描述；refuted＝不存在/已修复/被其他机制规避（须写明实际实现）；unverifiable＝证据不足。
- 历史核对：`性能审查报告-2026-11-20.md`、`docs/performance-review-2026-11-20.md`（§7.1 埋点、§7.4 折叠边界、§7.6 boot mark 补充）。

## 结论总表

| ID | 标题摘要 | 判定 | 修正后严重度 | 关键偏差 |
|---|---|---|---|---|
| D1 | 流式期间代码块无行数上限逐行渲染 | confirmed | P2 | 无（行号、调用点、折叠语义全部吻合；“streaming 期间不折叠”是代码注释明示的有意行为，但确实没有第二条兜底） |
| D2 | `range` 每次求值返回新对象 → watch 每帧多测一次高度 | partial | P3 | 机制属实（新对象 → watch 触发），但“双重强制布局”被拔高：多出的 `measure()` 被 rAF 合并且落在下一帧，读 `offsetHeight` 时布局本就要为绘制做一次，RO 随后再读命中干净布局，并非两次强制重排；量级是每帧几十次属性读，不是每帧两次重排 |
| D3 | 启动恢复把每条读回的对话整份重写回磁盘 | confirmed | P2 | 无（`loadOne` 不登记 `lastSavedRef`；“引用相同才跳过”的兜底因此对刚读回的对话全部失效） |
| D4 | 播放视图 `view` 写进消息对象并随 debounce 落盘/常驻内存 | partial | P3 | 代码与写入路径属实（Go 侧 `json.RawMessage` 原样落盘，`view` 确实进磁盘），但影响被拔高：只在 >400ms 到达停顿的间隙写一次、写的是当前一个对话、收尾即 `view: undefined` 覆盖回干净版本，属“临时冗余”而非长期磁盘膨胀 |
| D5 | `perfMark('boot')` 落在 onMounted 内，覆盖不到它所在的长任务 | confirmed | P3 | 无（`markBefore` 只取 `ts <= startTime`；boot mark 在挂载任务内部才写入，那次 227ms 任务永远匹配不到；真实日志里 `nearMark` 全部无 boot） |
| D6 | 附图缩略图 data URI 模块级缓存无上限 | confirmed | P3 | 无（`cache` 只有 set，全仓无 clear/delete/LRU；后端缩略图长边 320 / JPEG q82，webp·bmp 原样透传上限 2MB，条目可达数十 KB~数 MB） |

## 逐条证据

### D1 · confirmed（P2，行号全部准确）

代码核实：

- `CodeBlock.vue:31` `const linesArr = computed(() => props.code.split('\n'));`；`:61-68` `codeLineViews` 每次 `props.code` 变化重建 N 个 `{no,text}` 对象；`:111` `<div v-for="ln in codeLineViews" :key="ln.no" class="code-line">`，每行 1 div + `.ln` / `.lc` 两个 span（DOM = 3N）。
- `CodeBlock.vue:39` `collapsible = expandable && lines > 20`；`:40-41` `/* 生成期间仍显示内容… */ const folded = computed(() => collapsible.value && !props.streaming);` —— 流式中即使 2000 行也全量逐行渲染。`MAX_INLINE_LINES=20` 只在生成结束后生效。
- 调用点在生效路径上：`MdBlocks.vue:58-60` 的 `block.type === 'code'` 分支把 `:streaming="streaming"` 传进 `CodeBlock`；`FinalAnswer.vue:18` `streaming = computed(() => props.seg.open)`，`:105-110` 传给 `MdBlocks`。流式播放期间 `seg.open` 由 `buildPlayView`（`streamModel.ts:84` `open: playing || s.open`）保证为 true。
- 无第二条兜底属实：`FinalAnswer.vue:34-35` `FOLD_CHARS=20000 / FOLD_BLOCKS=120`，`:41-43` `foldable = !streaming.value && (…)` —— 流式期间超长正文不折叠（历史报告 §7.4 也记录了 `streaming=true` 时不折叠，属于有意取舍，但“长代码块边生成边全量渲染”的代价没有上限）。
- 增量解析只保住“前面的块”：`utils/markdown.ts:246-259` 只从最后一个块起点重解析尾部，正在增长的代码块正是最后一块 → 每批揭示都生成新 `block.text` → `CodeBlock` 重新渲染 N 行。

频率与规模：`useStreamPlayer.ts:37-38` `MIN_BPS=1.5 / MAX_BPS=30`，`:210-227` 每批间隔 ≥16ms，`:229-249` 每帧最多 patch 一次 → 流式 patch 上限约 30~60 次/秒。N=1000 行时代码块每批重建约 1000 个行对象 + 3000 个 vnode，播放整段的累计 work 与行数×批数同阶（批数∝已播字符数），描述中的“线性单次、累计二次”成立。建议的 `MAX_STREAM_LINES=200` 上限在当前代码中确实不存在。

### D2 · partial（P3，位置 `MessageList.vue:161` 准确）

机制属实：

- `MessageList.vue:161-185` `range` 的每个返回分支都是新对象字面量（`:163` `{ start: 0, end: n }`、`:175` `{ start, end }`）。
- `:140-142` `itemH` 依赖 `props.messages` 数组身份；`useConversations.ts:193-202` `patchMsg` 每次 `messages.map(...)` 产生新数组 → 每个流式 patch 都让 `itemH`/`range` 失效重算。
- `:453-459` `watch([range, virtual], () => { if (virtual.value) nextTick(scheduleMeasure); }, { flush: 'post' })` —— Vue 数组源用 `Object.is` 比较，新对象必然触发；`:451-452` 注释“不必跟着消息数据每帧测量”与实现确实矛盾。
- `virtual = messages.length > 8`（`:88`、`:108`），流式中的长对话必然命中。
- `:211-232` `measure()` 确实对渲染窗口每个 `[data-mid]` 节点读 `offsetHeight`；`:418-422` ResizeObserver 回调也调 `measure()`。

偏差（影响量级）：

- `scheduleMeasure`（`:233-240`）是 rAF 去重的，多出的测量最多一帧一次；`measure()` 在高度未变时 `changed=false` 直接返回，但仍会读一遍 `offsetHeight`（窗口 1~20 条）。
- “双重强制布局”不准确：这次多出的 `measure()` 落在下一帧 rAF，读取时布局本来就要为本次绘制发生一次；随后 RO 再读时布局已干净，不会第二次强制重排。实际浪费是每帧多一次查询+几十次属性读与一次 `heights` 比较，量级远小于同帧的 Markdown/代码块重渲染。
- 修法（watch 源改为 `range.value.start/end` 标量）正确、低风险，但按影响只能定 P3。

### D3 · confirmed（P2，位置 `useChatStore.ts:160` 准确）

- 读回产生新引用：`useChatStore.ts:87-107` `loadOne` 里 `{ ...c, messages: msgs }`（`:97`，合并分支 `:100` 也是新对象）；`:84` 启动时把所有对话 id 放进 `pending`，`:106` 每条读回后 `pending.delete(id)`。
- 写盘判定：`:124-130` `watch(chat)` → 400ms debounce → `persist`；`:132-171` 中 `:158-170` 遍历会话，`:160-161` `const prev = lastSavedRef.get(c.id); if (prev === c) continue;`，`:162-163` 只跳过“全新且无消息”，`:164` 调 `SaveConversation(...)`，`:167` **仅写盘成功后** `lastSavedRef.set(c.id, c)`。`loadOne` 全程不登记 → 刚读回的对话 `prev === undefined` 且非空 → 必定写盘。
- 触发条件成立：`:126-127` 在 `restored` 之前不写盘，`:120` 全部读完后置 `restored=true`；此后任意一次 chat 变更（发消息、切对话、App 启动修复半截气泡等）过 400ms 就会把本次启动读回的所有对话整份重写；`:175-182` 的 `pagehide` → `flushNow` 同样会触发。
- `pending` 守卫（`:159`）只覆盖“消息还没读回”的窗口，读回后即失效，不能规避这个问题。

量级：N 个对话各触发一次 `SaveConversation`（渲染进程侧逐个 `JSON.stringify` 消息数组 + 跨进程 RPC + Go 侧 `json.MarshalIndent` 写文件，`git.go:362-379`）。内容是磁盘上已有的同一份数据，属纯浪费；N 与对话体积越大越明显，维持 P2。建议（读回后登记 `lastSavedRef`，语义“磁盘已是该内容”）正确。

### D4 · partial（P3，位置 `useStreamPlayer.ts:243` 准确）

- `useStreamPlayer.ts:234-249` 每帧 patch：`opts.patch({ segments: smodel.segments, view: buildPlayViewLocal(), streaming: !playCompleted })`；`streamModel.ts:65-91` `buildPlayView` 对 text 段 `text: s.text.slice(0, chars)` 生成截断副本，think/tool 段按引用透传。
- `patch` 绑定 `useConversations.ts:193-202` `patchMsg`（`{...m, ...patch}`）→ 消息对象带上 `view`；`useChatStore.ts:126-130` 每帧 chat 变更重置 400ms debounce，`:164` 把 `messages` 整体交给宿主。
- Go 侧不剥字段：`git.go:362-379` `SaveConversation(..., messages json.RawMessage)`，`:370-371` `ConvSnapshot{..., Messages: messages}` 后 `json.MarshalIndent` 写盘 —— `view` 确实会进 `conversations\<id>.json`。
- 收尾 `useStreamPlayer.ts:279-287` 才 `view: undefined`；`MessageItem.vue:91` `if (msg.view && msg.streaming) return msg.view;` 证明只在流式中读。

偏差（影响量级）：

- 触发不是“每次 patch 都落盘”，而是“到达停顿 > 400ms 时落一次”（思考/工具执行/网络抖动），且只写当前这一个对话（其它对话引用未变被 `:161` 跳过）；收尾那次 patch 会把 `view` 置 undefined，磁盘最终版本干净。
- 因此实际是“流式期间若干次中间写盘多付一份已播正文的序列化 + 同时驻留一份截断副本”，内存增量约等于已播正文字节数级别（10 万字约 200~400KB，且收尾释放）。属正确但优先级不高的问题，P2 偏高，修正为 P3；建议（落盘前剥掉 `view`/`streaming`）正确且低风险。

### D5 · confirmed（P3，位置 `App.vue:341` 准确）

- `App.vue:328-341`：`onMounted` 内先 `startPerfProbe(...)`（`:331-338`），随后注释（`:339-340`“真实日志里最早的那条长任务(227ms)发生在启动首屏…打一个 boot 让启动阶段的长任务至少能归到「启动渲染」”）+ `perfMark('boot')`（`:341`）。
- `perfProbe.ts:392-407` 长任务归因 `const near = markBefore(e.startTime)`；`:113-118` `markBefore` 只返回 `ts <= t` 的 mark。`onMounted` 在组件挂载任务内部执行，挂载/首屏那次长任务的 `startTime` 一定早于 boot mark 的 `ts` → `markBefore` 返回 null。
- 启动顺序确认：`main.ts:13-20` `bootstrap()` 先 `await initUIStore()` 再 `createApp(App).mount('#root')`；`initUIStore` 的 RPC 续体与 mount 都发生在 boot mark 之前，该区间零 mark（`git grep perfMark` 只有 App.vue:341/753、useConversations:40、useStreamPlayer:242/267，全部在挂载之后/用户操作路径）。
- 真实日志旁证：`%AppData%\Felix\logs\perf-*.jsonl` 中全部 `ui.longtask` 仅一条带 `nearMark`（`"nearMark":"open-conv"`，2026-11-20 15:48），没有任何 `nearMark:"boot"`，说明 boot mark 至今未真正参与归因（数量少，不能证伪，但方向一致）。
- 历史项关系：这不是“已修复项重复”——11-20 报告 §7.6 正是为了补 227ms 无主记录而加 boot mark，本次指出该补丁对目标任务无效（修复不完整），成立。仅诊断价值、不影响用户可感知性能，维持 P3。

### D6 · confirmed（P3，位置 `useImageThumbs.ts:11` 准确）

- `useImageThumbs.ts:11` `const cache = new Map<string, string>();` 模块级；`:15-40` `loadImageThumb` 命中缓存直接返回，未命中才走 `App.ImageThumb`，`:28-37` 成功 `cache.set(path, uri || '')`、失败/无宿主也 `cache.set(path, '')`；全文件只有 `pending.delete`，没有对 `cache` 的删除/淘汰。
- 全仓 `git grep "cache.clear|cache.delete|LRU|MAX_CACHE" frontend/src` 无命中 → 建议的“上限/按对话清理”当前确实缺失。
- 生效路径：`MessageItem.vue:83-85` `const thumbs = useImageThumbs(msgImages)`（历史消息附图气泡）；`Composer.vue:187-194` 也调用 `loadImageThumb`（输入区待发附件），同一份模块缓存。
- 单条体积：后端 `message_image.go:25-33` 缩略图长边 ≤320、无 alpha 用 JPEG q82，`≤320` 的图原样转 data URI，webp/bmp 无法解码时原样透传上限 `thumbRawLimit = 2<<20`（2MB）——单条“几十 KB~数 MB”的范围成立，报告里“几十 KB~数百 KB”偏保守但量级方向一致。
- 只随进程内看过的带图消息数单调增长，无上限、不随对话切换释放，属真实的慢泄漏；相对 233~335MB 的堆不算大，维持 P3。

## 备注

- 本次未发现六条中有“看错代码/把注释当实现/死代码”的情况：D1/D3/D5/D6 的引用代码逐字吻合；D2/D4 的机制吻合但影响量级被拔高。
- D1、D5 与历史报告的关系已核对：D1 的“流式不折叠”是 11-20 报告 §7.4 明示的取舍（非新 bug），本条的实质是“该取舍缺少行数硬上限”；D5 是 §7.6 补丁不完整的后续项，均不标 `duplicate_of`。
