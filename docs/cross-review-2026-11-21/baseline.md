# 交叉审查基线（2026-11-21）

- 仓库：bee-llm-chat，HEAD `e524ff4`，工作区仅 `.felix/` 未跟踪（不影响审查）
- 代码规模：非测试 Go 源文件约 120 个；`frontend/src` 合计约 1.3 万行（App.vue 2206 行、SettingsModal.vue 1853 行）
- `go vet ./...`：通过（无输出，exit 0）
- `go test ./...`：全部通过（`felix` 66.7s、`felix/agent`、`builtinmcp`、`ctxlog`、`perfmon`、`video`、`webdoc` 41.7s 均 ok）
- `npm run build`（vue-tsc + vite）：通过；产物
  - `dist/assets/index-*.js` 299.34 KB（gzip 101.34 KB）
  - `dist/assets/SettingsModal-*.js` 68.92 KB（gzip 21.72 KB，懒加载）
  - `dist/assets/index-*.css` 124.15 KB（gzip 20.82 KB）
- 既有审查：`性能审查报告-2026-11-20.md`（后端性能）、`docs/performance-review-2026-11-20.md`（前端性能）
