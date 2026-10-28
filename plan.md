# 历史栏对话项交互改造

## 功能拆分(每个一次独立提交,dev 分支,完成后 --no-ff 合并 main)

- [ ] A. 布局:时间贴右对齐、取消标题省略号、标题悬停溢出时横向滚动
- [ ] B. 置顶与重命名:Conversation.pinned/titleEdited 字段 + 侧栏置顶分区 + 重命名内联编辑
- [ ] C. 悬停操作区(删除 + 置顶)与右键菜单(置顶/取消置顶、重命名、删除)
- [ ] D. 整体验证(npm run build、go vet、wails build)
