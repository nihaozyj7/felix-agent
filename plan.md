# 本轮改造计划

- [x] F1 dev/loop-detect-strict：循环检测只认「完全重复」（连续同参数 + 同结果），删除同名工具弱检测
- [x] F2 dev/settings-tabs-anchors：设置页左侧导航改顶部横向锚点 tab，全部设置项同页（加宽）
- [x] F3 dev/context-limit-combobox：上下文数量改可输入的下拉输入框（可直接输入/选预设）
- [x] F4 dev/settings-auto-scan：进入设置自动扫描技能与 MCP，仅在有变化时更新，移除刷新按钮
- [x] F5 dev/notify-sound-options：提示音音量提升到足够响 + 设置里可选通知声音（带试听）
- [x] F6 dev/docs-settings-overhaul：README 同步以上改动
- [ ] 整体验证：go vet / go test / npm run build / wails build
