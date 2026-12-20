# Felix · AI 助手工作指南

> 给第一次接手的助手:先读这里,细节在 `docs/`(文末索引),改某块代码前先读对应文档。本文件只留任务入口与最容易踩错的硬约束;发现与代码不符直接改这一行,不追加「已废弃」备注。

## 项目是什么

Felix 是 Wails v2 桌面大模型对话应用(**Go 1.25 + WebView2** 无边框窗口;**Vue 3 + TypeScript + Vite + Tailwind CSS v4**)。对话自身即 agent:模型在工具循环里自主调用内置与 MCP 工具直到给出最终回复。数据在 `%AppData%\Felix\`。

- **根包**(`main.go`、`app.go`、`settings.go` 等):入口、窗口、LLM 流式调用、设置与对话/UI 状态;Go 标准库风格,单文件平铺。
- **引擎** `agent/`:可脱离桌面壳复用的包——工具循环(`loop.go`)、上下文与预算(`context.go`/`context_pressure.go`/`microcompact.go`/`overflow.go`)、SSE 解析、提示词组装(`prompt.go`)。宿主胶水在 `agent.go`、`host_adapter.go`。
- **工具**:25 个内置工具(16 个宿主工具:`ls/read/write/grep/edit/glob/ask_user/show_files/background/memory/use_skill/web_fetch/view_image/plan/ocr` + 随本机 shell 命名的命令工具;9 个协同工具 `agent_*`)经 `registerTool` 注册;描述来自 `prompts/default.md` 的 `tool.<名称>` 段(命令工具固定 `tool.shell`)。MCP 客户端 `mcp.go`,内置 DeepSeek 搜索 server `builtinmcp/`。
- **子包**:`webdoc/`(网页抓取)、`ctxlog/` + `cmd/ctxreport`(上下文埋点与报告)。
- **版本管理**:`git.go` + `workspace.go`,每个对话有专属工作区,内置「影子仓库」用 go-git 自动提交,可回退到任意一条 AI 回复。
- **前端** `frontend/src/`:`App.vue` 装配与事件分派;`composables/` 管状态(`useChatStore`/`useSettings`/`useStreamPlayer`/`useSendQueue`/`useConversations` 等);`components/` 单文件组件;`utils/` 共用格式化与纯函数;播放逻辑在 `streamModel.ts` + `useStreamPlayer.ts`。
- **提示词**:唯一源是 `prompts/default.md`(`# [片段名]` 分段,`//go:embed` 进二进制);用户覆盖在 `%AppData%\Felix\prompts\default.md`。

## 怎么运行

```powershell
wails dev          # 开发模式(热重载,需 Wails CLI)
wails build        # 交付构建 → build/bin/felix.exe
cd frontend; npm run dev   # 仅浏览器预览 UI(无 window.go,不可对话)
felix.exe --acp    # ACP agent 模式(无窗口,stdio JSON-RPC)
```

- 构建/测试需 MinGW gcc(`CGO_ENABLED=1`):OCR 桥 `ocr_native.go` 是 cgo。
- 版本号在 `wails.json` 的 `productVersion`;测试版 `YY.MM.DD-Beta.hh.mm`,稳定版 `YY.MM.DD`。

## 常见任务 → 入口 → 必须同步的改动 → 验证

| 任务 | 入口 | 同步改动 / 先读 | 验证 |
|---|---|---|---|
| 内置工具 | `tools*.go` 等,`registerTool` | `prompts/default.md` 加 `tool.<名称>` 段(缺段模型看不到说明);schema 可走 `DynamicSchema` | 相关 `go test` + `go vet ./...` |
| 提示词 | 只改 `prompts/default.md` | 依赖行为的测试断言(只断言行为与不变式,不断言措辞) | 相关测试;真实验证见 `promptlab_test.go` |
| 设置项 | 设置界面 + `composables/useSettings.ts` | **`settings.go` 的 `Settings` 结构体必须有对应字段**,否则保存时静默丢键;`types.ts` 镜像 | 前端 build + Go 测试 |
| 前端界面 | `App.vue`、`components/`、`composables/` | 样式令牌 `styles/theme.css`、`styles/tailwind.css`;读 `docs/架构-前端.md` | `cd frontend; npm run build` + 对应 `scripts/e2e-*.mjs` |
| 上下文/压缩 | `agent/context*.go`、`microcompact.go`、`overflow.go`;根包 `context*.go`、`compact*.go` | 状态栏 `ctx_budget` 口径;读 `docs/架构-引擎与上下文.md` | 相关 `go test` |
| 协同 agent | `collab*.go`、`collab_tools.go`、`collab_wait.go` | `prompts/default.md` 的 `tool.agent_*`;读 `docs/架构-协同agent.md` | 相关 `go test` + `scripts/e2e-collab-*.mjs` |
| 工作区/git | `workspace.go`、`git.go`、`workspace_dirty.go` | 回退逻辑见硬约束;读 `docs/架构-宿主与工具.md` | 相关 `go test` |
| MCP/技能/记忆 | `mcp.go`、`skill.go`、`memory.go` | 内置技能正文改动要把旧正文摘要追加到 `skill.go` 的 `builtinSkillLegacyHashes` | 相关 `go test` |
| OCR | `ocr_engine/`、`ocr_native.go`、`ocr_tool.go`、`ocr_install.go` | 需 gcc;改 `ocr_engine.cpp` 后跑 `TestOCRRecognizeIntegration`(设 `FELIX_OCR_TEST_DIR`) | 对应测试 |
| 流式事件/渲染 | `stream.go`、`agent/stream.go` | 前端 `streamModel.ts`、`streamPayload.ts`、`useStreamPlayer.ts` 的事件 kind 同步 | 前端 build + Go 测试 |

## 容易出错的地方(硬约束)

- **工作区登记唯一真相是 `workspace\index.json`**:写路径用 `workspaceFor`(懒创建),**只读接口一律用 `workspaceIfRegistered`**——读路径懒创建会与前端并发 `ReuseWorkspace` 抢写,把项目工作区覆盖成临时目录。
- **回退到某条回复不能改回 go-git `HardReset`**:它不过忽略规则,会删掉 `node_modules/`、`.env`、`.gitignore` 等未跟踪文件。现行做法是 `HEAD..target` 的 DiffTree 逐路径写回 + 恢复与目标版本不一致的已跟踪文件,并留 `refs/felix/pre-revert/<ts>` 备份。
- **记忆有硬上限**:`MEMORY.md` 8KB、`global_memory.md` 4KB(`memoryBudgetProject/Global`),超限拒绝写入而非截断;`AGENTS.md` 无代码上限但每轮注入,只写「代码里读不到」的内容。`MEMORY.md` 是本地状态、已 gitignore;`AGENTS.md` 入库。
- **工具只提供能力,不教「何时用」**(用户明确要求):不要往 `base` 或工具段写「什么情况下用 X」的决策指导;参数使用场景一句话写在 schema 描述里即可。
- **常驻 goroutine 一律用 `safeGo`**(`panic_guard.go`):裸 `go` 里的 panic 会结束整个进程。
- **命令工具名随本机 shell 变化**(Windows `pwsh`/`powershell`/`cmd`,其余 `sh`):判定走 `isShellTool`,不要写死 `pwsh`。
- **写入实际逃逸工作区不直接拒绝**:引擎强制弹一次确认(`agent/loop.go` 的 `OutsideWriteTarget` / `OutsideWriteKey`),任何权限模式下都问。
- **OCR 默认关闭**(`settings.OCREnabled=false`),不打包 onnxruntime 与模型:四个文件未齐时 `ocr` schema 不暴露;首次启用从 npm 包下载并校验固定 SHA-256(`ocr_install.go`)。
- **前端硬规则**(细则在 `docs/架构-前端.md`):圆角只用 `rounded-xs/ctrl/card/modal` 四档;遮罩关闭只用 `v-dismiss`,不写 `@click`;滚动容器禁 `scroll-behavior: smooth`;状态栏对齐微调只写 `tailwind.css` 的 `.sb-num`;同体量大浮层复用设置弹层骨架;速率与上下文预算按 convId 隔离,请求用 `modelForConv(convId)`。
- **协同 agent**:等事件用 `agent_wait`(事件驱动,不要轮询);出错用 `agent_retry`(不销毁重派);`collab:progress` 独立 topic;删对话必须 `stopAll`;状态栏 token 与缓存命中率合并协同消耗,上下文占比与消息数不合并。
- **改提示词必须同步测试**:断言只测行为与不变式;历史上精简提示词留下过断言旧文案而变红的测试。
- **改内置技能正文必须登记旧正文摘要**:把被替换正文的 `skillTextHash` 追加到 `skill.go` 的 `builtinSkillLegacyHashes`,退役技能追加到 `retiredBuiltinSkillHashes`,否则老用户本机那份不会升级/清理。

## 怎么验证

分两档:日常小改动只跑相关验证;交付门禁不是每次小改必跑。

```powershell
go test ./agent -run <TestName>     # 日常:只跑相关用例
go vet ./...
cd frontend; npm run build          # vue-tsc 类型检查 + Vite 构建

pwsh scripts/check.ps1              # 交付门禁:gofmt + vet + golangci-lint + 全量测试(-coverpkg=./...)+ 前端 build
pwsh scripts/check.ps1 -SkipTests   # 只跑格式/静态检查/前端构建
wails build                         # 产出 build/bin/felix.exe
go test ./... "-coverpkg=./..." "-coverprofile=cover.out"   # 覆盖率必须聚合,参数要加引号
```

- **PowerShell 拆参**:不带引号的 `-coverpkg=./...` 会在 `=` 后的点处被拆成两个参数(Go 收到空 pattern、profile 不落盘);带点号的 go 参数一律加引号。
- **gofmt**:`.go` 文件 CRLF/LF 混存,裸 `gofmt -l .` 全误报;`check.ps1` 已按 LF 归一化比对。
- **端到端** `scripts/e2e-*.mjs`:需 `wails build` 产物;脚本把 `APPDATA` 指到临时目录、模型指向假 OpenAI 服务,界面操作经 `FELIX_SELFTEST_JS` 注入(`selftest.go`)。清单与注入坑见 `docs/开发与验证.md`。
- **提示词行为验证**:`go test -tags promptlab -run TestLab -v -timeout 1800s`,需 `LAB_KEY`/`LAB_BASE`/`LAB_MODEL`/`LAB_N`(见 `promptlab_test.go` 文件头)。

**交付约定**(用户要求):完成用户的功能需求后必须编译产出 `build/bin/felix.exe`,并 `git commit` + `git push origin main`,不等用户提醒。

## 文档索引

| 文件 | 内容 |
|---|---|
| `docs/开发与验证.md` | 全部命令、e2e 清单与机制、覆盖率口径、Go 编码约定 |
| `docs/架构-引擎与上下文.md` | `agent/` 引擎、工具循环、提示词存储、记忆、技能、MCP、上下文预算与压缩 |
| `docs/架构-宿主与工具.md` | App 根对象、工具权限、后台进程、web_fetch、附件、工作区与 git、ACP |
| `docs/架构-协同agent.md` | 协同 agent(派单、信箱、等待、状态栏合并)的全部约束 |
| `docs/架构-前端.md` | 前端约定与踩坑(圆角、遮罩、弹窗骨架、滚动、状态栏口径) |
| `docs/前端界面设计说明.md` | 界面现状与设计基线 |
| `docs/review/` | 两轮代码审查报告与修复记录(历史资料,非现行规范) |

## 维护本文件

只写代码里读不到的东西:模块职责一行、能阻止未来一次错误的约束、用户明确要求。细则外溢时写进 `docs/` 并在此留索引,别让本文件膨胀(目标 ≤10KB)。
