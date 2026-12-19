# 代码审查报告 — UI(交互正确性 / 状态一致性 / 视觉规范 / 可达性 / 文案与空状态)

> 审查范围:HEAD `5349b48` 的 `frontend/`(Vue 3 + TypeScript + Tailwind v4):`src/App.vue`、`src/components/`、`src/composables/`、`src/directives/`、`src/styles/`、`index.html`
> 审查者:UI 维度独立审查员(协同 agent)
> 审查时间:2026-12-19(HEAD `5349b48` 提交日)
> 只读:除本文件外未新建/修改任何文件;未执行 `wails build`、未启动 dev server、未执行 `npm run build`

## 0. 范围与方法

**覆盖的文件(标注读的方式)**

| 文件 | 覆盖情况 |
| --- | --- |
| `frontend/src/App.vue`(2711 行) | 分页读完(1-2711),重点复核 320-360(状态栏/等待态 computed)、800-830(streaming 集合)、1215-1265(stream 事件收尾)、2185-2235(全局快捷键)、2415-2470(ChatPane 装配)、2540-2711(5 个确认弹层) |
| `frontend/src/components/Composer.vue` | 读完 1-1200(输入区三态按钮 1158-1182、快捷键 850-880、粘贴/拖放 900-960) |
| `frontend/src/components/StatusBar.vue` | 读了 360-420、460-493(状态栏口径与 tooltip)+ 全文关键字检索 |
| `frontend/src/components/MessageItem.vue` | 读了 556-605(右键菜单与复制)、630-700、820-876(操作行) |
| `frontend/src/components/MessageList.vue`、`RoundBlock.vue`、`FinalAnswer.vue`、`ToolAskBar.vue`、`StepCard.vue`、`ThinkingStep.vue`、`MdBlocks.vue`、`CodeBlock.vue`、`CompactLog.vue` | 通读;`CodeBlock.vue` 另做 Esc/遮罩检索 |
| `frontend/src/components/CollabPanel.vue` | 读了 60-90、210-250、330-350、505-525(状态配色函数与错误条) |
| `frontend/src/components/BgTasksPanel.vue`(70-115)、`PlanPanel.vue`(55-80)、`CompactProgress.vue`(检索)、`FormPanel.vue`(568-580、1069-1132)、`ContextPanel.vue`(483、530、760、838、1086) | 读了相关段 + 关键字检索 |
| `frontend/src/components/SettingsModal.vue` | 读了 1046-1090(快捷键说明)、800-810、1175、1717-1800(遮罩)+ 检索 |
| `frontend/src/components/Toast.vue` | 全文 41 行 |
| `frontend/src/components/FontPicker.vue`、`ChatNavRail.vue`、`SendQueue.vue`、`ModelPicker.vue` | 全文 / 340-412 + 250-336 |
| `frontend/src/components/Sidebar.vue`、`SidebarConvItem.vue`、`ChatPane.vue`、`SearchOverlay.vue`、`ChatNavDrawer.vue`、`ContextMenu.vue`、`HtmlPreview.vue`、`TextPreview.vue`、`ImagePreview.vue`、`EditMessageModal.vue`、`TopBar.vue`、`Attachments.vue`、`ProcessStatus.vue`、`ComposerHints.vue`、`ActButton.vue`、`PromptsPanel.vue`、`Portal.vue` | 通读 + 遮罩/Esc/aria 检索 |
| `frontend/src/composables/useStreamPlayer.ts`、`useSendQueue.ts`、`useUiDialogs.ts`、`useAttachments.ts`、`useSearch.ts`、`useFormAutoSkip.ts`、`useSettings.ts` | 读关键段(播放器 400-460、660-705;队列 1-120) |
| `frontend/src/styles/theme.css`(212-250、285-315)、`tailwind.css`(10-38、188-240、398-500、975-995) | 检索 + 关键段 |
| `frontend/index.html`、`directives/overlayDismiss.ts`、`utils/inline.ts`、`utils/toolDesc.ts` | 通读 |

**未覆盖 / 有意跳过**
- `ContextPanel.vue`(1100+ 行)只读了与遮罩/焦点/输入相关的段,表单与记忆编辑的三栏布局未逐控件核对。
- `SettingsModal.vue` 1869 行只读了快捷键、遮罩、模型组合框相关段;各设置项的控件密度与对齐未逐项核。
- `PromptsPanel.vue`、`Attachments.vue` 的逐视觉细节未核。
- 性能(反复重渲染、每帧扫描)不在本维度展开,已由上一轮 `raw/frontend.md` 覆盖,仅在第 2 节末尾备注。
- 运行时验证一律没做(只读、不启动应用),所有结论均来自静态阅读;需要运行时确认的写在「置信度」与 §4。

**方法**
1. 对照 `AGENTS.md`「前端」硬约束条 + `docs/架构-前端.md` + `docs/前端界面设计说明.md`(第 2/4-7 节)逐条核。
2. 批量检索规范违规模式:`rounded-\[`、`scroll-behavior`、`@click.self`、`v-dismiss`、`window.confirm`、`Escape`、`aria-label|role=|tabindex`、`prefers-reduced-motion`、`animation:`、`text-danger|bg-input|bg-app`、`animate-pulse|animate-spin`、`focus-within|focus-visible`、`console.log`、`TODO` 等。
3. UI 状态机对账:把「谁决定忙/闲」「谁决定等待」「谁决定已完成」「谁决定可点」逐个追到唯一数据源,检查多个数据源是否一致(第 2 节 P2-3 即由此发现)。
4. 去重:重读 `docs/review/修复记录.md` 一、已修表(19 条),逐条避开;对已修条目做了 1 次独立验证(见 §3 第 5 条)。
5. 未使用 shell 改动任何文件,只用了只读 `git log/show/grep/read`。

## 1. 结论摘要

UI 维度的**骨架是健康的**:圆角严格四档(`theme.css` 的 `--xs/--ctrl/--card/--modal-radius`,全库 `rounded-[…]` 零命中)、遮罩一律 `v-dismiss`(无 `@click.self`)、无 `scroll-behavior: smooth`、`window.confirm` 只剩 1 处(上一轮已报)、空状态/错误文案覆盖到位、`.sb-num` 对齐口径没被绕过、全局 `:focus-visible` 轮廓有、状态栏三态配色与图表语义清楚。**真正的问题集中在「状态反馈的完整性」和「可达性」两条线上**,没有一项到 P0/P1:没有崩溃、没有数据丢失、没有静默的错误结论。

最要紧的 3 件事:

1. **一批 Tailwind 颜色类指向根本不存在的令牌**(`text-danger`/`border-danger/40`/`bg-danger/10`/`bg-input`/`bg-app`,共 12 处),后果是**协同面板「出错」态与正常态完全同色**、三个面板的错误条文字不变红、两处输入框没有底色。Tailwind 不认识这些类会**静默不生成 CSS**,构建不报错、类型检查不报错,所以一直没人发现。
2. **Toast 的「同文案不再弹」**:`Toast.vue` 用 `watch(() => props.message)`,而宿主 `toastMsg()` 只是 `toast.value = msg`(从不清空)。同一条文案第二次触发时 prop 没变化 → watch 不触发 → **完全没有提示**(例如连点两次「已移出排队」、连续两次同工具自动批准、两次保存到同一路径)。
3. **「忙」有两套口径**:发送按钮三态看「是否在收流(`streamingConvIds`)」,排队/发送决策看「收流 ∪ 气泡仍在播放(`m.streaming`)」。`done` 之后到播放结束的那段时间(正常 ≤1.5s,窗口最小化时可达 3~15s),队列头写着「上一轮已结束,可直接发出」但点发送其实是入队;**而且 `App.vue` 注释承诺的「done 后点停止让消息瞬间收尾」在 UI 上已无入口**(停止按钮当时不渲染)。

## 2. 问题清单

### [P2] 5 个 Tailwind 颜色类指向不存在的令牌:出错态无配色、两处输入框无底色

- **位置**:`frontend/src/components/CollabPanel.vue:77`、`CollabPanel.vue:223`、`CollabPanel.vue:238`、`CollabPanel.vue:516`、`frontend/src/components/BgTasksPanel.vue:81`、`BgTasksPanel.vue:107`、`frontend/src/components/PlanPanel.vue:68`、`frontend/src/components/SendQueue.vue:67`、`frontend/src/styles/tailwind.css:10-38`
- **分类**:视觉规范 / 状态一致性
- **现象**:`@theme inline` 只声明了 38 行里那批令牌(`bg/sidebar/border/text/text-secondary/status/error/success/warning/accent/…`),**没有** `danger`、`input`、`app`;但组件里用了 `text-danger`(6 处)、`border-danger/40`、`bg-danger/10`、`bg-input`、`bg-app`。`error` 令牌存在且已生成 `text-error/bg-error`,可 `danger` 这一组没有任何定义。
- **证据**:

  ```ts
  // CollabPanel.vue:71-83 —— 唯一没有配色的分支就是「出错」
  /** 状态点/胶囊配色:运行中走状态色,出错走危险色,已完成走成功色,其余次要 */
  const statusClass = (s: string): string => {
    switch (s) {
      case 'running':
        return 'text-status border-status/40 bg-status/10';
      case 'error':
        return 'text-danger border-danger/40 bg-danger/10';   // ← 三个类都不存在
      case 'done':
        return 'text-success border-success/40 bg-success/10';
      default:
        return 'text-text-secondary border-border bg-transparent';
    }
  };
  ```

  ```css
  /* styles/tailwind.css:10-26(@theme inline 的令牌清单,节选) */
  --color-status: var(--status);
  --color-error: var(--error);
  --color-success: var(--success);
  --color-warning: var(--warning);
  /* 没有 --color-danger / --color-input / --color-app */
  ```

  ```vue
  <!-- SendQueue.vue:64-71(排队项编辑框:bg-app 不存在 → 底色透明) -->
  <textarea
    v-model="draft"
    rows="2"
    class="flex-1 min-w-0 resize-none rounded border border-border bg-app px-1.5 py-1 text-[11.5px] leading-normal text-text outline-none focus:border-status"
  ```
- **为什么是问题**:Tailwind v4 对未知颜色类**不产生任何 CSS**,也不在 `vue-tsc`/`vite build` 报错,所以这些类静默失效:
  1. 协同面板的 agent 状态胶囊:运行中(蓝)/已完成(绿)/待命(灰)都有配色,**出错(红)与待命态一模一样**;`activityClass`、`logClass('err')` 的「出错行变红」也全部失效 → 用户在一屏 8 个 agent 里找不出哪个炸了,只能靠读「出错」两个字。
  2. `BgTasksPanel.vue:81`、`PlanPanel.vue:68`、`CollabPanel.vue:340` 的错误条:`bg-[rgba(255,0,0,0.08)]` 生效(红底有),但 `text-danger` 失效 → 红底 + 默认正文色,对比度和语义都掉了;`BgTasksPanel.vue:107` 的「结束」按钮 `hover:text-danger` 失效(悬停不变红,与 `ActButton` 的 `hover:text-error` 不一致)。
  3. `CollabPanel.vue:516`(给 agent 插话的输入框)与 `SendQueue.vue:67`(改排队消息的 textarea)没有底色,直接透出面板底色:在浅色主题下几乎看不出这是个输入框。
- **置信度**:高(令牌定义与用法都在同一仓库内,机械可验:在 `tailwind.css` 搜 `--color-danger|--color-input|--color-app` 零命中)
- **建议**:二选一,并加一条机械防线。①统一到既有 `error` 家族:把 6 处 `text-danger` → `text-error`、`border-danger/40` → `border-error/40`、`bg-danger/10` → `bg-error/10`、`bg-input` → `bg-hover-overlay`(或 `bg-sidebar`)、`bg-app` → `bg-bg`;②或在 `@theme inline` 补 `--color-danger: var(--error);--color-app: var(--bg);--color-input: var(--sidebar);`。无论选哪个,建议补一条**类名白名单校验**(构建期脚本/测试:扫 `frontend/src/**/*.{vue,ts}` 里的 `(text|bg|border|fill|stroke)-[a-z-]+`,对不在 `@theme` 令牌集里的名字报错)——这类 bug 只有机械检查抓得到。

### [P2] `Toast.vue` 用 `watch` 比对文案:同一条提示第二次触发时完全不弹

- **位置**:`frontend/src/components/Toast.vue:12-29`、`frontend/src/composables/useUiDialogs.ts:14-25`、`frontend/src/App.vue:185`
- **分类**:状态一致性 / 状态反馈
- **现象**:`Toast` 只在 `props.message` **发生变化**时启动滑入 + 定时移除;宿主 `toastMsg()` 只做 `toast.value = msg`(从不置 `null`),`Toast` 自己的 `state` 到期后也不回调宿主。于是「上一次提示文案」常驻在 prop 上。
- **证据**:

  ```ts
  // Toast.vue:11-29
  /** Toast 通知:message 变化时滑入,2.2s 后淡出并移除(与原型一致) */
  watch(
    () => props.message,
    (msg) => {
      if (!msg) return;
      state.value = { text: msg, leaving: false };
      const t1 = window.setTimeout(() => {
        if (state.value) state.value = { ...state.value, leaving: true };
      }, 2200);
      const t2 = window.setTimeout(() => { state.value = null; }, 2600);
      /* watch 回调的清理函数:下次触发或组件卸载时清除定时器 */
      return () => {
        window.clearTimeout(t1);
        window.clearTimeout(t2);
      };
    }
  );
  ```

  ```ts
  // composables/useUiDialogs.ts:14-25
  /** 全局提示条文案(null 表示不显示;下一次 toast 直接覆盖) */
  const toast = ref<string | null>(null);
  …
  const toastMsg = (msg: string): void => {
    toast.value = msg;      // ← 相同文案再调一次,值不变,watch 不触发
  };
  ```
- **为什么是问题**:同一个字符串第二次调用 `toastMsg` 时 `toast.value` 前后相等,Vue 的 `watch` 判定无变化 → 回调不执行 → **这次操作没有任何反馈**(不是「提前消失」,是完全不出现)。库里真实存在的重复文案至少 4 处:`useSendQueue.ts:114` 的 `'已移出排队'`(连续移除两条排队消息)、`App.vue:1294` 的 `` `自动批准:已同意${toolLabel(ev.tool)}` ``(同一工具连续两次自动批准)、`App.vue:2023`/`2085` 的 `` `已保存到 ${path}` ``(同一附件保存两次)、`useAttachments.ts:129` 的条数上限提示。另外,即使文案不同,只要第二次在 2.6s 内到达也是「定时器被清理后重开」,行为正常——所以这个 bug 只在"重复"时暴露,日常很难联想到原因。
- **置信度**:高(静态可证:prop 未被回写为 null)
- **建议**:给 Toast 一个自增序号:`toastMsg` 写成 `toast.value = { text: msg, seq: ++n }`,Toast 里 `watch(() => props.message, …)` 改成 `watch(() => props.message?.seq, …)`;或由 Toast 在 `t2` 到点时 `emit('dismissed')` 让宿主把 `toast` 置 `null`(后者还能顺手解决「同文案在 2.6s 内重弹时定时器不重置」的边角)。

### [P2] 「忙」的两套口径不一致:队列头文案为假、发送按钮承诺的动作与实际不符、「停止」在播放期无入口

- **位置**:`frontend/src/App.vue:326-330`、`App.vue:1225-1244`、`frontend/src/components/Composer.vue:1158-1182`、`frontend/src/components/ChatPane.vue:351-353`、`frontend/src/components/SendQueue.vue:8-9`、`SendQueue.vue:52-53`、`frontend/src/composables/useSendQueue.ts:69-74`、`frontend/src/composables/useStreamPlayer.ts:40`
- **分类**:状态一致性 / 文案不符
- **现象**:同一时刻「这一轮结束了吗」有两个判据:**A** = `streamingConvIds`(`done` 事件到达即删除)、**B** = `streamingConvIds ∪ 任一消息仍在 `streaming`**(播放器还要把剩余批次播完)。输入区三态与队列头用 **A**,而入队/直发决策用 **B**。
- **证据**:

  ```ts
  // App.vue:326-330 —— 输入区/队列头看到的「忙」
  const activeConvStreaming = computed(
    () => !!activeId.value && streamingConvIds.value.has(activeId.value)
  );
  ```

  ```ts
  // App.vue:1231-1244 —— done 一来就清 A,但播放器继续播
  /* 停止句柄保留到播放结束(fastFinish 才移除):
   * done 后气泡还在逐批播放,此时用户「立即发送」排队消息或点停止,
   * 仍需能把这条消息瞬间收尾,否则它会永远停在 streaming 态。 */
  markConvStreaming(convId, false);
  …
  player.markDone(ev);
  ```

  ```ts
  // composables/useSendQueue.ts:69-74 —— 发送决策看到的「忙」(B)
  /** 该对话是否正忙:接收中,或已 done 但气泡还在渲染播放(streaming 仍为 true) */
  const convBusy = (convId: string): boolean => {
    if (opts.streamingConvIds.value.has(convId)) return true;
    const c = opts.conversations().find((x) => x.id === convId);
    return !!c?.messages.some((m) => m.streaming);
  };
  ```

  ```vue
  <!-- Composer.vue:1158-1178 —— 三态只看 A -->
  <!-- 同一个位置只有一个按钮,按「输入框是否有内容 + 是否正在接收回复」切换三态: … -->
  <button v-if="streaming && !trimmed" … aria-label="停止生成" @click="onStop()">
  <button v-else … :class="{ 'composer-busy composer-busy-send': streaming }"
          :aria-label="streaming ? '排队发送' : '发送消息'"
          :title="streaming ? '排队发送:本轮回复全部结束后自动发送这条消息' : '发送'"
  ```
- **为什么是问题**:`done` 到播放结束这段时间(A 已假、B 仍真):
  1. `SendQueue.vue:53` 头部写「**待发送 N 条 · 上一轮已结束,可直接发出**」,但点「发送」走 `guideQueued` → 没有在跑的请求 → 退回排队(仍卡在队列里);文案与行为直接矛盾。
  2. 发送按钮显示「发送」(非呼吸态),用户以为会直发,实际入队并弹出「已加入排队(第 N 条)」toast——**同一个动作在不同瞬间有两种语义**,没有任何过渡提示。
  3. `App.vue:1231-1233` 的注释明确依赖「done 后点停止」,但 `Composer.vue:1164` 的停止按钮此刻**已经不渲染了**(`streaming` 取 A),用户没有入口;只有「立即发送排队消息」这一条绕路的 `onStop` 触发点。
  4. 时间窗有界但不总是可忽略:`useStreamPlayer.ts:40` 的 `CATCHUP_BUDGET_MS = 1500` 决定正常 ≤1.5s;窗口最小化/后台时 rAF 暂停,兜底定时器是 3~15s(`useStreamPlayer.ts:425-438`),此时用户切回来看到的正是「本轮已结束」的假文案。
- **置信度**:高(A/B 两个判据的代码都在上面;时间窗上界由常量直接给出)
- **建议**:把「忙」收敛成一个 computed(建议就叫 `convBusy`,从 `streamingConvIds ∪ m.streaming` 派生),**同一个值同时驱动** ①发送按钮三态 ②队列头文案 ③`convBusy()`(可以直接把这个 computed 传给 `useSendQueue`,替掉它内部那份重复实现)。同时把 `App.vue:1231-1233` 的注释改成与实际一致:要么在播放期保留一个可见的「立即收尾」入口(例如队列头「发送」旁直接显示「立刻发出」并把 `enqueue` 改成 `stop+dispatch`),要么删掉那句承诺。

### [P2] 位置指示器(`ChatNavRail`)整列平时 `opacity:0`,但里面的按钮/刻度仍可被 Tab 聚焦 → 键盘用户会把焦点送进不可见控件

- **位置**:`frontend/src/components/ChatNavRail.vue:37-40`、`ChatNavRail.vue:107-134`、`frontend/src/styles/tailwind.css:404-425`
- **分类**:可达性
- **现象**:刻度列与导航按钮是真实 `<button>`(有 `aria-label`、`title`),可见性只由 `hovered || scrolling` 控制,没有任何 `focus` / `focus-within` 分支;`.nav-rail` 是 `opacity: 0`,`.nav-rail-inner` 在不可见时是 `pointer-events: none`(只挡鼠标,不挡键盘)。
- **证据**:

  ```ts
  // ChatNavRail.vue:35-40
  /* 可见性:平时隐身,鼠标靠近这一列 或 消息区正在滚动时淡入。 */
  const hovered = ref(false);
  const scrolling = ref(false);
  const visible = computed(() => hovered.value || scrolling.value);
  ```

  ```vue
  <!-- ChatNavRail.vue:107-134(节选) -->
  <div ref="rootRef" class="nav-rail" :class="{ 'is-visible': visible }"
       @mouseenter="hovered = true" @mouseleave="hovered = false">
    <div class="nav-rail-inner">
      <button class="nav-rail-btn" title="对话导航" aria-label="对话导航" @click="onOpenDrawer">
      …
      <button v-for="t in ticks" :key="t.i" class="nav-tick" … :title="tickTitle(t.i)"
              :aria-label="tickTitle(t.i)" @click="onJump(messages[t.i].id)" />
  ```

  ```css
  /* tailwind.css:415-425 */
  opacity: 0;
  transition: opacity 0.18s var(--ease-out-soft);
  }
  .nav-rail.is-visible { opacity: 1; }
  .nav-rail-inner {
    @apply relative flex flex-col items-end pointer-events-none;
  }
  .nav-rail.is-visible .nav-rail-inner { pointer-events: auto; }
  ```
- **为什么是问题**:刻度按 `TICK_PITCH = 16px`、可用高度抽样,900px 高的窗口约 34 个刻度(`ChatNavRail.vue:66-76`,粗算 `(railH-46)/16`)。键盘用户从侧栏一路 Tab 进消息区时,会连续 **35 次**把焦点落到 `opacity:0` 的元素上——全局 `:focus-visible` 轮廓画在不透明度为 0 的父级里,**同样不可见**,用户只会看到「焦点消失了」,得再按 35 下 Tab 才回到可见控件。同一份代码里 `MessageItem.vue:675/832` 与 `SidebarConvItem.vue:296` 的悬停操作行都写了 `focus-within:opacity-100`,说明项目本来就有这条约定,这里漏了。
- **置信度**:高(纯结构判断;刻度数量按模板里写死的步长推算)
- **建议**:最省事也最正确的一行:`.nav-rail:focus-within { opacity: 1; }` 且 `.nav-rail:focus-within .nav-rail-inner { pointer-events: auto; }`(在 tailwind.css 的 `.nav-rail.is-visible` 旁边加)。同时给刻度容器一个 `aria-hidden` 的取舍要想清楚:刻度本身是「跳到第 N 条」的可用入口,建议保留可聚焦 + 加上 `tabindex="-1"` 只在鼠标路径使用,或把整列收敛成一个「对话导航」按钮(抽屉里已有等价列表)。三选一,但不要让焦点落在看不见的东西上。

### [P3] 弹层 Esc 覆盖不全:5 个确认弹层 + 代码查看器 + HTML 预览都没有 Esc

- **位置**:`frontend/src/App.vue:2551`、`App.vue:2584`、`App.vue:2629`、`App.vue:2658`、`App.vue:2683`、`frontend/src/components/CodeBlock.vue:120`、`frontend/src/components/HtmlPreview.vue:82`
- **分类**:交互正确性 / 一致性
- **现象**:全库有 16 个组件各自注册了 `Escape`(BgTasksPanel / CollabPanel / PlanPanel / ContextPanel / ContextMenu / FontPicker / FormPanel / ModelPicker / SearchOverlay / SettingsModal / TextPreview / ImagePreview / EditMessageModal / ChatNavDrawer / Composer),但 App.vue 里 5 个 `.overlay` 确认弹层与 2 个查看层只挂了 `v-dismiss`(遮罩点空白关闭),没有键盘 Esc。
- **证据**:

  ```vue
  <!-- App.vue:2551-2558(同款 5 处:.overlay + v-dismiss,无 keydown 处理) -->
  <div v-if="pendingRevert" class="overlay" v-dismiss="() => (pendingRevert = null)">
    <div class="dialog w-[440px]" @click.stop>
      <div class="dialog-head">
        <span>回退到此回复</span>
        <button class="icon-btn" aria-label="关闭" @click="pendingRevert = null">
  ```

  ```vue
  <!-- CodeBlock.vue:120(代码全屏查看器:同样只有 v-dismiss) -->
  <div class="overlay" v-dismiss="() => (viewerOpen = false)">
  ```
- **为什么是问题**:同一套「模态弹层」在设置面板里 `Esc` 能关(`SettingsModal.vue:288`)、在上下文面板能关(`ContextPanel.vue:442`),偏偏在**最需要键盘确认的破坏性确认框**(回退/删除/关闭保护)里 `Esc` 无效。用户按 Esc 会以为「取消了」——尤其 `closeConfirm`(关闭保护)按 Esc 无效时,窗口不会关,但用户也不知道确认框还挂着。设计说明 §2/§6 没有把 Esc 写成全部弹层的统一约定,所以这属于「组件各自实现」造成的口径漂移。
- **置信度**:高
- **建议**:把 Esc 收进 `v-dismiss`(它是唯一的遮罩指令,已经在每个 `.overlay` 上):指令里同时绑一个 `keydown`(捕获阶段、`key === 'Escape'` 且无其它更高层弹层即调 close),或抽一个 `.overlay` 级的公共 `keydown.esc`。这样以后新弹层自动获得 Esc,不会再有第 14 个例外。

### [P3] 压缩进度浮层没有 Esc(与另外三个状态栏面板不一致)

- **位置**:`frontend/src/components/CompactProgress.vue:79`、`frontend/src/components/StatusBar.vue:473-479`
- **分类**:交互正确性 / 一致性
- **现象**:状态栏有 4 个可点开的浮层:协同面板(`CollabPanel.vue:273` 有 Esc)、任务面板(`PlanPanel.vue:36`)、后台任务(`BgTasksPanel.vue:49`)都有 Esc;只有压缩进度浮层(`CompactProgress`,从状态栏胶囊打开)只有遮罩 `v-dismiss`。
- **证据**:

  ```vue
  <!-- CompactProgress.vue:79-81(全文件无 keydown/Escape) -->
  <div v-if="!inline" class="fixed inset-0 z-30" v-dismiss="onClose" />
  ```
- **为什么是问题**:同一个位置、同一类浮层,3 个能用 Esc 关、1 个不能。用户学到的操作习惯在压缩进行中(最可能打开这个面板的时刻)失效。注意它还有「停止压缩」按钮(`CompactProgress.vue:152`),Esc 与「停止压缩」语义不同,只应关面板、不应取消压缩——实现时要按 `onClose` 而不是 `onCancel`。
- **置信度**:高
- **建议**:在 `CompactProgress.vue` 里补一个与 `BgTasksPanel.vue:49` 同款的 `onMounted/onBeforeUnmount` 窗口 `keydown`(仅 `!inline` 时绑),或统一走 §P3-1 的 `v-dismiss` 内置 Esc。

### [P3] 思考档位浮层只有鼠标可达:键盘聚焦只切高亮、不展开浮层

- **位置**:`frontend/src/components/ModelPicker.vue:369-370`、`ModelPicker.vue:383-384`、`ModelPicker.vue:126-135`、`ModelPicker.vue:250-256`
- **分类**:可达性
- **现象**:模型面板每行 `@mouseenter="hoverModel(...)"` 才把 `hoverState.show` 置 true;`@focus="branch = m"` 只切分支、不展开档位浮层。浮层 `v-if="open && hoverState.show"`。
- **证据**:

  ```vue
  <!-- ModelPicker.vue:362-372 -->
  <button … role="menuitem" @mouseenter="hoverModel(m, $event)" @focus="branch = m" @click="pickModel(m)">
  ```

  ```ts
  // ModelPicker.vue:126-135(hoverState.show 的唯一写入口)
  const hoverModel = (name: string, e: MouseEvent): void => {
    …
    hoverState.show = true;
  };
  ```
- **为什么是问题**:键盘/无鼠标用户只能「点模型 → 得到第二档默认」(`pickModel` 走 `defaultLevel`),**永远到不了「具体档位」这一层**:浮层不出现也就没有可聚焦的 `role="menuitemradio"`(`ModelPicker.vue:395-408`)。这是「模型 × 思考档位」两维选择里有一维对键盘用户不可达。
- **置信度**:高(浮层显示条件的两个因子都在代码里;`focus` 未触碰 `hoverState.show`)
- **建议**:`@focus="openFlyoutFor(m, $event)`——把 `hoverModel` 的定位逻辑抽成不依赖 `MouseEvent` 坐标的版本(用行元素的 `getBoundingClientRect()` 定位,`hoverModel` 里已有 `row.top/height` 的读法),`focus` 也调它;顺手在模型行的 `aria-haspopup`/`aria-expanded` 上补语义。

### [P3] `prefers-reduced-motion` 漏了一大批常驻动画(含「工具授权条」的呼吸点)

- **位置**:`frontend/src/styles/theme.css:296`、`theme.css:306`、`frontend/src/styles/tailwind.css:737`、`tailwind.css:788`、`tailwind.css:195`、`tailwind.css:205`、`tailwind.css:1952`、`frontend/src/components/ToolAskBar.vue:175`、`frontend/src/components/CollabPanel.vue:350/408`、`frontend/src/components/CompactProgress.vue:94`、`frontend/src/components/ContextPanel.vue:577/594/649`、`frontend/src/components/StatusBar.vue:297/405`
- **分类**:视觉规范 / 可达性
- **现象**:全库 10 块 `@media (prefers-reduced-motion: reduce)`(tailwind.css 8 块 + FormPanel + SidebarConvItem)覆盖了 drawer/ shimmer/ composer-breathe / tool-chip / fold-in 等,但漏了:`.stream-cursor` 与 `.wait-dot` 的 `dot-breathe`(theme.css 里**一块 reduce 都没有**)、`.step-meta .dot.running` 的 `tpulse`、`.proc-spin`、`.overlay`/`.dialog` 入场、`.set-toast` 入场,以及模板里直接用 Tailwind 默认 `animate-pulse`/`animate-spin` 的 13 处(其中包含工具授权条 `ToolAskBar.vue:175` 的 `ask-breathe`)。
- **证据**:

  ```css
  /* theme.css:294-307(同文件内无任何 prefers-reduced-motion 块) */
  border-radius: 50%;
  background: var(--status);
  animation: dot-breathe 1.2s ease-in-out infinite;
  }
  .wait-dot {
    …
    animation: dot-breathe 1.2s ease-in-out infinite;
  }
  ```

  ```css
  /* tailwind.css:737 —— 附近没有 reduce 块(本文件 8 块 reduce 见 497/819/839/858/986/1303/1316/1413) */
  .step-meta .dot.running { background: var(--status); animation: tpulse 1s infinite ease-in-out; }
  ```
- **为什么是问题**:`docs/前端界面设计说明.md` §2.4 的基线是「动效在 `prefers-reduced-motion` 下关闭」,`utils/layoutMorph.ts:24` 也实现了同一约定,所以这是一处**已经成文的基线只落到了一半**。漏掉的恰好是最显眼的常驻动画:流式光标一直在缩放(它就在正文末尾,持久可见)、等待圆点、运行中的工具点、各处 spinner。对前庭敏感用户来说「持续缩放的小圆点」比一次性入场动画更难受。实际影响等级不高(不是功能错),但基线要么改要么补齐。
- **置信度**:高(逐条 grep 交叉验证:`animation:` 命中 33 处、`prefers-reduced-motion` 命中 10 处、`animate-pulse|animate-spin|animate-[` 命中 13 处,可重跑复核)
- **建议**:在 `theme.css` 加一块全局兜底:`@media (prefers-reduced-motion: reduce){ *,*::before,*::after{ animation-duration:0.001ms !important; animation-iteration-count:1 !important; transition-duration:0.001ms !important } }`,再把「必须保留提示性」的那几个(光标、运行点)改成静态可见形态(例如把缩放换成固定不动但颜色更亮)。用兜底块比逐个补 8 处更不容易再漏。

### [P3] 所有 Toast 一律用绿色勾图标:错误/失败提示也是「成功」的样子

- **位置**:`frontend/src/components/Toast.vue:32-40`
- **分类**:视觉规范 / 状态反馈
- **现象**:`Toast` 只有 `message: string | null` 一个 prop,图标写死 `<CheckIcon style="color: var(--success)" />`;而宿主用它承载的文案里相当一部分是失败:`` `标题生成失败:${res.error}` ``(App.vue:1050)、`'附件保存失败'`(App.vue:2025)、`` `打开所在位置失败` ``(App.vue:2037)、`` `已把粘贴内容存为 …` `` vs `` `保存粘贴内容失败` ``(useAttachments.ts:240/242)、`'当前为浏览器预览模式,不支持添加附件'` 等。
- **证据**:

  ```vue
  <!-- Toast.vue:32-40 -->
  <div v-if="state" class="fixed top-[52px] right-4 z-[100] bg-bg border border-border rounded-lg shadow-[0_4px_16px_rgba(0,0,0,0.35)] px-3.5 py-2.5 text-[13px] flex items-center gap-2 animate-[toast-in_0.25s_ease]" …>
    <CheckIcon style="color: var(--success)" />
    <span>{{ state.text }}</span>
  </div>
  ```
- **为什么是问题**:`✓` 是「成功」的通用符号,配上「保存失败」这种文案会造成一瞬的误读(尤其是扫视状态栏的习惯)。同一份代码里 `SettingsModal.vue:161` 的 `showToast(text, ok)` 已经区分了 ok/fail,说明这个需求是存在的,只是全局 Toast 没跟上。
- **置信度**:高
- **建议**:`toastMsg(msg, kind?: 'ok'|'err')`,失败类调用点传 `'err'`,图标换成 `ErrorIcon` 并用 `var(--error)`(或干脆失败时不配图标)。也可以偷懒按文案后缀判定,但不建议——那会把语义塞进字符串。

### [P3] Toast 没有 `pointer-events-none`,显示期间挡住面板顶栏右侧的按钮

- **位置**:`frontend/src/components/Toast.vue:35`、`frontend/src/components/ChatPane.vue:202-228`
- **分类**:交互正确性
- **现象**:Toast 是 `fixed top-[52px] right-4 z-[100]`,无 `pointer-events-none`;面板顶栏是 `h-12`(占 y=42~90),右侧正是「上下文 / 工作区(拆分按钮)」等 `z-20` 的按钮。
- **证据**:

  ```vue
  <!-- Toast.vue:35:z-[100]、top-[52px]、无 pointer-events-none -->
  <div v-if="state" class="fixed top-[52px] right-4 z-[100] bg-bg border border-border rounded-lg shadow-[0_4px_16px_rgba(0,0,0,0.35)] px-3.5 py-2.5 text-[13px] flex items-center gap-2 animate-[toast-in_0.25s_ease]" …>
  ```

  ```vue
  <!-- ChatPane.vue:202-228(顶栏右侧按钮,位置与 Toast 重叠) -->
  <div class="flex-none relative z-20 flex items-center gap-2.5 px-2.5 h-12">
    …
    <button class="pane-btn" … aria-label="上下文" @click="ctxPanelOpen = true">
  ```
- **为什么是问题**:Toast 每次出现占 2.6s,期间那 200×40px 的矩形范围内的点击落到 Toast 上(没有任何反应),用户会觉得「点了没反应」——恰好在「刚提示完某事、马上去点右上角」这个高频时序下(例如刚复制完就看到提示、接着点上下文)。几何上是确定的,但影响限于 2.6s 窗口,故列 P3。
- **置信度**:中(位置可算,但 Toast 宽度随文案变化,重叠面积需实际渲染确认;§4 有对应复核项)
- **建议**:`pointer-events-none` 加在 `Toast.vue:35` 的根 div 上(它没有交互元素,本来就不该吃点击)。

### [P3] 死代码 + 误导注释:`settingsShortcut` 的监听还在,但设置面板里的录制入口已被删除

- **位置**:`frontend/src/App.vue:2212-2229`、`frontend/src/composables/useSettings.ts:35`、`frontend/src/types.ts:503-504`、`types.ts:583`(对照:`frontend/src/components/SettingsModal.vue:1050-1073` 的「快捷键」小节只有 Ctrl+B/N/,三行)
- **分类**:死代码 / 文档不符
- **现象**:`App.vue` 仍注册 `onCustomKey`,按 `settings.settingsShortcut`(默认 `Ctrl+Alt+K`)开关设置面板,注释写「可在设置面板录制」;但设置面板的「快捷键」小节只列 Ctrl+B / Ctrl+N / Ctrl+,**既没有录制控件,也不显示这个键**。
- **证据**:

  ```ts
  // App.vue:2212-2229(节选)
  /** 自定义快捷键(打开/关闭设置,可在设置面板录制) */
  const onCustomKey = (e: KeyboardEvent) => {
    const sc = settings.value.settingsShortcut;
    if (!sc?.code) return;
    if (e.code !== sc.code) return;
    …
    settingsOpen.value = !settingsOpen.value;
  };
  ```

  ```ts
  // composables/useSettings.ts:35
  settingsShortcut: { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' },
  ```
- **为什么是问题**:①`git log -S settingsShortcut` 显示录制 UI 在 `f2619f6 fix(settings): 移除自定义快捷键录制行(触发键与恢复默认按钮)及其无用的录制逻辑与样式` 里被删掉,但**同一批「无用逻辑」在 App.vue 里没删**——注释说「可在设置面板录制」现在是假的;②用户按下 Ctrl+Alt+K 会意外开关设置,而界面上没有任何地方能查到或改掉这个键(隐藏快捷键);③`SettingsModal.vue:1050-1073` 的快捷键表也漏了 Ctrl+Alt+P(性能埋点快照,`utils/perfProbe.ts:413`)。
- **置信度**:高(git 记录 + 控件清单均可核实)
- **建议**:二选一并做完整:要么删(`onCustomKey` + `settingsShortcut` 字段 + types),要么把录制行恢复并加进快捷键说明表。顺手把 Ctrl+Alt+P 补进 `SettingsModal.vue:1050-1073`。

### [P3] 上下文占用的 tooltip 只在「正常」态给口径明细,接近/超限时反而丢掉

- **位置**:`frontend/src/components/StatusBar.vue:381-391`
- **分类**:状态一致性 / 文案
- **现象**:三态 `title` 是三元链:`over` 只给「已达压缩阈值 X%」,`warn` 只给「当前 X% / 阈值 Y%」,**只有 ok 分支**才拼 `budgetDetail`(固定开销 / 消息预算 / 本轮估算)和「模型未收录于内置上下文表,窗口按默认 128K 估算」的提示。
- **证据**:

  ```vue
  <!-- StatusBar.vue:384-391 -->
  :title="
    ctxState === 'over'
      ? `上下文占用已达压缩阈值 ${Math.round(compressThreshold)}%,继续对话将自动压缩旧消息`
      : ctxState === 'warn'
        ? `上下文占用接近压缩阈值(当前 ${Math.round(pct)}% / 阈值 ${Math.round(compressThreshold)}%)`
        : `上下文占用 ${fmtTokens(lastIn)} / ${fmtTokens(limit)}(${Math.round(pct)}%)` +
          (estimated ? `\n模型未收录于内置上下文表,窗口按默认 128K 估算——可在设置「模型」→ 模型列表里为该模型填写输入上下文` : '') + budgetDetail
  "
  ```
- **为什么是问题**:用户最想知道「为什么这么快就满了 / 这 60% 里都是什么」的时刻,正是 warn/over;此时 tooltip 反而比正常态信息更少(少了「本轮估算」「固定开销」「是否按 128K 估算」)。如果模型窗口走了 128K 兜底,超限态也不会提示去填真实窗口——而那是唯一能立刻消除误判的动作。
- **置信度**:高
- **建议**:三态统一为「状态行 + 口径行」:每支三元都把 `(estimated ? … : '') + budgetDetail` 拼上,只在首行区分 over/warn/ok。

### [P3] 状态栏「压缩上下文」提示胶囊与可点的「压缩中」胶囊同款配色,但点不动

- **位置**:`frontend/src/components/StatusBar.vue:460-472`(可点)、`StatusBar.vue:482-490`(不可点)
- **分类**:交互正确性 / 视觉规范
- **现象**:两者都是 `h-[17px] px-2.5 rounded-full bg-status text-white text-[11px] font-semibold flex items-center gap-1`,同样带 `CompressIcon`;区别只有前者是 `<button>` + `cursor-pointer` + `aria-haspopup="dialog"`,后者是 `<span>`。
- **证据**:

  ```vue
  <!-- StatusBar.vue:460-472(可点) -->
  <button … class="h-[17px] px-2.5 rounded-full bg-status text-white text-[11px] font-semibold flex items-center gap-1 tracking-[0.02em] tabular-nums cursor-pointer" …>
    <CompressIcon />
    <span>{{ runLabel }}</span>
  </button>

  <!-- StatusBar.vue:483-490(不可点,视觉几乎一致) -->
  <span v-if="!showRun && ctxState === 'over'"
        class="h-[17px] px-2.5 rounded-full bg-status text-white text-[11px] font-semibold flex items-center gap-1 tracking-[0.02em] tabular-nums"
        title="上下文占用已达阈值,继续对话将自动压缩旧消息">
    <CompressIcon />
    压缩上下文
  </span>
  ```
- **为什么是问题**:同一位置、同一形状、同一主色块,一个点得开一个点不开——用户点了「压缩上下文」没反应会以为程序卡住。状态栏 4 个可展开指示器(协同/进度/后台任务/压缩进度)都是 `sb-btn cursor-pointer hover:bg-hover-overlay`,只有它不符合。
- **置信度**:高
- **建议**:要么做成真按钮(点开解释「为什么现在会自动压缩 / 还剩多少余量」),要么降级成非按钮外观(`text-warning` 文字或 `sb-btn cursor-default` + 小圆点),把「实心主色块 = 可点」这个视觉承诺守住。

### [P3] 气泡右键菜单吞掉原生菜单,却没有「复制选中文本」——选中一段后右键只能复制整条

- **位置**:`frontend/src/components/MessageItem.vue:573-601`
- **分类**:交互正确性
- **现象**:气泡内 `contextmenu` 一律 `preventDefault()` 换成自绘菜单,菜单项固定为 3 项(用户)/6 项(AI),第一项永远是「复制」= 整条消息全文(`handleCopy` → `segmentsToFullText`)。
- **证据**:

  ```ts
  // MessageItem.vue:573-601(节选)
  const onBubbleContextMenu = (e: MouseEvent) => {
    e.preventDefault();
    ctxX.value = e.clientX;
    ctxY.value = e.clientY;
    ctxOpen.value = true;
  };

  const ctxItems = computed<ContextMenuItem[]>(() => {
    const copy: ContextMenuItem = { key: 'copy', label: copied.value ? '已复制' : '复制', onSelect: handleCopy };
    …
  ```
- **为什么是问题**:气泡正文是可选中文本(长 AI 回答里复制一段代码/一段结论是高频操作)。接管右键后,用户选中 3 行 → 右键「复制」→ 得到整条 5000 字回复,而浏览器原生的「复制」(只复制选区)已不可用;只能改用 Ctrl+C。菜单里加一项「复制选中文本」成本很低。
- **置信度**:高
- **建议**:`window.getSelection()?.toString()` 非空时,把第一项换成「复制选中文本」(并在菜单顶部加一行选中片段预览),`copy` 退第二项;或在有选区时不清 `preventDefault`。

### [P3] 状态栏的 `max-[760px]` / `max-[560px]` 响应式类在最小窗口 920×640 下永不生效

- **位置**:`frontend/src/components/StatusBar.vue:293`、`StatusBar.vue:328`、`StatusBar.vue:351`、`StatusBar.vue:374`、`StatusBar.vue:395`、`StatusBar.vue:429`、`StatusBar.vue:432`;对照 Go 侧 `main.go:33-34`(MinWidth 920 / MinHeight 640)
- **分类**:死代码 / 边界布局
- **现象**:状态栏用 `max-[760px]:hidden`、`max-[560px]:hidden`、`max-[760px]:w-11` 藏标签/缩进度条,但窗口最小宽度写死 920(且 `window_state.go:27-28` 的恢复兜底也按 920),这两个断点不可能命中。
- **证据**:

  ```vue
  <!-- StatusBar.vue:293 / 395(同类共 7 处) -->
  <span class="tracking-[0.02em] max-[760px]:hidden sb-t">协同</span>
  …
  <span class="relative w-16 h-1.5 rounded-full bg-progress-track flex-none overflow-hidden max-[760px]:w-11 max-[560px]:hidden sb-shape">
  ```

  ```go
  // main.go:33-34
  MinWidth:  920,
  MinHeight: 640,
  ```
- **为什么是问题**:两层含义。①这些类永远是死代码,维护者以为「窄窗口会自动收起标签」,实际上 920px 下状态栏要同时摆下 工作区名 / 协同 / 进度 / 后台任务 / 消息数 / 上下文占用+进度条+阈值 / 缓存命中 / tokens / 压缩胶囊(共 9 组,其中 6 组带 `sb-num` 对齐元素),没有任何重叠保护;②真需要窄窗口降级时,应该用 ≥920 的断点(例如 `max-[1040px]`)或 `flex-wrap`/`min-w-0` 的收缩策略。本次**未**在 920×640 下实测是否溢出(见 §4 复核项 6),所以这里只报「断点取值不可能命中」这个确定的事实。
- **置信度**:中(死代码部分是高的;「920 下是否真溢出」未运行验证)
- **建议**:把断点改到真实可达区间(先量 920px 的实际占用宽度),或干脆删掉这批类改为「可压缩项 + `min-w-0 truncate`」;`compactlab_test.go:304` 里已经留了「窄窗口 920x640 下面板不能跑出视口」的备注,建议把它落成 e2e 断言。

### [P3] `FontPicker` 的遮罩用 `@mousedown` 而非 `v-dismiss`(与其它浮层口径不一致)

- **位置**:`frontend/src/components/FontPicker.vue:165`;对照 `frontend/src/components/SettingsModal.vue:1175`(`.mm-combo-mask` 用的是 `v-dismiss`)
- **分类**:视觉规范 / 一致性
- **现象**:字体选择面板的透明遮罩写 `@mousedown="closePanel"`,而同类的模型组合框遮罩已改成 `v-dismiss`。
- **证据**:

  ```vue
  <!-- FontPicker.vue:165 -->
  <div class="fp-mask" @mousedown="closePanel"></div>
  ```
- **为什么是问题**:`AGENTS.md` 的硬约束是「遮罩关闭只用 `v-dismiss`(不要 `@click`)」。这里遮罩与面板是兄弟节点(`fp-mask` 覆盖全屏、面板在其上),所以**没有**拖选误关的实际风险(风险正是 v-dismiss 要防的那一类),因此严重度低。但它让「所有遮罩都挂 v-dismiss」这条可机械校验的约束出现例外,以后 grep `v-dismiss` 做审计会漏掉这个浮层。
- **置信度**:高
- **建议**:改成 `v-dismiss="closePanel"`(它内部本来就是「按下和抬起都在遮罩上才算单击」,比 `@mousedown` 更严格)。`ContextMenu.vue:108` 的 `@mousedown="close" @contextmenu.prevent="close"` 是右键菜单的特例(需要右键也关),可保留但在注释里写明为何是例外。

### 承上一轮已报、本次独立复核仍然存在(仅登记,不重复展开)

| # | 位置 | 现状 |
| --- | --- | --- |
| 1 | `App.vue:2645`/`App.vue:2670` 的 `bg-[var(--bg-soft,rgba(128,128,128,0.06))]`、`SidebarConvItem.vue:516-556`、`ActButton.vue:21`、`TopBar.vue:96`、`MessageList.vue` 的 `hover:bg-[#2b8fd6]`、9 处 `shadow-[0_8px_28px_rgba…]` | 仍在(`raw/frontend.md` 规范汇总表 1-9 行;行号已按 HEAD 重定位) |
| 2 | `ChatPane.vue:268-270` 打开方式下拉 `absolute right-0 top-full` 无纵向钳制 | 仍在(同上第 5 行) |
| 3 | `ModelPicker.vue:355` 模型主面板 `absolute right-0 bottom-full` 未做视口钳制 | 仍在(同上第 6 行) |
| 4 | `App.vue` 循环检测用 `window.confirm` 阻塞主线程 | 仍在(`raw/frontend.md` 的 P2) |
| 5 | `App.vue:357` 注释与 `const` 挤在同一行;`SettingsModal.vue:219-225` `.then` 缺 `?.` | 仍在(同上第 10/11 行) |
| 6 | 性能类(`App.vue` 事件 switch 单文件、全树重渲染、`MODEL_CONTEXT_TABLE` 双份) | 归性能/架构维度,此处不提 |

## 3. 值得肯定的设计

1. **圆角与遮罩两条硬约束是真守住了**:全库 `rounded-[…]` 零命中,组件只用 `rounded-xs/ctrl/card/modal/full` 或 `var(--xs-radius/--ctrl-radius/--card-radius/--modal-radius)`;13 个 `.overlay`/浮层全部 `v-dismiss`,没有一处 `@click.self`;`scroll-behavior` 只在注释里出现过一次。这两条最容易被「顺手写个 inline 值」破坏,目前没破。
2. **`v-dismiss` 的语义比原生 click 更严格**:`directives/overlayDismiss.ts` 判断「按下与抬起都在遮罩上」才算单击——从浮层里拖选文本到外面松手不会关闭弹层。这正是 `@click.self` 抓不到的那类误关,说明这个指令是按真实踩坑写的。
3. **首屏骨架的抗闪烁处理**(`index.html:19-58`):注释解释得很清楚——只画外壳分层色块、**不画占位横条**(避免被读成「假加载进度」),靠 `localStorage` 里的 `wrc-theme` 在 Vue 挂载前预设 `data-theme`,并对浅色主题写了明度镜像。这是「先想清楚这层壳承担什么语义」而不是堆骨架屏。
4. **状态栏口径的自解释**:`.sb-t/.sb-shape/.sb-num` 把「数字位按图标居中对齐」这一条最易碎的规则收进 CSS 令牌而不是每个组件手写 `top-[1.5px]`;每个指示器的 `title` 都写明口径(缓存命中的「(含协同 agent)」、tokens 的「输入 X / 输出 Y」、消息数的「当前对话共 N 条消息 · HH:MM」),空状态也有独立文案(`'尚未创建工作区'`/`'尚未创建对话'`/`'当前对话没有后台任务'` + 一行解释),`docs/前端界面设计说明.md` §7 的清单基本能一一对上。
5. **上一轮 P2-27 的修复确实到位**:`useStreamPlayer.ts:412-438` 的 rAF 兜底收尾(按剩余字数估 3~15s,到点走 `onPlayComplete` 而非 `fastFinish`,注释写明「不能用 fastFinish —— 那是停止/异常语义」)读起来是理解了这个 bug 才写的,不是贴着测试改的。同样地,P2-1 的 `recoverLostGuidance`(在 `done`/`error` 分支内联 `ev.lostGuidance`,`App.vue:1229/1254`)与 P2-5 的 `stopAll` 也都落到了位。
6. **错误与空状态的文案质量**:「循环检测」「引导没能进入本轮回复,已改为排队发送」「已是最后一条回复,无需回退」「这条回复之后已有新内容,无法继续;请用『重新生成』」「该回复没有对应的代码版本,只回退对话(工作区文件不动)」——都在解释「为什么不能做」和「接下来该点哪」,没有裸错误码或占位文案(TODO/FIXME 全库零命中)。

## 4. 复核请求(给二次校验者)

| # | 结论编号 | 需要复核什么 | 最快验证方法 |
| --- | --- | --- | --- |
| 1 | P2「未定义颜色令牌」 | 确认 Tailwind v4 对 `text-danger`/`bg-input`/`bg-app` 真的**不生成 CSS**(而不是走 fallback 变成某个默认色) | 跑一次 `cd frontend; npm run build`,在 `dist/assets/*.css` 里 grep `.text-danger{`/`.bg-app{`/`.bg-input{`——零命中即成立;或在 devtools 里看协同面板出错胶囊的 computed color 是否等于 `--text-secondary` |
| 2 | P2「Toast 相同文案不弹」 | 确认宿主没有在别处把 `toast` 置 `null`(我只看到 `useUiDialogs.ts:23-25` 一处赋值;`App.vue:2512` 是 `<Toast :message="toast" />`) | 全库 grep `toast\.value\s*=`;再实际连点两次同一个排队项的「×」(两次都应是 `'已移出排队'`),看第二次有无提示 |
| 3 | P2「忙的两套口径」 | 确认 `done` 到播放结束期间输入区 div 上的 `streaming` 取值确实是 `false`、而 `convBusy()` 是 `true` | 只看两处即成立:`App.vue:328-330` 与 `useSendQueue.ts:70-74`。运行验证:在 `App.vue:1234` 与 `onPlayComplete` 各打一条时间戳日志,比较 `SendQueue` 头部文案出现「上一轮已结束」的时刻是否落在两者之间 |
| 4 | P2「导航刻度焦点不可见」 | 确认 `.nav-rail` 的 `opacity:0` 会不会被任何 `:focus-visible`/`focus-within` 规则覆盖(我只在 tailwind.css 全文 grep 到 `.nav-rail.is-visible`) | 打开一个 30+ 条消息的对话,只用 Tab 一路从侧栏按进消息区,数一数是否出现「焦点消失若干次」;或直接看 devtools 里 `.nav-rail:focus-within` 是否命中样式 |
| 5 | P3「Esc 覆盖」 | 确认这 5 个确认弹层确实没有祖先级 keydown 处理(`App.vue` 的全局 key 只有 `onKeyB`/`onGlobalKey`/`onCustomKey`,都不处理 Esc) | 打开设置→回退确认框(有 `hasCode` 的回复)->按 Esc,看是否关闭;同样试 HtmlPreview 与「查看代码」全屏层 |
| 6 | P3「状态栏断点」 | 我在 920×640 下**没有**实测是否溢出,请补一次 | 把窗口拖到最小(920×640)、打开一条带上下文占用+缓存命中+tokens+压缩胶囊的对话,截图看状态栏是否有重叠/被裁;这也正好落实 `compactlab_test.go:304` 那条备注 |
| 7 | P3「Toast 遮挡点击」 | Toast 的实际宽度随文案变化,请确认它是否真盖住顶栏「上下文/工作区」按钮的可点区域 | 触发一条较长文案的 toast(如「已加入排队(第 1 条),本轮回复结束后自动发送」),在它显示的 2.6s 内点被它盖住的位置,看是否落到 Toast 上(devtools 高亮 `z-[100]` 的 div) |
| 8 | P3「死代码 settingsShortcut」 | 确认 `onCustomKey` 仍在被注册(不是遗留未挂的函数),以及设置里确实无任何录制 UI | `grep -n 'onCustomKey' frontend/src/App.vue` 看 `addEventListener`;再在设置面板的「快捷键」小节里数行数(我读到的 1050-1073 只有 3 行) |

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 0 |
| P2 | 4 |
| P3 | 13 |

> 另有「承上一轮已报、本次复核仍未修」6 条(1 张登记表,不计入上述统计);上一轮已修的 P2-27、P2-1(frontend 部分)、P2-5(frontend 部分)本次做了独立验证,均已到位,不再重报。
> 本次审查全程只读:除本报告外未新建/修改任何文件;未执行 `npm install` / `npm run build` / `vue-tsc` / `wails build`,未启动任何 dev server。
