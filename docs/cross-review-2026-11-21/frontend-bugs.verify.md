# 前端功能与竞态 Bug · 独立复核（frontend-bugs.verify）

> 复核对象：`frontend-bugs.md`（E1–E7，7 条）。
> 基线：HEAD `e524ff4`，工作区仅有未跟踪的 `.felix/`、`docs/cross-review-2026-11-21/`，源码与 HEAD 一致。
> 方式：只读代码复核（read + 定点 grep 调用方），未修改任何源码。行号以当前 HEAD 的 read 结果为准，与审查报告一致（抽查 E1/E2/E3/E4/E5/E6/E7 的 location 全部命中）。
> 结论口径：confirmed / partial / refuted / unverifiable；`verified_severity` 为复核后的严重度。
> 历史去重：`git log -S` 查过 `isComposing`、`pagehide`（针对 `useLocalStorage.ts`/`useSendQueue.ts`）、`wrc-send-queue`，历史从未实现过对应修复，**7 条均无历史修复项可对照，不存在 duplicate**。

## 结论总表

| ID | 结论 | 复核后严重度 | 一句话 |
|----|------|--------------|--------|
| E1 | confirmed | P1 | Composer 的 Enter 发送分支完全没有 IME 组合判断，且默认发送键就是裸 Enter；打拼音时按 Enter 提交候选会被 `preventDefault + submit()` 抢先吃掉 |
| E2 | confirmed | P2 | `sendPrompt` 拿到 `convId` 却全部按 `model.value`（激活对话）解析模型/窗口/输出上限；`requestAlign` 也是全局信号，会让当前对话滚到底 |
| E3 | confirmed | P2 | FormPanel 单实例 + `watch(props.form)` 重置，切走再切回答案确实被清成 default；但「自动批准 5 分钟倒计时仍会提交空答案」这一条影响描述不成立（用户一操作倒计时就被停掉） |
| E4 | confirmed | P2 | 草稿在 Composer 私有 ref、附件在 App 全局 ref，两处都没有 `:key`/切对话清空/按对话保存，切到 B 后 Enter 把 A 的半句与附件发进 B |
| E5 | confirmed | P3 | `busy` 只看「接收中」，done 后播放窗口里按钮写成「上一轮已结束」；点它会 `onStop → fastFinish`，绕开 `onPlayComplete/finishDone`，stats、耗时与 headCommit 全丢 |
| E6 | confirmed | P3 | 队列落盘 = useLocalStorage 自身 800ms debounce，无 pagehide/unmount flush；`flushUIStore` 只能冲已进 `dirty` 的键，入队后 800ms 内关窗确实丢 |
| E7 | confirmed | P3 | 每次 Ctrl+V 都先走 `onPasteFiles()`，其内部无条件 `ensureActiveConv()`；纯文本粘贴在无激活对话时会凭空建对话 + 工作区目录 |

严重度调整：无上调；无下调到不同档位（E3 保留 P2 但修正了一条影响描述）。

---

## E1 Enter 发送未排除 IME 组合状态 —— confirmed / P1

- 代码与描述一致：
  - `Composer.vue:675-680` `onKeyDown` 只有 `if (e.key === 'Enter' && isSendEnter(e)) { e.preventDefault(); submit(); }`；
  - `Composer.vue:654-659` `isSendEnter` 只判 `ctrlKey/shiftKey`；
  - 全 `frontend/src` grep `isComposing|composition|keyCode` 只命中 `PromptsPanel.vue`（其 `:220` 有 `@compositionend`，`:46/:85` 有组合标记），Composer.vue 内零命中——与描述「仅 PromptsPanel 有」一致。
- 生效路径确认：
  - `Composer.vue:964` textarea 直接 `@keydown="onKeyDown"`；
  - `Composer.vue:647-651` `submit()` 取 `trimmed.value` 后 `onSend`；
  - `useSettings.ts:35` 默认 `sendShortcut: 'enter'`（`useSettings.ts:98` 归一化也只会回落到 `'enter'`），即默认配置就是「裸 Enter 发送」，不需要用户改设置。
- 输入框的值由手写 `:value + @input` 维护（`Composer.vue:964`），没有 Vue `v-model` 的 composition 保护，所以组合期间的 `input` 事件会把未上屏字母写进 `text`，`submit()` 发出去的就是拼音原文——影响描述准确。
- 唯一需要修正的措辞：影响里「每次打字都会遇到」偏重，实际触发条件是**组合过程中按 Enter**（微软拼音/部分输入法用它提交原串或候选），但仍属中文用户高频操作，P1 保留。
- 无历史修复项（`git log -S "isComposing" -- frontend/src` 为空）。

## E2 队列派发到非激活对话时沿用 activeId 的模型/窗口 —— confirmed / P2

- 证据全部命中：
  - `App.vue:104-110` `model` computed 固定按 `chat.value.activeId` 查对话；
  - `App.vue:731` `sendPrompt(convId, …)` 虽收 `convId`，但 `:844` `avgSpeed(model.value)`、`:848` `reqModel = model.value`、`:1177` `resolveContextLimit(model.value, …)`、`:1178` `outputLimitFor(model.value, …)`、`:1182` `model: model.value` 全部读激活对话；
  - 跨对话派发路径成立：`App.vue:859` `onIdle: () => flushQueue(convId)` → `useSendQueue.ts:118-126` `flushQueue(convId)` → `:124` `opts.onDispatch(convId, …)` → `dispatchSend(convId,…)` → `sendPrompt(convId,…)`。播放结束时该对话已不在 `streamingConvIds`、消息 `streaming` 也被 `onPlayComplete` 置 false，`convBusy` 拦不住派发，所以「在 A 排队 → 切到 B → A 收尾 → 用 B 的模型发 A 的请求」确实成立；
  - `requestAlign`（`App.vue:839`）是无 convId 的全局信号；`MessageList.vue:499-509` 只监听 `alignTarget.seq`，`alignMsgTop`（`:292-301`）在当前列表里 `querySelector('#msg-<A的id>')` 找不到节点时 `return el.scrollHeight`，并先 `follow = true` → 用户正在读的 B 被滚到底。描述准确。
- 需要补充但不下调的细节：跨对话并发流式是设计支持的能力（`App.vue:154-160` 注释与 `streamingConvIds`），所以这不是「不该发生」的路径；错模型/错窗口属真实功能偏差（同一次请求走完全不同的模型与 max_tokens 口径），P2 合理。

## E3 切换对话清空 ask_user 表单答案 —— confirmed / P2（修正一条影响）

- 机制成立：
  - `FormPanel.vue:65-70` 答案只存组件内 `singleValues/multiValues/otherChecked/otherText/extraText`；
  - `FormPanel.vue:91-119` `watch(() => props.form, …, {immediate:true})`，回调无条件 `delete` 全部答案再按 `q.default` 重填；
  - 单实例 + 数据源按 activeId：`App.vue:256-258` `activeFormAsk`，`:2194` `:form-ask="activeFormAsk"`，`ChatPane.vue:291-297` 直接透传；ChatPane/FormPanel 都没有 `:key`（`App.vue:2139-2141`、`ChatPane.vue:291`）。切到 B 时 `props.form` 变 null（watch 清空），切回 A 时再变回原 ask（watch 再按 default 重填）——「白填了」成立。
- **需要修正的一处影响描述**：报告称「若开着自动批准，后台 5 分钟倒计时到期还会以空答案自动提交，用户输入彻底丢弃」。实际上 `useFormAutoSkip.ts:36-48` + `App.vue:643-645` 规定用户只要在表单里操作一次（面板根节点 `@pointerdown/@keydown/@input` → `onFormInteract`）就 `stopFormAutoSkip`，倒计时被取消；而没操作过的表单本就没有用户输入可丢。两个条件互斥，这条「彻底丢弃」的叠加场景不成立。`App.vue:635-638` 的 `answerForm(callId,'')` 只是自动批准下的既有降级设计，不是本 bug 的放大器。
- 主问题（切走再切回答案被重置）与 P2 严重度保留；修掉误报后仍是「正常操作导致已填内容丢失」。

## E4 输入框草稿与附件不跟对话走 —— confirmed / P2

- 证据全部命中：
  - `Composer.vue:106` `const text = ref('')`（草稿仅组件内）；
  - `App.vue:127-135` `pickedImages/pickedVideos/pickedFiles/attachOrder` 为 App 级 ref，只在本轮发送时清空（`App.vue:1280-1286`）；
  - 无 `:key`：`App.vue:2139-2141` `<ChatPane :conv-id="active ? active.id : ''" …>`、`ChatPane.vue:306-335` `<Composer …>` 都没有 key，切对话不重建组件；ChatPane 也不在 `v-if` 里（`App.vue:2111-2139` 常驻），空对话状态下同样存在；
  - 切对话只有一个 watch：`App.vue:275-278` 只清 `doneConvIds` 与 `ctxBudget`，不清草稿/附件；
  - 发送目标按 activeId：`App.vue:1266-1277`，所以 A 的内容会随 Enter 发进 B 的请求，附件路径也一起进 B 的上下文。影响描述准确。
- 备注：审查给的置信度是 medium，但代码层面没有看到任何规避机制（没有 `watch(activeId)` 保存/恢复草稿的实现），判 confirmed 而非 unverifiable。

## E5 done 已到仍在播放时队列按钮语义错位 —— confirmed / P3

- 链路逐段核对成立：
  - UI：`SendQueue.vue:51-52` `v-if="busy"` / `v-else` 文案；`busy` 来自 `ChatPane.vue:298-304` `:busy="streaming"` = `App.vue:248-250` `activeConvStreaming`（只看 `streamingConvIds`）；而 done 分支 `App.vue:968` 立即 `markConvStreaming(convId, false)`，播放仍由 `markDone → ensurePlay` 继续，消息 `streaming` 保持 true（`useStreamPlayer.ts:243-247` patch `streaming: !playCompleted`）。→ done 后播放窗口内按钮显示「上一轮已结束」，「引导」变「发送」；
  - 点击后：`useSendQueue.ts:137-152`，无附件 → `onGuide` → Go 端 `convStream` 已在 `Run` 的 defer 里删除（`agent/loop.go:283-288`），`InjectGuidance` 返回 false（`guidance.go:10-14`、`engine.go` 经 `convStream[convId]` 判定） → `:149` `if (convBusy(convId)) opts.onStop(convId)`；`convBusy` 含「消息 streaming」口径（`useSendQueue.ts:69-74`）→ 命中；
  - `App.vue:1142-1169` `doStop`：`player.isFinished()` 已为 true，跳过中断分支，直接 `player.fastFinish()`；`useStreamPlayer.ts:356-373` 的 `fastFinish` 不调 `onFinished/onIdle`，`onPlayComplete`（`:260-307`，stats/耗时/recordSpeed/onFinished/onIdle 都在这里）不再执行。
- 影响成立：`App.vue:904-936` 的 `finishDone` 不跑 → 无 `stats`、ms 丢、`CommitWorkspace` 不调 → `headCommit` 不写（`:924`）；而「回退到此回复」的代码回退确实依赖它（`App.vue:1466-1470` `hasCode = Boolean(msg.headCommit)`、`:1483-1493`）。窗口上限 `CATCHUP_BUDGET_MS = 1500`（`useStreamPlayer.ts:40`）与描述一致。
- 补充边界（不影响结论，P3 保留）：带附件的排队项在 `guideQueued` 里会直接 `kept`（`useSendQueue.ts:140-144`），不会走 `onStop`；因此本 bug 只在**纯文本**排队项上触发，可触发面比报告写的略窄，故维持 P3。

## E6 队列持久化 800ms debounce 无 flush —— confirmed / P3

- 代码与描述一致：
  - `useSendQueue.ts:56` `useLocalStorage<…>('wrc-send-queue', {}, 800)`，且 `:13-14` 文件头明确承诺「关闭窗口后未发出的消息仍在」；
  - `useLocalStorage.ts:31-41` 只有 `watch → window.setTimeout(() => setItem(key, …), delay)`，没有 `pagehide`/`onBeforeUnmount` 立即执行待写 timer 的逻辑（`git log -S "pagehide" -- frontend/src/composables/useLocalStorage.ts` 无结果，历史上从未有过）；
  - `uiStore.ts:134-136` 在 `initUIStore` 里注册 `pagehide/beforeunload → flush`，但 `flush()`（`:49-80`）只遍历 `dirty` 集合，而 `dirty` 由 `setItem`（`:152-164`）添加——「useLocalStorage 的 timer 还没触发」时这个键根本没进 uiStore，`flushUIStore()`（`:183-189`）也无能为力。与报告判断一致。
  - `useChatStore.ts:175-182` 的 `flushNow` 链路同样只能刷新已 `setItem` 的键，确属同根因的另一处遗漏，不是重复的历史项。
- 结论：入队后 800ms 内关窗/刷新确会丢该条；触发窗口窄（800ms）故 P3。

## E7 纯文本粘贴顺带创建空对话与工作区 —— confirmed / P3

- 链路成立：
  - `Composer.vue:588-610` `onPaste` 在判断剪贴板内容之前就无条件 `handled = await props.onPasteFiles()`（只有宿主不可用/异常才 false），纯文本粘贴同样先走这一枪；
  - `App.vue:1797-1815` `pasteClipboardFiles` 第一条 await 就是 `PasteClipboardAttachments(ensureActiveConv())`；
  - `App.vue:1625-1634` `ensureActiveConv` 在 `activeId` 为空/失效时 `setChat` 新建 `makeConv(id)` 并 `ensureConvWorkspace(id)`；`useConversations.ts:45-53` 调 Go `CreateWorkspace`，`workspace.go:146-163` 里 `os.MkdirAll(root/convId)` 真的建目录并登记索引；Go 侧 `PasteClipboardAttachments`（`clipboard.go:46-...`）在没有文件/位图时返回空结构，前端 `:1805` 返回 false，文本粘贴照常插进输入框。
  - 触发面确认：默认 `startMode: 'new'`（`useSettings.ts:32`），启动后 `activeId` 为 null（`useChatStore.ts:71-75` 首帧 activeId 一律 null），而 ChatPane/Composer 常驻（`App.vue:2111-2139` 无 v-if）→ 未建对话时粘贴任意文字/URL 即凭空出现「新对话」+ 工作区目录，并多一次宿主剪贴板 RPC。描述准确。
- 属于交互瑕疵（多一条空对话、多一个空目录，可删），P3 合理。

## 复核方法与本轮限制

- 逐条 read 了 location 周边代码（每处都覆盖到调用方/被调用方，而不是只看被引用的那一行）：`Composer.vue`（onKeyDown/isSendEnter/onPaste/submit）、`App.vue`（model/sendPrompt/doStop/finishDone/队列接线/ensureActiveConv/pasteClipboardFiles/回退）、`useSendQueue.ts`、`useLocalStorage.ts`、`uiStore.ts`、`useChatStore.ts`、`useFormAutoSkip.ts`、`FormPanel.vue`、`SendQueue.vue`、`ChatPane.vue`、`MessageList.vue`、`useStreamPlayer.ts`、`useConversations.ts`、`useSettings.ts`；Go 侧核对了 `agent/loop.go`（convStream 生命周期）、`guidance.go`、`workspace.go`（CreateWorkspace）、`clipboard.go`（粘贴入口）。
- 行号：7 条的 location 与周边行号在当前 HEAD 全部吻合，未发现偏移。
- 未做动态复现（只读、限时）：E1/E2/E4/E5/E7 的结论均由静态调用链闭合；E3 的「自动批准叠加」被证伪，其余影响成立；E6 依赖的「timer 未触发即关窗」时序由两层 debounce 的代码直接给出，无需运行。
