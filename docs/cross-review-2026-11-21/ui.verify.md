# UI 与交互建议 —— 独立复核（ui.verify）

> 复核对象：`docs/cross-review-2026-11-21/ui.md` 的 F1–F8（8 条）。
> 基线：HEAD `e524ff4`（源码工作区干净，仅有未跟踪的 docs/.felix）；方式：只读复核，逐条 `read` 引用位置 ±60 行、`grep` 确认使用方/是否已有实现，对比度按 WCAG 2.1 相对亮度公式**独立重算**；未修改任何源码。
> 历史重复核查：`docs/` 下对「对比度 / Toast / Esc / prefers-reduced-motion / 删除确认」等关键词检索，除本轮 cross-review 文件外无命中；`performance-review-2026-11-20.md` 不涉及这 8 条，故无 `duplicate_of`。

## 结论总表

| ID | 判定 | verified_severity | 位置修正 | 一句话理由 |
|----|------|-------------------|----------|-----------|
| F1 | confirmed | P2 | 不变（`theme.css:11`，浅色 `:50`） | 令牌值、使用点全部属实；独立重算 #666/#1E1E1E=**2.90**、/#222933=**2.55**、浅色 #717171/#ECECEC=**4.13**，默认主题就是 dark（`useSettings.ts:30`） |
| F2 | confirmed | P2 | 不变（`App.vue:2259`；Esc 误关根因 `SettingsModal.vue:258-264` + `App.vue:2228`） | 4 个确认框/HTML 预览/代码查看均为裸 `.overlay+.dialog`；全仓无 `role="dialog"`/`aria-modal`/焦点陷阱；`modelEditOpen` 子层无 Esc 分支而被父层直接关闭，草稿确实丢 |
| F3 | confirmed | P2 | 不变（`Toast.vue:33`） | 图标恒为 `CheckIcon`+`--success`；无 `role`/`aria-live`；2.2s 淡出/2.6s 移除；失败路径确实复用同一 Toast（`App.vue:1843/1855/896`） |
| F4 | confirmed | P3 | 不变（`SearchOverlay.vue:89`） | 两处角色标签、两处 hover 色硬编码逐字属实；独立重算 AI 标签深色 **3.28**、浅色 **3.44**，与描述一致 |
| F5 | confirmed | P3 | 不变（`theme.css:216`） | `.stream-cursor`/`.wait-dot`/`.overlay`/`.dialog` 及 `msg-in`/`toast-in` 均无 reduce 分支，且全仓无全局兜底；其余 7 处零散 reduce 证明这是漏覆盖 |
| F6 | confirmed | P3 | 不变（`useConversations.ts:129`） | 确认条件确实只在 `managed && !shared && files>0`；设置内 `removeModel`/`removeMCPServer`/`removeSkillDir` 无确认、无撤销、无 toast；历史栏删除 X 与置顶按钮相邻 |
| F7 | confirmed | P3 | `Composer.vue:867/902/912-914`（不变）；窗口下限 `main.go:26` 属实，侧栏默认 280/可拖到 400（`App.vue:73-86`），比描述更糟 | 工具栏无 `flex-wrap`/`overflow-x`、模型 select 无 max-width、token 用原始数字（未用现成 `fmtTokens`）均确认；「溢出窗口」是静态布局推论（未运行时实测），但缺失机制成立，与 medium 置信度吻合 |
| F8 | **partial** | P3 | 守卫部分 `App.vue:2001-2006` 属实；但「无任何界面提示」的观察位置错误：`SettingsModal.vue:1137-1193` 已有快捷键列表 | Ctrl+B 无输入区守卫、与 `onGlobalKey` 不一致属实；但设置面板「快捷键」分区已列出 Ctrl+B/Ctrl+N/Ctrl+,，Ctrl+B 也不是唯一有提示的键 → 可发现性一条**不成立**，剩余影响仅布局瞬间位移，且与 VS Code 等应用惯例一致 |

---

## 逐条证据

### F1 深色主题次要文字对比度不足（confirmed / P2）

- `theme.css:11` `  --text-secondary: #666666;`（深色）、`:50` `  --text-secondary: #717171;`（浅色）——与描述一致。
- 使用点确认（linter 级 grep 逐条打开）：
  - `tailwind.css:121` `.qs-input::placeholder { color: var(--text-secondary); }`
  - `tailwind.css:176` `.set-hint { @apply text-[11px] text-text-secondary ... }`、`:192` `.hint { ... text-text-secondary }`
  - `StatusBar.vue:94` 状态栏整排 `text-[11px] text-text-secondary`；`MessageItem.vue:624` 消息时间 `text-[10px]`；`Composer.vue:964/965` 输入占位；`TopBar.vue:39`、`SearchOverlay.vue:77` 等。
  - 默认主题确为深色：`useSettings.ts:30` `theme: 'dark'`（`:80` 非法值也回落 dark）。
- 独立重算（公式：#666/#1E1E1E = **2.903:1**；/#252526 = **2.67:1**；/#222933（`--default`，即 `.qs-input` 底色）= **2.551:1**；浅色 #717171/#ECECEC = **4.130:1**、/#F3F3F3 = **4.40:1**）——与审查数字一致，11px 说明/占位、10px 时间戳均低于 4.5:1，深色下连 3:1 都不到。
- 小偏差（不影响判定）：影响描述写「11~13px」，实际消息时间/角色标签为 10px（问题更重一档）；浅色 `--text-secondary` 在纯白 `--bg` 上为 4.88:1 已达标，审查也承认只在侧栏/输入底色上不达标。
- 建议可行：改 `--text-secondary` 两个 token 即全局生效；placeholder 单独降档与正文区分，属合理增强。
- 未发现同名历史修复项（`performance-review-2026-11-20.md` 无对比度内容）。

### F2 弹窗无 role/aria-modal/焦点陷阱，Esc 行为不统一（confirmed / P2）

- App 内 4 个确认框逐一读代码确认：`App.vue:2259`（pendingRevert）、`:2290`（pendingDelete）、`:2315`（exeConfirmPath）、`:2335`（closeConfirm），均为 `<div v-if=... class="overlay" ...><div class="dialog ..." @click.stop>`，无 `role`、无 `aria-modal`、无初始焦点、无 Tab 循环、无 Esc。
- 全仓 grep `role="dialog"|aria-modal|focus-trap`：App.vue/SettingsModal/HtmlPreview/CodeBlock 四处零命中；App.vue 的 keydown 监听只有 `onKeyB`/`onGlobalKey`/`onCustomKey`（`:2050-2052`），均不处理 Escape。
- 预览层确认：`HtmlPreview.vue:82` `.overlay z-[100]` 无 Esc；`CodeBlock.vue:120` `.overlay` 无 Esc（该文件无 keydown 监听）。反例也属实：`TextPreview.vue:55`、`SearchOverlay.vue:31`、`EditMessageModal.vue:40` 都实现了 Esc。
- Esc 误关根因确认：`SettingsModal.vue:258-264` 的监听只判 `mcpModalOpen` 后即 `props.onClose()`；`modelEditOpen` 子层在 `:1874` `v-if="modelEditOpen"`，没有 Esc 分支；父层关闭路径 `App.vue:2228` `:onClose="() => (settingsOpen = false)"` 无任何草稿保护。`modelEditDraft`（名称/上下文/输出/图片视频，`:367-373`）只在 `saveModelEdit`（`:403`）落盘，故 Esc 丢草稿可稳定复现。
- 补充：设置主面板（`SettingsModal.vue:880-881`）同样无 role/焦点陷阱，只有 `:892` tablist 有 role。
- 影响与建议均成立；建议中的「统一 Modal」当前仓库不存在（无 Modal.vue），不是已实现项。

### F3 全局 Toast 恒绿勾、无 aria-live（confirmed / P2）

- `Toast.vue:38` `    <CheckIcon style="color: var(--success)" />`——与 message 内容无关，恒为成功图标。
- 根节点 `:33-35` 只有 `fixed top-[52px] right-4 z-[100] ... animate-[toast-in_0.25s_ease]`，无 `role`/`aria-live`；`:11` 注释、`:17-22` 定时器 2200ms 淡出 / 2600ms 移除；单条 `state`，新消息直接覆盖。
- 失败路径确实走同一组件：`App.vue:1843` `toastMsg('附件保存失败')`、`:1855` `toastMsg('打开所在位置失败')`、`:896` `toastMsg('标题生成失败:调用出错')`（另有 `:1012` `模型调用失败`、`:1660/1792/1812` 附件/拖入/粘贴异常等大量失败文案，比审查列举更多）。
- 影响「失败被绿勾掩盖、2.2s 后不可追、读屏不播报」成立；建议的 kind/aria-live/重试入口在 Toast.vue 中均不存在。

### F4 角色标签/hover 色硬编码绕过主题令牌（confirmed / P3）

- 逐字命中：
  - `SearchOverlay.vue:89` 与 `ChatPane.vue:281` 同为 `:class="h.role === 'user' ? 'text-status bg-[rgba(0,122,204,0.15)]' : 'text-success bg-[rgba(30,142,90,0.15)]'"`，配合 10px `leading-4` 标签。
  - `MessageList.vue:558` `hover:bg-[#2b8fd6]`；`TopBar.vue:63` `hover:bg-[rgba(255,0,0,0.8)]`；另有 `ActButton.vue:21` `hover:bg-[rgba(255,0,0,0.12)]`（审查补充项，属实）。
- 独立重算：AI 标签深色 #2484a1 on rgb(30,47,39) = **3.28:1**；浅色 #1E8E5A on rgb(221,238,230) = **3.44:1**；用户标签 #007ACC on rgb(26,42,56) = **3.25:1**（审查写 3.16，差异来自混色取整，结论不变）。
- 主题语义错位属实：深色 `--success` 是 `#2484a1`（青蓝），浅色是 `#1E8E5A`（绿），而 `bg-[rgba(30,142,90,0.15)]` 写死的是浅色绿底——两套主题下 AI 标签观感不一致，且改令牌不会跟随。
- 10px 文字阈值 4.5:1，3.28/3.44 确实不达标；P3 合适（单字标签、影响面小）。

### F5 prefers-reduced-motion 覆盖不完整（confirmed / P3）

- `theme.css:216` `.stream-cursor { ... animation: dot-breathe 1.2s ease-in-out infinite; }`、`:225` `.wait-dot` 同；`tailwind.css:153` `.overlay { animation: overlay-in 0.25s ease; }`、`:158` `.dialog { animation: dialog-in 0.25s ease; }`——均无 reduce 分支。
- 另有审查指出的入场动画同样裸露：`MessageItem.vue:575/642` `animate-[msg-in_0.2s_ease]`（keyframes `tailwind.css:1892`）、`Toast.vue:35` `animate-[toast-in_0.25s_ease]`（keyframes `:1897`）。
- 全仓 `prefers-reduced-motion` 仅 9 处（`tailwind.css:580/600/619/745/1004/1017/1104`、`FormPanel.vue:1041`、`SidebarConvItem.vue:495`，另有 `utils/layoutMorph.ts` 的 JS 判定），逐处核对选择器，均不覆盖上述几项；`theme.css` 内没有任何 reduce 规则 → 无全局兜底。
- 影响（前庭敏感用户仍被 1.2s 无限呼吸/弹窗缩放刺激）与建议成立；「对照已处理动效」的论据也属实。

### F6 不可逆删除确认不一致（confirmed / P3）

- `useConversations.ts:126-135`：只有 `impact?.managed && !impact.shared && impact.files > 0` 才 `pendingDelete.value = {...}`，否则 `:133` `doDeleteConv(id)` 立即删；`doDeleteConv`（`:106-115`）只 `onNotify('已删除对话')`（`:114`），无撤销、无 toast 之外的反馈。
- 设置内删除三处均**无确认/无撤销/无 toast**：
  - `SettingsModal.vue:1367-1374` 删除模型按钮 → `removeModel`（`:499-512`）直接改 `draft` 并 `props.onSave(next)`；
  - `:1618` → `removeMCPServer`（`:647-654`）直接删并重连；
  - `:1674` → `removeSkillDir`（`:778-784`）直接删并重扫。
  - 三处只有 `markSaving()` 的「● 已保存」状态（`:347-353`），不告知删了什么。
- 「误点」触发条件属实：`SidebarConvItem.vue:228-239` 置顶按钮与删除 X 在同一悬浮操作组内相邻（`conv-act` + `conv-act-danger`），删除后 `DeleteWorkspace` 一并清工作区。
- 影响与建议成立；「行内二次确认/撤销 Toast」当前不存在。

### F7 输入区底部工具栏不换行/不截断（confirmed / P3，机制确认、溢出为静态推论）

- `Composer.vue:867` `<div class="flex items-center gap-2 px-0.5 pb-1.5 text-[11px] ...">`——无 `flex-wrap`、无 `overflow-x-auto`；子项依次为附件(flex-none)、模型下拉、token 预估、`flex-1` 弹簧、自动批准、对话导航、思考下拉。
- `:902` 模型 `<select>` 无 max-width/truncate；`:906-908` `option` 原样输出 `{{ m }}`。`:912-914` token 条 `whitespace-nowrap` 且直接输出 `{{ estTokens }} token`，未用现成的 `fmtTokens`（`utils/context.ts:118-123`，≥1M 显示 M、≥1万显示 K）；`Composer.vue` 的 import（`:6`）只引入 `middleEllipsis`，确未引用 fmtTokens。
- 窗口/侧栏：`main.go:26` `MinWidth: 920`；`App.vue:73-86` `MIN_W = 220` / `MAX_W = 400` / 默认 280。审查按默认 280 估算「输入区约 640px」；侧栏拖到 400 时只剩约 520px，比描述更紧张。
- 判定说明：工具栏「不换行、不截断、token 不缩写」三件事与状态栏 `StatusBar.vue:186` `fmtTokens(totalTokens)` 的格式不一致均已确认；「最右思考档位被推出窗口」依赖 Chromium 对 select/nowrap 文本的 min-content 计算，静态上机制成立（`body` 为 `overflow:hidden`，`theme.css:94`，溢出即被裁掉且不可滚动），但本次未运行应用实测——与审查自身 medium 置信度一致。修复成本低（flex-wrap + max-w + fmtTokens），P3 保留。

### F8 快捷键守卫/可发现性（partial / P3）

- 属实部分：`App.vue:2001-2006` `onKeyB` 只判 Ctrl/Cmd+B，无输入区守卫；`:2009-2013` `onGlobalKey` 有 `t.closest('input, textarea, select, [contenteditable]')` 守卫；两个监听都在 `:2050-2051` 注册。输入框内按 Ctrl+B 会折叠侧栏、导致输入区横向位移——代码事实成立。
- **不成立部分（关键）**：审查称「Ctrl+N / Ctrl+, 界面无提示」「Ctrl+B 是唯一有提示的快捷键」「设置面板无法查看 Ctrl+B/Ctrl+N」——实际 `SettingsModal.vue:1137-1193` 已有独立的「快捷键」分区，直接列出：
  - `:1176-1181` 「折叠 / 展开侧栏」+ `<span class="kbd">Ctrl</span>...B`；
  - `:1182-1187` 「新建会话」+ Ctrl+N；
  - `:1188-1193` 「打开设置」+ Ctrl+,。
  - 另有 `SettingsModal.vue:140-148` 的 `shortcutConflict` 在录制自定义键时提示「折叠侧栏/新建会话/打开设置(Ctrl+,)」，`ChatPane.vue:178` 的 Ctrl+B tooltip 也在。
  - 审查漏看的原因应是只 grep 了字面 `Ctrl+N`（模板里被 `<span class="kbd">Ctrl</span>...<span class="kbd">N</span>` 拆开），误把「App.vue:2008 注释」当成唯一出处。该分区由早于本轮审查的提交引入（`git log -S "折叠 / 展开侧栏"` → `e2a202e feat(ui): 弹窗组件迁移到 Vue`），不是新增修复。
- 残留复核：Ctrl+B 在输入框/弹窗打开时仍生效属实；但侧栏折叠不触碰输入内容、不丢草稿，仅是布局位移（审查也写成「字错位」而非丢失），且 VS Code 等桌面应用的 Ctrl+B 本就是全局折叠侧栏、在编辑器内也生效——是否算缺陷取决于产品取向，影响远小于描述。建议里「设置里加快捷键列表」已存在，只剩「给 Ctrl+B 补输入守卫」一条小改动。
- 故整体判 partial：两类主张中「可发现性」被现有实现推翻，「守卫不一致」成立但影响有限；严重度由审查的 P3 维持（偏 P3 下限）。
