# 前端性能 审查发现

> 审查范围：`frontend/src/App.vue`、`streamModel.ts`、`composables/useStreamPlayer.ts`、`useConversations.ts`、`useChatStore.ts`、`components/{MessageList,MessageItem,RoundBlock,MdBlocks,CodeBlock,FinalAnswer}.vue`、`utils/{markdown,inline,layoutMorph,perfProbe,uiStore,sentences}.ts`。
> 已核对历史结论（`性能审查报告-2026-11-20.md`、`docs/performance-review-2026-11-20.md`）：不重复「虚拟滚动没工作 / markdown 每帧全量重解析 / 逐 token 整树重排 / 埋点自身开销 / uistate 体积」等已排除项；F5 是对历史修复项 `perfMark('boot')` 的补充（修复不完整）。

## F1 流式期间代码块无行数上限地逐行渲染，成本随行数线性、累计二次

- 位置: frontend/src/components/CodeBlock.vue:39
- 类别: frontend-perf
- 严重度: P2；置信度: medium
- 证据:
  - `CodeBlock.vue:39` `const collapsible = computed(() => props.expandable && lines.value > MAX_INLINE_LINES);`
  - `CodeBlock.vue:41` `const folded = computed(() => collapsible.value && !props.streaming);`（注释写明「生成期间仍显示内容(边生成边看),生成结束且超限才折叠」）
  - `CodeBlock.vue:31` `const linesArr = computed(() => props.code.split('\n'));`，`CodeBlock.vue:61-67` `codeLineViews` 每次随 `props.code` 变化重建 N 个对象
  - `CodeBlock.vue:111` `<div v-for="ln in codeLineViews" :key="ln.no" class="code-line">`（每行 1 个 div + 2 个 span）
  - 调用点：`MdBlocks.vue:60` `<CodeBlock :code="stripToolTokens(block.text)" :lang="block.lang" :streaming="streaming" />`；`FinalAnswer.vue:110` 把 `streaming = props.seg.open` 传入，播放期间恒为 true。
- 触发条件: 模型回复体里包含长代码块（>20 行，常见 200~2000 行的整文件/长 HTML/SQL）并且在流式输出中。`FinalAnswer` 的超长正文折叠（`FOLD_CHARS = 20000`，`FinalAnswer.vue:34`）在 `streaming` 期间也不生效（`FinalAnswer.vue:41-43` 的 `!streaming.value`），所以没有第二条兜底。
- 影响: 每次 patch（`useStreamPlayer` 上限 `MAX_BPS = 30` 批/秒）都要为整个代码块重建 `split('\n')` 数组 + N 个行对象、再 keyed diff N 个子节点；DOM 为 3N。N=1000 行时单次约 3000 节点 patch + 整块（约 2 万 px 高）重新布局，30 次/秒 → 每秒约 3 万节点级 diff；整段播放累计 O(N²)。表现是长代码块输出时逐帧掉帧、光标跟随卡顿（与历史日志里 `streaming=true` 时段的 150~557ms 长任务同源场景）。
- 建议: 给流式期间的渲染加硬上限（例如只渲染最后 `MAX_STREAM_LINES = 200` 行并在上方显示「已省略 N 行」），流式结束仍走现有的 20 行折叠；同时 `codeLineViews` 只在行数变化时重建（`watch(lines)` 缓存），而不是每个字符变化都重建全部对象。
- 验证方法: 打开 `CodeBlock.vue` 确认 `folded` 含 `!props.streaming`；用 DevTools Performance 录制一段 1000 行代码块输出（或用 harness 直接改 `props.code` 递增），观察每次 patch 的 `Patch`/`Recalculate Style`/`Layout` 时长与 DOM 节点数随行数线性增长。

## F2 `range` 每次求值返回新对象，使 watch 每帧触发一次重复高度测量（双重强制布局）

- 位置: frontend/src/components/MessageList.vue:161
- 类别: frontend-perf
- 严重度: P2；置信度: high
- 证据:
  - `MessageList.vue:161-163` `const range = computed(() => {` / `const n = props.messages.length;` / `if (!virtual.value || n === 0) return { start: 0, end: n };`；`MessageList.vue:175` `return { start, end };` —— 每次求值都是新的对象字面量。
  - `MessageList.vue:140-141` `const itemH = computed(() =>` / `props.messages.map((m) => (heights.get(m.id) ?? estimateH(m)) + gapPx.value)` —— 依赖 `props.messages` 的**数组身份**；流式期间 `patchMsg` 每帧都替换该数组，`itemH`/`range` 随之每帧重算为新对象。
  - `MessageList.vue:453-458` `watch([range, virtual], () => { if (virtual.value) nextTick(scheduleMeasure); }, { flush: 'post' });` —— 对象身份变化即触发。
  - `MessageList.vue:219-227` `nodes.forEach((nd) => { ... const h = nd.offsetHeight; ... heights.set(id, h) ...})` —— 每次 measure 对全部已渲染节点读 `offsetHeight`（强制同步布局）。
  - 同一帧里还有一次测量：`MessageList.vue:418-422` `ro = new ResizeObserver(() => { ... syncViewport(); measure(); ...})`。
  - 与代码自身意图矛盾：`MessageList.vue:451-452` 注释「单条消息高度变化由 ResizeObserver 覆盖，不必跟着消息数据每帧测量」。
- 触发条件: 任意 `virtual.value === true`（消息数 > `THRESHOLD = 8`）且正在流式回复——每帧都会走一次 `range` 重算 → watch → `nextTick(scheduleMeasure)` → 下一帧 `measure()`，与 ResizeObserver 的 `measure()` 叠加。
- 影响: 流式期间主线程每帧多一次「遍历渲染窗口 + 读 N 个 `offsetHeight`」的同步布局。渲染窗口 ≈ 一屏 + `OVERSCAN = 900px`，普通对话 10~20 条（20~60 次布局读/帧）；打开超长消息（单条上千 px）时窗口仅 1~3 条但节点数量大。每帧一次多余强制布局对 60fps 预算（16.7ms）是稳定扣费，越长的对话/越高的消息越明显；这属于纯浪费——窗口并没有真的平移。
- 建议: 把 watch 的源改为标量：`watch([() => range.value.start, () => range.value.end, virtual], ...)`；并让 `measure()` 在「节点集合未变化且高度未变」时直接短路（例如先比较 `nodes.length` 与首节点 id，或用 RO 的 entry 只处理受影响元素）。
- 验证方法: 在 `measure()` 首行与 `ResizeObserver` 回调各打一个计数器，流式播放 1 分钟内统计调用次数（应约为帧数×2）；把 watch 源改成 start/end 标量后计数应降为仅 RO 一路。

## F3 启动恢复把每条从磁盘读回的对话整份重写回磁盘（N 次全量 SaveConversation 突发）

- 位置: frontend/src/composables/useChatStore.ts:160
- 类别: frontend-perf
- 严重度: P2；置信度: high
- 证据:
  - `useChatStore.ts:93-101` 读回消息后整体替换对话对象：`chat.value = { ...prev, conversations: prev.conversations.map((c) => { if (c.id !== id) return c; ... return { ...c, messages: msgs }; }) }` —— 产生全新对象引用。
  - `useChatStore.ts:160-164` `const prev = lastSavedRef.get(c.id);` / `if (prev === c) continue; // 引用未变 → 跳过` / `if (!prev && empty) continue;` / `go.main.App.SaveConversation(c.id, c.title, c.summary, (c.messages || []) as unknown)` —— `lastSavedRef` 只在**写盘成功后**登记（`useChatStore.ts:167`），`loadOne` 从不登记；因此刚读回的对话 `prev === undefined` → 被判为「需要写盘」。
  - `useChatStore.ts:110-118` 启动后按 `requestIdleCallback` 逐条 `loadOne`（`ordered.slice(1)`），每次都在替换引用。
- 触发条件: 启动恢复历史对话，随后发生任意一次 `chat` 变更并过 400ms debounce（`useChatStore.ts:126-130`，`restored.value` 变 true 之后才有写盘）。此时 `persist` 会把本次会话内所有「刚读回、从未写过」的对话全部排队写一遍——内容与磁盘上完全一致。
- 影响: 每次启动白白重写 N 个对话文件（N = 历史对话数）。每个对话的 `messages` 都要在渲染进程里 `JSON.stringify` 一次再跨进程发给 Go 并原子写盘：以 50 条对话 × 200KB 计 ≈ 10MB 同步序列化突发（一次性集中到同一批 `persist` 调用里），落在用户「刚启动后第一次操作」的那一帧上；磁盘上则是 N 次无意义写入（也在 uistate/perfmon 的慢操作统计里制造噪声）。对话越大、条数越多越明显。
- 建议: `loadOne` 成功写入 `chat.value` 后，把新对话对象直接登记进 `lastSavedRef`（`lastSavedRef.set(id, conv)`），语义是「磁盘上已经是这份内容」；`pending.delete(id)` 之后即可。
- 验证方法: 在 `persist` 的 `SaveConversation` 调用处加日志，启动应用后不做任何编辑、只点一下界面，观察是否出现「与本次启动加载数量相同」的写盘调用；改后应无。

## F4 流式 patch 把整段播放视图写进消息对象，随 debounce 落盘并常驻内存（正文双份）

- 位置: frontend/src/composables/useStreamPlayer.ts:243
- 类别: frontend-perf
- 严重度: P2；置信度: medium
- 证据:
  - `useStreamPlayer.ts:243-247` `opts.patch({ segments: smodel.segments, view: buildPlayViewLocal(), streaming: !playCompleted, });` —— `view` 是 `buildPlayView` 生成的、正文按播放进度截断的**又一份段数组**（`streamModel.ts:84` `out.push({ ...s, text: s.text.slice(0, chars), open: playing || s.open })`）。
  - `useChatStore.ts:164` `go.main.App.SaveConversation(c.id, c.title, c.summary, (c.messages || []) as unknown)` —— 落盘时把 `messages` 整体交给宿主，`view` 字段一并序列化。
  - `useStreamPlayer.ts:281` 收尾时才 `view: undefined`（流式期间一直存在）。
- 触发条件: 流式回复期间出现 >400ms 的到达停顿（模型思考、工具执行、网络抖动）→ `useChatStore` 的 debounce 到点 → 把正在流式的这条消息（`segments` + `view` + 冻结的 `text/think`）整份写盘。工具轮次多的 agent 对话里，这种停顿每轮都会出现多次。
- 影响: 每次落盘的 payload 近乎翻倍（`view` ≈ 已播正文的副本），且渲染进程要为主线程 JSON 序列化这段冗余；内存里同一条回复同时存在 `segments`、`view`、`text` 三份正文（10 万字回复约多占 200~400KB，长会话叠加后与历史日志里 heap 233~335MB 的量级一致）。`view` 对持久化没有任何意义（重启后 `segs` 计算只在 `msg.streaming` 时用 `msg.view`，见 `MessageItem.vue:91`），读回也不会用到。
- 建议: 不要把 `view` 写进 `ChatMessage`：让播放视图留在 `StreamPlayer` 内部（例如 App 层用 `shallowRef` 单独传 `view`），或至少在 `useChatStore.persist` 落盘前剥掉 `view`/`streaming` 这两个临时字段；`text/think` 与 `segments` 的冗余同理可在落盘时二选一。
- 验证方法: 在 `persist` 前打印 `JSON.stringify(c.messages).length` 与其中 `view` 的有无；对照同一条回复流式结束后的长度，差值即每次落盘多付的字节；在 DevTools Memory 里观察 10 万字回复同时存在三份文本。

## F5 启动埋点 `perfMark('boot')` 落在 onMounted 内，覆盖不到它所在的那次长任务

- 位置: frontend/src/App.vue:341
- 类别: frontend-perf
- 严重度: P3；置信度: medium
- 证据:
  - `App.vue:339-341` 注释「真实日志里最早的那条长任务(227ms)发生在启动首屏……打一个 boot 让启动阶段的长任务至少能归到「启动渲染」」，紧接着 `perfMark('boot');`。
  - `perfProbe.ts:397` longtask 归因取 `const near = markBefore(e.startTime);`，`markBefore`（`perfProbe.ts:113-118`）只返回 `ts <= t` 的 mark。
  - `main.ts:14-19` 先 `await initUIStore()`（一次 `UIStateLoad` RPC，Go 侧 `ReadDir` + 每键读文件 + `json.Unmarshal`，见 `uistate.go:138-163`）才 `createApp(App).mount('#root')`。
- 触发条件: 冷启动。若那条 227ms 长任务正是「求值/挂载 App」这一次任务，其 `startTime` 早于 `App.vue` 的 `onMounted`，boot mark 的 `ts` 必然大于 `startTime` → `markBefore(startTime)` 返回 null，该长任务仍然 `nearMark` 缺失；而 mount 之前的 JS 解析/`initUIStore` 阶段更是完全没有 mark。
- 影响: 历史结论「补 boot mark 后启动长任务可归因」并不成立，启动段的长任务仍无法区分是「首屏渲染」「UI 状态 RPC」还是「设置/配置序列化」。只影响诊断，不影响用户可感知性能，但会让后续性能回归无法定位（这正是 11-20 报告里 P1「来源未定位」的遗留）。
- 建议: 把启动第一个 mark 前移到 `main.ts` 脚本求值最开头（`bootstrap()` 第一行，甚至在 `main.ts` 模块顶层），并在 `initUIStore` 前后各打一个 mark（`boot:uistate-start/end`）；`App.vue` 的 `perfMark('boot')` 改为 `boot:mounted`。这样 `markBefore(startTime)` 在启动任务里才能命中最靠前的 mark。
- 验证方法: 读 `perfProbe.ts:392-407` 的 longtask 回调与 `markBefore` 实现；在 `main.ts` 顶部临时插入 `perfMark('t0')` 后触发一次长任务，观察 `nearMark` 是否从 null 变为 `t0`。

## F6 附图缩略图 data URI 的模块级缓存无上限、不随对话切换或卸载释放

- 位置: frontend/src/composables/useImageThumbs.ts:11
- 类别: frontend-perf
- 严重度: P3；置信度: medium
- 证据:
  - `useImageThumbs.ts:11` `const cache = new Map<string, string>();`（模块级，进程生命周期内不清理）
  - `useImageThumbs.ts:28-32` `const task = api(path).then((uri) => { cache.set(path, uri || ''); return uri || ''; })` —— 把宿主返回的 data URI 直接存进 Map，失败也缓存空串。
  - `useImageThumbs.ts:43-49` `useImageThumbs(images)` 的 watch 只负责写入 `thumbs`，组件卸载时不清 `cache`。
- 触发条件: 浏览过带附图的对话（每张图都走 `ImageThumb` 返回 data URI）；虚拟滚动卸载/重挂同一消息也会再读一次缓存（这部分是好的），但缓存条目永不淘汰。
- 影响: 内存随「本进程内看过的带图消息数」单调增长且不回落：每张缩略图 data URI 常见几十 KB~数百 KB，累计看 100 张即数 MB~数十 MB 常驻；与历史日志里 `streaming=true` 时段 heap 233~335MB 的堆压力叠加，放大 GC 停顿。对「大对话 + 大量贴图」的用户最明显。
- 建议: 给 `cache` 加上限（如 LRU 64 条 / 总字节上限），并在切换对话（App 的 `selectConv`）或 `MessageItem` 批量卸载时按对话清理；`pending` 同样需要在上限下跳过缓存。
- 验证方法: 读 `useImageThumbs.ts` 确认只有 `cache.set` 没有 `delete`/`clear`；用 DevTools Memory 快照对照「打开一个 20 张图的对话」前后 `Map` 的 retained size，来回切换 10 个对话后该 Map 条目数应持续增长。
