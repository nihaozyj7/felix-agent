# 提示词外置（用户可编辑模板）实施计划

- [ ] F1 dev/prompts-core：提示词片段模板骨架（agent 包 + 根包 embed 默认资产、渲染/覆盖/校验、单测）
- [ ] F2 dev/prompts-wire：全部渲染点接入（identity / judge / auto_continue / 记忆约定 / 探索纪律 / meta / compaction / image_attach）
- [ ] F3 dev/tool-desc-override：内置工具 Description 完全覆盖
- [ ] F4 dev/prompts-ui：后端提示词 API（List/Save/Reset/Preview）+ 设置面板「提示词」编辑页（含重置）
- [ ] F5 整体验证（go vet / go test / npm run build / wails build）并汇报
