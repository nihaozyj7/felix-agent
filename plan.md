# 用户附图与 view_image 统一图片管线

- [ ] 功能1 dev/attach-image-budget：prepareImages 改走 prepareViewImage（缩放/体积/像素上限与 view_image 完全一致）+ 测试
- [ ] 功能2 dev/attach-image-count：附件张数上限统一（后端截断 + 前端限制）与 agent.MaxAttachedImages 对齐 + 测试
- [ ] 整体验证：go vet / go test / npm run build / wails build
