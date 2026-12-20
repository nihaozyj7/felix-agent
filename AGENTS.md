# Felix · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + Vue 3 前端),对话自身即 agent:工具调用循环、MCP 客户端、Skill 加载、工作区记忆、go-git 版本管理。代码注释与文档均用简体中文。

**细则在 `docs/`(见文末索引),本文件只留索引与最易踩错的硬约束。改某块代码前先读对应 docs 文件。**

## Project

- 桌面壳:Go + WebView2(Wails v2,frameless 自定义标题栏;版本以 go.mod 为准),入口 `main.go`
- 前端:`frontend/` Vue 3(script setup)+ TypeScript + Vite;样式 Tailwind CSS v4——`styles/theme.css` 的 CSS 变量经 `tailwind.css` 的 `@theme inline` 生成 `bg-*`/`text-*` 令牌,`[data-theme]` 切换深浅主题;入口 `src/main.ts` + `src/App.vue`
- LLM:OpenAI 兼容接口(默认 `https://api.deepseek.com/v1`);未配置 key 时对话报错提示,不提供模拟回复
- 数据持久化:`%AppData%\Felix\`(由 `os.UserConfigDir()` 决定)——settings.json、`uistate\`、`conversations\<对话id>.json`(正文快照,损坏回落 `.bak`、空快照拒绝覆盖非空)、`workspace\<对话id>\`、`attachments\<对话id>\`、`toolcache\<对话id>\`、`compact\<对话id>\`、`git\<对话id>`(影子仓库元数据)、`logs\`、`prompts\`、`skills\`、window.json。首次启动整体迁移旧的 `%AppData%\bee\`。前端状态存后端 `uistate\`(`UIStateLoad/UIStateSave`),不用 WebView2 的 localStorage(按 exe 名隔离,改名即丢)
- 暴露给前端的功能一律实现为 `App` 的方法(可放任意 .go 文件,前端 `window.go` 自动可见)

## 常用命令

```powershell
go test ./...              # 单测(httptest 模拟 API,无需真实 key)
cd frontend; npm run build # 前端类型检查(vue-tsc)+ 生产构建
wails build                # 产出 build/bin/felix.exe。交付/发布前才跑;完成用户的功能需求后必须产出该 exe
pwsh scripts/check.ps1     # 交付前门禁:gofmt + vet + golangci-lint + 全量测试 + 前端构建(-SkipTests 可跳过测试)
```

- **触发条件分档**:小改动只跑相关验证(相关包测试 + 必要编译),不跑无关全量,验证串行、不开常驻 dev server;`wails build` / `check.ps1` 是交付门禁,不是每次小改动都要跑
- 端到端脚本 `scripts/e2e-*.mjs` 的完整清单(每个覆盖什么)、e2e 「不碰用户数据」的实现机制、覆盖率口径、PowerShell 拆参等坑 → `docs/开发与验证.md`
- 以 ACP agent 模式跑:`felix.exe --acp`(无窗口,stdio JSON-RPC,供编辑器接入;stdout 只能有 JSON-RPC,日志一律 stderr;无窗口时工具授权走 `session/request_permission`,表单与循环检测降级)

## 硬约束速查(每条 docs 里都有依据)

- **工作区登记唯一真相是 `workspace\index.json`**:`workspaceFor` 懒创建(只给写路径用),只读接口一律用 `workspaceIfRegistered`——读路径懒创建会跟前端并发的 `ReuseWorkspace` 抢写,把项目工作区覆盖成临时目录。前端 UI 索引里的 `workspace` 只是镜像,启动时按后端 `RegisteredWorkspaces()` 无条件回填
- **回退到此回复不用 go-git `HardReset`**(它不过忽略规则,会删掉 `node_modules/`、`.env`、`.gitignore` 等未跟踪文件):按 DiffTree 逐路径写回 + 安全引用;细节见宿主文档
- **系统提示词集中在 `prompts/default.md`，输入框 `/` 指令是用户消息模板，改 `frontend/src/utils/slashCommands.ts`**:改提示词必须同步测试断言——断言只测行为与不变式(设置值出现在 prompt、MEMORY.md 在 base 之后、模板分支生效、路径在代码块里),不能测措辞或标题
- **工具只提供,不教「何时用」**(用户明确):是否/何时用某个工具、何时派单由模型自己判断,不要往 `prompts/default.md` 的 base 或工具段里补「什么情况下该用 X」这类工作指导;参数的使用场景一句话写在 schema 描述里即可。模型的判断力只会越来越强,人不需要教它怎么用工具
- **记忆预算**:`MEMORY.md` 8KB / `global_memory.md` 4KB,超限拒绝写入而不是截断;`AGENTS.md` 不设上限,但每轮注入,只写读不到的信息
- **压缩**:路径与子 agent 有一长串必踩约束(虚拟工具段绝不能进模型上下文、沙箱子 agent 路径只能走 `Sandbox.Resolve`、段 ID 用内容哈希、产物不设长度上限、子 agent 不设轮数/token 上限、校验要求每段真被读到结尾)→ `docs/架构-引擎与上下文.md`
- **协同 agent**:`collab:progress` 独立 topic、等事件走 `agent_wait`(不要轮询)、出错用 `agent_retry`(别销毁重派)、删对话必须 `stopAll`、状态栏 token 与缓存命中率合并协同消耗而上下文占比/消息数不合并 → `docs/架构-协同agent.md`
- **前端**:圆角只用四档令牌(`rounded-xs/ctrl/card/modal`);遮罩关闭只用 `v-dismiss`(不要 `@click`);滚动容器禁 `scroll-behavior: smooth`;状态栏对齐偏移只写在 `tailwind.css` 的 `.sb-num`;大浮层复用设置弹层骨架;速率与上下文预算按 convId 隔离、发起请求用 `modelForConv(convId)` → `docs/架构-前端.md`
- **工具权限**:目标实际逃逸工作区的写入不直接拒绝,而是弹一次确认(`agent.OutsideWriteApproved`);命令工具名随本机 shell 变化,判定一律走 `isShellTool`;MCP 连接必须在锁外关闭
- **设置的每个前端字段都必须在 Go `Settings` 结构体里有对应字段**,否则保存时静默丢掉该键
- **OCR 工具默认关闭且软件默认不打包引擎/模型**:`ocrEnabled` 默认 false,`%AppData%\Felix\ocr\` 四个文件(onnxruntime.dll/det.onnx/rec.onnx/dictionary.json)未齐时工具 schema 不暴露;下载走 npm 包并按固定 SHA-256 校验;`ocr_native.go` 是 cgo(需 MinGW gcc),改 `ocr_engine.cpp` 后先跑 `TestOCRRecognizeIntegration`(设 `FELIX_OCR_TEST_DIR`)验证
- **常驻 goroutine 一律用 `safeGo`**(裸 `go` 里 panic 会结束整个进程,用户只看到闪退)

## 文档索引

| 文件 | 内容 |
|---|---|
| `docs/开发与验证.md` | 全部命令与 e2e 脚本清单、e2e/自检注入机制与坑、覆盖率口径、Go 编码约定 |
| `docs/架构-引擎与上下文.md` | `agent/` 引擎与工具循环、提示词存储、记忆、技能、MCP、上下文成本在线治理、压缩全部路径与子 agent、压缩可见性、流式与思考档位、设置持久化 |
| `docs/架构-宿主与工具.md` | App 根对象、工具执行与权限、用户引导、后台进程、web_fetch、附件入口、工作区与 git、perfmon、预览、窗口/退出/panic 兜底、plan 面板、ACP、`/` 与 `@` 输入 |
| `docs/架构-协同agent.md` | 多对话协同 agent(派单、信箱、等待、状态栏合并)的全部约束 |
| `docs/架构-前端.md` | App.vue、状态栏口径、右侧菜单、速率信息行、滚动、位置指示器、圆角/遮罩/弹窗、组件约定 |
| `docs/前端界面设计说明.md` | 界面现状与设计基线 |

## 文档维护(本文件与 `docs/`、`MEMORY.md`)

- **只写「代码里读不到」的**:模块职责一行、能阻止未来一次错误的约束、用户的明确要求。不复述实现细节(代码与 git log 里都有),不写「要小心/要简洁」这类行为期望。
- **改提示词必须同步测试断言**:断言只能测行为与不变式,不能测措辞或标题。历史教训:三次精简提示词留下 11 个红测试,全是断言旧文案。
- **发现不符就当场改掉**:文件与代码不一致时直接改这一行,不要追加勘误或「已废弃」备注。
- 细则外溢时写进 `docs/` 对应文件并在本文件留索引,别让本文件重新膨胀(目标 6~8KB)。
