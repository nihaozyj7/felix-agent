# 代码审查复核报告 — 前端(Vue 3 + TypeScript)

> 复核对象:`docs/review/raw/frontend.md`(审查者:协同 agent(前端维度))
> 复核者:独立复核员(不参与原报告撰写)
> 复核时间:2026-12-12
> 复核方式:**只读**。逐条回源码验证(不采信报告引用的片段,每条结论都重新读了一遍实现)。未跑 `npm install` / `npm run build` / `vue-tsc` / `wails build`,未启动 dev server;唯一用到的「既有产物证据」是仓库里的 Go 测试源码(读断言,不执行)。

## 0. 复核范围与方法

- 完整读:`frontend/src/App.vue`(330-700、960-1460、1500-1900、2200-2400)、`composables/useStreamPlayer.ts`(全文)、`useSendQueue.ts`(全文)、`useChatStore.ts`(全文)、`useConversations.ts`(90-336)、`useSettings.ts`(130-174)、`useSearch.ts`(全文)、`components/MessageList.vue`(全文)、`components/SendQueue.vue`(全文)、`components/SearchOverlay.vue`(全文)、`components/Portal.vue`、`components/MessageItem.vue`(1-140 + 模板关键段)、`components/Sidebar.vue`(1-120)、`utils/context.ts`(1-60)
- 片段读:`SettingsModal.vue`(200-280)、`ChatPane.vue`(props 与转发)、`ModelPicker.vue`(350-360)、`Toast.vue`(35)
- 后端对照(为判定 P1 时序必须读):`agent/loop.go`(300-380、440-560、780-905)、`agent/guidance.go`(全文)、`agent/context.go`(85-145)、`agent/context_window_test.go`(全文)、`stream.go`(12-50)、`workspace.go`(240-320)
- 键集检索:`EventsOn|visibilitychange|document.hidden|isComposing|guidance_lost|takeGuidance|withMessagesChanged|compactedCount|bg-soft|shadow-[0_8px_28px|absolute right-0|@input=|clearQueue|flushQueue|streamStops`
- 判定口径:确认 / 夸大 / 误判 / 无法验证。行号一律写我自己读到的位置;与报告不一致的在第 2 节指出。
- 抽样:6 条 P2 全部复核;P3 的 5 个独立小节抽 3 个(`MODEL_CONTEXT_TABLE`、`App.vue` 体量、类型安全)+ 规范汇总表抽 6 行(#1、#4、#5、#6、#10、#11);反查新增 4 条。

## 1. 复核结论表

| 编号 | 标题(摘要) | 判定 | 我的证据行号(亲自读到) | 严重度建议 |
| --- | --- | --- | --- | --- |
| P1 | 引导在「本轮最后一次请求进行中」投递被静默丢失 | **夸大**:机制残留成立,但报告的触发路径**不会**丢(那条路径被后端 `hasGuidance` 处理掉了);真正的丢失窗口是 µs 级竞态 | `agent/loop.go:816-830`(尤其 821 的 `hasGuidance` → `continue`)、`345-359`、`858-864`;`agent/guidance.go:22-30`;`stream.go:19-33`;`App.vue:1069-1070`、`1150-1151`、`1172-1173`、`1271-1300` | **P1 → P3**。改写为「引导回退兜底是死代码,与后端语义不匹配」,并给出「后端把 done 与引导排空收进同一把锁」的根治修法 |
| P2-1 | 流式每帧 patch 引发全树重渲染 | **确认**(机制);量级未实测;**两处成员写错**(StatusBar 不参与、TopBar 参与) | `App.vue:2210-2211`、`2233-2240`、`2267`、`2280-2299`(内联箭头)、`2258`(messages 每帧换身份)、`2323-2346`(StatusBar 无内联箭头);`useChatStore.ts:39`、`194-203`;`MessageList.vue:145-147`、`121-135`、`149-164`、`202-221`;`MessageItem.vue:637-644`、`709-744`;`Sidebar.vue:46-50`、`87-113` | **保留 P2**,但必须改写成员清单与「修哪个」:先修 `MessageList.itemH` 的每帧 O(全历史) 重算 + 稳定走 `MessageList` 的那组函数 props |
| P2-2 | 「本轮结束」收口挂在 rAF 上:最小化时队列不发、气泡停在 streaming | **确认**(且项目自己已把这条平台行为写进注释) | `useStreamPlayer.ts:467-477`、`413-478`、`297-344`、`163`、`482-500`;`App.vue:986-988`、`998-1000`、`1150-1165`;`useSendQueue.ts:70-76`、`118-127` | **保留 P2,且这是最该先修的一条**(见第 4 节) |
| P2-3 | 编辑/删除消息清掉 `compacted`,下次发送整段重发 | **部分夸大**:①编辑文本**不**会清(走 `patchMsg`);②「重则上游超窗报错」基本不会发生(后端每轮先压缩) | `useConversations.ts:189-192`;`App.vue:1806-1813`(editMsgText→patchMsg)、`1833-1840`、`1635-1640`、`1660-1665`、`1797-1802`、`1571-1576`;`agent/loop.go:544-560` | **P2 → P3**。保留「count 可以就地修正而不是整份清空」的建议 |
| P2-4 | `historyLimit` 裁剪会话既不提示也不清磁盘 | **确认**(孤儿目录比报告列的还多一类:conversations 快照与 git 元数据目录) | `App.vue:668-678`;`useConversations.ts:106-116`;`workspace.go:286-310`(清理清单) | **保留 P2**(定性改成「半实现的清理功能」,不是「静默数据丢失」) |
| P2-5 | 设置项每次变更整份落盘,文本/滑块逐键触发 IPC + DPAPI | **确认**(滑块比文本更密);「受控输入框会掉字」这条不成立 | `SettingsModal.vue:257-262`、`880`、`991`、`1041`、`1058`、`1286`;`App.vue:2355`;`useSettings.ts:158-171` | 保留 P2 |
| P2-6 | 循环检测用 `window.confirm` 阻塞主线程;该分支 `go.main` 无守卫 | **确认事实,建议降级**:阻塞场景本就在「等用户选择」;真正该修的是无守卫 | `App.vue:1251-1265`;`agent.go:227` | **P2 → P3** |
| P3-1 | `MODEL_CONTEXT_TABLE` 两门语言各一份、无交叉校验 | **误判**:已有测试直接读前端源码逐条比对,「改表漏同步」会红 | `agent/context_window_test.go:56-113`;`agent/context.go:97-100`;`utils/context.ts:17-48` | **建议整条删除**(最多保留「表本身仍是双份」的记录性说明) |
| P3-2 | `App.vue` 2501 行单文件 | **确认**(行数无误;`chat:stream` switch 确实是 P1/P2 的时序风险集中地) | `App.vue:1076-1334`;文件总行数 2501 | 保留 P3 |
| P3-3 | 类型安全:`as unknown` / `any`、「后端改名即静默 undefined」 | **确认**(抽查行号准确) | `useChatStore.ts:205`(`as unknown`)、`useChatStore.ts:39`;`env.d.ts` | 保留 P3 |
| P3-4 | 规范汇总表 11 行 | **基本确认**,第 1 行的清单有两处错(见 2.4);抽查 #1/#4/#5/#6/#10/#11 全部属实 | 见 2.4 | 保留 P3(修表即可) |
| P3-5 | 静默 `catch` 64 处 | **无法验证**(未抽样;我按另一口径数到 84 处/27 文件,口径不可比) | — | 维持报告自评 |

> 结论:1 条 P1 **不成立为 P1**(降 P3),6 条 P2 中 3 条保留(P2-1/P2-2/P2-4)、1 条保留但需改写(P2-5)、2 条降 P3(P2-3/P2-6),1 条 P3 误判应删,另补 4 条新问题。

## 2. 逐条详情

### 2.1 P1 判为「夸大」:丢失窗口只有亚毫秒级,报告的触发路径被后端接住了

先把两条时序都摆出来(全部是我自己读到的行号)。

**后端:引导在哪里被消费**

- `agent/guidance.go:22-30` `InjectGuidance`:只要 `e.convStream[convId]` 还存在,就把文本 append 进 `e.guidance[rid]` 并返回 `true`。
- `agent/loop.go:480-485` 每轮**开头** `takeGuidance(req.RequestId)` 取走全部待注入引导,写成 `user` 消息并 `host.Emit(Kind: "guidance")`。
- `agent/loop.go:816-830` 是 P1 的关键:**模型返回「无工具调用」时,先判 `e.hasGuidance(req.RequestId)`;有引导就 `continue` 再跑一轮**(注释写明「本轮答复只是中间产物」)。这一步发生在 `Emit(done)` **之前**,也发生在 `finish_reason=length` 的错误分支(`839-847`)之前。
- `agent/loop.go:345-359` 的 defer 才是 `guidance_lost` 的唯一来源:把收尾时**仍然剩下**的引导发回前端。defer 在函数 `return` 之后执行,而 `done` 在 `858-863` 发出、`864` `return`。

于是「引导被丢失」需要的完整时序是:

```
T0  模型调用返回(无 tool_calls)          loop.go:816
T1  hasGuidance() == false                loop.go:821   ← 判定发生
T2  ...(Join content / 判 length / Emit(done))...       849-863
T3  return → defer 拿 e.mu                loop.go:346   ← 排空并 Emit(guidance_lost)
        ↑ 只有在这个区间里 InjectGuidance 才可能落空
```



T1→T3 之间只做了一次 `strings.Join` 拼正文、几次字符串比较、一次 `Emit(done)`(Wails `EventsEmit` 的 JSON 序列化,`stream.go:21-33`;`done.Content` 是整篇回复,体量大的时候这条序列化本身就要几百微秒)。整体量级是**几十微秒到约一毫秒**——而 T1 之前的**整段模型生成时间(秒级到分钟级)**是被 `hasGuidance` 接住的。

也就是说:**报告写的触发动作(「模型正在写最终答案,用户顺手补一句要求」)恰好是被正确处理的路径**;这条引导会换来一个额外轮次,模型确实读到了。真正会丢的是「引导的 IPC 恰好落在 T1..T3 这个亚毫秒窗口里」,按 30s 的回复时长均匀分布估算,单次概率 ~10⁻⁴ 量级——用户实际撞不上。

**前端:两个独立的丢弃点(确实都存在)**

- `App.vue:1150-1151`:`case 'done'` 第一句 `unsub?.()`;`case 'error'` 同理(`1172-1173`)。
- 即便没取消订阅,`App.vue:1070` 的 `if (player.isFinished() || ev.requestId !== requestId) return;` 也会拦掉:`useStreamPlayer.ts` 的 `markDone` 先把 `finished = true`(在 `case 'done'` 里由 `player.markDone(ev)` 同步调用),后续事件一律早退。
- `App.vue:1271-1300`(`guidance_lost` 的「撤气泡痕迹 + `takeGuided` 取回附件 + `enqueueSend` 退回排队 + toast」)因此**只在上面那个 µs 窗口内**才可能执行。

**结论**

- **不是「必然」,是「纳米级竞态」**;报告「代码路径与时序都确定」的判断方向错了:确定的是「前端兜底几乎不可达」,不确定/没验的是「引导什么时候会真的丢」。后者才是严重度的分母。
- 真实用户撞上的方式:`onGuide`(`App.vue:1507-1522`)`await InjectGuidance` 成功返回 `true` → 前端在气泡里落一条 guide 痕迹(`1543-1551`)→ 后端在 T1..T3 之间把请求收尾 → 痕迹留着但模型没看到。**这是「界面承诺送达但没送到」,是真缺陷,只是概率可忽略。**
- 报告「附件备份表永不回收」这条:`takeGuided` 只在 `guidance_lost` 里调、`dropGuided` 在 `guidance` 事件里调(`App.vue:1266-1269`)。正常路径有 `guidance` 事件回收,丢失路径不回收,且 `clearQueue`(`useSendQueue.ts:171`)只清队列、不清 `guidedItems` → 删除对话也不回收(见新增 N4)。这一条成立,但量级是「几条路径字符串」。
- **更好的修法是后端收口(报告没提)**:把 `Emit(done)` 与「排空剩余引导」放进同一把 `e.mu`(`loop.go:346` 那把锁)里,`InjectGuidance` 就不可能插进 T1..T3;这样 `guidance_lost` 从「极少发生」变成「不可能发生」,前端的兜底与 `guidedItems` 备份表可以**整体删掉**。其次是报告给的「done 后不 unsub」,但要注意还得同时放过 `1070` 的早退判据,否则改了 unsub 也没用。

### 2.2 P2-1 判「确认」,但成员清单与「修哪个」都要改

**确认的部分(机制链完整)**

1. `patchMsg` → `setChat` 换掉整个 `chat.value`(`useChatStore.ts:39` `shallowRef<ChatState>`、`194-203`)。于是 `conversations`(以及 `active`/`activeMessages`/`waitingConvIds`/状态栏各数字)全部失效,`App` 每帧重渲染。
2. `App` 模板给子组件的 props 里有一大把**每帧新建的内联箭头**:`2210-2211`(TopBar)、`2233`/`2239`/`2240`(Sidebar)、`2267`、`2280-2299`(ChatPane,含 `on-save-attachment`/`on-reveal-attachment`/`on-save-folder` 等)。`ChatPane` 原样下传给 `MessageList`,`MessageList` 再原样传给每个 `MessageItem`(`MessageList.vue` 模板 `:on-save-attachment="onSaveAttachment"` 等 15 个)。
3. Vue 的 `shouldUpdateComponent` 只在「所有 props 全等 + 无 slot/动态子节点」时跳过子组件。函数 props 每帧换身份 ⇒ **窗口内每一条 `MessageItem` 都跟着重渲染**,即使它的 `msg` 引用没变。
4. `MessageItem` 自己的模板里还有内联箭头与「返回新数组的调用」:`637-644`、`709-744`(`:on-toggle="() => toggleGuide(...)"`、`:think-view="thinkViewOf(grp.segs)"`),所以它一重渲染,内部的 `ActButton`/`RoundBlock` 也拦不住。全库没有一处 `v-memo`。

**需要修正的三点**

- ① **`StatusBar` 不参与全树重渲染**。它的 props(`App.vue:2323-2346`)里没有任何内联箭头(`:on-cancel-compact="cancelCompact"`、`:on-kill-bg-task="killBgTask"` 都是稳定引用),`:message-count` 在流式中是常量(占位消息是原地 patch),`:usage` 只在 `usage` 事件时变。所以它大概率被跳过。反过来 **`TopBar`(`2210-2211` 有内联箭头)每帧都会重渲染,报告漏了**。同理 `Sidebar`/`ChatPane`/`MessageList` 的重渲染主要来自**数组 props 每帧换身份**(`2258` `:messages`、`2226` `:conversations`、`2232` `:style="{...}"` 也是每帧新对象),内联箭头是「让跳过机制彻底失效」的那把锁,两者叠加才是报告描述的效果。
- ② **「`MessageItem` 每次渲染重新执行 `thinkViewOf`」属实,但「Markdown 重新解析」不属实**。`FinalAnswer` 的块解析走 `computed`(+ 实例级 `mdCache`),父级重渲染不会重解析;每次重渲染的成本是 vnode 创建 + diff + 模板内联调用。报告原话容易被读成「每帧重新解析 markdown」,进最终报告时要改。
- ③ **报告举证时漏掉了最能量化的一条**:`MessageList.vue:145-147` 的 `itemH` 依赖 `props.messages`,每帧重算;其中 `heights.get(m.id) ?? estimateH(m)` 会对**每一条尚未实测的消息**调用 `contentChars`(`121-135`),后者遍历该消息的**全部段**。虚拟滚动只保证「挂载的 DOM 少」,**不减少这部分计算**;紧接着 `offsets`(`149-158`)、`totalH`(`160-164`)再各 O(n) 一遍。历史 200 条(只有窗口内十几条被实测)时,每帧 ≈ 200 次段遍历 —— 这才是「历史越长越卡」的直接机制,且与组件重渲染可以分开优化。

**运行时判据(静态无法定量)**:`MessageItem` 里加 `onUpdated` 计数 + 读 `%AppData%\Felix\logs\perf-*.jsonl` 的 `ui.longtask`/`ui.lowfps`,并与 `useStreamPlayer.ts:279` 的 `perfMark('stream-patch')` 对齐;`perfProbe` 已有现成链路,不需要新造工具。

**严重度**:保留 P2。但「修哪个」要改准:先修 ③(itemH 增量/按 id 缓存估算)与「把走 `MessageList` 的那组函数 props 提成 `const`」——收益最大、风险最低;「拆 `chat` 的存储结构」不必先做(它牵动 `useChatStore` 的持久化口径)。

### 2.3 P2-2 判「确认」:而且项目自己已经把这条平台行为写进注释了

- 收尾唯一入口是 `onPlayComplete`(`useStreamPlayer.ts:297-344`):`patch(streaming:false)` + `clearStopHandle` + `stopTokTimer` + `onFinished`(耗时定格/git 提交,`341`)+ `onIdle`(队列 flush,`343`)。它只有两个调用点:`467-477` `ensurePlay` 的同步分支(仅当 `done` 时已无待播内容),和 `413-434` `playTick`(rAF 回调)播完的分支。
- `done` 到达时(total 与 played 相差约 `SMOOTH_TAU_MS` 量级的尾巴)通常走 rAF 分支;rAF 在文档不可见时停摆 ⇒ `onPlayComplete` 不触发 ⇒ 队列不发、`streaming` 停 true、`tokTimer`(`163`)与 `eventLog` 不释放。
- **旁证**:`App.vue:998-1000` 的注释写着「窗口最小化/切后台时 requestAnimationFrame 会被暂停」——团队为了让标题生成不受影响,已经把它从播放路径里挪走了。同一个坑在收尾路径上**没挪**。这条事实性证据比报告自评的「置信度中高」更硬。
- 报告没写的两个细节,建议进最终报告:①`case 'done'` 已经把**对话级** streaming 清掉了(`App.vue:1155` `markConvStreaming(convId,false)`),所以状态栏/输入区按钮显示「已结束」而气泡消息的 `streaming` 仍是 `true` —— 状态分裂;②**兜底改法的坑**:不能简单在 `markDone` 里补一个 `setTimeout` 调 `flushQueue`,因为 `convBusy`(`useSendQueue.ts:70-76`)会看 `messages.some(m => m.streaming)`,此时仍为 true,`flushQueue` 直接空转。正解是把「本轮是否结束」从「动画是否播完」里剥离(例如让 `convBusy` 只看 `streamingConvIds`),再把 `onFinished`/`onIdle` 移到 `markDone` 里同步触发,动画只负责观感。
- **严重度**:P2 恰当,且见第 4 节 —— 这条比 P1 更该先修。

### 2.4 P2-3 判「部分夸大」、P2-6 判「确认但降级」、P3 汇总表订正

**(a) P2-3 `compacted` 被清空**

- 报告说「所有写路径(**含编辑文本**)都会清」。**编辑文本不会**:`App.vue:1806-1813` `editMsgText` 走的是 `patchMsg`(`useConversations.ts:194-203`),不动 `compacted`。真正会清的只有 4 处:`deleteMsg`(`1836`)、`regenerate`(`1638`)、`reanswer`(`1663`)、`revert`(`1800`)——全部经 `withMessagesChanged`(`useConversations.ts:189-192`)。
- 「整段重发」成立:`dispatchSend` 用 `prev.compacted.count > 0` 算 `compacted`(`App.vue:1571-1576`),清空后 `compactedCount = 0`,前端 `toHistory` 传全量历史(`useConversations.ts:257-263`),后端 `BuildAgentMessagesWithImages` 不再跳过头段。
- 但「重则直接触发上游输入超窗报错」**基本不会发生**:`agent/loop.go:544-560` 每轮调用前按估算判 `overThreshold || overBudget` 并先压缩/削减,超窗在到上游之前就被拦了。所以代价是「一次全量 prompt 计费 + 一次几分钟的重新压缩」,不是失败。**建议 P2 → P3**,并保留「按操作位置就地重算 count」的建议(比整份清空省事得多)。

**(b) P2-6 `window.confirm`**

- 事实确认:`1259-1264` 原生 `confirm`,`1263` `go.main.App.AnswerLoop(...)` 无 `?.`(`go` 来自 `App.vue:898` 的 `const go = window.go`)。
- 但「阻塞主线程」的严重度被高估:走到这个分支时后端**本来就在阻塞等 `AnswerLoop`**(`agent.go:227`),界面「停摆」与「等用户拍板」语义一致;它只发生在循环检测触发时,不是常规路径。
- 真正值得写进最终报告的是**无守卫的后果**,报告只说了一半:该 `throw` 会从中打断整个 `chat:stream` switch 的分派(`loop_detected` 之后还有 `guidance`/`guidance_lost`/`ctx_budget`/`model_retry`/`model_switched`/`context_compacted` 六个 case),并且 `AnswerLoop` 永不回传 → 后端等到超时。**建议 P2 → P3**,描述重心改成「缺守卫 + 与全项目自定义弹层口径不一致」。

**(c) P3 汇总表抽查 6 行**

| 行 | 结论 |
| --- | --- |
| #1 浮层阴影 9 处 | **数量对、清单错**。全库 `shadow-[0_8px_28px_...]` 确有 9 处,但 `Toast.vue:35` 是 `shadow-[0_4px_16px_rgba(0,0,0,0.35)]`(**不是**同一个阴影,不该并入);而报告漏了 `ModelPicker.vue:355`(模型主面板,也是 `0_8px_28px`,与 #6 同一行却被只列在 #6)。 |
| #4 `var(--bg-soft, rgba(128,128,128,0.06))` | **确认**:4 处(`App.vue:2435`、`App.vue:2460`、`TextPreview.vue:146`、`tailwind.css:1752`),`theme.css:45`/`126` 定义值是 `0.07`。 |
| #5 `ChatPane.vue:268` | **确认**:`absolute right-0 top-full mt-1` 属实(违反「弹层一律走 `useViewportPanel`」口径)。 |
| #6 `ModelPicker.vue:355` | **确认**:`absolute right-0 bottom-full mb-1`;它自己的档位浮层(`386`)是 `fixed` + 钳制,主面板没有,报告描述准确。 |
| #10 `App.vue:338` | **确认**:注释与 `const waitingConvIds = computed(...)` 挤在同一行。 |
| #11 `SettingsModal.vue:219-225` | **确认**:`window.go?.main?.App?.ListSystemFonts?.()` 后直接 `.then(...)`,`?.()` 短路成 `undefined` 时 `.then` 抛 `TypeError`(对比 `App.vue:542-547` 的 `?.then`)。 |

### 2.5 P3-1(`MODEL_CONTEXT_TABLE`)判「误判」:交叉校验已经存在

`agent/context_window_test.go:56-113` 的 `TestContextTableMatchesFrontend` 会**直接读** `../frontend/src/utils/context.ts`,用正则抓 `MODEL_CONTEXT_TABLE` 的表项与 `DEFAULT_CONTEXT_TOKENS`,逐条比对键名、键序与数值,条数不一致直接 `Fatalf`;`agent/context.go:97-100` 的注释也写明「改表必须两处同步,`agent/context_window_test.go` 会直接读前端文件校验一致性」。

我另外核对了表内容:前端 22 条(`utils/context.ts:17-48`)、Go 22 条(`agent/context.go:104-138`),键名与数值逐条一致。

**所以「不会编译失败、不会测试变红」这句话是错的**,这条 P3 的核心论点(结构会腐)失去依据。建议从最终报告里**整条删除**;要保留的话只能降成一句记录性说明(「同一张表维护两份,靠 Go 测试兜住」)。



### 2.6 P3-5(静默 `catch`)判「无法验证」及未抽样项说明

- 我按两个口径各数了一次(`catch {` 与 `.catch(() => undefined)` 合计 84 处 / 27 个文件),与报告的「64 处 / 24 个文件」**口径不同不可比**——报告可能只数了一种写法或排除了某些目录。数字不影响结论(「数量偏多」成立),但不该以精确计数进最终报告,除非把口径写清。
- 报告点名的两处我读过:`useChatStore.ts:205-212` 落盘失败时 `.catch(() => undefined)` 且不写 `lastSavedRef`(下次变更重试);`useConversations.ts:114` 删除工作区失败也是静默。事实成立,**但严重度取决于磁盘异常**,报告自评「中」合适,维持 P3。
- 未抽的两条 P3 只做了顺带核对:事件 switch 的闭包结构(`requestId`/`convId`/`aiMsgId`/`player`/`unsub`,以及 3 处分散的 `unsub?.()` 在 `1151`、`1173`、`1343`)属实;`wails.d.ts` 的字段一致性报告自评「当前全部一致」,我未逐字段复核,不予背书。

## 3. 复核新增问题

### N1 [P3] 搜索浮层打开时,流式每帧全库重扫;命中列表无上限

- `useSearch.ts:31-62` 的 `searchHits` 是 `computed`,里面读了 `opts.conversations()` / `opts.active()`(都读 `chat.value`)⇒ **流式每帧 patch 都会让它失效**;`SearchOverlay` 只要开着(`App.vue:2213` `v-if="searchOpen"`)就是它的消费者,于是每帧把「当前对话/全部对话的**每一条消息正文**」重新 `toLowerCase().indexOf()` 一遍。
- 命中结果 `v-for="h in hits"`(`SearchOverlay.vue:80-96`)**没有条数上限**,只靠 `max-h-[420px]` 滚动;大历史里搜一个常用字就是几千个 `<button>`。
- 量级:300 条消息 × 2k 字 ≈ 60 万字扫描/帧;叠加 P2-1 的每帧重渲染,表现是「搜索框打开 + 正在回复」时明显发黏。
- 建议:给命中数设上限(如 200 + 「结果过多,请细化关键词」)、给 `searchHits` 加至少 200ms 去抖,并让它**不依赖 `chat.value`**(改成打开时的快照)。

### N2 [P3] 「气泡播放尾部」点队列里的「发送」会跳过本轮收尾(自动 git 提交 + `headCommit` 永久丢失)

- 证据链:`SendQueue` 的 `busy` 来自 `ChatPane.vue:350` `:busy="streaming"`,而 `streaming` 是**对话级**(`App.vue:2261` `:streaming="activeConvStreaming"`,在 `done` 时已被置 false,`1155`)。所以气泡还在播放时,队列按钮显示「发送」。
- 点下去 → `App.vue:2282` → `guideQueued`(`useSendQueue.ts:139-153`)→ `onGuide` → `InjectGuidance` 返回 `ok=false`(后端 `convStream` 已删,`agent/guidance.go:22-27` 与 `loop.go:346-350`)→ 前端拿到 `null` → `if (injected)` 不成立 → `if (convBusy(convId))` **成立**(`convBusy` 看 `messages.some(m => m.streaming)`,`useSendQueue.ts:70-76`)→ `opts.onStop(convId)` → `doStop`(`App.vue:1339-1366`):`player.isFinished()` 已为 true,跳过整段「取消请求 + 写中断提示」,**只调 `player.fastFinish()`** → `fastFinish`(`useStreamPlayer.ts:482-500`)不发 `onFinished`/`onIdle`。
- 后果:这条回复**永远不会触发 `finishDone`**(`App.vue:1033-1067`)——不自动提交版本快照、`headCommit` 不写(气泡的「回退到此回复」因此无法回退代码)、耗时不定格。而且剩余正文被瞬间全显,用户看到的是「动画突然跳完」。
- 严重度 P3(触发窗口是 done 之后的播放尾巴,通常 0.3~2s),但后果是「核心功能静默缺失」,建议在最终报告里点明。修法:`fastFinish` 前补 `opts.onFinished(undefined)` 或以 `markDone` 里的一次性收尾标志兜住。

### N3 [P3] `MessageList` 每帧 O(全历史) 的高度模型(独立于组件重渲染)

见 2.2 ③。单列一条是因为它可以在**不动存储结构**的前提下单独修:`estimateH`/`contentChars` 按 `m.id` 缓存(段数变化时才失效),`offsets` 改成增量前缀和;这两项能拿掉「历史越长越卡」的大头。

### N4 [P3] `guidedItems` 备份表既不由 `guidance_lost` 回收(几乎不触发),也不随对话删除清理

`useSendQueue.ts:49-51` 的 Map 只在 `dropGuided`(收到 `guidance`)与 `takeGuided`(收到 `guidance_lost`)里删;`clearQueue`(`171`)只清队列。删除对话时 `App.vue:763` 调的就是 `clearQueue` ⇒ 带附件的引导快照(路径 + 名称)常驻到进程退出。量级很小,但和 P1 是同一处逻辑,一并修掉最省事。

### 已核查、**不是**问题(避免最终报告误报)

- **输入法组合态**:`Composer.vue:879-881` 已判 `e.isComposing || e.keyCode === 229`,并在 `compositionend` 再收口一次;`PromptsPanel.vue:34-48/88` 也处理了「组合被中断导致标记卡死」。
- **portal/teleport 残留**:`Portal.vue` 就是 `<Teleport to="body"><slot/></Teleport>`,卸载由 Vue 负责,无手写 DOM 残留。
- **队列并发发送**:`flushQueue`(`useSendQueue.ts:118-127`)先 `takeQueued`(同步从队列摘除)再 `onDispatch`,同一 head 不会被发两次;跨对话各自成队,互不影响。
- **`chat:stream` 的 `EventsOn` 回调里没有 `await`**(整个 handler 是同步 switch),报告 P1 讨论的那个隐患不存在;异步回调(`collab:progress`)内部已有 `try/catch` + 序号防乱序(`App.vue:382-405`)。

## 4. 总结

**可直接进最终报告**:P2-2(rAF 收尾,证据最硬)、P2-4(historyLimit 不清理,补上 `conversations` 快照与 git 元数据目录两类孤儿)、P2-5(设置逐键落盘,删掉「掉字」的说法、补上滑块 `@input`)、P2-1(全树重渲染,但成员清单按 2.2 改:去掉 StatusBar、补 TopBar、并写明「不是重新解析 markdown」)。

**必须降级**:P1 → P3(改写成「引导回退兜底与后端语义错位:兜底几乎不可达、附件备份不回收」,并把根治修法改成「后端把 `Emit(done)` 与引导排空收进同一把 `e.mu`」);P2-3 → P3(编辑文本不影响 `compacted`、不会超窗报错);P2-6 → P3(阻塞语义可接受,重心是无守卫的后果)。

**必须删除**:P3「`MODEL_CONTEXT_TABLE` 无交叉校验」——`agent/context_window_test.go:56-113` 就是这把锁。

**P1 与「rAF 收尾」哪条先修**:先修**「rAF 收尾」(P2-2)**。理由:①P1 的实际丢失窗口是几十微秒的竞态(真实的秒级~分钟级窗口被 `agent/loop.go:821` 的 `hasGuidance` 接住了),用户基本不可能撞上;而 rAF 那条在「发出去就最小化窗口」这个**最常见用法**下 100% 触发,后果是「回复其实已完成但界面说还在生成、排队消息永不发出、版本快照不提交」——可见、可复现、影响核心闭环。②rAF 那条的修法是把业务收口与动画解耦(注意 2.3 里 `convBusy` 的坑),属于结构性修正,顺手就把 P2-1 的一部分每帧成本也带走了。③P1 剩下的部分本质是「删死代码 + 后端加一把锁」,是 P3 顺手活,不该占 P1 的预算。

**建议的修复顺序**:P2-2(rAF 收尾) → P2-1 的 `itemH`/稳定 props(N3) → P2-4(磁盘清理 + 告知) → P2-5(设置去抖 + 串行落盘) → P1/P2-3/P2-6 的降级项与新增 N1/N2/N4。
