# 上下文管理画布化设计方案

## 设计总览

把现有 480px 勾选列表弹窗（ContextManagerModal.vue）升级为**近全屏画布弹窗**，以「用户回合」为画布单元：

- **一单元 = 一条用户消息 + 其后的整条 AI 回复**（对应后端 `splitMessageTurns` 的回合口径）
- 用户消息：完整文本预览 + 携带勾选（映射现有 `inContext`）
- AI 回复内部按**段序列（Seg）逐轮展开**：
  - `think` 段 → 折叠的「思考」节点（默认收起，标注「不随上下文发送」）
  - `text` 段 → 正文节点，携带勾选
  - `tool` 段 → 工具节点：工具名、状态（running/done/error/denied）、结果预览（前 N 行）、时长；默认标注「仅当次请求往返，不跨请求携带」，**可勾选改为携带**
  - 顶部保留「全部携带 / 清空上下文」，新增「仅正文携带」（一键回到默认行为）
- **token 维度**：每个回合卡片右上角显示估算 token（前端复刻 `estimateTextTokens` 的 CJK/ASCII 加权口径，保证与 Go 端一致）；画布顶部一条占比条（复用 `MODEL_CONTEXT_TABLE` + `contextLimitFor` + settings.compressThreshold），被取消携带/被压缩的部分在条上标灰
- **压缩状态可视化**：`conv.compacted` 的摘要块显示为画布最顶部的特殊节点（「上下文摘要，覆盖前 N 条」），工具往返被裁剪的事实通过工具节点的「不携带」标注体现

## 关键架构事实（实现依据）

- 发给模型的上下文目前只有 user + AI 正文：`toHistory`（App.vue:707）只取 text 段；Go 端 `buildAgentMessages`（agent/context.go:48）也只保留 user/assistant
- 工具往返只在当次请求内存在；压缩阶段①`dropToolRoundTrips`（context.go:227）会免费裁掉旧往返组
- 前端已有完整 Seg 结构（types.ts），工具调用信息齐全（tool/args/status/result/durMs），画布是纯展示层重组 + 少量携带逻辑扩展

## 原子功能拆分（按 AGENTS.md 流程逐个 dev 分支开发）

1. **`dev/context-canvas-shell`** — 画布骨架
   前端新增 `utils/contextCanvas.ts`：把 `ChatMessage[]` 切成回合单元（user + 其后 ai 为一组）；重写 ContextManagerModal.vue 为近全屏弹窗（保留 Esc/点击关闭、组件懒加载），回合卡片式时间线布局，勾选仍走现有 `onToggleMsg`/`onSetAll`，行为与旧版完全兼容。纯前端，零后端改动。

2. **`dev/context-canvas-rounds`** — AI 回合逐轮展开
   回合卡片内渲染 Seg 序列：think 折叠节点、text 节点、tool 节点（状态徽标 + 结果预览 + 时长，长结果显示「已落盘/已省略」文案对齐 context.go 的价值分级标注）。工具节点默认展示「不跨请求携带」标记。

3. **`dev/context-canvas-tokens`** — token 可视化
   `utils/contextCanvas.ts` 内实现与 Go `estimateTextTokens` 同口径的估算；顶部占比条（已携带 token / contextLimit，压缩阈值线），每回合卡片显示自身估算值。

4. **`dev/context-carry-tool`** — 工具结果可选携带（唯一需要后端改动的功能）
   - 前端：tool Seg 增加 `inContext?: boolean`；`toHistory` 对勾选的工具段输出 `{role:"tool", tool_call_id, content}` 及其所属 assistant 的 tool_calls（WailsChatMessage 类型扩展）
   - Go：`buildAgentMessages` 保留成对的 tool 往返；`dropToolRoundTrips` 跳过带 carry 标记的往返（压缩不丢用户显式携带的工具结果）；`EstimateMessagesTokens` 已兼容
   - 画布上勾选工具节点即切换该标记，token 占比条实时反映

每个功能独立分支 `--no-ff` 合并回 main、保留 dev 分支；本地验证 `go vet ./...` + `go test ./...` + `cd frontend && npm run build`。

## 交互示意

```
┌─ 上下文画布 ──────────────────── 已携带 45.2K / 128K (35%) ─ ▓▓▓▓░░ ┐
│ ┌ 摘要块：上下文摘要（覆盖前 6 条，压缩而来）── 不可取消 ─────────┐ │
│ └──────────────────────────────────────────────────────────────┘ │
│ ┌ 回合 1 · 1.2K ──────────────────────────────── [✓] 携带 ──────┐ │
│ │ 你：帮我看看为什么测试挂了                                    │ │
│ │ AI · 3 轮                                                    │ │
│ │   ◦ 思考（已折叠 · 不发送）                                    │ │
│ │   ✓ 正文：问题出在 xxx ……（可折叠）             [✓] 携带      │ │
│ │   🔧 grep "xxx" · done · 320ms · 结果预览…      ☐ 默认不携带  │ │
│ └──────────────────────────────────────────────────────────────┘ │
│ [全部携带] [仅正文携带] [清空上下文]                    [完成]     │
└──────────────────────────────────────────────────────────────────┘
```