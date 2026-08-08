# NyaaChat · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + React 前端),对话自身即 agent:工具调用循环、MCP 客户端、Skill 加载、工作区记忆、go-git 版本管理。代码注释与文档均用简体中文。

## Project

- 桌面壳:Go + WebView2(Wails v2.13,frameless 自定义标题栏),入口 `main.go`
- 前端:`frontend/` React 18 + TypeScript + Vite,纯 CSS 变量双主题(深/浅)
- LLM:OpenAI 兼容接口(默认 `https://api.deepseek.com/v1`),缺省回退本地模拟回复
- 数据持久化:`%AppData%\nyaachat\`(settings.json + workspace\<对话id>\);前端状态在 localStorage(`wrc-*` key)

## Commands

```powershell
wails dev          # 开发模式,热重载(需 Wails CLI;仅桌面窗口)
cd frontend; npm run dev    # 纯浏览器预览(无 window.runtime/window.go,走模拟回复)
wails build        # 发布 exe → build/bin/nyaachat.exe
go vet ./...       # Go 静态检查
go test ./...      # Go 测试(httptest 模拟 API,无需真实 key)
cd frontend; npm run build  # 前端 TypeScript 检查 + 生产构建
```

## Architecture

- `app.go` — App 根对象:`Chat`/`ChatStream` 方法、LLM 调用(`callLLM`)、`startup` 后台连 MCP
- `agent.go` — Agent 引擎:`runAgent` 工具循环(单轮 ≤12 次)、权限判定(`permissionDecide`)、ask 确认流、`streamLLMWithTools`
- `tools.go` / `tools_extra.go` / `command.go` / `command_policy.go` — 内置工具(list_dir/read_file/write_file/grep/replace_in_file/glob/multi_edit/delete_range/move_file/show_files/run_command 等)与命令权限策略
- `background.go` — 后台任务:`run_command` 的 `background:true` 启动长驻进程(游戏控制程序/服务器),配套 read_background / kill_background / wait_background;按对话隔离,应用退出时 `killAllBackground` 清理
- `js_tool.go` — `run_js`:QuickJS 沙箱执行 JS(无文件/网络能力,视为只读)
- `memory.go` — 工作区 `AGENTS.md`(常驻指令)+ `MEMORY.md`(remember/forget 维护),作为 system prompt 稳定前缀注入
- `skill.go` — 扫描 `<skill目录>/*/SKILL.md`(frontmatter: name/description),`use_skill` 按需加载
- `mcp.go` — MCP 客户端(mcp-go):stdio/http/sse,工具以 `mcp__<server>__<tool>` 暴露
- `workspace.go` / `git.go` — 对话专属工作区、路径安全、go-git 自动提交/历史/回退
- `settings.go` / `dpapi_windows.go` — 设置持久化与密钥 DPAPI 加密
- `appmemory.go` — 应用级持久记忆(所有对话共享):JSONL + 内存缓存 + 余弦语义检索;嵌入走 OpenAI 兼容 `/embeddings`(设置中独立配置向量模型,留空继承对话配置);App 方法 SaveMemory/QueryMemory/ListMemories/DeleteMemory/TestEmbedding + agent 工具 save_memory/query_memory;前端入口 `components/MemoryPanel.tsx`(顶栏记忆库按钮)
- `stream.go` — SSE 流式对话(`chat:stream` 事件)
- `frontend/src/App.tsx` — 前端主状态;`components/` 各 UI 组件;`utils/markdown.ts` 轻量渲染;`wails.d.ts` 绑定类型

## Conventions

- Go:标准库风格,单文件平铺(无子包),注释写简体中文;表驱动测试,用 `httptest` 模拟 LLM API
- 工具权限:只读默认放行;写操作受工作区约束(逃逸拒绝,见 `pathInWorkspace` 测试);`run_command` 必须提供 `command`/`purpose`/`impact` 且需用户确认
- 前端:组件位于 `frontend/src/components/`,状态/常量用 `wrc-*` localStorage key;样式用 CSS 变量,勿硬编码颜色
- 环境变量兜底:`WRITING_CAT_API_KEY` / `WRITING_CAT_BASE_URL` / `WRITING_CAT_MODEL` / `WRITING_CAT_MODEL_DEEP`
- 暴露给前端的功能实现为 `App` 的方法(可放任意 .go 文件,`main.go` 绑定 `app` 实例,前端 `window.go` 自动可见)

## Notes

(待补充)
