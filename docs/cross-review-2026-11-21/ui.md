# UI 与交互建议 审查发现

> 审查时间 2026-11-21。只报告有当前代码证据的可修问题；已排除历史报告（性能审查 2026-11-20）结论中"已修复/已实测排除"的项，本域不涉及这些根因。
> 对比度按 WCAG 2.1 相对亮度公式手算（sRGB：c≤0.04045 时 c/12.92，否则 ((c+0.055)/1.055)^2.4），正常文字阈值 4.5:1，大字/图形 3:1。

## F1 深色主题次要文字对比度不足（2.9:1），大量说明/占位/时间文字不可读

- 位置: frontend/src/styles/theme.css:11
- 类别: ui
- 严重度: P2；置信度: high
- 证据:
  - `frontend/src/styles/theme.css:11`：`  --text-secondary: #666666;`（深色主题值）；`:50` 浅色主题 `  --text-secondary: #717171;`
  - `frontend/src/styles/tailwind.css:14`：`  --color-text-secondary: var(--text-secondary);`
  - 该令牌被大量小字号文本使用：`tailwind.css:121` `  .qs-input::placeholder { color: var(--text-secondary); }`、`tailwind.css:176` `  .set-hint { @apply text-[11px] text-text-secondary mt-1 leading-normal; }`、`tailwind.css:192` `  .hint { @apply text-[0.85em] text-text-secondary tracking-[0.01em]; }`、`tailwind.css:281` `.sb-btn`（`text-text-secondary text-[11px]`，状态栏整排）；组件层同样使用该令牌，如 `frontend/src/components/TopBar.vue:39` `      class="flex-none max-w-[38vw] truncate text-[13px] leading-none text-text-secondary select-none"`（工作区名）、`frontend/src/components/SearchOverlay.vue:77` `      <div v-if="!query.trim()" class="px-3 py-10 text-center text-[13px] text-text-secondary">输入关键词搜索消息内容</div>`、`frontend/src/components/Composer.vue:912` token 预估条。
  - 手算对比度：#666666 / #1E1E1E = **2.90:1**；#666666 / #252526（侧栏）= **2.67:1**；#666666 / #222933（`--default` 输入框底）= **2.55:1**。浅色：#717171 / #FFFFFF = 4.88:1，但 / #F3F3F3（侧栏）= **4.40:1**、/ #ECECEC（`--default`）= **4.13:1**，也低于 4.5:1。
- 触发条件: 深色主题（默认）下，任何设置项说明、输入框占位提示、状态栏、消息时间、搜索空态、步骤预览等 11~13px 次要文字；浅色主题在侧栏/输入框底色上同样触发。
- 影响: 次要信息（设置项解释、快捷键提示、token 预算、时间戳）在深色主题下几乎不可读：2.9:1 低于 3:1，连图形对象阈值都不到；用户看不清"这个开关是干什么的""输入框该填什么"，只能靠点开猜。这是全局 token 一个问题放大到全界面。
- 建议: 只改两个 token 值即可全局生效——深色 `--text-secondary` 提到 `#8C8C8C`（/ #1E1E1E ≈ 4.96:1、/ #252526 ≈ 4.5:1），浅色提到 `#6B6B6B`（/ #ECECEC ≈ 4.51:1、/ #FFFFFF ≈ 5.33:1）；同时把 `.qs-input::placeholder` 单独再压一级不透明度（占位文本允许低对比，但不要用同一个值）。
- 验证方法: 读 theme.css:11/50、tailwind.css:14/121/176/192/281；任取一个颜色组合用 WCAG 公式复算；`wails dev` 深色主题打开设置面板，肉眼对比「设置项说明」与正文。

## F2 弹窗可访问性基座缺失，且 Esc 行为不统一（有的关不掉、有的误关损失草稿）

- 位置: frontend/src/App.vue:2259
- 类别: ui
- 严重度: P2；置信度: high
- 证据:
  - App 内 4 个确认框都是裸 `.overlay + .dialog`，无 `role="dialog"`/`aria-modal`/初始焦点/焦点陷阱/无 Esc：`frontend/src/App.vue:2259` `<div v-if="pendingRevert" class="overlay" @click="pendingRevert = null">`、`:2260` `    <div class="dialog w-[440px]" @click.stop>`；同构的还有 `:2290`（删除对话）、`:2315`（exe 确认）、`:2335`（关闭保护）。
  - HTML 预览同样无 Esc：`frontend/src/components/HtmlPreview.vue:82` `    <div class="overlay z-[100]" @click="onClose">`；代码查看弹层同样：`frontend/src/components/CodeBlock.vue:120` `    <div class="overlay" @click="viewerOpen = false">`（该文件无 keydown 监听）。
  - 反例（说明这是可实现的）：`TextPreview.vue:55` `  if (e.key === 'Escape') props.onClose();`；`SearchOverlay.vue:31` 同。
  - 误关：`SettingsModal.vue:252` 注释「Esc 关闭：优先关闭 MCP 编辑子弹窗（若打开），否则关闭整个设置面板」，但 `:259-260` 只判 `mcpModalOpen`：`      if (mcpModalOpen.value) {` / `        mcpModalOpen.value = false;`——`:1874` 的 `v-if="modelEditOpen"` 模型编辑子层没有分支，在其中按 Esc 会直接把整个设置面板关掉，`modelEditDraft`（名称/上下文/图片视频标记，未点「保存」不会落盘）随之丢弃。
  - 设置主面板也缺 `role`/焦点陷阱：`SettingsModal.vue:880-881` `  <div v-if="open" class="overlay" @click="onClose">` / `    <div class="dialog settings-dialog" @click.stop>`（只有 `:892` 的 tablist 有 role）。
- 触发条件: 键盘用户打开任一确认框/预览/设置，Tab 键会从弹窗内走到被遮住的背景（侧栏、输入框）；在设置 →「模型」→ 编辑模型弹层里按 Esc（用户想取消子层）会关闭整个设置并丢失未保存编辑。
- 影响: 弹窗不是模态语义，屏幕阅读器不会宣告"对话框"，焦点可能落到遮罩后的按钮上；4 个不可逆确认框（回退/删除/exe/关闭）只能鼠标点，Esc 习惯失效；模型编辑草稿丢失是稳定可复现的数据丢失（仅该弹层内）。
- 建议: 抽一个统一 `Modal.vue`（`role="dialog" aria-modal="true"` + 打开时 focus 首个可聚焦元素 + Tab 循环 + Esc 回调 + 关闭后回焦触发元素），把 App 4 个确认框、SettingsModal/TextPreview/EditMessage/HtmlPreview/CodeBlock 预览都换过去；子层弹窗各自注册 Esc 并在父层 Esc 之前消费（SettingsModal 的 Esc 分支改为「先 modelEditOpen 再 mcpModalOpen 再 onClose」）。
- 验证方法: 读 App.vue:2258-2356、HtmlPreview.vue:80-100、CodeBlock.vue:119-150、SettingsModal.vue:252-269/880/1874；运行时在设置里打开模型编辑弹层按 Esc，观察设置面板整体关闭。

## F3 全局 Toast 一律显示绿色对勾、无 aria-live，失败信息被当成成功且 2.2s 后不可追

- 位置: frontend/src/components/Toast.vue:33
- 类别: ui
- 严重度: P2；置信度: high
- 证据:
  - `frontend/src/components/Toast.vue:38` `    <CheckIcon style="color: var(--success)" />`——无论 message 内容，图标恒为成功绿勾；根节点 `:33-35` `  <div` / `    v-if="state"` / `    class="fixed top-[52px] right-4 z-[100] ..."` 无 `role="status"`/`aria-live`。
  - 自动消失：`:11` 注释「2.2s 后淡出并移除」，`:19` `    }, 2200);`、`:22` `    }, 2600);`，且只有单条 `state`（新消息直接覆盖上一条）。
  - 失败信息确实走这里，例如 `frontend/src/App.vue:1843` `    toastMsg('附件保存失败');`、`:1855` `    toastMsg('打开所在位置失败');`、`:896` `        toastMsg('标题生成失败:调用出错');`、`:1384` `    toastMsg('这条回复之后已有新内容,无法继续;请用「重新生成」');`；附件保存失败时无重试入口。
- 触发条件: 任意失败路径（保存附件失败、打开位置失败、标题生成失败、回退/继续被拒绝等）；用户正在看别处或屏幕阅读器用户时。
- 影响: 失败被绿勾+"已保存"式观感掩盖，用户以为操作成功；2.2s 后文本消失且不可复制、不可重试；读屏软件完全不会播报（无 live region），错误等于静默丢失。
- 建议: Toast 增加 `kind: 'success' | 'error' | 'info'`（图标/颜色按 kind，error 用 `var(--error)` 并延长到 5s 或需手动关闭）；根节点加 `role="status" aria-live="polite"`（error 用 `role="alert"`）；失败文案里的补充信息（路径、原因）保留可选中，并提供「重试」按钮回调（如附件保存失败时重开保存对话框）。
- 验证方法: 读 Toast.vue 全文、App.vue:1843/1855/896；`wails dev` 下制造一次附件保存失败（取消保存对话框或只读目录），观察绿勾 + 2.2s 消失且无重试。

## F4 角色标签/悬停色硬编码绕过主题令牌，深色下 10px 标签对比度 3.2~3.7:1 不达标

- 位置: frontend/src/components/SearchOverlay.vue:89
- 类别: ui
- 严重度: P3；置信度: high
- 证据:
  - `frontend/src/components/SearchOverlay.vue:89` `              :class="h.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"`（配合 `:88` `class="flex-none text-[10px] leading-4 rounded px-1.5"`）
  - 同一份色值复制在 `frontend/src/components/ChatPane.vue:281` `              :class="m.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"`
  - 其它绕过主题的硬编码：`frontend/src/components/MessageList.vue:558` `hover:bg-[#2b8fd6] hover:scale-[1.06]"`（滚动到底部按钮）；`frontend/src/components/TopBar.vue:63` `  <button class="icon-btn w-10 hover:bg-[rgba(255,0,0,0.8)] hover:text-white" aria-label="关闭" @click="close">`；`frontend/src/components/ActButton.vue:21` `      danger ? 'hover:bg-[rgba(255,0,0,0.12)] hover:text-error' : '',`。
  - 手算（rgba 与底色混合后取实色）：深色主题 #2484a1 on rgb(30,47,39) = **3.28:1**；浅色主题 #1E8E5A on rgb(221,238,230) = **3.44:1**；#007ACC on rgba(0,122,204,0.15) 深色 3.16:1 / 浅色 3.72:1。10px 文字需 4.5:1。
- 触发条件: 打开搜索面板或「对话导航」浮层，每条命中的「我/AI」10px 角色标签；深浅两套主题都触发（色值是浅色主题取值硬编码，深色下只当淡底用）。
- 影响: 角色标签是最短的一条 UI 信息（1 个字），却正好卡在对比度下限之下，弱视/低亮度屏幕上看不清；硬编码还导致以后调整主题令牌时这两处不跟随（同类控件两套观感）。
- 建议: 用 `theme.css` 里加两个语义令牌如 `--chip-user-bg` / `--chip-ai-bg`（`color-mix(in srgb, var(--status) 15%, transparent)` 等）并在 `@theme inline` 暴露，两处统一改成 `bg-[var(--chip-user-bg)]`；标签字号从 10px 提到 11px 并加深文字（直接用 `--status`/`--success` 的深色加深版）；`hover:bg-[#2b8fd6]` 换成 `color-mix(in srgb, var(--status) 85%, white)` 或令牌，TopBar 关闭按钮红色同样走令牌。
- 验证方法: 读 SearchOverlay.vue:86-90、ChatPane.vue:279-282；grep `#`/`rgba(` 于 components 复现清单；按公式复算上述三组对比度。

## F5 「减少动效」覆盖不完整：流式呼吸点/弹窗入场/消息入场仍在动

- 位置: frontend/src/styles/theme.css:216
- 类别: ui
- 严重度: P3；置信度: high
- 证据:
  - `frontend/src/styles/theme.css:216` `  animation: dot-breathe 1.2s ease-in-out infinite;`（`.stream-cursor`，流式中每个气泡末尾常驻）；`:225` `  animation: dot-breathe 1.2s ease-in-out infinite;`（`.wait-dot`，空态等待点）。
  - `frontend/src/styles/tailwind.css:153` `    animation: overlay-in 0.25s ease;`、`:158` `    animation: dialog-in 0.25s ease;`（所有弹窗入场，含设置/预览/确认框）；`tailwind.css` 中 `@keyframes msg-in`（:1892）、`toast-in`（:1897）同样未加 reduce 分支。
  - 对照：项目其它动效已逐条处理，例如 `tailwind.css:580` `  @media (prefers-reduced-motion: reduce) {`（只关 `.tool-text-shimmer`）、`:600` 只关 `.composer-busy`、`:1104` 只关 `.round-think > .step`、`SidebarConvItem.vue:495` 关标题跑马灯——即做法已有，只是没覆盖到上面几处。
- 触发条件: 系统开启「减少动画」后使用应用：每次打开弹窗仍有 0.25s 缩放/淡入；流式回复期间光标小球以 1.2s 周期无限缩放闪烁；等待首字时同样无限闪。
- 影响: 前庭功能敏感用户（Windows 辅助功能里的关闭动画是系统级承诺）仍被无限呼吸动画持续刺激；说明该偏好只被部分尊重，用户无法预期哪些动画会停。流式小球是长时间（整轮回复）常驻动画，影响面最大。
- 建议: 在 theme.css 末尾补一条全局兜底：`@media (prefers-reduced-motion: reduce) { .stream-cursor, .wait-dot { animation: none; } }`；在 tailwind.css 的 reduce 块里统一关掉 `.overlay`/`.dialog`/`[class*="animate-"]` 的入场（或给 `overlay-in`/`dialog-in`/`msg-in`/`toast-in` 各加一条 `animation-duration: 0.01ms`），保留 `transition` 的即时状态变化。
- 验证方法: 读 theme.css:203-236、tailwind.css:145-171 与 580/600/1104/1017 附近；Windows 设置→辅助功能→视觉效果→关闭动画，然后 `wails dev` 观察流式小球与设置弹窗。

## F6 不可逆删除的确认策略不一致：会话大多无确认即删，设置里的模型/MCP/技能目录直接删无撤销

- 位置: frontend/src/composables/useConversations.ts:129
- 类别: ui
- 严重度: P3；置信度: high
- 证据:
  - 会话删除只在很窄条件下确认：`frontend/src/composables/useConversations.ts:128` `        /* 仅在「内置工作区 + 未被其它对话复用 + 有文件」时提示,避免无谓打扰 */`、`:129` `        if (impact?.managed && !impact.shared && impact.files > 0) {`，其余路径 `:133` `        doDeleteConv(id);` 直接删；`doDeleteConv` 只回一条 `opts.onNotify('已删除对话');`（`:114`），历史栏删除按钮是悬浮出现的 `XSmallIcon`（`SidebarConvItem.vue:4` 引入、模板中与置顶按钮相邻），没有撤销。
  - 设置内删除同样无确认：`SettingsModal.vue:1367-1371` `                    <button` / `                      class="icon-btn mt-btn mt-del"` / `                      :title="`删除模型 ${m}`"` / `                      :aria-label="`删除模型 ${m}`"` / `                      @click="removeModel(m)"`（`removeModel` 在 `:499-512` 直接改草稿并 `props.onSave(next)`，不弹确认、无 toast）；MCP 删除 `:1618` `@click="removeMCPServer(s.name)"`、技能目录移除 `:1674` `@click="() => void removeSkillDir(d)"` 同样直接生效。
- 触发条件: 在历史栏点某条对话右侧悬浮的删除 X（或右键菜单「删除」），只要工作区不是「内置且未被复用且有文件」，消息立即永久删除；在设置里点模型行的删除按钮，该模型的上下文/输出上限/图片视频标记配置立即消失。
- 影响: 同一应用里"删除对话"有时确认有时不确认，用户学不到稳定规则；配错模式的模型行被误点删除后只能重新加模型再手填上下文上限（如 1M），成本高且没有撤销；与已有的回退/删除确认弹窗（App.vue:2290）形成不一致体验。
- 建议: 统一为「不可逆操作必确认」：会话删除一律弹 App 已有的确认浮层（文案按 index 是否为空区分即可，不必探测工作区）；设置里的删除模型/删除 MCP/移除技能目录改成行内二次确认（按钮变「确认删除?」2s 内再点生效）或删除后 Toast 带「撤销」。至少给 `removeModel`/`removeMCPServer`/`removeSkillDir` 加 `toastMsg` 反馈，让用户知道发生了什么。
- 验证方法: 读 useConversations.ts:101-143、SettingsModal.vue:499-512/1367-1371/1618/1674；运行后删除一个只有临时工作区、无文件的对话，确认无任何确认层直接消失。

## F7 输入区底部工具栏无换行/截断：最小窗口 + 长模型名时最右「思考程度」被推出可视区；token 数字格式与状态栏不一致

- 位置: frontend/src/components/Composer.vue:867
- 类别: ui
- 严重度: P3；置信度: medium
- 证据:
  - 工具栏是一行不换行的 flex：`frontend/src/components/Composer.vue:867` `  <div class="flex items-center gap-2 px-0.5 pb-1.5 text-[11px] tracking-[0.02em] text-text-secondary">`（无 `flex-wrap`、无 `overflow-x`），子项依次是附件、模型下拉、token 预估条、`flex-1` 弹簧、自动批准、对话导航、思考下拉。
  - 模型下拉宽度由最长 option 决定、无 max-width/省略：`:902` `      <select class="appearance-none font-[inherit] text-[11px] tracking-[0.02em] text-text bg-default border border-border rounded h-6 pl-2 pr-5.5 cursor-pointer transition-[border-color] hover:border-text-secondary focus-visible:outline focus-visible:outline-status" :value="model" @change="onModelChange(($event.target as HTMLSelectElement).value)" aria-label="选择模型">`（`option` 文本 `:906-908` 原样输出 `{{ m }}`）。
  - token 预估条不缩写且不可压缩：`:912` 的 class 为 `class="inline-flex items-center h-6 px-1.75 rounded border border-border text-[11px] tracking-[0.02em] text-text-secondary whitespace-nowrap"`（`whitespace-nowrap`，title 是「按下回车后,预计会消耗的token数量,不包括工具调用。」）；`:913` `      {{ trimmed.length > 0 ? `${trimmed.length} 字 · ` : '' }}本次预计 {{ estTokens }} token`，其中 `:152` `const estTokens = computed(() => props.contextTokens + Math.round(trimmed.value.length * TOKEN_PER_CHAR));`，长对话下 `contextTokens` 可达 6~7 位数字。
  - 窗口下限 920px（`main.go:26` `		MinWidth:  920,`），侧栏默认/可拖 280~400px（`App.vue:73-74` `const MIN_W = 220;` / `const MAX_W = 400;` 与 `useLocalStorage<number>(SIDEBAR_KEY, 280)`），余下输入区约 640px；`flex-1` 弹簧被压到 0 后，右侧「自动批准/对话导航/思考程度」组整体右溢出，而 body `overflow: hidden`（theme.css:94）。
  - 格式不一致：同一概念在状态栏用缩写 `frontend/src/components/StatusBar.vue:186` `          <span class="num mono">{{ fmtTokens(totalTokens) }}</span>`（如 `1.2M`），输入区则是原始数字 `1234567 token`。
- 触发条件: 窗口拉到最小（920px）或侧栏拖宽，同时模型列表里有较长模型 ID（约 25 字符以上，第三方 OpenAI 兼容端点常见）或对话上下文已过 10 万 token。
- 影响: 最右的思考档位下拉（含档位文案「思考程度: 中」）被裁到窗口外，用户看不到也点不到，只能先拉宽窗口或收窄侧栏；token 预估不缩写使这个问题在长对话中更早出现，且与状态栏同一指标两套写法，数字不易对照。
- 建议: 给工具栏加 `flex-wrap`（或 `overflow-x-auto` + `scrollbar-hide`），模型下拉加 `max-w-[168px] truncate`；token 预估条改用现有 `fmtTokens`（`utils/context.ts`）缩写成 `123K token`；若仍紧张，把「自动批准」「对话导航」在 `<760px` 时收成纯图标（同状态栏 `max-[760px]:hidden` 的既有做法）。
- 验证方法: 读 Composer.vue:867-950、main.go:26、StatusBar.vue:186；`wails dev` 把窗口拉到 920px，设置里加一个 30 字符的模型名并选中，观察底部工具栏最右控件是否越界。

## F8 快捷键可发现性与守卫不一致：Ctrl+B 有提示但输入框内也生效，Ctrl+N / Ctrl+, 无任何界面提示

- 位置: frontend/src/App.vue:2001
- 类别: ui
- 严重度: P3；置信度: high
- 证据:
  - `frontend/src/App.vue:2001-2005`：
    ```
    const onKeyB = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
        e.preventDefault(); // 阻止浏览器默认加粗
        setSidebarCollapsed((v) => !v);
    ```
    该监听没有排除输入区；而紧接着的 `:2009-2013` `const onGlobalKey = (e: KeyboardEvent) => {` / `  const mod = e.ctrlKey || e.metaKey;` / `...` / `  if (t && t.closest('input, textarea, select, [contenteditable]')) return;` 明确排除输入框——两套快捷键守卫不同。
  - 可发现性：Ctrl+B 唯一提示在 `frontend/src/components/ChatPane.vue:178` `        :title="sidebarCollapsed ? '展开历史记录 (Ctrl+B)' : '折叠历史记录 (Ctrl+B)'"`；Ctrl+N 仅在注释里（grep 全前端仅命中 `App.vue:2008` 的注释「新建会话(Ctrl+N)、打开设置(Ctrl+,)」），界面与设置面板都没有列表；设置里只能录制「打开设置」一个自定义键（`SettingsModal.vue:292` 起），无法查看/修改 Ctrl+B/Ctrl+N。
- 触发条件: 用户在 Composer 输入框或搜索框里输入时按 Ctrl+B（习惯性"加粗"或误触）→ 侧栏折叠、输入区宽度突变（输入框获得焦点时页面布局跳动）；新用户则完全不知道 Ctrl+N 可新建对话。
- 影响: 输入时界面突然横向跳变（侧栏 280px 消失/出现），正在敲的字位置移动，容易误导为应用出错；同时三个全局快捷键里只有一个被提示，学习成本与"这个应用有快捷键吗"的疑问留存在每次使用中。
- 建议: 把 Ctrl+B 也纳入输入区守卫（照抄 `onGlobalKey` 的 `closest('input, textarea, select, [contenteditable]')` 判断）或改为仅在非输入态生效；在设置面板「基本」分区加一个只读快捷键列表（新建对话 Ctrl+N、折叠侧栏 Ctrl+B、打开设置 Ctrl+,、搜索对话？），并在新建/侧栏按钮的 `title` 里补上对应组合键（与已存在的 Ctrl+B tooltip 同口径）。
- 验证方法: 读 App.vue:2001-2021、ChatPane.vue:176-184；grep 全前端 `Ctrl+N` 只命中注释即可证明无提示；运行后在输入框内按 Ctrl+B，观察侧栏折叠与输入框位移。
