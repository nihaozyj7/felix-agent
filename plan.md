# dev/view-image-budget 计划

- [x] 1. 创建分支 dev/view-image-budget
- [x] 2. 新建 vision_budget.go：限额常量 + prepareViewImage(解码/缩放/转 JPEG/体积校验) + resizeImage
- [x] 3. agent/toolcontext.go：新增 MaxAttachedImages 常量，AttachImage 返回 bool 并在超限时拒绝登记
- [x] 4. view_image.go 改用 prepareViewImage，超限时给出可用文本提示，描述里说明限额
- [ ] 5. 新增 vision_budget_test.go 表驱动测试(缩放/体积/不可解码格式/超上限)
- [ ] 6. go vet ./... + go test ./... + npm run build 验证
- [ ] 7. 提交并 --no-ff 合并回 main，wails build