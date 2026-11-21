# 前端功能与竞态 Bug 审查发现

> 分域:frontend-bugs(编号前缀 E)。只读审查,未修改任何源码。
> 说明:历史审查已排除「长对话无虚拟滚动 / SettingsModal 体积 / markdown 每帧全量重解析 / 逐 token 整树重排 / backdrop-filter / 埋点自身开销」,以下不与这些重复。

## E1 Enter 发送未排除输入法组合(IME)状态,中文输入按回车选字会直接把拼音发出去

- 位置: frontend/src/components/Composer.vue:675
- 类别: bug
- 严重度: P1;置信度: high
- 证据:
  ```ts
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'Enter' && isSendEnter(e)) {
      e.preventDefault();
      submit();
    }
  };
  ```
  同文件 654-659 的 `isSendEnter` 只判断 `ctrlKey/shiftKey`:
  ```ts
  const isSendEnter = (e: KeyboardEvent) => {
    const { ctrlKey, shiftKey } = e;
  ```
  整个前端只有 PromptsPanel 处理了组合事件(`frontend/src/components/PromptsPanel.vue:46`、`:220` 的 `@compositionend`),Composer 既没有 `compositionstart/compositionend` 标记,也没有 `e.isComposing`/`e.keyCode === 229` 判断。
- 触发条件: 默认发送模式(`sendShortcut='enter'`)下使用微软拼音/搜狗等中文输入法:在输入框里打拼音(候选框弹出)→ 按 Enter 选词。Chromium(WebView2)在组合期间会派发 `keydown`(key='Enter',`isComposing=true`,keyCode 229)。
- 影响: `preventDefault()` 阻止了输入法提交候选,同时 `submit()` 把 textarea 里**尚未上屏的拼音字母**(如 `nihao`)当作消息发给模型,而用户想打的中文丢失。对中文应用是每次打字都会遇到的高频输入破坏。
- 建议: 在 `onKeyDown` 开头加 `if (e.isComposing || (e as any).keyCode === 229) return;`;并在 textarea 上挂 `@compositionstart/@compositionend` 维护 `composing` 标记,`submit()` 前再兜一道判断(某些输入法在 `compositionend` 之后才派发 Enter,可参考 PromptsPanel 的做法)。
- 验证方法: 读 Composer.vue:654-680 确认无组合判断;手动验证:切换中文输入法 → 输入 `nihao` 不选词直接回车,观察消息列表出现 "nihao" 且候选未上屏。

## E2 队列/后台对话派发时用「当前激活对话」的模型与上下文上限,并让当前对话列表跳到底部

- 位置: frontend/src/App.vue:104
- 类别: bug
- 严重度: P2;置信度: high
- 证据:
  ```ts
  const model = computed<string>(() => {
    const cur = chat.value.conversations.find((c) => c.id === chat.value.activeId);
  ```
  `sendPrompt(convId, …)` 虽然拿到了目标 `convId`,但请求参数全部读 `model.value`(即 activeId 的模型):App.vue:1177 `const maxContextTokens = resolveContextLimit(model.value, settings.value.modelContexts);`、App.vue:1179-1183 `model: model.value,`;`avgSpeed(model.value)` / `reqModel = model.value`(844、848 行)同样取激活对话的模型。而队列派发正是跨对话的:`frontend/src/composables/useSendQueue.ts:124` `opts.onDispatch(convId, head.text, head.images, head.videos, head.files || []);`,由 `onIdle: () => flushQueue(convId)`(App.vue:859)在该对话本轮播放结束时触发,此时 activeId 可能已是另一个对话。
- 触发条件: 在对话 A 里发送(流式中)→ 再发一条入队 → 切到对话 B 阅读 → A 本轮结束 → 队列自动发出。或对 A 的排队项点「发送/引导」(`useSendQueue.ts:150`)时 B 是激活对话。
- 影响: ①A 的请求用 B 的模型名下发,结果用错模型(可能是完全不同价位/能力的模型);②`maxContextTokens`/`maxOutputTokens` 按 B 的模型折算,可能超出 A 模型窗口被服务端拒绝或输出被过度限制;③速度样本记到错误模型(影响后续播放节奏);④`requestAlign(aiMsgId)`(App.vue:839)是全局信号,A 的对齐会让**当前正在看的 B** 触发 `MessageList.vue:499-509` 的 align watch,`MessageList.vue:297-298` 找不到节点时 `return el.scrollHeight;` → 用户正在读的 B 被强行滚到底部。
- 建议: `sendPrompt` 内部改为按 `convId` 解析模型(新增 `modelOf(convId)` 计算/函数,与 App.vue:768 `convTh` 的解析方式一致),并把 `resolveContextLimit`/`outputLimitFor`/`requestAlign` 也按 convId 走;`requestAlign` 至少只在 `convId === activeId` 时触发。
- 验证方法: 读 App.vue:104-110、1177-1193、859 与 useSendQueue.ts:118-126 确认跨对话派发路径;手动复现:两对话各设不同模型,在 A 排队后切到 B,观察 Go 端 `StartStream` 收到的 model(可在 `%AppData%\Felix\logs\ctx-*.jsonl` 或设置不同窗口长度的模型上看错误)。

## E3 切换对话会清空正在填写的 ask_user 表单答案

- 位置: frontend/src/components/FormPanel.vue:91
- 类别: bug
- 严重度: P2;置信度: high
- 证据:
  ```ts
  watch(
    () => props.form,
    (f) => {
      for (const k of Object.keys(singleValues)) delete singleValues[k];
  ```
  FormPanel 是 ChatPane 里的单实例,数据源是 `activeFormAsk`(App.vue:256-258 按 activeId 取),模板 App.vue:2194 `:form-ask="activeFormAsk"`。表单答案只存在组件内的 `singleValues/multiValues/otherText/extraText`(65-70 行)里,不在对话数据中。
- 触发条件: 某对话正在等待 ask_user 表单(流式已阻塞),用户填了一部分 → 点侧栏切到任意其它对话(props.form 变 null)→ 切回来(props.form 变回原对象)。每次 `props.form` 引用变化都会执行上面的 reset 并重新套用 `q.default`。
- 影响: 已填答案全部丢失,只剩默认值;用户回来看到表单「白填了」。若该对话开着「自动批准」,倒计时(`useFormAutoSkip`,App.vue:1058)在后台继续走,5 分钟后还会用**空答案**自动提交(`onTimeout: (callId) => { … answerForm(callId, ''); }`,App.vue:635-638),即用户填的内容被彻底丢弃、模型按「未获得回答」继续。
- 建议: 把答案草稿提升到 App 层按 `callId` 保存(或对 FormPanel 加 `:key="formAsk.callId"` 并在 App 保存 `drafts[callId]` 回填),使「切走再切回」只在 callId 变化时重置。
- 验证方法: 读 FormPanel.vue:91-119 与 App.vue:2194/256-258;手动复现:等一次 ask_user 表单 → 勾选若干项 → 切到别的对话再切回,观察选项被清空/回落到默认值。

## E4 输入框草稿与已附件不跟对话走:切换对话后内容保留,Enter 会发到新对话

- 位置: frontend/src/components/Composer.vue:106
- 类别: bug
- 严重度: P2;置信度: medium
- 证据:
  ```ts
  const text = ref('');
  ```
  草稿只存在 Composer 组件内;ChatPane 复用同一个 Composer 实例(App.vue:2139-2140 的 `<ChatPane :conv-id="active ? active.id : ''" …>` 与 ChatPane.vue:306 的 `<Composer` 都没有 `:key`,切换对话不会重建组件)。附件则是 App 级 ref:App.vue:127-131 `const pickedImages = ref<PickedImage[]>([]);`,只在发送时清空(App.vue:1280-1286)。
- 触发条件: 在对话 A 里打了半句并附加了图片/文件 → 点侧栏切到对话 B → 输入框内容与附件托盘原样还在 → 按 Enter。
- 影响: 半句话与 A 的附件被发送到 B(附件路径会进 B 的请求与上下文,可能与 B 的工作区无关);同时 A 的草稿永久丢失(切回 A 时输入框是 B 的内容或空)。
- 建议: 草稿与附件按 convId 存在 App 层(切换时保存/恢复),或给 `Composer` 加 `:key="convId"`(草稿持久化到地图),附件同理按对话清空/恢复。
- 验证方法: 读 App.vue:127-135/2139-2140、ChatPane.vue:306、Composer.vue:106;手动复现:对话 A 输入文字+附加一张图 → 切换对话 B → 观察输入框与附件仍在,回车后消息出现在 B。

## E5 done 已到但仍在播放时,队列按钮语义错位:被判为「上一轮已结束」后立即打断收尾,跳过 finishDone

- 位置: frontend/src/components/SendQueue.vue:51
- 类别: contract
- 严重度: P3;置信度: medium
- 证据:
  ```html
  <span v-if="busy">排队中 {{ queued.length }} 条 · 本轮回复结束后自动发送</span>
  <span v-else>待发送 {{ queued.length }} 条 · 上一轮已结束,可直接发出</span>
  ```
  `busy` 来自 ChatPane.vue:300 `:busy="streaming"` = App.vue:248-250 的 `activeConvStreaming`,只表示「正在接收」;而 `convBusy` 还包含「done 后气泡仍在播放」:`useSendQueue.ts:70-74` `const c = opts.conversations().find((x) => x.id === convId); return !!c?.messages.some((m) => m.streaming);`。于是播放期间点这条按钮会走 `useSendQueue.ts:146-151`:先 `onGuide`(Go 端已结束 → false),再 `if (convBusy(convId)) opts.onStop(convId);` → `doStop`(App.vue:1142-1169)在 `player.isFinished()` 为真时走 `player.fastFinish()`,使 `onPlayComplete` 不再执行。
- 触发条件: 流式 done 已到、气泡还在逐批播放时(最长约 CATCHUP_BUDGET_MS=1500ms,见 useStreamPlayer.ts:40、223-224)点排队项的「发送」。
- 影响: 本应走 `onPlayComplete` 的收尾被跳过(App.vue:904-936 `finishDone`):本次 `stats`/耗时定格不写、`recordSpeed` 不记录;更重要的是不会调 `CommitWorkspace`,即**该回复的 headCommit 丢失**,气泡上的「回退到此回复」无法把工作区代码回到该版本(只剩对话截断)。UI 上还先显示「上一轮已结束」再把它当用户中断处理,语义自相矛盾。
- 建议: `busy` 改用与 `convBusy` 同口径的判定(接收中 **或** 消息 `streaming` 仍为 true);或 `guideQueued` 在 `onGuide` 返回 false 时先等播放收尾(`flushQueue` 路径)而不是 `onStop`。
- 验证方法: 读 SendQueue.vue:51-52、ChatPane.vue:300、App.vue:248-250、useSendQueue.ts:70-74/137-152、useStreamPlayer.ts:260-307;手动复现:流式回复完成后 1 秒内点队列的「发送」,观察气泡右下角无 stats/耗时行,且「回退到此回复」提示「没有对应的代码版本」。

## E6 排队消息的持久化有 800ms debounce,关窗会丢最后一次入队(与文档承诺不符)

- 位置: frontend/src/composables/useSendQueue.ts:56
- 类别: bug
- 严重度: P3;置信度: high
- 证据:
  ```ts
  const [msgQueues, setMsgQueues] = useLocalStorage<Record<string, QueuedSend[]>>('wrc-send-queue', {}, 800);
  ```
  `frontend/src/composables/useLocalStorage.ts:32-41` 的实现是 watch → `window.setTimeout(() => setItem(key, …), delay)`,组件卸载/关窗都没有 flush 逻辑;而文件头注释承诺 `wrc-send-queue` 「关闭窗口后未发出的消息仍在」。`uiStore.flushUIStore()`(utils/uiStore.ts:183-189)只能冲刷已经进过 `dirty` 的键,`setItem` 还没被调用时它无能为力。
- 触发条件: 本轮流式中入队一条消息(`sendMessage` → `enqueueSend`)后 800ms 内关闭窗口/刷新;或入队后很快就退出应用。
- 影响: 该条排队消息丢失,与「排队消息会持久化、重启后继续发」的设计承诺相反;用户以为已排队的任务静默消失。历史上「uistate 落盘」修复的是 `useChatStore.flushNow → flushUIStore` 这条链路(useChatStore.ts:175-182),并不覆盖 useLocalStorage 自身 debounce 中尚未落到 uiStore 的键,这是同根因的另一处遗漏。
- 建议: `useLocalStorage` 增加 `pagehide`/`onBeforeUnmount` flush(把待写 timer 立即执行 `setItem`),或在 useSendQueue 里对队列变化用 `flushUIStore()` 前先同步 `setItem`。
- 验证方法: 读 useSendQueue.ts:56、useLocalStorage.ts:31-41、uiStore.ts:49-85/183-189;手动复现:流式中发一条入队,立刻关闭窗口重开,检查 `wrc-send-queue`(uistate)里没有该条。

## E7 纯文本粘贴会顺带创建一个空对话与工作区

- 位置: frontend/src/App.vue:1804
- 类别: bug
- 严重度: P3;置信度: high
- 证据:
  ```ts
  const res = await go.main.App.PasteClipboardAttachments(ensureActiveConv());
  ```
  `ensureActiveConv()`(App.vue:1625-1634)在 `activeId` 为空时会 `setChat` 新建一个对话并 `ensureConvWorkspace(id)`(CreateWorkspace RPC)。而 `pasteClipboardFiles` 是 Composer 每次 Ctrl+V 都会先调用的(`Composer.vue:600-605` `handled = await props.onPasteFiles();`),与剪贴板里是否有文件无关。
- 触发条件: 启动后尚未创建对话(activeId=null,startMode=new 时首屏即如此)在输入框里 Ctrl+V 粘贴一段普通文字/URL。
- 影响: 侧栏凭空多出一个「新对话」,并在 `%AppData%\Felix\workspace\<新id>` 创建空工作区;历史栏/分组模式出现用户没建过的条目。每次粘贴还多一次宿主剪贴板 RPC(即便只是纯文本)。
- 建议: `pasteClipboardFiles` 改为「已有激活对话才读宿主剪贴板」(`const id = activeId.value; if (!id) return false;`),或在需要落盘附件时才创建对话;`pickAttachments` 之外的大段文本落盘(`attachPastedText`)也按同一口径延后创建。
- 验证方法: 读 App.vue:1625-1634/1800-1815、Composer.vue:588-615;手动复现:启动后不新建对话,复制任意文字到输入框 Ctrl+V,观察侧栏是否新增「新对话」。
