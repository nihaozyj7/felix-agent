# Felix · 桌面大模型对话应用

Wails v2 桌面端大模型聊天应用:Go 1.25.5 后端 + WebView2 无边框窗口,前端 Vue 3 + TypeScript + Vite + Tailwind CSS v4,单 exe 发布。**对话自身即 agent**——模型在工具循环里自主调用内置与 MCP 工具,直到给出最终回复;用户数据一律在 `%AppData%\Felix\`。

当前主要能力:24 个内置工具(14 个宿主工具 `ls/read/write/grep/edit/ask_user/show_files/background/memory/use_skill/web_fetch/view_image/plan/ocr` + 随本机 shell 命名的命令工具 + 9 个协同工具 `agent_*`);MCP 客户端(stdio / HTTP / SSE,另有进程内内置的 DeepSeek 搜索 server,工具名 `mcp__<server>__<tool>`);Skill 加载与工作区记忆(`AGENTS.md` 常驻指令 + `MEMORY.md` 持久事实,与全局记忆一起拼进 system prompt 稳定前缀);上下文预算与摘要压缩;每对话专属工作区 + go-git 影子仓库(自动提交、可回退到某条 AI 回复);OCR(默认关闭);ACP 模式(`felix.exe --acp`,无窗口 stdio);上下文埋点 `ctxlog/` + `cmd/ctxreport`。

## 代码分布

应用源码与 Wails 工程在 `app/`，下文源码路径及 Go、前端命令均相对该目录。`docs/`、`scripts/`、工作区记忆及交付路径相对仓库根。更新 `app/wails.json` 版本后从仓库根运行 `pwsh scripts/build.ps1`。

- 根包 `package main`,单文件平铺:`main.go` 窗口入口、`app.go` 暴露给前端的绑定、`stream.go` 流式对话与 `chat:stream` 事件、`tools*.go` 内置工具注册(`registerTool`)、`agent.go`/`host_adapter.go` 宿主胶水、`workspace.go`/`git.go` 工作区与影子仓库、`settings.go`/`uistate.go` 持久化、`memory.go`/`skill.go`/`mcp.go` 能力接入、`collab*.go` 协同 agent、`compact*.go` 压缩、`acp_bridge.go` ACP 桥。
- 可脱离桌面壳复用的子包:`agent/`(工具循环 `loop.go`、上下文与预算、SSE 解析、提示词组装)、`webdoc/`(网页抓取)、`builtinmcp/`、`compact/`、`ctxlog/`、`acp/`。
- 前端 `frontend/src/`:`App.vue` 只做装配与事件分派;状态在 `composables/`;组件在 `components/`;`streamModel.ts` + `useStreamPlayer.ts` 负责段事件 → 播放视图;持久化一律经 `utils/uiStore`。
- 提示词唯一源是 `prompts/default.md`(`# [片段名]` 分段,`//go:embed` 进二进制,含 `base` 与各 `tool.<名称>` 段);用户覆盖在同名文件的 `%AppData%\Felix\prompts\default.md`。
- 设计/踩坑细则在 `docs/`(见文末索引),改某块代码前先读对应文档。

## 容易踩错的硬约束

- **工作区登记的唯一真相是 `%AppData%\Felix\workspace\index.json`**:写路径用 `workspaceFor`(懒创建),只读接口一律用 `workspaceIfRegistered`——读路径懒创建会和前端并发登记抢写,把真实工作区覆盖成临时目录。
- **回退到某条回复不能用 go-git `HardReset`**:它不过忽略规则,会删掉 `node_modules/`、`.env`、`.gitignore` 等未跟踪文件。现行做法是 `HEAD..target` 的 DiffTree 逐路径写回已跟踪文件,并留 `refs/felix/pre-revert/<ts>` 备份。
- **常驻 goroutine 一律走 `safeGo`**(`panic_guard.go`):裸 `go` 里的 panic 会让整个进程退出。
- **命令工具名随本机 shell 变化**(Windows `pwsh`/`powershell`/`cmd`,其余 `sh`):判定走 `isShellTool` / `shellToolName()`,不要写死 `pwsh`;提示词段固定叫 `tool.shell`。
- **写入逃出工作区不直接拒绝**:引擎强制弹一次确认(`agent/loop.go` 的 `OutsideWriteTarget` / `OutsideWriteKey`),任何权限模式下都问。
- **设置项必须落到 `settings.go` 的 `Settings` 结构体字段**:缺字段时 JSON 往返会静默丢键,前端改动看似生效、保存一次即回退;同步维护 `frontend/src/types.ts` 与 `composables/useSettings.ts` 的镜像。
- **新增内置工具要补 `prompts/default.md` 的 `tool.<名称>` 段**:描述来自那里直接进发给模型的 schema,缺段模型看不到任何说明;参数解析一律用 `decodeToolArgs`(拒绝未知字段并报出可用参数),裸 `json.Unmarshal` 会把拼错的参数名静默忽略、退回默认值。
- **改内置技能正文(`assets/skills/` 下)必须把被替换正文的摘要登记到 `skill.go` 的 `builtinSkillLegacyHashes`**(退役技能登记到 `retiredBuiltinSkillHashes`):老用户本机的旧文件只有命中历史摘要才会被升级或清理。
- **提示词只提供能力,不教「何时用」**(用户明确要求):「什么情况下用 X」的决策指导不写进 `base` 或工具段,参数使用场景一句话留在 schema 描述里。改提示词时同步检查测试——断言只测行为与不变式,别断言旧文案。
- **记忆有体积硬上限**:`MEMORY.md` 8KB、`global_memory.md` 4KB,超限拒绝写入而非截断;`AGENTS.md` 无代码上限,但每轮全量注入。三者只写「代码里读不到、能阻止未来一次错误决策」的长期结论(外部约束、非显然的设计取舍、用户明确要求),不写实现细节、文件清单与临时进度。`MEMORY.md` 是本地状态、已在 `.gitignore`;`AGENTS.md` 正常入库。
- **前端硬规则**(细则见 `docs/架构-前端.md`):圆角只用 `rounded-xs/ctrl/card/modal` 四档令牌,不写一次性数值;遮罩关闭只用 `v-dismiss`;滚动容器禁 `scroll-behavior: smooth`;速率与上下文预算按 `convId` 隔离,发起请求用 `modelForConv(convId)`;同体量大浮层复用设置弹层骨架。
- **协同 agent**:等事件用 `agent_wait`(事件驱动,不轮询);出错用 `agent_retry`,不销毁重派;删对话必须 `stopAll`;状态栏 token 与缓存命中率合并协同消耗,上下文占比与消息数不合并。

## 验证与交付

日常小改动只跑相关验证:改 Go 跑相关 `go test` 与 `go vet ./...`,改前端跑 `cd frontend; npm run build`(vue-tsc 类型检查 + 构建)。`pwsh scripts/check.ps1` 是交付门禁(gofmt 按 LF 归一化比对 + vet + golangci-lint + 全量测试 + 前端 build,`-SkipTests` 可跳过用例),只在发布/交付前或用户要求时跑,不是每次小改的必跑项。构建与测试需要 MinGW gcc(`CGO_ENABLED=1`,OCR 桥 `ocr_native.go` 是 cgo)。

- 覆盖率统计一律 `go test ./... "-coverpkg=./..."`,漏掉 `-coverpkg` 会严重低估;PowerShell 会把不带引号的 `-coverpkg=./...` 在 `=` 后的点处拆成两个参数(空 pattern、退出码仍为 0),带点号的 go 参数必须加引号。
- 裸 `gofmt -l .` 在本仓库无效:`.go` 文件 CRLF/LF 混存,会被全报为不合规;`check.ps1` 已按 LF 归一化比对。
- 端到端脚本 `scripts/e2e-*.mjs` 需要 `wails build` 产物;它们把 `APPDATA` 指向临时目录、模型指向假 OpenAI 服务,界面操作经 `FELIX_SELFTEST_JS` 注入(`selftest.go`),不碰用户数据。
- 提示词/Skill 的行为验证靠 build tag `promptlab` 打真实模型(`LAB_KEY`/`LAB_BASE`/`LAB_MODEL`/`LAB_N`),不参与常规测试。
- 代码约定:Go 标准库风格、根包单文件平铺、注释写简体中文、表驱动测试,用 `httptest` 模拟 LLM API(常规测试不需要真实 key)。
- **交付约定**(用户明确要求):完成了用户的功能/改动需求后,必须编译产出 `build/bin/felix.exe`,并 `git commit` + `git push origin main`,不等用户提醒;纯问答、排查或只读讨论没有文件改动,不触发这些动作。版本号写在 `wails.json` 的 `productVersion`,测试版格式 `YY.MM.DD-Beta.hh.mm`,稳定版 `YY.MM.DD` 仅在用户要求时使用。

## 文档索引

| 文件 | 内容 |
|---|---|
| `docs/开发与验证.md` | 全部命令、e2e 清单与机制、覆盖率口径、Go 编码约定 |
| `docs/架构-引擎与上下文.md` | `agent/` 引擎、工具循环、提示词存储、记忆、技能、MCP、上下文预算与压缩 |
| `docs/架构-宿主与工具.md` | App 根对象、工具权限、后台进程、网页抓取、附件、工作区与 git、ACP |
| `docs/架构-协同agent.md` | 协同 agent 的派单、信箱、等待与状态栏合并 |
| `docs/架构-前端.md` | 前端约定与踩坑(圆角、遮罩、弹层骨架、滚动、状态栏口径) |
| `docs/前端界面设计说明.md` | 界面现状与设计基线 |
| `docs/review/` | 历史审查记录,仅供参考,不是现行规范 |

本文件在对话以本目录为工作区时作为 `AGENTS.md` 每轮注入 system prompt 并参与前缀缓存,改动会让已有对话的缓存失效一次。只留模块职责一行、能阻止未来一次错误的约束与用户明确要求;细则外溢时写进 `docs/` 并在此留索引,发现与代码不符直接改对应行。
