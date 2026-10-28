# 上下文管理 phase2 计划

- [x] 1. 日志埋点设施(`ctxlog/` 子包 + `cmd/ctxreport` 分析器)+ 现有流程关键点埋点
- [ ] 2. 压缩收益门槛(clear_at_least)+ 摘要块稳定性(减少无谓重生成)
- [ ] 3. 免费裁剪改为「工具结果占位替换」,保留 tool_calls 结构
- [ ] 4. 工具 schema 动态裁剪(近 N 轮未使用的工具不发送)
- [ ] 5. 预算口径回传前端,StatusBar 阈值刻度与后端一致
- [ ] 6. 整体验证:go vet / go test / npm run build / wails build
