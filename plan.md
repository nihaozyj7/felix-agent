# webdoc 无头浏览器泄漏修复计划

问题：felix 非正常退出时无头 Edge 变孤儿进程永久驻留（43 个 profile 残留、400+ 进程打满 CPU/内存）。

- [ ] 功能A dev/browser-job：Windows Job Object（KILL_ON_JOB_CLOSE），宿主进程死亡即整棵浏览器树被杀
- [ ] 功能B dev/browser-graceful-close：CDP Browser.close 优雅关闭 → Wait 确认 → taskkill 兜底 → profile 目录删除重试
- [ ] 功能C dev/browser-single-instance：全局单实例互斥，并发抓取不叠加浏览器进程
- [ ] 功能D dev/browser-startup-sweep：启动时清扫 %TEMP%\bee-webdoc-* 残留目录与孤儿 msedge 进程
- [ ] 整体验证：go vet ./... + go test ./... + wails build
- [ ] 清理本机现有 43 个残留 profile 目录
