# Felix · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + Vue 3 前端),对话自身即 agent:工具调用循环、MCP 客户端、Skill 加载、工作区记忆、go-git 版本管理。代码注释与文档均用简体中文。

## Project

- 桌面壳:Go + WebView2(Wails v2,frameless 自定义标题栏;版本以 go.mod 为准),入口 `main.go`
- 前端:`frontend/` Vue 3(script setup)+ TypeScript + Vite;样式为 Tailwind CSS v4——`styles/theme.css` 的 CSS 变量经 `tailwind.css` 的 `@theme inline` 生成 `bg-*`/`text-*` 令牌,`[data-theme]` 切换深浅主题;入口 `src/main.ts` + `src/App.vue`
- LLM:OpenAI 兼容接口(默认 `https://api.deepseek.com/v1`);未配置 key 时对话报错提示,不提供模拟回复
- 数据持久化:`%AppData%\Felix\`(settings.json + uistate\ + workspace\<对话id>\ + attachments\<对话id>\ + toolcache\<对话id>\ + logs\ + prompts\ + skills\);首次启动迁移旧的 `%AppData%\bee\`;前端状态存后端 `uistate\`(`UIStateLoad/UIStateSave`),不用 WebView2 的 localStorage(按 exe 名隔离,改名即丢)

## Commands

```powershell
wails dev          # 开发模式,热重载(需 Wails CLI;仅桌面窗口)
wails build        # 发布 exe → build/bin/felix.exe,交付前必跑
pwsh scripts/check.ps1           # 交付前门禁:gofmt(按 LF 归一化比对)+ vet + golangci-lint + 全量测试 + 前端构建(-SkipTests 可跳过测试)
go vet ./...       # Go 静态检查
golangci-lint run ./...  # 更严格的静态检查(配置见 .golangci.yml)
go test ./...      # Go 测试(httptest 模拟 API,无需真实 key)
go test ./... "-coverpkg=./..." "-coverprofile=cover.out"  # 覆盖率,必须带 -coverpkg;PowerShell 会给不带引号的 =值 拆参(见下方说明)
cd frontend; npm run build  # 前端类型检查(vue-tsc)+ 生产构建
cd frontend; npm run dev    # 仅预览 UI(无 window.go,不可对话)
node scripts/e2e-picker-default.mjs  # 端到端:点模型默认取第二档思考程度(先 wails build -o felix-verify.exe)
node scripts/e2e-sidebar-elapsed.mjs # 端到端:执行中的对话项右侧显示实时耗时 mm:ss、结束后回到对话时间
node scripts/e2e-sidebar-group-sort-fold.mjs # 端到端:分组模式组内按最后活动时间倒序、超过 5 个折叠为「展开剩下的 N 个对话」、整组收起再张开才重新折叠
node scripts/e2e-sidebar-header-align.mjs # 端到端:「置顶」分区标头与分组组头的图标同尺寸同左沿、文案同左沿
node scripts/e2e-tool-file-preview.mjs # 端到端:工具详情「读取的文件」查看/预览(文本+图片)+ 交付卡片图片预览
node scripts/e2e-round-think-preview.mjs # 端到端:本块没有正文时顶在正文位置的思考摘要只显示第一段(多轮「思考+工具」并块时不再把工具详情里的思考全拼进来)
node scripts/e2e-context-tabs-head.mjs # 端到端:「上下文」弹层标签在标题栏内贴左、关闭按钮贴右,且与设置弹层同骨架(尺寸/标题栏/胶囊标签/按钮逐项比对计算样式)
node scripts/e2e-compact-progress.mjs # 端到端:压缩过程可见性(面板压缩后顶部概要卡/按钮原地不动 + 按钮变「压缩中…」+ 下方日志新的在最上边 + 关闭面板确认条 + 状态栏常驻「压缩中 · Ns」+ 浮层停止压缩 + 完成回写)
node scripts/e2e-compact-card.mjs # 端到端:自动压缩在气泡里呈现为 compact_context 虚拟工具卡片(有进度、落终态、文案不进模型上下文、段标记 virtual)
node scripts/e2e-compact-panel.mjs # 端到端:上下文面板标签只在成立时显示(临时工作区无 AGENTS.md/MEMORY.md → 只剩「上下文」+「全局记忆」)、「上下文」tab 的占用构成清单 + 点行弹详情浮层(正文=该行全文)+ 两档压缩(点「保留质量」后压缩子 agent 走通并回写 compacted);并断言概要卡在固定区 .ctx-pinned(不随清单滚动)、压缩两档与刷新同处概要卡操作区、清单行徽标不与 label 重复
node scripts/e2e-startmode-persist.mjs # 端到端:设置「启动时」选项重启后仍保持(改 last → 落盘 → 重启回读)
node scripts/e2e-workspace-resync.mjs  # 端到端:UI 索引里丢了 workspace 时,启动按后端登记回填(状态栏/历史栏分组) 
node scripts/e2e-plan-panel.mjs # 端到端:任务面板(plan.md)入口/内容/消失,以及窄窗口下弹出面板完整留在视口内
node scripts/e2e-collab-panel.mjs # 端到端:协同 agent(没有 agent 时不显示入口→模型调 agent_spawn 真派出→状态栏入口/面板向上弹/收起态就有用量与工具次数/过程页滚出请求·工具·结果·收尾·输出页正文/往来消息/窄窗口钳制→销毁后入口消失)
node scripts/e2e-collab-wait.mjs  # 端到端:agent_wait 阻塞等待(等待期间 CollabList.wait 非空、面板顶部「主对话正在等待」行在走、状态栏脉冲点出现→协同 agent 上报后立刻返回、等待态与脉冲点消失、工具卡结果含「等到了」)
node scripts/e2e-statusbar-align.mjs # 端到端:状态栏每条目「图标 / 数字 / 中文标签」的墨迹中心是否落在同一水平线上(探针页 frontend/sbalign.html 渲染真实组件,canvas 度量 + 逐条算像素偏差)
node scripts/icons-crisp-probe.mjs # 图标清晰度量化:把 icons.ts 每个图标按声明尺寸 1x 光栅化,统计满覆盖/半覆盖像素比例(ghost 越低越锐利;改图标尺寸或线宽后必跑)
felix.exe --acp      # 以 ACP agent 模式跑(无窗口,stdio JSON-RPC),供编辑器/其它客户端接入
```

> 端到端验证怎么做到「不碰用户数据」:脚本把 APPDATA 指到临时目录(应用数据目录由 `os.UserConfigDir()` 决定,于是设置/对话/uistate 全在临时区),模型指向脚本内置的假 OpenAI 服务;界面操作经 `selftest.go` 的 `FELIX_SELFTEST_JS` 注入执行(外部键鼠事件进不了 WebView2),不设该变量时是空操作。

> 覆盖率口径:`go test ./agent -cover` 只算 agent 包自己的测试,会严重低估引擎覆盖率(约 46% vs 全项目聚合约 79%)——大部分路径由根包的 app 级测试驱动。判断包健康度一律用 `-coverpkg=./...` 聚合。根包 `felix` 那行的百分比就是全项目语句覆盖率。带点号的参数一律加引号:**PowerShell 会给不带引号的 `-flag=值` 在「= 后那个点」处拆成两个参数**,`-coverpkg=./...` 变成空 pattern —— 退出码 0、覆盖率照打、profile 不落盘(别再归因成 Go 版本行为)。

## Development Workflow(新功能开发流程)

用户提出新功能需求时,严格按以下流程执行(目的是让每个功能可独立回退、可单独 diff 对比):

1. **基线提交**:先检查 `git status`。工作区不干净就先提交 checkpoint(`chore: checkpoint before <功能描述>`)
2. **需求拆分**:拆成原子性功能——粒度以「一个可描述的行为变化、一次独立提交」为准,互不依赖;开发前向用户展示拆分清单
3. **逐功能开发**:从 `main` 建分支 `dev/<功能slug>`(kebab-case)→ 实现 → conventional commits(`feat(scope): ...`/`fix(scope): ...`)→ 本地验证(相关 Go 测试 + `go vet ./...` + 前端 `npm run build`)→ `--no-ff` 合并回 `main`,**保留 dev 分支不删**(便于 `git diff main dev/<功能>`)
4. **继续下一个**:一个原子功能合并后再开始下一个;全部完成后整体验证并汇报

## Architecture

> 每条只写「职责 + 唯一需要记住的约束」。实现细节在代码与 git log 里,不在本文件复述——本文件每轮进 system prompt,写长了既费 token 又必然腐烂。找「某功能在哪个文件」查 `docs/结构索引.md`(平铺包的功能域索引,本文件不复述文件清单)。

- `main.go` / `app.go` — 入口与 App 根对象:LLM 调用(`callLLM`)、startup 连 MCP 并启动保活。**暴露给前端的功能一律实现为 `App` 的方法**(可放任意 .go 文件,前端 `window.go` 自动可见)。
- `agent/` — Agent 引擎包:`engine.go` 引擎与停止表、`loop.go` 工具循环(轮数不设上限 + 循环检测,每轮经 `Host.CurrentModel` 重读模型;上游 `finish_reason=length`(输出预算耗尽)按失败处理——发 `error` 让用户调高该模型输出上限后点「继续」原地重试,不再静默发 done)、`stream.go` SSE 解析、`context.go` system prompt 与 token 估算、`microcompact.go` 旧工具结果占位化、`parallel.go` 同轮只读工具并发预取。宿主侧适配在根包 `host_adapter.go`(**不在本包内**)。
- `agent.go` / `formanswers.go` — 宿主侧工具执行(`executeTool`:内置 + MCP)、权限询问与自动批准、`tool_ask`/`tool_form` 回传(表单答案渲染成带 id 的可读文本)。
- `guidance.go` — 对「正在生成」的回复追加用户引导:不打断本轮(已生成的输出与工具结果全部保留),引导作为 user 消息在下一次模型请求前插入。**引导可带附件,且与普通发送同构——只把路径清单(`attachAttachmentPrefix`)拼进引导文本,不复制、不预读**;`InjectGuidance` 返回 `(实际注入文本, ok)`,ok=false 表示该对话没有运行中的回复(前端据此退回普通发送),注入文本用于把未消费引导对回原消息(退回排队时须带回原附件,不能拿注入文本重发)。**未消费的引导必须搭终态事件(done/error 的 `LostGuidance`)交回前端**:单独的 `guidance_lost` 由 defer 在 return 之后才发,而前端在 done/error 里就退订了 —— 那顺序会让恢复逻辑变成结构性死代码。
- `tools.go` / `tools_extra.go` / `command.go` / `command_policy.go` — 内置工具与命令权限策略。**命令工具名随本机 shell 变化(`shellToolName()`),判断「是不是命令工具」一律走 `isShellTool`,不在别处硬编码工具名**;危险命令只由 `command_policy.go` 的极危黑名单硬拦。`show_files` 是模型可调用的**交付**工具(写工具改过的文件不再自动罗列)。大工具结果不回填全文:超阈值落 `%AppData%\Felix\toolcache\<对话id>\`,`FeedResult` 只回填预览 + 缓存文件路径,模型自己用 `read` 翻页(`toolcache.go`/`context.go`)。
- `promptstore.go` / `prompts_api.go` / `prompts/default.md` / `agent/prompt.go` — **全部提示词只有一个文件** `prompts/default.md`,分段标记与变量表写在文件头;用户自定义写 `%AppData%\Felix\prompts\default.md`(只写要改的段、缺段回落默认;仍用旧语法「## 片段名」或含已退役片段 key 时整份自定义会被停用并备份为 `.legacy-bak`,不是静默生效)。内置工具描述也是这里的片段(`tool.<工具名>`,命令工具固定 `tool.shell`)。改提示词必须同步测试断言(见「文档维护」)。
- `memory.go` / `memory_api.go` — 记忆:工作区 `AGENTS.md`(本文件,项目规范)+ `MEMORY.md`(`memory` 工具 `action=add|replace|remove`)+ 全局 `global_memory.md`,均注入 system prompt 稳定前缀。顶栏「上下文」(`ContextPanel.vue`)是这三份的用户入口 + 这个对话的用量视图:前三个 tab 是文件(`GetMemories`/`SaveMemory`,面板保存后下一轮即生效),第 4 个 tab「上下文」是 `InspectContext`(固定开销 + 逐条消息的估算占用,只读;清单每行可点开 `InspectContextDetail` 看该行全文)与 `CompressContext`(两档压缩率,见下文的压缩子 agent)。**标签只显示「成立」的那些**:没有工作区就只剩全局记忆,某份文件还不存在时它的标签也不出现(有才显示,没有不显示),所以标签列表由 `visibleTabs` 算出来、不要写死四个。`AGENTS.md` 不设体积上限,两份记忆按字节计预算。
- `skill.go` / `skill_builtin_legacy.go` — 扫 `<root>/*/SKILL.md`(一层子技能 `<root>/<父>/<子>/SKILL.md` 带 Parent 字段),`use_skill` 按需加载。扫描根有三处,同名覆盖优先级 **工作区 `<ws>\skills` > 设置里的额外目录 > `%AppData%\Felix\skills`**;内置技能从 `assets/skills/` 嵌入、启动时落地到默认目录,「未编辑才升级」,改内置正文须把旧版追加进 `skill_builtin_legacy.go`(退役技能进 `retiredBuiltinSkills`,仅当用户未编辑时才被清理)。
- `mcp.go` / `builtinmcp/` — MCP 客户端(stdio/http/sse/builtin)与内置 MCP server(进程内、免安装);后台心跳 + 断线重连。**连接必须在锁外关闭**:`detachLocked`(锁内摘除)+ `closeMCPConn`(锁外 Close),因为 stdio 的 Close 是「等 2s → Kill → 等 3s」,而 `mcp.mu` 是每轮组装工具 schema 的必经之路 —— 在锁内关会让一次 MCP 断线卡住所有对话数秒。
- `agent/microcompact.go` + 根包 `compact_digest.go` / `compact_record.go` / `compaction_merge.go` + `compact/` — 上下文压缩。**路径顺序**:①先把待压区间做**确定性瘦身**(`compact_digest.go`:工具调用一行 + 白名单参数、工具结果只留首行线索与存档路径、长正文保首尾);瘦身后 ≤ `compactDigestDirectMaxTokens` 就直接当 checkpoint(**0 模型调用**,毫秒级);②否则用瘦身文本喂**单次摘要**(`compact_oneshot.go`,关思考)——提示词要求先梳理、只把结论写进 `<state_snapshot>`,宿主只取标签内(gemini-cli 做法);③瘦身后仍超窗口才降级压缩子 agent(见下);④上游报「输入超窗」走单次快速摘要(`compactMessages`,对时间最敏感,不套子 agent);旧工具结果另做占位化微压缩。写回(`applyCompactSummary`)必做三件事:**被压区间的用户原话逐字并入摘要块**(上限 min(20k, 压缩目标/4),参考 codex——摘要会改写,用户原话不会再说第二遍)、保留工具结果缓存路径、**压后估算变大就整体回滚**(参考 gemini-cli,历史原样不动)。所有路径都把段原文落 `compact/<convId>/archive/` 并在摘要尾部给出**回查索引**(绝对路径,模型用 read 直接取回原文——压缩因此可回查)。每次压缩 `compact_record.go` 追加一条记录(方式/前后 token/耗时/保留原话条数/是否回滚),面板「最近压缩」显示最近 3 条。摘要统一用 `SummaryBlock`+`EnsureSummaryAck` 呈现。`agent/overflow.go` 的措辞识别负责区分「超窗」与「超时」——别把它误认成超时。轮末压缩(`roundCompact`/`CompactRound`)已按用户判断「价值不高」整体移除,不要再加回来。
- `compact/` + `compact_segments.go` / `compact_chapter.go` / `compact_run.go` / `compact_api.go` / `compact_llm.go` / `compact_oneshot.go` / `compact_progress.go` — **压缩子 agent(降级路径)**:把被压内容按回合切成段落盘(`%AppData%\Felix\compact\<convId>\archive\<内容哈希>.md`),子 agent 在沙箱里自己 ls/grep/read,产出 `out/chapter.json`,宿主校验后渲染成摘要替换旧历史。必记约束:①沙箱路径只能走 `Sandbox.Resolve`(四区 input 只读 / notes 跨次复用 / scratch / out),**不要复用 `resolveInWorkspace`**——那绑的是对话工作区;②「读完即占位」是子 agent 窗口不爆的前提,删了它读几十段必然超窗;**但只有读到段尾的 read 结果才能占位**——没读完的那页尾部带着「还有 N 行,继续读请传 start_line=X」,占位掉就等于骗模型「这段读完了」(大段从此永远读不完,而校验要求每段读完);③段 ID 用内容哈希,笔记才能跨次复用;④`compactSegment.From/To` 必须是**相对整段 messages 的绝对下标**(用子切片下标会在有旧摘要块时整体错位,已踩过);⑤产物校验三件:段全覆盖、**每个段必须真被读到结尾**(否则模型第 1 轮直接写 `chapter.json` 就能通过,而摘要一个字节原文都没读过)、verbatim 逐字回查原文(容忍 read 输出的行号前缀);「原文已不可读」这类永不通过的失败返回 `compact.ErrAbort` 让子 agent 立刻收口,不许继续催促(否则空转到撞上游窗口);**产物长度不设上限**——压缩激进程度只由提示词的 Quality 档位决定,不设 max_tokens、不做"摘要过长"拒收(曾把几万 token 压成几百字符,用户明确要求移除);⑥子 agent 模型窗口必须 ≥ 当前对话模型(`resolveCompactionModel` 硬回退,提示词里不提示);⑦子 agent 不设轮数/token/墙钟上限(用户明确要求质量优先),刹车只有停滞检测与用户取消;⑧自动压缩的事件一律 `Silent: true`(只走状态栏,不弹 toast)。**压缩调用关思考**:`compactModelLLM.Chat` 按模型家族下发 `thinkingOff`(compactlab 实测思考让单次耗时翻倍、输出 token 翻倍)。
- **压缩过程可见性**(`compact_progress.go` + `CompactProgress.vue` + App 的 `compactRuns`) — 压缩可能跑几分钟,「界面静止但网关还在请求」曾被用户判为黑箱。两条事件通道:自动压缩包成气泡里的**虚拟工具卡片**(`compact_context`,走 `chat:stream` 的 `tool_begin`/`tool_progress`/`tool_result`);手动压缩没有请求流,走独立 topic `compact:progress`。两路在前端汇成按对话保存的 `CompactRunState`(状态栏常驻胶囊 + 面板过程视图共用)。必记约束:①**虚拟工具段绝不能进模型上下文**:`toHistory` 只取正文段,`resumeHistory` 必须跳过 `Seg.virtual`(否则「继续」会把不存在的工具调用发给模型);②引擎必须在 `actx` 注入 `RequestIdKey`——卡片事件带空 requestId 会被前端 `ev.requestId !== requestId` 整条丢弃(踩过:所有进度凭空消失);③手动压缩支持 `CancelCompact`,同一对话禁止并发压缩;④压缩卡片的 `round` 取自 `agent.CompactRound(ctx)`,压缩发生在哪一轮就落在哪一轮;⑤卡片终态必须在 defer 里收口,任何返回路径(成功/降级/取消/无内容)都要发 `tool_result`,否则气泡里留一张永远转圈的卡片。
  - **过程日志**是这套可见性的主体(用户原话:每次请求、干了什么、输出了什么都要在下方滚出来):`compact.Run` 的 `Event{Kind:"log"}` → `CompactLogLine{At,Text}`,环形缓冲 400 行存在 `compactSession` 里。推送分两种:`logAppend=true` 的**增量**(只带新那行,否则每多一行就重发几百行),以及阶段事件/`CompactStatus` 带的**全量快照**(面板重开靠它补历史)。一行日志绝不能既当阶段文案又当日志发两遍;`round` 事件必须带上 `Done: prevCovered`,早期实现不带导致面板段进度每次回到 0。面板里**失败的运行**会保留过程日志直到点「收起」(那几十行是唯一诊断材料),成功/取消则立刻退回清单。**压缩期间面板顶部不换不挪**(概要卡 + 两档压缩 + 刷新原地不动,被点那颗按钮自己变成「压缩中…」+ 转动圈,固定 `min-width` 防止整排左移),只有下方清单区换成过程日志;日志由 `CompactLog.vue` 统一渲染,**新的插入到最上边**(倒序渲染,因此不做自动滚屏,与状态栏浮层同一组件)。**跨次记录**在 `compact/<convId>/log.jsonl`(每压缩一次一条,`CompactHistory` 读最近 20 条),面板概要卡下方的「最近压缩」显示最近 3 条:时间 · 方式(digest/oneshot/subagent)· 前→后 · 省 % · 耗时,回滚的记录标「已回滚」。
  - **停滞(重复)检测已关闭**:`compactRunAgent` 传 `StallRounds: -1`(负数=不判定)。用户实测「基本上都会触发」——因为只有 `read` 读满一段才算进展,`write`/`grep`/`ls` 全被算作无进展,写笔记的正常节奏也会被判停滞。恢复时先修「什么算进展」再谈阈值。
  - 压缩中关面板只给两个选择:「取消压缩并退出」/「等待压缩完成」(`.mem-ask-layer` 叠在弹层内的确认层;用户明确不要第三个「后台压缩并关闭」)。
- `background.go` — 命令工具 `background:true` 起的长驻进程 + `background` 工具(read/wait/kill);按对话隔离,退出时 `killAllBackground`。
- `web_fetch.go` + `webdoc/` — 内置工具里唯一的网页取回能力(MCP 是另一条出网路径);`webdoc` 手写最小 CDP(不引入 chromedp/rod),含 HTML→Markdown。
- `clipboard*.go` / `attach_prefix.go` / `filedrop.go` / `attachpick.go` / `pasteimage.go` / `paste_text.go` — 附件入口统一(附件按钮/拖放/粘贴)都经 `classifyPaths` 分流;**发送时只带原绝对路径,不复制、不预读、不预处理**。两处例外:剪贴板位图(截图/录屏)落 `%AppData%\Felix\attachments\<对话id>\`、超阈值的粘贴文本落成工作区文件(消息里只带路径)。用户附的图片同样**不填 `VisionImages`、不读像素**——图片进上下文的唯一入口是模型自己调 `view_image`(缩放/体积闸在 `vision_budget.go`,动图见 `gifanim.go`:多帧 GIF 只能看到首帧,结论里点明帧数)。前端 `onPaste` 必须在第一个 await 之前同步快照 `clipboardData`。
- `workspace.go` / `git.go` — 对话工作区、路径安全、go-git 自动提交/历史/回退;影子仓库忽略规则 = 内置清单 + 用户 git 配置,另无条件排除记忆文件与粘贴落盘目录。**回退到此回复不是 `HardReset`**:go-git 的 hard reset 不过忽略规则,会把工作区里所有未跟踪文件(`node_modules/`、`dist/`、用户 `.env`,连 `.gitignore` 本身)一起删掉。现在按 `HEAD..target` 的 DiffTree 逐路径写回 + 把「工作区内容与目标版本不一致的已跟踪文件」一并恢复,未跟踪文件一个都不碰,`.gitignore`/`.gitattributes` 永不删除,回退前记 `refs/felix/pre-revert/<ts>` 安全引用。**别改回「给 HardReset 设 `wt.Excludes`」的写法**(reset 路径根本不过忽略规则)。`workspace\index.json` 是唯一丢了不可自愈的登记:原子写 + `.bak` 回读,主文件损坏且无备份时所有读-改-写一律拒绝,绝不拿空表 merge 写回。
- `stream.go` / `thinking_caps.go` — SSE 流式(`chat:stream` 事件带全局 `seq`)。**思考档位由 `agent/stream.go` 的 `thinkingCapsRules`(前端可选档位)与 `thinkingStrengthRules`(下发参数)共同决定,改一处必须同步另一处**,`agent/thinking_caps_test.go` 校验。
- `settings.go` / `dpapi_windows.go` / `uistate.go` — 设置持久化(密钥 DPAPI 加密)、前端状态镜像。**前端 `Settings` 的每个字段都必须在 Go `Settings` 结构体里有对应字段**,否则 SaveConfig 序列化时静默丢掉该键(用户改完保存一次就回默认值,曾因此让「启动时」选项存不住)。
- `perfmon/` + `perf_setup.go` + `frontend/src/utils/perfProbe.ts` — 卡顿诊断:后端只记异常(慢操作、CPU/内存采样、goroutine 转储),前端探针测 longtask/loopLag/帧率(帧率以**本机基线**判定,且判定必须放定时器里——rAF 在主线程被饿死时根本不执行);`Ctrl+Alt+P` 手动快照。用户报「卡了」时先读 `%AppData%\Felix\logs\perf-*.jsonl`。上下文类问题(占用超预期、估算偏差、压缩收益)用 `go run ./cmd/ctxreport` 分析同目录的 `ctx-*.jsonl`。
- `openpath.go` / `file_preview.go` / `htmlpreview.go` / `fonts_windows.go` — 气泡路径点击打开、交付卡片预览、系统字体列表。图片/文本能否在程序内查看由宿主判定(魔数说了算):`PreviewConversationFile`(工具读过的文件,按对话工作区解析相对路径)、`ImagePreview`(查看大图 data URI)。前端只用扩展名挑按钮文案,**类型一律以回传的 `kind` 为准**(text → TextPreview、image → ImagePreview、other → 系统默认程序)。
- `plan.go` / `components/PlanPanel.vue` / `composables/usePlanTasks.ts` — 任务面板:工作区根 `plan.md`(coding 技能的待办清单)存在时,状态栏出现「任务 done/total」入口,点开是只读清单;**清理由宿主做**:用户发新消息时(`StartStream` 里 `cleanupFinishedPlan`)若发现每条都已勾选就删掉它,不靠模型自觉(模型收尾常忘,残留清单会让下一轮技能读到「全部 [x]」而跳过拆分);文件不存在后入口与面板自动消失(前端 3 秒轮询 `ReadPlanTasks`)。**只读**:面板不回写文件、`plan.md` 也不进 system prompt(它描述本轮进度,不是长期事实)。状态栏/顶栏的弹出面板位置一律走 `composables/useViewportPanel`(fixed + 按按钮矩形与视口尺寸钳制),**不要写 `absolute right-0`**——那是相对触发按钮,而按钮不在窗口右端,窗口一窄面板就整块跑到窗口外。
- `acp/` + `acp_bridge.go` — ACP(Agent Client Protocol v1)agent 侧:`felix --acp` 不建窗口,stdio 行分隔 JSON-RPC,被编辑器(Zed 等)当 agent 调用。`acp/` 只管分帧与方法分发(`initialize`/`session/new`/`session/prompt`/`session/cancel`),一轮 prompt 由 `acp_bridge.go` 接现有 `StartStream`,`session/new` 的 cwd 登记为该对话工作区(写工具落用户项目目录)。**无窗口环境下没有前端**:工具授权改走 `session/request_permission`(客户端回 -32601 即放行),表单与循环检测直接降级(`App.acpHooks`,nil = GUI 行为);stdout 只能有 JSON-RPC,日志一律 stderr。
- `collab.go` / `collab_run.go` / `collab_tools.go` / `collab_wait.go` / `collab_api.go` + `components/CollabPanel.vue` — **协同 agent(多对话互联)**:主对话用 `agent_spawn` 把一件独立的事派给后台的「另一条对话」,双方靠异步信箱通信(`agent_send` 引导/回答、`agent_ask` 提问、`agent_report` 上报、`agent_inbox` 收信、`agent_wait` 阻塞等事件、`agent_transcript` 读对方最近 N 条),状态栏「协同」入口(该对话有未销毁的 agent 才出现,没有就不显示;面板向上弹)可见状态/往来/手动发信/销毁。派单判据写在 `prompts/default.md` 的 base 段与 `tool.agent_spawn`(用户实测模型会把「五种互不相干的排序程序」全自己串行做完,提示词不给判据就不会派单)。必记约束:①协同 agent 复用**同一个** `agent.Engine`(只换宿主 `RunWith`),外部仍能用 `Stop`/`InjectGuidance` 刹车与递话,而事件走独立 topic `collab:progress`——走 `chat:stream` 会推进主对话的气泡;②`workspaceFor`/`CurrentModel` 必须经 `collabOwnerConv` 把 `cl-*` 映射回主对话,否则协同 agent 会懒建出另一个工作区(与主对话共享工作区是需求本身);③只有一层:协同侧工具集里没有 `agent_spawn`(见 `collabMainOnlyTools`/`collabAgentOnlyTools`,两侧 `ToolSchemas` 走 `toolSchemasFor`);④「即时送达」走引擎的引导机制,收件方没在跑就留信箱、由主对话下一次 `StartStream` 前置(`takeCollabInbox`);⑤协同 agent 续跑只带纯文本历史(任务 + 各轮结论),工具往返不跨轮保留;⑥无人值守:需要用户确认的调用一律拒绝、`ask_user` 不可用(要问就问主对话);⑦**管理器自己产生的事件也要推给前端**:`collabManager.logHook` 必须在 `CollabManager()` 里接到 `emitCollab`(消息投递、销毁改状态都走它),否则状态栏入口/徽标停在旧值(踩过:销毁后入口一直挂着);⑧**面板不能是黑箱**(用户原话:`看不见具体状态和信息,有点像黑箱`):`collabHost.Emit` 把引擎事件逐条压成过程日志(`collabAgent.Log`,环形 400 行,随状态变更落盘;快照只给尾部 `collabLogViewMax` 行),「正在写什么」走 400ms 节流的 live 事件而**不走快照刷新**(逐字重拉整份快照会刷爆 WebView,`App.vue` 的徽标刷新也跳过 live);日志只在 `collabStart`(每轮开始)、`deliverLocked`(来信)、`Emit`(工具/结果/用量/收尾)、`stop` 里产生。**卡片收起态每行只讲一件事**(用户要求):①任务(它是干什么的,单行溢出省略,全文在「任务」页)②正在(当前活动行)③输出(上一次正文单行省略,运行中显示正在写的正文)④工具(`recentTools` 只给中文名 + 累计次数,**不可点、不给详情**,要看参数去「过程」页;名字由 `noteToolCall` 按 callId 去重记录,引擎对同一次调用会发两条 `tool_begin`)⑤跑了多久/token/活动时间——**模型不显示**(与主对话一致);明细四页(过程·往来·输出·任务)默认不自动展开。⑨**「等」走 `agent_wait`(`collab_wait.go`),不要用 `agent_inbox` 轮询**(每次轮询一次模型请求):它阻塞到事件发生或超时,期间不消耗 token,醒来顺手取走目标发来的未读信;事件判定用「消息时间戳 > 等待起点基线」而**不是「未读」**——主对话在跑时来信会被「即时送达」注入成引导并标已读,用未读判定会漏掉整个事件;等待者是 `collabManager.waiters`,信号点在 `deliverLocked`/`setStatus`/`addRound`/`endRun`/`stop`(判定只写在等待方一处,信号点不认识事件语义);它 ReadOnly=false 且 `NoTimeout=true`(自己控上限:默认 120s、最多 900s),ctx 取消(用户点停止)立刻返回,目标全部终结时立刻返回「不会有新事件」而不空等;只有主对话能用——两个协同 agent 互相等会一起卡死,协同之间一律走异步信箱。等待状态存 `collabManager.waits` 并经 `CollabList` 的 `wait` 字段暴露:面板顶部「主对话正在等待 … 已等 Ns」行与状态栏协同按钮的脉冲点都靠它(主 agent 卡在等待上,界面必须看得出来)。⑩**出错不要销毁重派**:`agent_retry`(`collabManager.retry`)往它信箱投一条「从中断处继续、不要从头重做」的引导再唤起,上下文与已完成的产出全部保留;面板对 error/idle 给出「重试/继续」按钮(`CollabRetryAgent`),正在跑与已销毁的明确拒绝。用户实测主 agent 以前只会 `agent_stop` + `agent_spawn`,`tool.agent_stop` 与 base 段都写明了「先 retry,别重派」。⑪**删除对话必须停掉它的协同 agent**(`collabManager.stopAll` / `CollabStopAll`,前端 `onBeforeDelete` 与后端 `DeleteWorkspace` 各兜一层):它们与主对话共享工作区,不停就会在「对话已删除」之后继续改用户的文件。
- `workspace_files.go` / `frontend/src/utils/slashCommands.ts` / `components/ComposerHints.vue` — 输入框 `/` 指令(初始化 / 更新 AGENTS.md)与 `@` 引用当前对话工作区文件:`@` 的候选清单由后端 `ListWorkspaceFiles` 一次取全、前端本地过滤,选中后走既有附件链路(`onDropPaths`→`classifyPaths`);`/` 选中后把提示词填进输入框(不自动发送),提示词是**用户消息模板**,不进 `prompts/default.md`(那是 system prompt)。
- `frontend/src/App.vue` — 前端主状态与 sendPrompt 流式核心;`components/` 单文件 SFC,状态逻辑在 `composables/`(`use*`),持久化一律经 `utils/uiStore`(权威 `%AppData%\Felix\uistate\`,localStorage 仅纯浏览器预览的回退);重弹窗(设置/编辑消息)经 `defineAsyncComponent` 懒加载,props 绑定用 camelCase(`:onOpenDir`,`defineAsyncComponent` 下 kebab-case 映射不可靠)。**「本轮结束」的收尾不能挂在 rAF 上**:窗口最小化时 Chromium 暂停 `requestAnimationFrame`,而播放推进全靠它 —— `useStreamPlayer.markDone` 会安排一次兜底收尾(按剩余字数估 3~15s),到点还没播完就直接走完整收尾(`onPlayComplete`,不是 `fastFinish`:后者是停止/异常语义,不触发 `onFinished`/`onIdle`,排队消息与自动 git 提交都会丢)。

## Conventions

- Go:标准库风格,根包单文件平铺;可脱离桌面壳复用的逻辑拆独立子包(`agent/`、`webdoc/`、`builtinmcp/`);注释写简体中文;表驱动测试,用 `httptest` 模拟 LLM API
- 工作区登记:`workspaceFor` 会懒创建并登记 `%AppData%\Felix\workspace\<id>`,**只给写路径用**(agent 工具、粘贴落盘、git 快照);只读接口(任务面板、@ 文件清单、附件读取/另存、HTML 内联预览、资源管理器打开工作区、`OpenWorkspaceWith`)一律用 `workspaceIfRegistered`——读路径懒创建会跟前端并发的 `ReuseWorkspace`(把新对话登记到项目文件夹)抢写,后写盘把项目工作区覆盖成临时目录(曾导致「在项目里新建对话,实际却在临时工作区干活」)。懒创建写登记用 `setIfAbsent`(已有登记优先),显式登记永远胜出。**工作区的唯一真相是 `workspace\index.json`**:前端 UI 状态索引里每个对话的 `workspace` 只是镜像,启动时用 `RegisteredWorkspaces()` 无条件按后端回填(镜像丢了会让状态栏显示「无工作区」、历史栏把对话归进临时对话组,而对话其实一直在自己的项目里干活——system prompt 与工具只认后端)。
- 工具权限:只读默认放行;写工具受工作区所有权约束(词法 + symlink/junction 真实路径双重校验),目标**实际逃逸工作区时不直接拒绝**,而由引擎强行弹一次确认条(任何权限模式下都问,允许一次即放行,`agent.OutsideWriteApproved`)。三档 `permissionMode`:`auto`(工作区内写操作直接执行)/`ask`/`yolo`,`toolPermissions` 单工具覆盖优先于全局模式,`AlwaysAsk` 工具在任何模式下都要确认一次。命令工具只要求 `command`,标记 `NoConfirm`/`NoTimeout`,不再逐次询问。
- 状态栏(`StatusBar.vue`)口径:右侧分**指示器区**(协同 / 进度 / 后台)与**数据区**(消息 / 上下文 / 缓存 / tokens),竖线只画在**相邻条目之间**:指示器之间(前一个指示器成立才画)、指示器区与数据区之间的收口、数据区各条目之间;**指示器区最前面那条不画**——它左边是工作区路径与一段空白,画出来就是孤线(用户明确要求去掉);plan.md 的入口文案是「进度 done/total」,不是「任务」。**垂直对齐不许靠肉眼调**:整体一律走 `flex items-center`(几何居中,`svg`/中文/普通文字都不加 top);唯一例外是**数字**——指示器区的三个数字(协同的活数 / 进度的 done/total / 后台运行数)与数据区的上下文占用% / 压缩阈值% / 缓存命中% / tokens 一律加 `.sb-num`(现值 `top:2px`),其中消息数再叠 `.sb-num-msg` 单独上抬 2px(净 `top:0`),偏移量只写在 `tailwind.css` 一处,别在模板或别处再叠 top。中文墨迹全在基线上方,`items-center` 会让图标比中文低约 4px(当前实测口径,用户按视觉定的,别再"修正"回去:图标 +4.00、数字 +2.00、消息数 +1.00);数值由 `scripts/e2e-statusbar-align.mjs` 实测(探针页 `frontend/sbalign.html` 渲染真实组件后逐条算偏差),该脚本**只判同类元素彼此一致**(图标/数字/中文各自 ≤0.5px,消息数自成一组)、相对偏移量仅打印,改字号/行高必须重跑。
- 前端:组件位于 `frontend/src/components/`,状态/常量用 `wrc-*` key;样式走 Tailwind 令牌类(`bg-bg`/`text-text`/`border-border` 等),颜色只在新样式需要时先进 `theme.css` 定义变量,不在组件里硬编码色值
- 圆角只有四档令牌(`theme.css` 的 `--xs-radius`/`--ctrl-radius`/`--card-radius`/`--modal-radius` → `rounded-xs/ctrl/card/modal`),按体量定档:小件 4px / 控件 8px / 卡片 12px / 弹窗 16px;圆形用 `50%`,≤2px 细线端头用 `999px`。**禁止再写 `rounded-[7px]`、`border-radius: 6px` 这种一次性数值**(Tailwind 尺度表 `rounded-sm/md/lg` 已映射到前两档,裸 `rounded` 由 `@layer utilities` 覆盖成控件档)。另外**实心色块子元素会以方角盖掉父级圆角**:圆角容器里若有不透明标题栏/工具栏子元素,必须给父级加 `overflow: hidden`(设置弹窗就是这样丢掉圆角的)
- 遮罩关闭一律用全局指令 `v-dismiss`(`frontend/src/directives/overlayDismiss.ts`,main.ts 注册):按下与抬起都落在遮罩自身上才算一次单击。**不要在遮罩上写 `@click`**——click 的 target 是按下点与抬起点的公共祖先,用户在弹层里按下鼠标、拖到遮罩上松开(拖选文本/拖选内容就是这么发生的)时它会被触发,弹层被误关。值是函数(内联写法包成 `() => (open = false)`),弹层内容不必再写 `@click.stop`。回归脚本 `scripts/e2e-overlay-dismiss.mjs`。
- 弹窗:.dialog-body 自身**不带内边距**(它是给编辑器/预览这类满幅内容的骨架),小尺寸确认框一律「`.confirm-body`(带内边距、可滚动)+ `.confirm-foot`(通栏 border-t 操作行)」两段式,别把正文和按钮直接塞进 .dialog-body——那样文字贴描边、按钮压在右下圆角上。.dialog-head 的 pl 与 .confirm-body 的 px 都取 16px(标题与正文左边缘必须同一条线)。`.dialog-head` 是 `justify-between`:塞三个子元素时中间那个(标题后的分类标签)会被撑到弹层正中,要左侧分组就换用设置弹层那套骨架。**同体量的大浮层一律复用设置弹层骨架**:上下文弹层与设置弹层共用 `settings-dialog`/`settings-head`/`settings-tabs`/`set-tab`/`btn-outline`/`btn-solid`(标题栏与内容同为色块分层、胶囊标签、无描边),两边外观分歧由 `scripts/e2e-context-tabs-head.mjs` 逐项比对计算样式兜住——不要给某一侧另写一套 tab/按钮/弹层尺寸。同一脚本还会点遍所有标签页,断言「切换选中不改变按钮 left/宽度」(`.set-tab` 的标签文字必须包一层 `.set-tab-label` + `data-label`,用隐形粗体副本预占宽度,否则选中态加粗会让整排标签左右抖)。设置弹层**没有底部状态栏**(保存状态早已是即改即存,别再加回来),标签页开头也不写「控制 Felix 可以调用的工具…」这类整段导语(信息写在各分组的 section-head / 行内 small 里)。
- 改动后只跑相关验证(编译 + 相关用例),不跑无关全量;验证串行,不开常驻 dev server

## 文档维护(本文件与 MEMORY.md)

这两份文件每轮注入 system prompt,腐烂的代价是每轮付 token 换错误信息。三条规则:

- **只写「代码里读不到」的**:模块职责一行、能阻止未来一次错误的约束、用户的明确要求。不复述实现细节(代码与 git log 里都有),不写「要小心/要简洁」这类行为期望。
- **改提示词必须同步测试断言**:断言只能测行为与不变式(设置值出现在 prompt 里、MEMORY.md 在 base 之后、模板分支生效、路径在代码块里),不能测措辞或标题。历史教训:三次精简提示词留下 11 个红测试,全是断言旧文案。
- **发现不符就当场改掉**:本文件与代码不一致时直接改这一行,不要在下面追加勘误或「已废弃」备注。
