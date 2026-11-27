# Felix · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + Vue 3 前端),对话自身即 agent:工具调用循环、MCP 客户端、Skill 加载、工作区记忆、go-git 版本管理。代码注释与文档均用简体中文。

## Project

- 桌面壳:Go + WebView2(Wails v2.13,frameless 自定义标题栏),入口 `main.go`
- 前端:`frontend/` Vue 3(script setup)+ TypeScript + Vite,纯 CSS 变量双主题(深/浅);入口 `src/main.ts` + `src/App.vue`
- LLM:OpenAI 兼容接口(默认 `https://api.deepseek.com/v1`);未配置 key 时对话报错提示,不提供模拟回复
- 数据持久化:`%AppData%\Felix\`(settings.json + uistate\ + workspace\<对话id>\);首次启动会把旧的 `%AppData%\bee\` 目录整体迁移过来;前端状态(对话索引与界面偏好,`wrc-*` key)存后端 `uistate\`(`UIStateLoad/UIStateSave`,启动预热内存镜像),不用 WebView2 的 localStorage(按 exe 名隔离,改名即丢)

## Commands

```powershell
wails dev          # 开发模式,热重载(需 Wails CLI;仅桌面窗口)
cd frontend; npm run dev    # 仅预览 UI(无 window.runtime/window.go,不可对话)
wails build        # 发布 exe → build/bin/felix.exe
go vet ./...       # Go 静态检查
golangci-lint run ./...  # 更严格的静态检查(errcheck/staticcheck/bodyclose 等,配置见 .golangci.yml)
go test ./...      # Go 测试(httptest 模拟 API,无需真实 key)
go test ./... -coverpkg=./... -coverprofile=cover.out  # 覆盖率:必须带 -coverpkg,按包单独统计会漏掉跨包覆盖
cd frontend; npm run build  # 前端类型检查(vue-tsc)+ 生产构建
```

> 覆盖率的统计口径:`go test ./agent -cover` 只算 agent 包**自己的**测试,会严重低估引擎覆盖率(46% vs 实际的 91%)——agent 包大部分路径是由根包的 app 级测试驱动的。判断某个包的健康度一律用 `-coverpkg=./...` 聚合。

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

- `app.go` — App 根对象:LLM 调用(`callLLM`)、`startup` 后台连 MCP + 启动 MCP 自动保活
- `perfmon/` + `perf_setup.go` — 性能埋点(卡顿诊断):与 `ctxlog` 同构的异步 JSONL 写入(`%AppData%\Felix\logs\perf-*.jsonl`),只记异常不记流水——`Start/End` 慢操作计时(超阈值或失败才落盘)、每 60s 本进程 CPU/内存/句柄采样(CPU>50% 或内存跳涨 200MB 才写,另每 10 分钟一条基线)、`PerfReport` 接收前端上报(强制 `ui.` 前缀并限 64KB)、`PerfDump` 按函数聚合转储 goroutine;LLM 与工具耗时已由 `ctxlog` 覆盖,不重复记
- 前端 `utils/perfProbe.ts` — 渲染进程侧卡顿探针(主线程被占满时后端指标完全正常,只能靠它):`longtask`(单任务 >150ms)、`loopLag`(500ms 定时器迟到 ≥250ms)、`lowfps`(每秒采样,连续两个窗口低于**本机基线** 60% 才报——120Hz 屏满帧 121,写死 60 阈值会把明显掉帧判成正常);帧率判定必须放定时器里,rAF 回调里判定在主线程被饿死时根本不执行;`Ctrl+Alt+P` 手动快照并触发 `PerfDump`
- `agent.go` — Agent 宿主侧:权限询问与自动批准(`permissionDecide`/`toolAskConfirmed`)、`tool_ask`/`tool_form` 请求与回传(`AnswerToolAsk`/`AnswerForm`)、`executeTool`(内置 + MCP)、`streamLLMWithTools`(委托 `agent.StreamLLM`);表单回传的结构化载荷在 `formanswers.go` 渲染成带 id 的可读文本(取消/超时不算失败)
- `agent/` — Agent 引擎包:`engine.go` 引擎与停止表、`loop.go` 工具循环(`Engine.Run`,轮数不设上限 + 循环检测;每轮经 `Host.CurrentModel` 重读对话模型,运行中切换模型下一轮即生效并重算预算口径)、`stream.go` SSE 流式解析、`context.go` system prompt 与 token 估算、`host.go`/`toolcontext.go` 宿主接口与工具上下文、`microcompact.go` 旧工具结果常态化占位化(最近若干轮之外的长结果换一行提示,不调模型,推迟昂贵的摘要压缩;结果已占位的旧调用参数一并瘦身为 `{}`——write/edit 的整文件正文是历史膨胀的另一半)、`parallel.go` 同轮只读工具(read/grep/glob/ls)并发预取(事件与消息仍按 calls 顺序产出);`runAgent` 的宿主侧适配在**根包** `host_adapter.go`(不在本包内)
- `tools.go` / `tools_extra.go` / `command.go` / `command_policy.go` — 内置工具(ls/read/write/grep/glob/edit/ask_user/show_files/pwsh 等)与命令权限策略;命令执行工具的**工具名随本机 shell 变化**(`command.go` `shellToolName()`:pwsh/powershell/cmd/sh),描述与 `tool_guide` 都不写死 shell;`show_files` 是模型可调用的**交付**工具(把成果文件展示为卡片,写工具改过的文件不再自动罗列);`write`/`edit` 目标在工作区外时由引擎(`agent/loop.go` `OutsideWriteTarget`)强制弹确认条,用户允许一次即放行(`agent.OutsideWriteKey` 标记 ctx)
- `background.go` — 后台任务:命令工具(pwsh)的 `background:true` 启动长驻进程(游戏控制程序/服务器),配套 `background` 工具(`action=read|wait|kill`,read/wait 只读、kill 需确认);按对话隔离,应用退出时 `killAllBackground` 清理
- `memory.go` — 记忆:工作区 `AGENTS.md`(常驻指令)+ `MEMORY.md`(`memory` 工具 `action=add|remove` 维护,scope=project),全局 `global_memory.md`(scope=global,所有对话共享),均注入 system prompt 稳定前缀
- `promptstore.go` / `prompts_api.go` / `prompts/default.md` / `agent/prompt.go` — 可编辑提示词:**全部提示词只有一个文件** `prompts/default.md`(`# [片段名]` 一级标题分段——一级标题 + 方括号是「程序用的片段 key」标记,给模型看的标题用 `##` 二级标题;旧写法 `## 片段名`/`### [片段名]` 已废弃,解析时明确报错、`//go:embed` 嵌入,文件头写明格式规则与全部可注入变量),`%AppData%\Felix\prompts\default.md` 为同名自定义文件(只写要改的段、缺段回落默认),text/template 渲染,解析/渲染失败回落默认;引擎包不带提示词文件,默认来源经 `agent.PromptDefaultSource` 注入、渲染经 `agent.Config.PromptFunc`;内置工具描述也是片段(`tool.<工具名>`,命令工具固定 `tool.shell`),动态工具按 `VisionCapable`/`HelperModel`/`VideoCapable` 等变量条件渲染,`Tool.DynamicSchema` 只负责参数;工具「怎么用」的策略集中在 `tool_guide`(`host_adapter.go` `SystemContext` 注入),工具描述只讲「是什么 + 参数」
- `skill.go` — 扫描 `<skill目录>/*/SKILL.md`(frontmatter: name/description),`use_skill` 按需加载;内置技能随 exe 分发到默认目录,落地规则是「未编辑才升级」(历史正文在 `skill_builtin_legacy.go`,改内置正文须把旧版追加进去);同目录附属文件(如 `coding/ANALYSIS.md`)不进索引,正文用 `{{SKILL_DIR}}` 占位、加载时展开为真实目录
- `web_fetch.go` + `webdoc/` — 唯一出网能力:内置工具 `web_fetch`(参数解析与结果排版在根包),抓取实现独立成 `felix/webdoc` 包:HTTP 直取(编码嗅探)+ 无头 Edge/Chrome 渲染(手写最小 CDP,不引入 chromedp/rod)+ HTML→Markdown(噪音剪枝按 class/id 分词精确匹配、主体定位);`Mode=auto` 按「正文是否疑似 JS 渲染」自动回退浏览器
- `screenshot.go` + `webdoc/screenshot.go` — 页面截图,定位是**给 AI 做视觉自检**(改完前端要「看到」渲染结果,而不是自己写 PowerShell 脚本调试截图):入口 `url` / `path`(本地文件或目录取 index.html,工作区外需确认)/ `html`(内联片段写临时页面并注入 base 标签保留相对路径),按 `viewports` 多视口(≤4,与 `agent.MaxAttachedImages` 同口径)一次拍完,`fullPage`/`maxHeight` 控制整页。webdoc 侧只产字节不碰磁盘(落盘在根包,走 `attachmentDir(agent.ConvId(ctx))`);视口用 `Emulation.setDeviceMetricsOverride` 精确设定(不是 `--window-size`,后者 headless 下含浏览器外框),截图前等 `document.fonts.ready` + 滚动触发懒加载 + 图片解码;截完按模型能力二选一——`agent.AttachImage` 附图给能看图的模型,否则 `host.VisionDescribe` 交给读图模型代看并回填文字结论(不做这一步,工具在默认纯文本模型下等于不可用)
- `mcp.go` — MCP 客户端(mcp-go):stdio/http/sse/builtin,工具以 `mcp__<server>__<tool>` 暴露;后台自动心跳 + 断线重连(`startAutoReconnect`);`type=builtin` 用 `client.NewInProcessClient` 连本进程内的 server
- `desktop.go` + `desktop_windows.go` / `desktop_other.go` — 本机桌面 GUI 操作(内置工具 `desktop`),替代模型临时编写 PowerShell 桌面脚本:`windows` 枚举顶层窗口、`shot` 截全屏/窗口(`PrintWindow` 优先,回退屏幕 BitBlt;落盘附件目录并复用 `reviewShots` 的视觉双模)、`wait` 等窗口出现/消失、`click`/`drag`(客户区相对坐标)/`type`(Unicode 注入)/`key`(`{Ctrl}c` 语法解析在 `desktop.go`,可在任意平台单测)/`focus`/`launch`/`close`(先 `WM_CLOSE` 超时再 `taskkill /T /F`)。只依赖 `golang.org/x/sys/windows` 的 LazyProc,不引入 cgo;进程内幂等设置 Per-Monitor-V2 DPI 感知(否则高 DPI 屏坐标与截图错位);非 Windows 由 `desktop_other.go` 桩返回不支持
- `builtinmcp/` — 内置 MCP server(进程内、免安装):`builtinmcp.go` 注册表(`Specs`/`Build`/`IsBuiltin`,配置用 `ConfigFunc` 每次调用读取最新设置),`deepseek.go` DeepSeek 网页搜索工具 `search`(`POST /v1/tools/search`,结果排版 Markdown、错误码分类提示)
- `view_video.go` + `video/` + `videoattach.go` / `attachpick.go` / `video_helper.go` — 视频能力(与读图同构):内置工具 `view_video`(path 传视频 / images+interval 传连续帧,工具内部按 fps 抽帧、压到 480P、必要时合成 mp4 后转 data URI);处理实现独立成 `felix/video` 包(ffmpeg/ffprobe 定位与静默执行、ExtractFrames/ExtractStill、ComposeImages、NormalizeVideo、DataURI;仅依赖本机 ffmpeg,设置项 `ffmpegPath` 可指定、空则探测 PATH);输入区视频三条入口——`attachpick.go` `PickAttachments`(附件按钮统一对话框)、`filedrop.go` `HandleDroppedPaths`(拖放)、`pastevideo.go` `SavePastedVideo`(Ctrl+V 粘贴),三者共用 `classifyPaths` 分流;发送时 `prepareVideos` 不做任何预处理:路径以文本随消息附带,由模型自行决定是否调 `view_video` 并自拟描述词;`video_helper.go` 是「视频代看模型」调用;引擎侧经 `agent.VisionVideo`(video_url part + fps/media_resolution)附加(只由工具内部触发),单轮上限 `agent.MaxAttachedVideos=1`,用完降级为一行占位
- `clipboard.go` / `clipboard_windows.go` / `clipboard_bitmap.go` / `attach_prefix.go` / `filedrop.go` / `attachpick.go` — 附件入口统一成「接受任意对象」:三条入口(附件按钮 `PickAttachments`、拖放 `HandleDroppedPaths`、剪贴板 `PasteClipboardAttachments`)都调 `classifyPaths` 分流为 图片/视频/文件与文件夹(`PickedFile{Path,Name,IsDir}`,只带路径不预读内容);WebView2 里 JS 的 `File` 没有 path、文件夹更是读不到内容,所以资源管理器复制后粘贴由宿主读剪贴板 CF_HDROP(`DragQueryFileW`);没有 CF_HDROP 时再读**图片对象**(从网页/微信/Word/截图工具复制的位图,只有像素没有路径):注册格式 "PNG"/"JFIF" 直接落盘,CF_DIBV5/CF_DIB 经 `clipboard_bitmap.go` 的 `dibToPNG` 解成 PNG(支持 BI_RGB/BI_BITFIELDS 的 8/16/24/32 位,32 位 alpha 全 0 视为不透明;剪贴板里有非空 CF_UNICODETEXT 时优先让位给文本,避免 Excel 复制单元格被位图预览截胡),结果以 `HasImages` 标记;两样都没有才回退到前端 data URI 落盘(截图)与纯文本粘贴,且前端 `onPaste` 必须在第一个 await 之前同步快照 `clipboardData`(让出事件循环后 DataTransfer 已失效);发送时 `attach_prefix.go` 的 `attachAttachmentPrefix` 只做一件事:把四类附件的**原绝对路径**清单(不复制文件、不预读内容)拼成「用户原话 + 附件代码块」(片段 `attach_note.md`),清单里没有任何使用指导,模型自行决定 ls/read/view_image/view_video 或都不用;唯一仍落盘的是剪贴板位图(没有源路径,见 `pasteimage.go`/`pastevideo.go`/`clipboard.go` → `%AppData%\Felix\attachments\<对话id>\`)
- `fonts_windows.go` — `ListSystemFonts`:读注册表返回系统已安装字体(内容字体下拉)
- `openpath.go` / `htmlpreview.go` — `openpath.go` 气泡路径点击打开:InspectPath(目录/exe/文本/其他探测)、OpenExternal(默认程序打开)、ReadTextPreview(文本预览,不限工作区、≤1MB)、RevealInExplorer(交付卡片里工作区外文件的「打开所在位置」,Windows 走 `explorer /select,`);前端按类型分流:目录→资源管理器、exe→二次确认、文本→自带预览层、其他→默认程序,URL 走 Wails BrowserOpenURL。交付卡片的按钮同源:`👁 查看`/`查看源码` 走 ReadTextPreview,`▶ 预览` 走 `htmlpreview.go` 的 ReadInlineHtml(内联相对资源;工作区外文件也允许,内联边界收窄为文件所在目录),`↗ 打开` 走 openPath
- `workspace.go` / `git.go` — 对话专属工作区、路径安全、go-git 自动提交/历史/回退;影子仓库的忽略规则 = 内置默认清单(`builtinExcludeNames`:node_modules 等常见依赖/构建产物目录与嵌套 `.git`,最低优先级、可被工作区 `.gitignore` 的 `!` 规则找回)+ 用户 git 配置(工作区 `.gitignore` + 用户级 `core.excludesFile`),另无条件排除记忆文件与粘贴落盘目录;规模熔断按同一口径计数
- `settings.go` / `dpapi_windows.go` — 设置持久化与密钥 DPAPI 加密
- `stream.go` / `thinking_caps.go` — SSE 流式对话(`chat:stream` 事件带全局 `seq`,段事件协议;`StartStream`/`StopStream`/`GenerateMeta`;`thinkingParamFor` 按模型注入思考参数;`ThinkingCaps` 暴露 `agent.ThinkingCapabilities` 给前端,思考下拉的可选档位/标签由 `agent/stream.go` 的 `thinkingCapsRules` 单点决定——与下发参数的 `thinkingStrengthRules` 逐条对应,`agent/thinking_caps_test.go` 校验,改一处必须同步另一处)
- `frontend/src/App.vue` — 前端主状态与 sendPrompt 流式核心;`components/` 各 UI 组件(单文件 SFC);`composables/` useChatStore/useLocalStorage;`utils/` markdown/inline/context 等;`wails.d.ts` 绑定类型;弹窗(SettingsModal 等)经 `defineAsyncComponent` 懒加载,组件 props 绑定用 camelCase(`:onOpenDir` 等,`defineAsyncComponent` 下 kebab-case 映射不可靠)

## Conventions

- Go:标准库风格,根包单文件平铺;可脱离桌面壳复用的逻辑拆独立子包(`agent/` 引擎、`webdoc/` 抓取、`builtinmcp/` 内置 MCP server),注释写简体中文;表驱动测试,用 `httptest` 模拟 LLM API
- 工具权限:只读默认放行;写操作默认受工作区约束(逃逸拒绝,见 `pathInWorkspace` 测试),目标在工作区外时强制弹一次确认条(与权限模式无关),用户允许后放行(对话开启「自动批准」时由前端自动应答);命令工具只要求 `command`(purpose/impact 已随「不再审核」一并移除),标记 `NoConfirm`/`NoTimeout`——不再逐次询问用户,危险命令只由 `command_policy.go` 的极危黑名单硬拦(命中即拒绝执行,原因回给模型);引擎判断「是不是命令工具」一律走 `isShellTool`(兼容历史名 run_command),不要在别处硬编码工具名
- 前端:组件位于 `frontend/src/components/`,状态/常量用 `wrc-*` localStorage key;样式用 CSS 变量,勿硬编码颜色
- 暴露给前端的功能实现为 `App` 的方法(可放任意 .go 文件,`main.go` 绑定 `app` 实例,前端 `window.go` 自动可见)
