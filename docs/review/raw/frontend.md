# 代码审查报告 — 前端(Vue 3 + TypeScript)

> 审查范围:`frontend/src/App.vue`、`composables/`(16 个)、`components/`(45 个 .vue + icons.ts)、`utils/`、`streamModel.ts`、`types.ts`、`wails.d.ts`、`styles/`、`directives/`、`main.ts`、`package.json`、`vite.config.ts`、`tsconfig.json`
> 审查者:协同 agent(前端维度)
> 审查时间:2026-12-12

## 0. 范围与方法

**读完(全文)**

- `App.vue`(2501 行,分 6 段全部读完)、`streamModel.ts`、`types.ts`、`wails.d.ts`(200/759 行,其余按需)、`main.ts`、`env.d.ts`、`vite.config.ts`、`tsconfig.json`、`package.json`
- `composables/`:16 个全部(`useStreamPlayer` 分 4 段读完、`useChatStore`、`useConversations`、`useSendQueue`、`useImageThumbs`、`useAttachments`、`useBgTasks`、`usePlanTasks`、`useFormAutoSkip`、`useSearch`、`useSettings`、`useLocalStorage`、`useUiDialogs`、`useViewportPanel`、`useWorkspaceOpeners`、`useSettingsScan`)
- `utils/`:`markdown.ts`、`inline.ts`、`pendingInline.ts`、`sentences.ts`、`layoutMorph.ts`、`duration.ts`、`context.ts`、`diskMessages.ts`、`uiStore.ts`、`poller.ts`、`perfProbe.ts`、`notification.ts`
- `components/`(重点 22 个全文):`MessageItem`(836)、`MessageList`(610)、`ChatPane`、`Composer`、`Sidebar`、`SidebarConvItem`、`SettingsModal`(1767,读关键段)、`ContextPanel`、`CollabPanel`、`CompactProgress`、`CompactLog`、`ToolStep`、`StepCard`、`RoundBlock`、`FinalAnswer`、`ProcessStatus`、`StatusBar`、`MdBlocks`、`CodeBlock`、`SearchOverlay`、`SendQueue`、`ModelPicker`、`FormPanel`(读 1-120 + 定位段)、`TopBar`、`Toast`、`Portal`、`ChatNavRail`、`BgTasksPanel`
- `styles/theme.css`、`tailwind.css`、`directives/overlayDismiss.ts`

**未读完 / 有意跳过**

- `SettingsModal.vue` 的 1767 行里只读了状态/监听/保存/字体/扫描段(400 行左右),模板的逐字段表单未逐行读——它是对 `draft` 的机械绑定,风险集中在「保存调用频率」与「监听清理」两处,已覆盖
- `FormPanel.vue` 模板(1000+ 行)只读了状态机与 props 契约
- `PromptsPanel.vue`、`FontPicker.vue`、`HtmlPreview.vue`、`ImagePreview.vue`、`TextPreview.vue`、`ComposerHints.vue`、`GuideLine.vue`、`EditMessageModal.vue`、`Attachments.vue`、`ContextMenu.vue`、`ChatNavDrawer.vue`、`ActButton.vue`、`LogoMark.vue`、`StatsLine.vue`、`ThinkingStep.vue`:仅按关键字检索(`setInterval`/`addEventListener`/`rgba`/`rounded-[`/`v-dismiss`)与类型引用核对

**方法**

- 纯静态阅读 + 数据流追踪(`chat:stream` → `useStreamPlayer.feed` → `patchMsg` → `setChat` → computed 链 → 组件渲染)
- 前后端打通过读 `agent/loop.go`、`agent/types.go`、`stream.go`、`workspace.go` 核对事件时序、`json` tag 与前端字段一致性
- 约束对照:`AGENTS.md`(样式令牌/圆角四档/`v-dismiss`/弹层骨架/状态栏对齐/uistore 权威/工作区登记)
- 全库关键字检索:监听与定时器成对性、硬编码色值、一次性圆角、`absolute right-0`、`any`、静默 catch
- **未执行**:`npx vue-tsc --noEmit`(本次审查硬约束:禁 `npm install`/`npm run build`/`wails build`)、任何运行时验证。类型结论均为人工核对,不是编译期结论

## 1. 结论摘要

整体健康度**偏上**:流式播放器把「数据层(段模型)」与「播放层(分批揭示)」拆开、渲染合批到 rAF、虚拟滚动 + 实测高度、图片缩略图 LRU 带字节上限 + 切换对话释放、`poller` 合并定时器并在窗口隐藏时停表——这些都是踩过坑之后留下的正确结构,不要为了「更简洁」拿掉。

最要紧的三件事:

1. **引导(guidance)在「本轮最后一次模型请求进行中」投递时被静默丢弃**(P1)。Go 端在 `done` 之后才发 `guidance_lost`,而前端在 `done` 分支里同步 `unsub()` 并且在处理器开头用 `player.isFinished()` 早退,于是那段精心写的「退回排队」逻辑(含提示「已改为排队发送」)在真实时序下**永不执行**;用户看到气泡里出现引导痕迹、以为模型收到了,实际没有,也没进队列。
2. **流式每帧 patch 会重渲染整棵不在虚拟化范围内的组件树**(P2):`chat` 是单个 `shallowRef`,任何一条消息的 patch 都会让 `conversations` 等 computed 失效 → `App` 重渲染 → `App` 模板里十几个内联箭头 props 每次都换新身份 → `Sidebar`/`StatusBar`/`ChatPane`/`MessageList` 及其窗口内**每一条** `MessageItem` 全部跟着重渲染,60fps 下约每秒上千次组件渲染。`MessageList` 自己已经用「稳定 props」反补过同类问题,但没解决上游。
3. **「本轮结束」的收口挂在 rAF 上**(P2):队列 flush(`onIdle`)与消息定态(`streaming:false`)只在 `onPlayComplete` 里发生,而它靠 `requestAnimationFrame` 推进;窗口最小化/被遮挡时 Chromium 暂停 rAF → 回复其实早完成了,气泡仍显示「正在生成」、排队的消息一直不发,直到窗口回来。

另有一批**规范符合性**问题(P3,汇总成表):浮层阴影与语义色大面积硬编码 `rgba(...)`(同一语义重复 9 次、透明度分两档)、两处 `absolute right-0` 弹层定位(风险低但与统一口径不一致)。

## 2. 问题清单

### [P1] 引导在本轮最后一次请求进行中投递 → 静默丢失(界面显示已送达)

- **位置**:`frontend/src/App.vue:1151`、`frontend/src/App.vue:1070`、`frontend/src/App.vue:1271-1299`、`agent/loop.go:345-359`、`agent/loop.go:858-864`
- **分类**:数据一致性
- **现象**:引导的消费点在每轮请求前(`agent/loop.go:480` `takeGuidance`)。若用户在**最后一轮**模型请求已经在跑时投递引导,引擎没有下一次请求可消费它,于是把剩余的引导留到函数收尾的 defer 里发 `guidance_lost`(loop.go:351-358),而这个 defer 在 `done` 事件(loop.go:858)**之后**才执行。前端侧:`case 'done'` 第一句就是 `unsub?.()`,`case 'error'` 同理;即使监听器还在,处理器开头 `if (player.isFinished() || ev.requestId !== requestId) return;` 也会因为 `markDone` 已把 `finished=true` 而直接返回。→ `guidance_lost` 的处理器(1271-1299,含「撤掉气泡痕迹 + 取回原附件 + 退回排队 + toast」)在真实时序下不可达。
- **证据**:
  ```ts
  // App.vue:1069-1070
  const unsub = window.runtime?.EventsOn('chat:stream', (ev: WailsStreamEvent) => {
    if (player.isFinished() || ev.requestId !== requestId) return;
  // App.vue:1150-1151
  case 'done': {
    unsub?.();
  ```
  ```ts
  // App.vue:1271-1277  这段在真实时序下收不到
  case 'guidance_lost': {
    /* agent:引导投递后本轮恰好结束,没能进入模型上下文 → 撤掉刚插的气泡,
     * 退回排队(它会在本轮收尾时正常发出,那时再作为普通用户消息出现) */
    const gText = ev.content || '';
    const gConv = ev.convId || convId;
    if (!gText) break;
  ```
  ```go
  // agent/loop.go:345-359(在 return 之后执行)
  defer func() {
      ...
      left := e.guidance[req.RequestId]
      delete(e.guidance, req.RequestId)
      e.mu.Unlock()
      for _, g := range left {
          host.Emit(StreamEvent{Kind: "guidance_lost", ...})
      }
  }()
  // agent/loop.go:858  done 先发,然后 return → 上面的 defer 才跑
  host.Emit(StreamEvent{Kind: "done", ...})
  ```
- **为什么是问题**:触发路径很常见——「模型正在写最终答案,用户顺手补一句要求」。结果:①模型从未看到这条要求,答案与用户预期不符;②前端把引导渲染成气泡里的一条 `guide` 痕迹(用户以为送达),既没有 toast 也没有进队列,用户只能自己发现并重输;③`takeGuided` 里的附件备份表(`useSendQueue.ts:147-165`)永不回收,该条附件元数据常驻到对话结束。第 ③ 项是次要泄漏,①② 是「静默丢消息」。
- **置信度**:高(代码路径与时序都确定)。唯一不确定的是 Wails 事件是否严格有序投递,但即便乱序也无济于事——`unsub` 已摘掉监听器。
- **建议**:让「引导回退」不依赖已结束的那次订阅。最小改法:在 `case 'done'`(以及 `error`)里**不要立刻 `unsub`**,改成保留监听器、只把状态标记为「已完成」,把 `if (player.isFinished()) return;` 改成放行 `guidance_lost`(它幂等,靠 `guides` 里 `key` 定位);再在 `fastFinish`/`onPlayComplete` 里 `unsub`。或者更简单:让 `guidance_lost` 走**独立的常驻监听** topic(例如后端另发 `chat:guidance_lost`),与请求生命周期解耦。同一处建议补一条 e2e(现有 `scripts/e2e-collab-wait.mjs` 那套注入框架可直接用)。

### [P2] 流式每帧 patch 引发全树重渲染(内联箭头 props + 单一 `chat` shallowRef)

- **位置**:`frontend/src/composables/useStreamPlayer.ts:271-286`、`frontend/src/composables/useChatStore.ts:39`、`frontend/src/App.vue:2210-2219`、`2280-2299`、`2267`、`frontend/src/components/MessageList.vue:145-220`
- **分类**:性能
- **现象**:播放器每帧最多 patch 一次(`scheduleRender` → `opts.patch`),这是对的;但 `patchMsg` 走的是 `setChat` 换整个 `chat.value`(`useChatStore.ts:39` 是 `shallowRef<ChatState>`),凡是读过 `chat.value` 的 computed(`conversations`、`active`、`activeMessages`、`waitingConvIds`、模型、历史模式分组、状态栏各数字)全部失效并重算。`App` 模板里给子组件传的是**每帧新建的内联箭头函数**:`Sidebar` 拿到 `:on-settings="() => (settingsOpen = true)"`、`:on-toggle-sidebar`, `ChatPane` 拿到 `:on-stop`、`:on-guide-queued`、`:on-save-attachment`、`:on-reveal-attachment`、`:on-save-folder` 等。`ChatPane` 把这些 props 原样下传给 `MessageList`,于是**每个渲染窗口内的 `MessageItem` 的 props 每帧都变**(函数身份变了),整条链无一能走 `shouldUpdateComponent` 的短路。
- **证据**:
  ```ts
  // useStreamPlayer.ts:271-285
  const scheduleRender = () => {
    if (renderDirty) return;
    renderDirty = true;
    renderRaf = requestAnimationFrame(() => {
      ...
      opts.patch({ segments: smodel.segments, view: buildPlayViewLocal(), streaming: !playCompleted });
    });
  };
  ```
  ```vue
  <!-- App.vue:2295-2299  每帧都是新函数 -->
  :on-save-attachment="(path: string) => void saveAttachment(path)"
  :on-reveal-attachment="(path: string) => void revealAttachment(path)"
  :on-save-folder="(group: string, paths: string[]) => void saveBatchFolder(group, paths)"
  ```
  ```ts
  // MessageList.vue:145-147  每次 messages 失效都要 O(n) 重建高度表
  const itemH = computed(() =>
    props.messages.map((m) => (heights.get(m.id) ?? estimateH(m)) + gapPx.value)
  );
  ```
- **为什么是问题**:一次流式回复按 60fps、历史栏 100 个对话、渲染窗口 10 条消息估算 ≈ 每秒 60 ×(1 个 App + 1 个 Sidebar + 100 次 `SidebarConvItem` props 比对 + 1 个 ChatPane + 1 个 MessageList + 10 个 MessageItem 全量重渲染)≈ **每秒上千次组件渲染**,其中 `MessageItem` 每次渲染都会重新执行 `thinkViewOf(msg)` 之类「返回新数组」的模板调用、`replyElapsedMs`、类名拼接。`Sidebar` 的 `groups` computed(分组 + 按最后活动时间排序)也每帧重算。用户可感知的是:长对话/历史栏很多时,流式期间输入框打字发黏、切换对话掉帧、CPU 占用高;`perfMark('stream-patch')`(`useStreamPlayer.ts:279`)标注的就是这一帧,历史 perf 日志里最常命中的慢帧应落在此处。
- **置信度**:中(机制确定;绝对耗时未实测,建议用 `%AppData%\Felix\logs\perf-*.jsonl` 的 `ui.longtask`/`ui.lowfps` 与 `Ctrl+Alt+P` 快照确认量级)
- **建议**:①把「消息内容」与「对话列表元数据」分开存:列表 computeds 只依赖标题/时间/状态,消息正文放独立容器(如 `useChatStore` 暴露 `msgStore(cid)` 的 `shallowRef`,或让 `patchMsg` 只替换该对话对象里的 `messages` 引用而**保持对话对象身份不变**);②`App` 模板里所有内联箭头改成 `const` 稳定函数(与 `MessageList` 已有的做法一致),至少把传给 `ChatPane`→`MessageList`→`MessageItem` 的那一组改成稳定引用;③`MessageItem` 可对「整条消息」加 `v-memo`,只有 `msg` 引用变化才重渲染。

### [P2] 「本轮结束」的收口挂在 rAF 上:窗口最小化时排队消息不发、气泡停在 streaming

- **位置**:`frontend/src/composables/useStreamPlayer.ts:413-478`、`frontend/src/composables/useStreamPlayer.ts:297-344`、`frontend/src/App.vue:986-989`、`frontend/src/App.vue:988`
- **分类**:性能 / 状态一致性
- **现象**:`onPlayComplete` 是唯一的收尾入口:它负责 `patch({streaming:false, text, think, stats})`、`clearStopHandle()`、`onFinished`(耗时落定 + git 提交)与 `onIdle`(= `flushQueue(convId)`)。而 `onPlayComplete` 只从两处调用:①`ensurePlay()` 里「没有待播内容且 `finished`」的同步分支;②`playTick`(rAF 回调)里播完的分支。`done` 到达时通常还有几百毫秒的待播文本,于是走 ②;rAF 在文档 `hidden`(最小化 / 被遮挡 / 切到别的桌面)时被暂停,`onPlayComplete` 就一直不触发。
- **证据**:
  ```ts
  // useStreamPlayer.ts:467-477
  const ensurePlay = () => {
    if (playCompleted) return;
    if (hasPending()) {
      if (!playRaf) { ...; playRaf = requestAnimationFrame(playTick); }   // 靠 rAF 推进
    } else if (finished) {
      onPlayComplete();
    }
  };
  // useStreamPlayer.ts:341-343  收尾顺带发排队消息
  opts.onFinished(stats);
  opts.onIdle();
  ```
  ```ts
  // App.vue:998-1000  团队已经知道 rAF 会被暂停(标题生成因此特意不依赖播放完成)
  /* 在 done 事件里立即发起,不依赖气泡播放完成:窗口最小化/切后台时
   * requestAnimationFrame 会被暂停,播放回调迟迟不触发,标题就会一直停在截断。 */
  ```
- **为什么是问题**:用户最常见的用法之一就是「发出去、最小化去干别的」。这时回复其实已经从 Go 端完整到达(`done` 已处理、`streaming` 标记已清),但:①气泡仍显示逐字播放/「生成中」,回来才突然收尾;②用户在等待期间又发的消息进了排队(`sendQueue`),`flushQueue` 一直等不到 `onIdle`,窗口不回来就永不发出;③`streamStops` 里的停止句柄、播放器闭包、`eventLog`(整个请求的全部事件)一直不释放;④`onFinished` 里的耗时落定与自动 git 提交被推迟。
- **置信度**:中高(机制确定:rAF 依赖文档可见性;`document.hidden` 在 WebView2 最小化/被完全遮挡时预计为 true,建议按复核项 3 实测)
- **建议**:给收尾加一条**不依赖 rAF 的兜底**:`markDone` 里除了 `ensurePlay()`,再用 `setTimeout(...)` 排一个「CATCHUP_BUDGET_MS + 余量」的定时器,到点若仍未 `playCompleted` 就 `fastFinish()`(逻辑已存在);或把「队列 flush / 耗时落定 / git 提交」从 `onPlayComplete` 拆出来,直接在 `markDone` 里同步触发(动画只是观感,不该决定业务收口)。

### [P2] 编辑/删除消息会清掉 `compacted`,长对话下次发送把压缩掉的历史整段重发

- **位置**:`frontend/src/composables/useConversations.ts:189-191`、`frontend/src/App.vue:1397-1408`、`frontend/src/App.vue:1572-1576`
- **分类**:数据一致性
- **现象**:所有「消息集合变了」的写路径(`withMessagesChanged`,含删除单条、编辑文本、重新生成、重新回答、继续)都会把 `compacted` 置为 `undefined`,理由是「覆盖条数口径会错位」。而 `compacted.summary/count` 正是把「已被压缩掉的前 N 条」从前端全量历史里剔除的唯一凭据。
- **证据**:
  ```ts
  // useConversations.ts:189-191
  /** 消息集合变化后的会话更新:compacted 覆盖条数口径失效需清空 */
  ... return { ...c, messages, compacted: undefined };
  ```
  ```ts
  // App.vue:1400-1408  压缩掉的部分只靠 compactedCount 跳过
  conv.compacted && conv.compacted.count > 0
    ? { summary: conv.compacted.summary || '', count: Math.min(conv.compacted.count, history.length) }
    : ...
  ```
- **为什么是问题**:一个已经压缩过的长对话(例如 300k token 被压成 2k 摘要),用户删掉或编辑其中一条早期消息 → `compacted` 被清 → 下次发送 `compactedCount=0`,前端把**压缩前的全部历史**重新塞进请求。后果:轻则一次巨额 prompt 计费 + 后端重新压缩(几分钟),重则直接触发上游「输入超窗」报错,用户看到发送失败却不知为何。`count` 口径错位其实可以按「被删消息在 `count` 之内的条数」就地修正,不必整份丢弃。
- **置信度**:中(取决于对话是否真的压缩过;未压缩的对话行为完全正常)
- **建议**:删除/编辑时按操作位置重算 `count`(`删掉的那条下标 < count` → `count-1`;`>= count` → 不变),只在无法定位(如整体替换历史)时才清空;或至少在被清空时给一条 toast(「本对话的压缩摘要已失效,下次发送将重新计算」),让用户对「又一次长耗时压缩」有预期。

### [P2] 「历史保留条数」裁剪会话时既不提示、也不清理磁盘

- **位置**:`frontend/src/App.vue:668-678`、对照 `frontend/src/composables/useConversations.ts:107-116`(`doDeleteConv` 会调 `DeleteWorkspace`)
- **分类**:资源泄漏 / 数据一致性
- **现象**:`historyLimit > 0` 时,`setChat` 直接把超出部分从列表里切掉,没有 toast、没有确认;而被切掉的对话走的是「静默丢弃」路径,与手动删除不同——**不会**调用 `go.main.App.DeleteWorkspace(id)`,磁盘上的工作区目录与对话快照原样保留。
- **证据**:
  ```ts
  // App.vue:668-678
  watch([() => settings.value.historyLimit, () => conversations.value.length], () => {
    const limit = settings.value.historyLimit;
    if (!limit || limit <= 0) return;
    setChat((s) => {
      if (s.conversations.length <= limit) return s;
      const keep = s.conversations.slice(0, limit);
      return { conversations: keep, activeId: nextActive };
    });
  });
  ```
- **为什么是问题**:①用户切到「最近 50 条」后,第 51 条对话在下次启动/新增时无声消失,他会以为是数据丢了(文件其实还在硬盘,但界面上再也找不回,搜索也只搜内存里的);②`workspace\<id>`、对话快照、`compact\<id>`、`toolcache\<id>`、`attachments\<id>` 全部变成孤儿目录,只增不减——长期使用下 `%AppData%\Felix` 会持续膨胀(而手动删除是有清理的,两条路径口径不一致)。
- **置信度**:高(逻辑直读)
- **建议**:裁剪时对每个被丢弃的 id 调一次 `DeleteWorkspace`(与 `doDeleteConv` 同一口径),并用 toast 告知「已按设置清理 N 个最旧对话」;若要保留可恢复性,则改为「归档」而不是静默删除。

### [P2] 设置项每次变更就整份落盘;文本输入类字段逐键触发 IPC + DPAPI 加密

- **位置**:`frontend/src/components/SettingsModal.vue:257-262`、`1040-1041`、`1057-1058`、`630-636`、`880`、`frontend/src/composables/useSettings.ts:158-171`、`frontend/src/App.vue:2355`
- **分类**:性能
- **现象**:`set(k, v)` 直接 `props.onSave(next)` → `persistSettings` → `await SaveConfig(整份 Settings)`;而 API 地址、API 密钥、界面语言、内置搜索密钥这几个**文本输入框**都绑在 `@input` 上,每敲一个字符就触发一次完整序列化 + IPC + Go 端落盘(密钥还要 DPAPI 加解密)。
- **证据**:
  ```ts
  // SettingsModal.vue:257-262
  /** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
    const next = { ...draft.value, [k]: v };
    draft.value = next;
    props.onSave(next);
  };
  ```
  ```ts
  // useSettings.ts:158-171  没有任何去抖
  const persistSettings = async (data: Settings): Promise<void> => {
    const normalized = normalizeSettings(data);
    settings.value = normalized;
    writeThemeMirror(normalized.theme);
    await go.main.App.SaveConfig(normalized);
  };
  ```
  ```vue
  <!-- SettingsModal.vue:1040-1041 / 1057-1058 逐键落盘(密钥还带 DPAPI 加解密) -->
  :value="draft.apiServer"
  @input="set('apiServer', ($event.target as HTMLInputElement).value)"
  :value="draft.apiKey"
  @input="set('apiKey', ($event.target as HTMLInputElement).value)"
  ```
- **为什么是问题**:输入一个 40 字符的 URL ≈ 40 次 IPC + 40 次整份 settings.json 写盘 + 40 次 DPAPI 加解密;WebView2 与 Go 之间的往返在输入法连打时会明显掉字/发黏(输入框受控,值要等一轮 `set` → `draft` → 回流)。同时 `SaveConfig` 的并发调用之间没有排序,先发的慢写可能后落地(理论上会写回旧值;概率低但存在)。
- **置信度**:高(绑定与调用链都已逐行确认)
- **建议**:文本类字段只更新 `draft`(本地),用 300~500ms 去抖后再 `onSave`;开关/下拉保持即时落盘。`persistSettings` 内部加一个「串行队列 + 最后一版胜出」的合并(避免并发 `SaveConfig` 乱序)。

### [P2] 循环检测用 `window.confirm` 阻塞主线程;该分支还有未加守卫的 `go.main`

- **位置**:`frontend/src/App.vue:1251-1265`
- **分类**:错误处理 / 一致性
- **现象**:`loop_detected` 走原生 `window.confirm`,且随后的 `go.main.App.AnswerLoop(...)` 没有 `?.` 守卫(与同文件其余位置 `window.go?.main?.App?.` 的写法不一致)。
- **证据**:
  ```ts
  // App.vue:1259-1264
  const cont = window.confirm(
    '检测到工具调用可能陷入循环(相同的工具反复调用)。\n\n确定(继续) — 继续执行\n取消(结束) — 结束本次对话'
  );
  go.main.App.AnswerLoop(ev.requestId, cont);
  ```
- **为什么是问题**:①`window.confirm` 是**同步阻塞**的,它卡住整个渲染进程:那一刻正在跑的流式播放、`setInterval`(耗时/token 速率)、`poller`、`perfProbe` 全部停摆,用户在对话框上犹豫十秒,回来界面时间戳就跳了十秒,WebView2 在阻塞期间也不重绘;②与全项目自定义弹层(骨架复用、`v-dismiss`)完全不是一个观感,frameless 窗口里弹系统对话框也突兀;③绑定缺失/改名(如 `AnswerLoop` 被重命名)时这一行会抛 `TypeError`,而 `break` 在它后面,后面的事件分派逻辑被跳过。
- **置信度**:高
- **建议**:改成 `useUiDialogs` 里的自定义确认弹层(与「仍要删除」「确认运行 exe」同一套),并把 `AnswerLoop` 调用改成 `window.go?.main?.App?.AnswerLoop?.(...)`;若后端允许长等待,先回一个「正在等待你的选择…」占位也可以。

### [P3] 规范符合性汇总(逐条给行号)

| # | 位置 | 问题 | 违反条款 | 建议 |
| --- | --- | --- | --- | --- |
| 1 | `BgTasksPanel.vue:61`、`ChatPane.vue:268`、`CollabPanel.vue:313`、`CompactProgress.vue:84`、`ModelPicker.vue:386`、`PlanPanel.vue:45`、`SearchOverlay.vue:41`、`ContextMenu.vue:111`、`Toast.vue:35` | 同一语义(浮层阴影)在 9 处写成 `shadow-[0_8px_28px_rgba(0,0,0,X)]`,透明度分成 0.35 / 0.4 两档 | 「颜色只在新样式需要时先进 `theme.css` 定义变量,不在组件里硬编码色值」 | 在 `theme.css` 定义 `--pop-shadow` / `--pop-shadow-sm`,组件统一用配置类;顺手把两档收敛成一档 |
| 2 | `BgTasksPanel.vue:81`、`CollabPanel.vue:340`、`PlanPanel.vue:68`、`SidebarConvItem.vue:485/523`、`ActButton.vue:21`、`TopBar.vue:66` | 危险色块写死 `rgba(255,0,0,0.08)` / `rgba(255,0,0,0.12)` / hover 态 `rgba(255,0,0,0.8)` | 同上(且不随主题变化) | 加 `--danger-soft` / `--danger-hover` 令牌 |
| 3 | `BgTasksPanel.vue:94`、`PlanPanel.vue:55`、`SearchOverlay.vue:89`、`ChatNavDrawer.vue:60` | 成功/状态色块写死 `rgba(30,142,90,0.15)`、`rgba(0,122,204,0.15)` | 同上 | 加 `--success-soft`/`--status-soft` 令牌 |
| 4 | `App.vue:2435`、`App.vue:2460`、`TextPreview.vue:146`、`tailwind.css:1752` | 同一背景色四处写成 `var(--bg-soft, rgba(128,128,128,0.06))` 的内联兜底,而 `theme.css:45/126` 的定义值是 `0.07` —— 兜底值一旦生效就和主题不一致 | 「颜色先定义变量再用,不在组件里硬编码色值」 | 组件里只写 `var(--bg-soft)`;确实需要的话把兜底收敛到 `theme.css` 一处 |
| 5 | `ChatPane.vue:268` | 工作区打开方式下拉用 `absolute right-0 top-full`(相对触发按钮定位),纵向无钳制 | 「弹出面板一律走 `useViewportPanel`,不要写 `absolute right-0`」 | 横向:该按钮本来就在 pane 最右端,**当前不会溢出**;纵向 `top-full` 在窗口极矮时无钳制。属口径不一致(风险低),建议统一走 `useViewportPanel` |
| 6 | `ModelPicker.vue:355` | 模型面板 `absolute right-0 bottom-full`(它自己的档位浮层做了完整视口钳制,主面板没有) | 同上 | 横向同上不会溢出(按钮在输入区右端);建议至少对 `panelRef` 做一次与档位浮层同口径的钳制,保持一致 |
| 7 | `FormPanel.vue:578/1069`、`ToolAskBar.vue:142`、`FontPicker.vue:256`、`SidebarConvItem.vue:498` | 组件内 `<style>` 里写死 `box-shadow rgba(...)` 与 `color:#fff` | 硬编码色值 | 移到 `theme.css`(或改成 `--shadow-*`/`var(--modal-fg)`) |
| 8 | `PromptsPanel.vue:372/464`、`TopBar.vue:96` | `var(--accent, #4c9aff)` 的内联兜底(定义值见 `theme.css:23/103`),以及 `#74d4ff` 直接写进渐变 | 硬编码色值 | 去掉兜底、只写 `var(--accent)`;`#74d4ff` 提成 `theme.css` 里的变量(它不随主题变,说明这条渐变是固定色) |
| 9 | `HtmlPreview.vue:83`、`MessageList.vue:602` | `bg-white` + `text-white`;`HtmlPreview` 的浮层阴影用 0.45(全库最重) | 硬编码色值 | `MessageList` 的回到底部按钮建议用 `var(--status-fg)`;`HtmlPreview` 固定白底若是有意(内联 HTML 按白底渲染)请加注说明 |
| 10 | `App.vue:338` | 注释与 `const` 挤在同一行:`*/const waitingConvIds = computed(...)` | 可读性 | 换行 |
| 11 | `SettingsModal.vue:219-225` | `window.go?.main?.App?.ListSystemFonts?.()` 后接 `.then(...)`:`?.()` 短路成 `undefined` 时 `.then` 直接抛 `TypeError` | 错误处理 | 补 `?.then`(与 `App.vue:549` 的写法一致) |

> 说明:`border-radius: 999px` / `50%`(如 `ContextPanel.vue:1005`、`FormPanel.vue:657`、`ToolAskBar.vue:161`)属于「圆形 / ≤2px 细线端头」的允许用法,未计入问题;`.sb-num` 的 `top:2px` 与 `.sb-num-msg` 是 `AGENTS.md` 明确规定的状态栏对齐口径,**不是**违规,请不要"修正"。`absolute right-0.5`(`tailwind.css:1999`)是对图标内部做绝对定位,不属于弹层定位,同样不计。

### [P3] `MODEL_CONTEXT_TABLE` 在两门语言里各维护一份,无任何交叉校验

- **位置**:`frontend/src/utils/context.ts:20-52`、`agent/context.go:109-137`
- **分类**:可维护性
- **现象**:模型名关键词 → 上下文窗口的映射表在前端(TypeScript)与 Go 端各有一份,靠注释约定「与 Go 端一致」,前端没有任何测试比对。
- **证据**:
  ```ts
  // utils/context.ts:20-24
  export const MODEL_CONTEXT_TABLE: Record<string, number> = {
    'deepseek-flash': 1_048_576,
    'deepseek-v4': 1_048_576,
  ```
  ```go
  // agent/context.go:109-110
  {"deepseek-flash", 1_048_576},
  {"deepseek-v4", 1_048_576},
  ```
- **为什么是问题**:两边现在**完全一致**(我逐键核对过 20 个键),但这是巧合的稳定而非结构的稳定:Go 端新增模型(或修正某个窗口)时忘了改 TS,不会编译失败、不会测试变红。后果是状态栏的「上下文占用 %」「压缩阈值刻度」与引擎的真实压缩判定用两个分母——用户会看到「才用了 30% 就被压缩了」这种无法解释的现象。
- **置信度**:高(重演概率取决于流程纪律)
- **建议**:把这张表从前端搬走,由宿主暴露 `ModelContextTable()`(或复用已有的 `ThinkingCaps` 那类接口),前端只在启动时取一次;退一步的做法是在 Go 侧生成一份 JSON 供前端 import,或加一个只读接口 + 前端启动断言。

### [P3] `App.vue` 2501 行仍是单文件「什么都干」;部分职责可以下沉

- **位置**:`frontend/src/App.vue`(2501 行)
- **分类**:可维护性
- **现象**:请求生命周期(`sendPrompt` 的 470 行,含事件分派 1076-1334、播放器装配、续写、压缩、标题生成、git 提交)集中在 `App.vue` 里;`composables/` 已经承担了不少职责,但「`chat:stream` 巨型 switch」仍在组件内,与 `App.vue` 里另外 30 多个 handler 共享同一个作用域。
- **为什么是问题**:这个 switch 是前端最容易出错的地方(本次 P1、P2 全部落在它的时序假设上),每加一个事件都要在 800 行上下文里改;`requestId`/`convId`/`aiMsgId`/`player`/`unsub` 五个闭包变量相互引用,任何一处提前 `unsub` 都会重演 P1 的静默丢事件,而没有任何类型或结构去约束。
- **置信度**:高(纯结构判断)
- **建议**:把该 switch 整体提到 `composables/useChatStreamEvents.ts`(输入 `player`、`convId`、`aiMsgId` 与一组回调),并显式导出一个 `dispose()`;`unsub` 的调用点收敛到一处(如「收到终态事件后再由播放器收尾时统一摘除"),取代当前 3 处分散的 `unsub?.()`。

### [P3] 类型安全:少量 `as unknown` / `any` 与「后端改名即静默 undefined」

- **位置**:`frontend/src/composables/useChatStore.ts:205`、`frontend/src/env.d.ts:6`、`frontend/src/App.vue:121`、`frontend/src/components/StatusBar.vue:27`、`frontend/src/types.ts`(8 处 `any`)
- **分类**:类型安全
- **现象**:`SaveConversation(c.id, ..., messagesForDisk(...) as unknown)` 绕过了生成的绑定类型;`env.d.ts` 里 `DefineComponent<..., any>` 让所有 `.vue` 的 props 在非 `vue-tsc` 场景下无约束;`App.vue:121` / `StatusBar.vue:27` 把「本轮预算口径」整份声明成 `ref<any>`(字段 `limit/fixed/budget/trigger/est` 的下标访问因此没有任何校验)。而 `wails.d.ts` 是一份**手工维护**的 Go 结构体镜像,字段改名不会有编译期反馈。
- **为什么是问题**:后端 `agent/types.go` 的 `json` tag 一旦改名(如 `ctxTrigger`),前端 `open/pct` 会静默变 `undefined` → 阈值刻度消失或归零,测试不一定能发现。我逐字段核对了 `ctxLimit/ctxFixed/ctxBudget/ctxTrigger/ctxEst/ctxPressure`、`firstMs/totalMs`、`segId`、`silent`、`compactLog`、`coveredCount`——**当前全部一致**,属于「结构上会腐」而非「现在就错」。
- **置信度**:高
- **建议**:`App.vue:121` / `StatusBar.vue:27` 的 `any` 换成具体接口(字段就是 `agent/types.go` 的五个 key);`SaveConversation` 的 `as unknown` 换成生成的 `WailsChatMessage[]` 类型;有条件时给 `wails.d.ts` 加一层「从 Go 结构体生成」的脚本(哪怕只是手工跑一次的校验)。

### [P3] 静默 `catch` 数量偏多(64 处),其中少数会吞掉用户可感知的失败

- **位置**:全库 64 处(24 个文件),典型:`App.vue:1064`(scaleWarn toast 的 catch)、`App.vue:1744`(`ReuseWorkspace`)、`composables/useChatStore.ts:210`(`SaveConversation` 失败)、`composables/useConversations.ts:114`(`DeleteWorkspace`)、`composables/useWorkspaceOpeners.ts:31`
- **分类**:错误处理
- **现象**:绝大多数是有意的「不打扰用户」(轮询/缩略图/可选能力),但 `SaveConversation` 与 `DeleteWorkspace` 的失败也是**完全静默**的:前者靠 `lastSavedRef` 不记录来「下次重试」,后者失败就直接什么都没发生(用户以为对话已删,重启后目录还在)。
- **为什么是问题**:落盘失败(磁盘满、权限、路径被占用)是用户最需要知道的错误之一,静默意味着「这次对话的内容可能在关窗后消失」而用户毫无察觉。
- **置信度**:中(需要磁盘异常才能触发,但后果严重)
- **建议**:给这两处各加一次节流 toast(`'保存对话失败,将在下次变更时重试'` / `'删除工作区失败'`),其余静默 catch 保持不动(它们确实该静默)。

## 3. 值得肯定的设计

1. **数据层与播放层分离**(`streamModel.ts` + `useStreamPlayer.ts`):段模型(`think/text/tool` 有序段 + `segId`)与播放游标(`playCursor`)彻底解耦,`键=segId` 的增量模型让「乱序到达 → 按 seq 全量重放」成为可能;`shiftRound` 给续写的段加命名空间,避免了「继续」把整轮输出塞进最后一个思考段这类经典 bug。
2. **渲染合批 + 增量 Markdown**:`scheduleRender` 保证一帧最多 patch 一次;`markdownToBlocksIncremental` 只重解析最后一块(`FinalAnswer.vue:21-24` 的 `mdCache` 是**组件实例级**而不是模块级,多消息并存时不会互相刷掉缓存),`hidePendingMarks` 专门处理「逐字符揭示时露出未闭合 `**`」——这类细节说明渲染路径被真实调过。
3. **虚拟滚动的高度模型**:实测高度(`heights`)+ 按正文量估算(`estimateH`)+ 尾部锚定(`tailAnchored`)解决「打开长对话时底部在哪算不准」;`activeIndex` 用二分而不是线性扫描,并在注释里写明「不能再减 padTop」——这种"把踩过的坑写进注释"的做法,是这份代码里最值钱的部分。
4. **图片缩略图的 LRU 双上限 + 按对话释放**(`useImageThumbs.ts`):条数 64 + 总字符 8MB 双限,命中即刷新 LRU 序,`App.vue:345-354` 在切对话时 `pruneImageThumbs(keep)` —— 内存不随「看过多少带图消息」单调增长。
5. **共享轮询器 + 可见性联动**(`utils/poller.ts`):同间隔订阅合并成一条 timer、最后一个订阅者退订即停表、`visibilitychange` 时停表/补拉 —— 后台任务与任务面板共用一个 tick,窗口隐藏时不烧 CPU。
6. **`utils/layoutMorph.ts`**:`growHeight`/`shrinkHeight` 量亚像素高度(不用 `scrollHeight` 的整数近似)、`absorbGap` 吃掉多余的 flex gap、`reduceMotion` 尊重系统偏好——把「展开/收起抖一下」这一类顽疾从根源上处理掉了。

## 4. 复核请求(给二次校验者)

| # | 结论 | 需要复核什么 | 最快验证方法 |
| --- | --- | --- | --- |
| 1 | P1 引导静默丢失 | Go 端 `guidance_lost` 是否确实总在 `done` 之后发出;Wails `EventsEmit` 到 JS 的投递与 `unsub()` 的先后 | 在 `agent/loop.go` 的 defer 里临时加日志,前端在 `case 'done'` 与 `guidance_lost` 各打一条 `console.log`,跑「模型输出中途投递引导」并观察两条日志的顺序与完整性 |
| 2 | P2 全树重渲染 | 量化:60fps 期间 `MessageItem` 的 `onUpdated` 计数 | 在 `MessageItem.vue` 加 `onUpdated(() => { window.__u = (window.__u||0)+1 })`,流式一轮后读 `window.__u`;同时看 `perf-*.jsonl` 的 `ui.longtask` |
| 3 | P2 队列在最小化时停滞 | `document.hidden` 在 WebView2 最小化时是否为 true、rAF 是否暂停 | 最小化窗口后用 `setTimeout` 观察 `onIdle` 是否被调用(临时日志);或对比 `done` 时刻与窗口恢复后 `flushQueue` 的时刻 |
| 4 | P2 `compacted` 被清空的影响 | 压缩过的对话编辑一条早期消息后,`StartStream` 载荷里 `compactedCount` 是否真为 0 | 在 `App.vue:1376` 的 `StartStream` 前打印 `buildStreamPayload` 的 `compactedSummary/compactedCount` |
| 5 | P2 历史裁剪不清理磁盘 | `historyLimit` 裁剪后 `%AppData%\Felix\workspace\` 是否留下孤儿目录 | 把 `historyLimit` 设成 3、建 5 个对话、重启,再列 `workspace\` 与 `workspace\index.json` |
| 6 | P2 设置逐键落盘 | 全部窗口都这样,无例外 | 在 `persistSettings` 打印调用次数,在「API 地址」框里输入 10 个字符,看计数是否为 10(`apiServer`/`apiKey` 已确认绑在 `@input` 上) |
| 7 | P3 浮层阴影/语义色清单 | 是否有意为之(某些色块可能刻意不随主题) | 逐条看上面表格 1-4 行的 6 个文件,确认是否有「不随主题」的设计意图 |
| 8 | P3 `App.vue` 事件 switch 拆分 | 是否有 e2e 依赖当前闭包结构 | `scripts/e2e-*.mjs` 里对这些行为的断言是否走 UI 而不走内部符号(看起来是),拆分前跑一遍全部 e2e |

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 1 |
| P2 | 6 |
| P3 | 5 个独立小节 + 规范汇总表 11 行 |

> 备注:本次审查全程只读,除本报告外未新建/修改任何文件;未执行 `npm install` / `npm run build` / `vue-tsc` / `wails build`。
