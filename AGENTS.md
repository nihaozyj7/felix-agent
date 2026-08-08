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

## Development Workflow(新功能开发流程)

用户提出新功能需求时,严格按以下流程执行(目的是让每个功能可独立回退、可单独 diff 对比):

1. **基线提交**:先检查 `git status`。若工作区不干净,先提交一个 checkpoint(commit message 用 `chore: checkpoint before <功能描述>`),确保从干净基线开始
2. **需求拆分**:把需求拆成原子性功能——拆分粒度以「一个可描述的行为变化、一次独立提交」为准,每个功能互不依赖、可单独回退;开发前向用户展示拆分清单
3. **逐功能开发**:对每个原子功能:
   - 从 `main` 创建分支 `dev/<功能slug>`(slug 用英文 kebab-case,如 `dev/path-open`)
   - 实现功能,提交用 conventional commits(`feat(scope): ...` / `fix(scope): ...`,与现有历史一致)
   - 本地验证:相关 Go 测试 + `go vet ./...` + 前端 `npm run build` 通过
   - 用 `--no-ff` 合并回 `main`(保留 merge commit 以便整功能回退),**保留 dev 分支不删除**(随时 `git diff main dev/<功能>` 对比)
4. **继续下一个**:完成一个原子功能并合并后再开始下一个;全部完成后做整体验证并向用户汇报

## Architecture

- `app.go` — App 根对象:`Chat`/`ChatStream` 方法、LLM 调用(`callLLM`)、`startup` 后台连 MCP
- `agent.go` — Agent 引擎:`runAgent` 工具循环(单轮 ≤12 次)、权限判定(`permissionDecide`)、ask 确认流、`streamLLMWithTools`
- `tools.go` / `tools_extra.go` / `command.go` / `command_policy.go` — 内置工具(list_dir/read_file/write_file/grep/replace_in_file/glob/multi_edit/delete_range/move_file/show_files/run_command 等)与命令权限策略
- `background.go` — 后台任务:`run_command` 的 `background:true` 启动长驻进程(游戏控制程序/服务器),配套 read_background / kill_background / wait_background;按对话隔离,应用退出时 `killAllBackground` 清理
- `js_tool.go` — `run_js`:QuickJS 沙箱执行 JS(无文件/网络能力,视为只读)
- `memory.go` — 工作区 `AGENTS.md`(常驻指令)+ `MEMORY.md`(remember/forget 维护),作为 system prompt 稳定前缀注入
- `skill.go` — 扫描 `<skill目录>/*/SKILL.md`(frontmatter: name/description),`use_skill` 按需加载
- `mcp.go` — MCP 客户端(mcp-go):stdio/http/sse,工具以 `mcp__<server>__<tool>` 暴露
- `openpath.go` — 气泡路径点击打开:InspectPath(目录/exe/文本/其他探测)、OpenExternal(默认程序打开)、ReadTextPreview(文本预览);前端按类型分流:目录→资源管理器、exe→二次确认、文本→自带预览层、其他→默认程序,URL 走 Wails BrowserOpenURL
- `workspace.go` / `git.go` — 对话专属工作区、路径安全、go-git 自动提交/历史/回退
- `settings.go` / `dpapi_windows.go` — 设置持久化与密钥 DPAPI 加密
- `userprofile.go` — 用户画像(所有对话共享):单个全局 markdown 文件(`%AppData%\nyaachat\memory\user-profile.md`)维护用户偏好/行事准则/习惯,AI 用通用工具自行读写(system prompt 注入文件路径与维护说明,不注入内容);该文件是写工具唯一允许的工作区外路径(白名单 `resolveWritePath`);由设置「对话→记忆」开关控制(默认开启),启动时清理旧版 `memories.jsonl`
- `stream.go` — SSE 流式对话(`chat:stream` 事件)
- `frontend/src/App.tsx` — 前端主状态;`components/` 各 UI 组件;`utils/markdown.ts` 轻量渲染;`wails.d.ts` 绑定类型

## Conventions

- Go:标准库风格,单文件平铺(无子包),注释写简体中文;表驱动测试,用 `httptest` 模拟 LLM API
- 工具权限:只读默认放行;写操作受工作区约束(逃逸拒绝,见 `pathInWorkspace` 测试);`run_command` 必须提供 `command`/`purpose`/`impact` 且需用户确认
- 前端:组件位于 `frontend/src/components/`,状态/常量用 `wrc-*` localStorage key;样式用 CSS 变量,勿硬编码颜色
- 环境变量兜底:`WRITING_CAT_API_KEY` / `WRITING_CAT_BASE_URL` / `WRITING_CAT_MODEL`
- 暴露给前端的功能实现为 `App` 的方法(可放任意 .go 文件,`main.go` 绑定 `app` 实例,前端 `window.go` 自动可见)
