# Felix · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + Vue 3 前端),名称 **Felix** 源自拉丁语「幸运的、成功的」,也是经典猫系名字(与 logo 形象一致)。**对话自身即 agent**:内置工具调用循环、MCP 客户端、Skill 加载、工作区记忆、上下文压缩与 go-git 版本管理,所有对话开箱即具自主执行能力。

## 功能亮点

- 🖥️ **桌面原生**:Wails v2(frameless 自定义标题栏 + WebView2),单 exe 发布,无需外置服务器;关闭时记忆窗口位置/尺寸/最大化状态,下次启动恢复(多显示器校验,位置失效自动居中主屏)
- 🤖 **对话即 agent**:模型可自主调用工具(17 个内置 + MCP),循环执行直到给出最终答复,工具调用全程以可视化工具条/时间线呈现在回复流中
- 🧰 **17 个内置工具**:ls / read / write(文件读写)、grep / glob(搜索)、edit(精确替换,支持 replace_all)、run_command(命令执行)、background(后台任务 read/wait/kill)、web_fetch(网页抓取,JS 渲染回退)、screenshot(页面截图:按多视口渲染截图后给模型看图,用于视觉自检)、desktop(操作本机桌面 GUI:枚举窗口 / 截窗口图 / 键鼠注入 / 启动与关闭程序,替代模型临时编写的 PowerShell 桌面脚本)、memory(记忆 add/remove)、use_skill(技能加载)、ask_user(用户提问)、show_files(把成果文件作为交付物展示给用户)、view_image / view_video(图片与视频输入)。工具描述只讲「是什么 + 参数」,「怎么用」的纪律集中在 system prompt 的可编辑片段 `tool_guide`
- 🔌 **MCP 客户端**:stdio / HTTP(Streamable)/ SSE 三种传输,外加**进程内内置 server**(DeepSeek 网页搜索,免安装),外部能力即插即用
- 🧠 **上下文自动管理**:上下文占用实时监控(状态栏进度条)、工具结果价值分级回填(大结果落盘 + 预览)、超阈值自动摘要压缩(手动「发送起点」已移除——收益太小)
- 💾 **工作区记忆**:`AGENTS.md` 常驻指令 + `MEMORY.md` 持久事实,作为 system prompt 稳定前缀注入(利于供应商 prompt-cache 命中)
- 🕐 **版本管理**:工作区即 git 仓库,对话完成自动提交文件改动,可**回退到任意一条 AI 回复**(对话截断 + 代码回到该版本)
- 🎨 **深浅双主题**:纯 CSS 变量,按 `UI设计规范.md` 复刻 VS Code 深色工作台视觉

## 技术栈

| 层 | 技术 |
|---|---|
| 桌面壳 | Go 1.25 + WebView2(Wails v2.13,frameless 自定义标题栏,Win32 窗口状态持久化) |
| 前端 | Vue 3(script setup)+ TypeScript + Vite(运行时仅 vue 一个依赖) |
| 样式 | 纯 CSS 变量双主题(`frontend/src/styles/theme.css`,深色默认) |
| 对话 | Go 后端调用 OpenAI 兼容大模型(SSE 流式;未配置 API Key 时对话报错提示) |
| Agent | 工具调用循环 + 17 个内置工具 + MCP 客户端(mcp-go,含内置 server)+ Skill 加载 + go-git |
| 其他 | Windows DPAPI 密钥加密、GBK 输出解码(x/text) |

## 目录结构

```
.
├── main.go             # Wails 入口:窗口配置(frameless)、启动/退出钩子
├── app.go              # App 根对象:LLM 调用(流式/非流式)、流式取消表、启动连 MCP
├── agent.go            # Agent 宿主侧:权限询问/自动批准、tool_ask 与 tool_form 请求回传、executeTool(内置 + MCP)
├── agent/              # Agent 引擎包(可脱离桌面壳复用):engine.go 会话与停止表 / loop.go 工具循环(轮数不设上限 + 循环检测) / stream.go SSE 解析 / context.go system prompt 与 token 估算 / judge.go 异常结束判定 / toolcontext.go 工具上下文
├── stream.go           # 流式对话:chat:stream 事件(18 种 kind)、思考模式参数、标题/摘要生成
├── context.go          # 上下文管理:工具结果价值分级回填、token 估算、摘要压缩、免费裁剪
├── toolcache.go        # 工具结果缓存:大结果落盘 %AppData%\Felix\toolcache\(工作区外)
├── tools.go            # 内置工具:ls / read / write / grep / run_command
├── tools_extra.go      # 增强工具:glob / edit
├── file_write.go       # 工具写文件:原子写(临时文件+rename)、权限沿用、非 UTF-8 文本校验
├── panic_guard.go      # 常驻 goroutine 的 panic 隔离(safeGo),避免单个 panic 让应用闪退
├── command.go          # run_command 执行:cmd/sh 子进程、超时、进程树强杀、输出编码
├── command_policy.go   # 命令危险识别:高危命令表/敏感组合/路径越界/shell 包装器递归
├── background.go       # 后台任务:run_command background:true + background(action=read/wait/kill)
├── memory.go           # 工作区记忆:AGENTS.md / MEMORY.md + memory 工具(action=add/remove)
├── skill.go            # Skill 加载:扫描 SKILL.md(frontmatter)+ use_skill + 目录管理
├── promptstore.go      # 可编辑提示词片段:内置默认(embed prompts/*.md)+ 用户覆盖 + text/template 渲染 + 回落
├── prompts_api.go      # 提示词编辑 API:ListPrompts / SavePrompt / ResetPrompt / PreviewPrompt / PromptDir
├── prompts/            # 系统提示词出厂默认模板(嵌入二进制):tool_guide / memory_convention / explore_discipline / meta / compaction / attach_note
├── web_fetch.go        # 内置工具 web_fetch:网页抓取(参数解析与结果排版;抓取实现在 webdoc/ 子包)
├── mcp.go              # MCP 客户端:stdio/http/sse/builtin 连接、工具暴露(mcp__server__tool)、命名清洗、自动重连
├── builtinmcp/         # 内置 MCP server(进程内运行,免安装):DeepSeek 网页搜索(search 工具)
├── fonts_windows.go    # ListSystemFonts:读注册表返回系统已安装字体(内容字体下拉)
├── workspace.go        # 工作区:对话专属文件夹、index.json 映射、路径安全、附件保存/HTML 读取
├── git.go              # 版本管理:go-git 自动提交、对话快照 conversation.json、代码回退/diff
├── settings.go         # 设置持久化 + 模型列表拉取(/models)
├── uistate.go          # UI 状态存储:对话索引与界面偏好(localStorage 的后端替代,%AppData%\Felix\uistate\)
├── dpapi_windows.go    # 密钥 DPAPI 加密(Windows;非 Windows 见 dpapi_other.go)
├── openpath.go         # 气泡路径点击打开:InspectPath / OpenExternal / ReadTextPreview
├── openers.go          # 「打开工作区」下拉:探测本机资源管理器与常用 IDE,按所选方式打开工作区
├── proc_windows.go     # 子进程静默启动:CREATE_NO_WINDOW,打开工作区不弹控制台窗口(非 Windows 见 proc_other.go)
├── proc_other.go       # 非 Windows 平台实现:configureShellCommand 空实现、killProcessTree 用 pkill/SIGKILL
├── htmlpreview.go      # HTML 附件预览:相对资源(script/css/img/url)内联为独立文档
├── imageattach.go      # 输入区图片附件:data URI 读取、发送前按模型能力预处理(选择入口见 attachpick.go)
├── videoattach.go      # 输入区视频附件:首帧缩略图、发送时附路径(由模型按需调 view_video)
├── attachpick.go       # 附件统一入口:PickAttachments(任意文件/图片/视频同一对话框,「所有文件」为首选过滤器)、PickFolder(选文件夹)
├── clipboard.go        # 剪贴板「任意对象」粘贴:PasteClipboardAttachments 读 CF_HDROP 路径后走同一套分流,无文件时读位图对象落盘
├── clipboard_windows.go # Win32 剪贴板读取:CF_HDROP 文件路径(DragQueryFileW)、注册格式 PNG/JFIF、CF_DIBV5/CF_DIB 位图
├── clipboard_bitmap.go # 剪贴板 DIB 位图解码:dibToPNG(BI_RGB/BI_BITFIELDS 的 8/16/24/32 位,alpha 全 0 视为不透明)
├── pastevideo.go       # 剪贴板视频粘贴:SavePastedVideo 把 data URI 落盘成临时文件换取真实路径
├── view_video.go       # 内置工具 view_video:视频文件 / 连续帧+间隔 两路输入,480P 抽帧合成后送入视觉通道
├── video_helper.go     # 视频代看模型:当前模型不支持视频时转调设置中的模型并回填文字结论
├── video/              # 视频处理子包:ffmpeg/ffprobe 定位与静默执行、抽帧、图片序列合成、480P 转码、base64 输出
├── filedrop.go         # 文件/文件夹拖放与附件分流:classifyPaths 统一规则(图片/视频进媒体附件,其它文件与文件夹进 files)
├── attach_prefix.go    # 附件路径清单统一前置:四类附件(文件/文件夹/图片/视频)的路径清单拼在用户原话前面
├── pasteimage.go       # 剪贴板图片粘贴:SavePastedImage 把 data URI 落盘成临时文件换取真实路径
├── window_state.go     # 窗口状态持久化(Win32,多显示器可见性校验)
├── wails.json / go.mod
├── build/              # 应用图标与产物:appicon.png(1024,圆角 + 四角透明)/ windows/icon.ico(多尺寸 16–256,同为圆角)/ bin/felix.exe
├── *.go 测试文件        # 表驱动测试(httptest 模拟 LLM API,无需真实 key)
├── promptlab_test.go    # 提示词行为实验室(夹具 + 真实模型会话驱动;需 -tags promptlab)
├── promptlab_metrics_test.go # 实验室指标与 A/B、消融实验(build tag promptlab)
├── webdoc/             # 独立包:网页抓取与正文提取
│   ├── webdoc.go       #   抓取主流程:URL 规范化、HTTP 直取、auto 模式判定与浏览器回退
│   ├── html.go         #   抓取结果 → Markdown 的入口、文本提取与空行压缩
│   ├── markdown.go     #   HTML→Markdown:结构化标签、噪音剪枝、主体定位、链接地址补全
│   ├── browser.go      #   无头 Edge/Chrome 渲染:最小 CDP 客户端、等待 DOM 稳定、取 outerHTML
│   └── proc_windows.go / proc_other.go  # 浏览器进程静默启动(CREATE_NO_WINDOW)与进程树清理
├── docs/promptlab/      # 实验室用法、两种失败模式、explore 技能实测数据与调优记录
└── frontend/           # Vue 3 前端(Vite + TypeScript,纯 CSS 变量双主题)
    ├── src/App.vue           # 根组件:装配各 composable、事件分派、快捷键与模板
    ├── src/components/       # TopBar / Sidebar / ChatPane / MessageList / MessageItem / RoundBlock
    │                         # / Composer / SendQueue / StatusBar / SettingsModal / EditMessageModal
    │                         # / ToolAskBar / FormPanel / ProcessStatus / ThinkingStep / StepCard
    │                         # / ToolStep / Attachments / CodeBlock / MdBlocks / FinalAnswer / WaveDots
    │                         # / LogoMark / HtmlPreview / TextPreview / SearchOverlay / Toast / Portal / icons
    ├── src/composables/      # useChatStore(会话状态)/ useLocalStorage
    │                         # / useSettings(设置状态与持久化)/ useConversations(会话增删改与消息补丁)
    │                         # / useStreamPlayer(流式播放器:段模型、分批播放、速率)/ useSendQueue(排队发送)
    │                         # / useFormAutoSkip(表单倒计时)/ useSearch(消息搜索)/ useWorkspaceOpeners(打开工作区)
    │                         # / useSettingsScan(设置页自动扫描)/ useSectionNav(设置分区锚点)
    ├── src/utils/            # markdown 渲染 / 行内样式 / 句子分批切分 / 工具名与参数摘要 / toolTokens
    │                         # / 模型上下文表 / 耗时格式化 / 速度估算 / 字体 / 通知提示音(notification.ts)
    │                         # / uiStore(UI 状态存储:localStorage 的后端替代,启动预热 + 旧数据迁移)
    │                         # / theme(主题镜像:后端值 + localStorage 副本供首帧防闪)
    │                         # / ids(uid、时间、截断)
    ├── src/streamModel.ts    # 段事件 → 播放视图(按句分批)
    ├── src/types.ts          # 前端类型(会话/消息/段/附件/Settings 镜像)
    ├── src/styles/           # tailwind.css(组件原子类)+ theme.css(双主题 CSS 变量)
    └── src/wails.d.ts        # window.runtime / window.go 类型声明(手写)
```

## 快速开始

**开发模式(热重载,推荐)**:Wails 自动启动 Vite dev server 并打开 WebView2 窗口,前端改动即时生效。

```powershell
wails dev
```

**构建发布 exe**:

```powershell
wails build        # 产物:build/bin/felix.exe(内嵌前端资源)
```

**纯浏览器预览前端**(无桌面窗口、无 `window.runtime`/`window.go`,**仅预览 UI,不可对话**):

```powershell
cd frontend
npm install
npm run dev        # 浏览器打开 http://localhost:5173
```

## 接入真实大模型

**① 界面配置(推荐)**:顶栏 ⚙ 设置 →「模型」页签填写 API 地址与密钥 →「测试连接」(结果显示为弹窗顶部的小浮层)→ 点「添加模型」(模型名是可输入下拉,点击即从 `{API}/models` 拉取候选、也可直接手输)加入列表 → 在列表里点**「编辑」**逐模型设置**输入上下文 / 输出上限 / 图片输入**(留空 = 输入按内置上下文表自动匹配、输出不限制) → 指定默认对话模型与标题生成模型 → 保存。配置持久化在 `%AppData%\Felix\settings.json`(密钥以 DPAPI 密文 `enc:v1:` 落盘,见 `dpapi_windows.go`)。

未配置 API Key 时对话直接报错提示,不提供模拟回复。

## 主界面功能地图(UI → 代码)

界面框架在 `frontend/src/App.vue`:`TopBar`(顶栏)→ `Sidebar`(左)+ 拖拽分隔条 + `ChatPane`(右)→ `StatusBar`(底),外加 Toast 通知与 2 个懒加载弹窗(设置 / 编辑回复;气泡文本预览复用 `TextPreview` 组件)。

**状态与逻辑分层**(`frontend/src/composables/`,App.vue 只做装配与事件分派):`useChatStore`(会话状态与落盘)/ `useSettings`(设置状态与持久化)/ `useConversations`(会话增删改、工作区登记、消息补丁与用量累计)/ `useStreamPlayer`(一次流式回复的播放器:段模型累积、分批播放、实时速率与 token 速率、收尾)/ `useSendQueue`(排队发送)/ `useFormAutoSkip`(自动批准的表单倒计时)/ `useSearch`(消息搜索)/ `useWorkspaceOpeners`(探测与打开工作区);设置页另有 `useSettingsScan`(MCP 与技能自动扫描)、`useSectionNav`(分区锚点与高亮)。

| 区域 | 功能 | 组件 | 后端对应 |
|---|---|---|---|
| 顶栏 | 品牌「Felix」(logo + 名称,无副标题)(logo 为位图 `LogoMark.vue` ← `src/assets/logo.png`,与 exe 图标同源)、主题切换、设置入口、最小化/最大化/关闭(frameless 自绘) | `TopBar.vue` | `window.runtime.WindowMinimise/WindowToggleMaximise/Quit`;窗口状态恢复见 `main.go` + `window_state.go` |
| 侧边栏 | 会话搜索(按标题/摘要)、新建对话、会话列表(今天/昨天/更早/其他分组,项内边距与组间距放宽、留白更松)、悬停删除、会话状态指示(运行中 = 左侧状态色流动光条 + 时间前呼吸圆点;等待你的操作 = 琥珀呼吸竖条 + 琥珀圆点,优先显示;竖条上下各让出卡片圆角半径 4px,两端贴在卡片左侧直边上,不会被圆角切成歪的);拖拽调宽(220–400px,Ctrl+B 折叠,均持久化) | `Sidebar.vue`、`App.vue`(startResize/快捷键) | localStorage `wrc-sidebar-w` / `wrc-sidebar-collapsed` |
| 聊天头部 | 折叠侧栏、对话标题、**图标+文字操作按钮**(体现含义,常驻细边框轮廓使整行成组,窄窗只留图标):**新对话**(在当前工作区新建对话,置于按钮组最右)、**打开工作区拆分按钮**(左段直接打开、右段展开下拉换打开方式;左段直接显示当前选用的打开方式——资源管理器 / 某个 IDE 的图标+名称,下拉列表带勾选标记,选中后按钮随之替换并记住,见 `wrc-workspace-opener`;按钮不设禁用,对话尚未登记工作区时由 Go 端懒创建并把路径回填给对话)、**临时对话**(全新的独立工作区对话) | `ChatPane.vue` | `OpenWorkspaceFolder`、`ListWorkspaceOpeners`/`OpenWorkspaceWith`(openers.go) |
| 消息列表 | 用户气泡(复制/删除/重新回答)、AI **回复卡片**(**按正文切块**:每块 = **正文前一枚思考灯泡**(该块已结束的思考合并成一枚小灯泡图标,点开才在原位展开全文)+ 正文行(完整 markdown)+ 一行**工具调用条**(该正文之后到下一段正文之前的全部工具调用,时间序排列,最早在左最新在右,一行装得下多少条就显示多少条、真放不下时更早的才平滑收起(宽度收 0 + 淡出,不露半截名字)、新插入的从右侧滑入,运行中的名称高亮加粗并带转圈,工具条尾部跟**实时执行态**(思考中 / 等待响应,文案后跟三球波浪加载);如「读取文件，搜索文本，编辑文件 ⣾ 思考中 ●●● 5 个工具调用」;**本块没有工具调用时这一行不显示**;;**模型正在思考时**展开的思考卡片落在气泡最下方(此刻它是最新发生的动作,见「思考过程」条目));点工具条才在该块下方**内联展开**工具调用详情(逐条),**未展开的内容完全不渲染**(展开后工具行**吸顶**,详情再长也能就地收起);另含附件 + 操作按钮(复制 / 重新生成 / **回退到此回复** / 分叉 / 编辑 / 删除)+ 用量指标 + **卡片右下角外侧的实时耗时**)、代码块、**编辑弹层**(操作行的「编辑」不再在气泡里塞小表单,改为打开独占弹层:大尺寸输入区 + 字数与快捷键提示,Ctrl+Enter 保存、Esc 关闭;表单状态放在 `App.vue`,虚拟滚动卸载消息也不会丢草稿)、自动跟随 + 滚动到底按钮、**长对话虚拟滚动**(阈值 12,打开对话只挂载最近几条,其余按估算高度占位) | `MessageList.vue`、`MessageItem.vue`、`RoundBlock.vue`、`CodeBlock.vue` | 流式事件渲染(见下) |
| 对话记录 | 消息索引浮层,点击滚动到对应消息(虚拟滚动下由列表先扩窗再定位) | `ChatPane.vue`(浮层) | — |
| 输入区 | 模型下拉、字数+预计 token、**自动批准开关**、对话导航、思考模式开关、**附件添加四途径**(**三类入口语义完全一致:接受任意对象(文件/文件夹/图片/视频),接收后分类为图片、视频、文件、文件夹四组展示在输入框上方,发送时只把路径清单前置进用户请求,由模型自行决定 ls/read/view_image/view_video**;①**附件按钮下拉菜单**:「文件」走同一个文件对话框(「所有文件」为首选过滤器)、「文件夹」选目录,全部进附件列表;②**拖拽**任意文件/文件夹到窗口→全部进附件列表(图片/视频进媒体附件,其它进文件附件,不再往输入框插路径)(JS 拿不到 `File.path`,路径由宿主 `wails:file-drop` 事件提供,见 `filedrop.go`;`OnFileDrop` 必须传 `useDropTarget=false`,否则默认只认 `.drop-target` 元素、整窗拖拽静默失效);③**Ctrl+V 粘贴任意对象**→宿主先读剪贴板 CF_HDROP 拿真实路径(资源管理器复制的文件/文件夹,`clipboard_windows.go`),没有文件格式才退回老逻辑:截图走 data URI 落盘、纯文本保持默认粘贴;右键「粘贴」同样先试这一步;④…拖入时输入框高亮并提示「松开即可添加」,落下/粘贴成功闪一下)、自动增高 textarea(Enter/Ctrl+Enter/Shift+Enter 发送,发送清空后高度立即回落到两行;**新建对话后自动聚焦**——`Composer` 暴露 `focusInput`,`ChatPane` 转发为 `focusComposer`,`App.newConv/newConvInWorkspace` 在切到新对话后 `nextTick` 调用,建完即可直接打字)、**一个按钮三态**(同一位置按「输入框是否有内容 + 是否正在接收回复」切换:有内容+空闲=**发送**;有内容+接收中=**排队发送**(本轮不打断,消息入队);无内容+接收中=**停止**;接收中显示的按钮带 1.7s **呼吸光晕**:停止=错误红晕、排队发送=主色晕,只动 box-shadow/opacity 不碰 transform,`prefers-reduced-motion` 下静态) | `Composer.vue` | `StartStream` / `StopStream`(stream.go)、`PickAttachments` / `PickFolder`(attachpick.go)、`HandleDroppedPaths` / `PasteClipboardAttachments` / `PickFolder`(clipboard.go、attachpick.go) |
| 排队发送 | AI 正在回复(接收中或气泡还在渲染播放)时再次发送**不再打断本轮**,而是入队;输入区上方列出「排队中 N 条」,本轮**全部结束**后自动发出队首(异常收尾也会继续发,不卡队列)。每条排队项可**立即发送**(打断当前轮并马上发出这条)或**移出排队**;附件随消息一起入队。队列按对话隔离、仅存内存(应用重启不保留),删除对话时一并丢弃 | `SendQueue.vue`、`App.vue`(msgQueues/enqueueSend/flushQueue/sendQueuedNow) | — |
| 状态栏 | 工作区路径(点击用资源管理器打开;悬浮/按下用半透明浮层着色,深/浅色主题下文字均可读)、消息数、上下文占用%+迷你进度条(ok/warn/over 三态,**上限按模型解析**:设置里该模型的输入上下文 → 内置上下文表 → 128K 兜底,模型名为空或未收录时也恒显示进度与统计,tooltip 标注「估算」并提示可在设置 → 模型列表里为该模型填写)、缓存命中率、token 总消耗、达到压缩阈值提示 | `StatusBar.vue` | `OpenWorkspaceInExplorer`(workspace.go)、`usage` 事件累加 |

**消息流渲染**(`MessageList.vue` + `composables/useStreamPlayer.ts`):数据驱动双层架构——Go 端经 `chat:stream` 推送**段事件**(每个事件带全局 `seq`),前端把事件追加到事件日志并经纯函数 reducer(`streamModel.ts`)派生出有序段序列 `segments`(think 思考段 / text 正文段 / tool 工具段),气泡按段序渲染,工具位置由段序决定(不依赖文本锚点);乱序到达按 seq 排序重放,增量丢失自愈。事件 kind: `start` / `think_begin|think_delta|think_end`(每轮独立思考段)/ `text_begin|text_delta|text_end`(每轮独立正文段)/ `tool_begin`(工具占位,幂等合并)/ `tool_result`(终态,可异步晚到)/ `usage`(每轮工具调用结束即时上报,实时刷新会话统计与上下文占用)/ `tool_ask`(工具授权条)/ `loop_detected`(循环检测弹窗)/ `context_compacted`(压缩提示)/ `done` / `error`。**分批播放**:数据到多少收多少(不阻塞),段内文本按**句子/短句**切分(`utils/sentences.ts`——句末标点与换行硬切,逗号/顿号/冒号等软切点在距上一批累计到一定长度后才切,超长无标点片段按长度兜底),一次揭示一整批(批内不会出现半句),节奏跟随本次流式输出的实时速率(**只统计正文增量**——思考段占字符数 90% 以上,算进去会把速率抬得虚高);**只有正文参与播放排队,思考段整段透传不排队**(气泡不渲染思考正文,让它排队会把后面的正文全挡住:工具条已刷好几条、上方正文却迟迟不出);正文段及其间的工具段严格段序(工具段等前面正文播完才显示,避免工具行先出现、正文随后插入把工具行顶下去造成重排;状态行与统计走数据层不受此影响);done 后剩余批次在约 1.5s 预算内补完,停止/异常立即全显。

**消息操作**:重新生成(regenerate)、重新回答(reanswer)、分叉为新对话(fork)、编辑/删除消息,均在 `App.vue` 中实现;编辑用弹层(懒加载 `EditMessageModal.vue`,经 `Portal` 挂 body,打开才挂载)。

**回退到此回复**(AI 气泡操作行的回旋箭头按钮,`RevertWorkspaceCode`):确认后把**对话截断到该条回复**(其后的消息全部删除)并把**工作区文件硬回退到这条回复完成时的版本**。每条 AI 回复完成后前端把当时的版本库 HEAD 记在消息上(`ChatMessage.headCommit`,`CommitWorkspace` 无改动时也返回当前完整 HEAD),回退据此精确 reset;旧数据没有该字段时只截断对话、不动文件,并在确认框里说明。原先聊天头部的「历史」按钮与工作区版本历史弹层已移除(回退改绑到对话上更直观)。

## 设置面板(顶部居中悬浮胶囊导航)

顶部一排横向 tab「基本 / 模型 / MCP / 技能 / 工具」是**居中的悬浮胶囊条**,同时也是**锚点导航而非分页**——**所有设置项都在同一页**里纵向排布,点 tab 平滑滚动到对应分区(tab 浮在内容之上,内容从其下方穿过;内容区顶部留出 56px,锚点定位与高亮反推都减掉 `NAV_OFFSET` 52px,分区标题不会被胶囊盖住),滚动时胶囊内高亮自动跟随当前所在分区(点击后 600ms 内不反推,避免高亮来回跳)。弹窗加宽到 940×660,每行设置项因此有更充裕的宽度。全部设置**即时生效并自动持久化**(无保存/取消按钮):

- **基本**:主题(深/浅)、界面字号、气泡字号(仅聊天气泡与历史列表)、内容字体(后端获取系统已安装字体)、回复语言(注入 system prompt 强制模型使用)、发送快捷键(Enter/Ctrl+Enter/Shift+Enter)、历史保留条数(超限自动清理最旧会话)、启动时打开的对话、通知提示音开关 + **通知声音风格**(经典 / 和弦铃 / 木琴 / 铃铛 / 柔和,带「试听」按钮)、自定义设置快捷键(默认 Ctrl+Alt+K,键盘录制);
- **模型服务**(OpenAI 兼容):API 地址 / 密钥(可显隐,DPAPI 加密)/ 测试连接(结果用弹窗顶部小浮层提示,成功显示模型数量、失败显示具体错误,数秒后自动消失,不再占用一行「连接状态」)/ **模型列表表格**(**只读展示**:模型名称(默认模型带「默认」标记)、输入上下文、输出上限、图片支持;操作列只有**编辑 / 删除**两个按钮——默认模型不再在表格里勾选,统一由下方「默认模型」下拉设置)/ 「编辑」打开**编辑弹层**:可改模型名称(改名会同步默认模型、标题模型、图片支持与上下文设置的引用)、最大输入、最大输出、是否支持图片输入,非法输入直接在弹层内提示而不是静默清零;标题行右侧「添加模型」按钮展开添加区,模型名是**可输入下拉**——点击即从 `{API}/models` 拉取候选(带加载态、失败重试、关键字过滤、已添加置灰),也可直接手输;新增模型时按内置上下文表自动带出其输入上下文 / 默认对话模型 / 标题生成模型(自动生成标题与摘要,建议低成本)/ 深度思考默认值 / temperature / **上下文上限按模型设置**(输入上下文留空 = 按内置模型表自动匹配、再兜底 128K;输出上限留空 = 请求不注入 `max_tokens`,填了才随请求发送;两处均支持 `128k`、`1m` 简写)/ 压缩阈值(默认 70%);
- **MCP**:管理外部能力服务器(添加/编辑/启用/删除)。三种传输:`stdio`(本地子进程:命令+参数+环境变量)、`http`(Streamable HTTP)、`sse`(旧版 HTTP+SSE),均可配请求头;已连接 server 的工具以 `mcp__<server>__<tool>` 暴露(非法字符自动 base64 编码清洗,展示层还原原名)。**启停入口只有这一处**:新建/编辑/删除服务器与拨动开关后都立即按最新配置重连(先等设置落盘再重连,期间开关禁用并显示行内转圈),不需要再跑到「工具」分区启用一遍,也不必等 5 秒定时扫描。**内置 server**:列表上方固定一行「DeepSeek 网页搜索」(进程内运行、免安装、不可删除),带开关与搜索密钥输入(地址固定官方,无需填写),默认启用,工具名 `mcp__deepseek__search`(详见下文「内置 server」)。**连接状态**:进入设置即自动按当前配置重连/校验一次,之后每 5 秒只读比对状态,有变化才更新界面(`AUTO_SCAN_MS`);
- **技能**:管理 skill 目录(添加/浏览/移除,默认目录 `%AppData%\Felix\skills` 永远扫描),扫描 `<目录>/*/SKILL.md`(frontmatter:`name`/`description`),应用只提供加载机制,技能由用户自行提供。技能列表同样**进入设置自动扫描 + 定时增量刷新**(新增/删除技能目录内容后无需点「扫描」);
- **工具**:工具权限模式(`ask` 写操作前询问 / `auto` 自动执行 / `yolo` 全部直接执行,按钮以档位名 `ask` / `auto` / `yolo` 展示)+ **自动批准模式**(开关,开启后新建的对话默认勾选输入区的「自动批准」,已存在的对话不受影响)+ 18 个内置工具逐个启用/禁用 + 单工具权限覆盖(仅写工具生效)。**MCP 工具不在这里管理**:启停只在「MCP」分区(服务器行开关 / 内置 DeepSeek 网页搜索开关),开启即代表该 MCP 的工具对模型可见。禁用的工具不暴露给模型 schema;

> **按钮布局**(`frontend/src/styles/tailwind.css`):`.btn-solid` / `.btn-outline` / `.btn-ghost` / `.btn-primary` / `.btn-danger` 统一为 `inline-flex + items-center + justify-center + gap(6px) + whitespace-nowrap + flex:none`,按钮内 SVG 另加 `flex:none`。按钮内常见「图标 + 文字」组合(如 MCP 分区的「创建 MCP 服务器」、技能分区的「打开技能目录」):若按钮仍是行内流,被同一行的长提示文字挤压时文字会折到第二行、图标独自留在首行,看起来「错位」;`flex:none` 让按钮不被压窄、`whitespace-nowrap` 让按钮整块不折行(挤压时由同行的 `.hint` 换行吸收),图标与文字恒在同一行居中、间距一致。

> **通知提示音**(`frontend/src/utils/notification.ts`):Web Audio 实时合成,无音频资源文件。三类事件旋律不同(授权请求 低→高双音 / 问卷提问 高→低双音 / 任务完成 上行三连音),**音色由所选「通知声音」风格决定**(见 `TIMBRES`),**整体响度由设置项「提示音响度」`notifyVolume`(20–150%,100 为标准)缩放**。输出链为「音符 → master(按音量缩放)→ 压限器(DynamicsCompressor,阈值 −24dB / 比率 8:1 / 起音 3ms)→ 输出」:单音增益 0.5–0.72 且在包络中保持满幅约 45% 时长,再经压限器接住峰值 —— 于是混在音乐/视频里也能听清,调大音量也不会削波破音。偏好保存在 `notifySoundStyle` / `notifyVolume`。

## Agent 能力(工作区 / 工具 / MCP / Skill / 记忆 / 上下文 / 版本)

对话自身即 agent:不需要单独定义 agent,所有对话都具备工具调用能力。

### 工作区

每个对话在 `%AppData%\Felix\workspace\<对话id>\` 拥有专属文件夹(对话对文件夹拥有所有权,写类工具默认只能落在此范围;映射表持久化在 `workspace\index.json`)。聊天头部的**打开工作区拆分按钮**——**左段点击直接用当前选用的方式打开,右段箭头展开下拉换打开方式**(按钮上直接显示当前选用的是什么程序)可按**系统资源管理器**或**本机已安装的 IDE/编辑器**(VS Code / Cursor / VS Code Insiders / Trae / Windsurf / Sublime Text / Notepad++ / JetBrains 全家桶)打开当前对话工作区——打开方式由 `openers.go` 在展开下拉时探测(绝对路径 + PATH 命令 + JetBrains Toolbox 通配路径,只列真实存在的,资源管理器恒在首位);选中某一项后**打开成功**才替换按钮显示(图标 + 名称)并持久化在 localStorage `wrc-workspace-opener`,下次启动沿用,被卸载则自动回退资源管理器;打开失败一律 toast 出原因(不会「点了没反应」),成功后把 Go 端懒创建的工作区路径回填到对话上(状态栏路径随即可点)。Windows 下经 `cmd.exe` 启动 `.cmd`/`.bat` 启动器时用 `CREATE_NO_WINDOW`(`proc_windows.go` 的 `hideWindow`)**静默启动,不会闪出黑色控制台窗口**。侧边栏「打开文件夹」可手动选一个外部文件夹 → 自动分叉新对话并设为工作区,所属工作区显示在状态栏左侧。删除对话时:`InspectWorkspaceForDelete` 先探测影响——**内置自动工作区里还有文件时弹确认浮层**,提示删除会一并删掉这些工作内容(外部文件夹、被其它对话复用的共享工作区不提示);确认后对话**立即从列表移除**,磁盘清理(工作区文件夹 + git 元数据 + 消息快照 + toolcache)交给后台 goroutine,索引登记同步移除,不再卡前端。用户手动打开的外部文件夹只移除登记,绝不删除用户数据。

### 工具调用循环(agent/loop.go,宿主侧胶水在 agent.go / host_adapter.go)

模型可调用 17 个内置工具与 MCP 工具,执行结果回填后继续,直到给出最终回复(**轮数不设上限**,疑似死循环由循环检测弹窗兜底)。每轮调用前检查上下文预算,超阈值自动压缩(见「上下文管理」)。

- **回复卡片**(`MessageItem.vue` + `RoundBlock.vue`):一个 AI 回复 = **一张卡片**(`.ai-reply`),卡片内**按正文切块**渲染(一段正文一块,**块与块之间画一条细线** `.round-sep` 断开,避免长回复看起来糊成一团;该细线用 **-3px 负外边距**抵消容器 gap,上下各只留约 3px,让「工具调用条」与下一段正文贴得紧凑)。每块的结构是两张行:
  - **正文行**:该块正文按 markdown **完整渲染**,行尾**不挂任何耗时/速率**(统一由气泡右下角外侧的实时耗时承担);
  - **工具调用条**:该正文之后、下一段正文之前的**全部工具调用**(可能横跨多个没有正文的轮次)压在一行里,按调用时间排序——**最早的在左、最新的在右**,相邻以「，」分隔,**正在执行的那条名称用主色加粗高亮**并在名字后面带转圈;工具条**与正文左缘严格对齐**(工具行自身的左右内边距 6px 用**等量负外边距抵消**,图标与工具名不再比正文多缩进;hover 底色仍能外扩到卡片内边距里,左侧不留空),**一行装得下多少条就显示多少条**——可用宽度 = min(全部工具都显示时的自然宽, 气泡列宽度上限 78%) − 同行其它元素(图标/执行态徽标/统计/箭头) − 间距,**不做任何固定预扣**(早先末尾减了 2px「安全余量」,气泡未被列宽限制时可用宽度就恒比自然宽小 2px,于是**永远固定吞掉最早的那一条**,只有 1 个工具时更是整条被收起、行里只剩图标和「1 个工具调用」),这个口径**与当前隐藏了谁无关**(气泡是内容自适应宽度,若拿「当前行宽」去算,隐藏旧调用会让气泡变窄、可用宽度更小、又得隐藏更多,一路自激收缩到最后只剩一条);**真放不下的更早调用才平滑收起**(宽度收到 0 + 淡出,先量出每条的**裸宽**再算哪几条放不下——裸宽 = 元素真实布局宽**减去**左侧伪元素「，」与 chip 内 `columnGap`(实测 11.5px 字号下 element 宽 61.5、纯文本 46、差 15.5),已收起的条目退回 `Range` 量文本自然宽;**这里绝不能返回「含分隔符」的宽度**——累加时会按「可见条数 − 1」再单独加分隔,重复计数让每条约高估 11px,3 个工具调用就够把一条 46px 的工具名整体挤掉,表现为「只有三个调用却只显示两个」),分隔符宽度统一由 `fontSize × 1em + columnGap` 得出(早先各处用 `fontSize × 0.95` 估算,漏掉了 chip 内的 gap),分隔符按「可见条目数 − 1」计、不按原始下标计,最新的一条无论如何都保留,新插入的调用则从右侧**滑入淡入**,观感就是「旧调用被挤进去、新调用挤进来」——这两个动画**只在流式 AI 回复期间播放**,历史气泡(`.round-tool-strip.no-anim`)直接呈现最终形态,打开旧对话不会再演一遍收起过程;点开详情才逐条回看;行尾统计 `N 个工具调用`(含失败数,**不显示耗时**)与箭头靠右,**整行可点**(不再有【详情】按钮);**只要本块有工具调用这一行就显示**——包括「本轮还没有正文」的流式阶段(此时执行态由工具条尾部徽标承担),**没有工具调用时整行不出现**(连「N 段思考」占位也不显示);
  - 点工具调用条 → 在该块下方**内联展开**本块过程详情(紧凑时间线,思考段与工具**逐条**按发生顺序展示而非聚合;思考段在这里**默认收起**成一行「思考过程 · 字数」的头部(点开才在原地展开该段全文,不再收成灯泡;十几段思考全铺开会把工具调用挤散);折叠态落在工具条下方的那张思考卡片此时不再重复渲染),再点收起。**展开状态下这行会吸顶**(`position: sticky; top: 0`,仅在 `.round-block` 范围内生效,整块滚出视口后自动解除)——详情再长,滚到下面也能直接点它收起,不必滚回顶部;吸顶时下方内容会从它身上滚过,所以底色不透内容(卡片色 `--weak-card` 是半透明,单用会透出正文,改为「半透明卡片色叠在页面底色 `--bg` 上」两层渐变,铺在 `::before` 上并左右各外扩 12px = 卡片内边距,避免从两侧缝隙透出滚动的正文)。展开区用 `v-if` 挂载、步骤由懒求值的 computed 生成——**未展开时完全不渲染任何步骤节点**,这是长对话气泡渲染压力的主要来源;
  - 第一段正文之前的过程单独成块(只有工具条,无正文);没有工具的块只显示正文行(没有工具调用就没有可点行,`N 段思考` 占位也已去掉)。**「既无正文、也无工具调用、也无思考」的块整块过滤掉**;只剩思考的块照常保留(它就是正文前那枚灯泡);若全部块都被过滤掉且仍在流式中,则保留一块用来承载执行态行。**工具条 / 状态行 / 统计用数据层段序列**(`dataSegs`,不随播放进度滞后——播放视图里工具段按段序排队,工具条与执行态始终能看到正在执行的工具);
  - **实时耗时**:气泡**右下角外侧**(卡片下方信息行右端)在回复过程中持续显示 `耗时 12.4 秒`(每秒刷新,<1 秒不显示以免跳字),计的是**整轮回复的总耗时**——锚点是消息自带的 `startedAt`(请求发出时刻,数据层),不是工具执行时间、也不是组件挂载时刻(虚拟滚动会卸载重挂消息,按挂载时刻计时会归零重来);回复结束后由同一位置的用量指标(`StatsLine`)接替;`RoundBlock` 的正文行与工具条都不再显示耗时/tok/s;
- **行内执行态**(`RoundBlock.vue` + `ProcessStatus.vue`):分两种承担方式,同一时刻只出现一处——
  - **工具调用条尾部徽标**(工具条在显示时,**包括本轮还没有正文的流式阶段**):**思考中** = `思考中` + 三球波浪,**等待响应** = `等待响应` + 三球波浪(段都闭合、下一段还没到达),两者统一为「**文案在前、三个小球在后**」,**前面加一个与工具名之间的「，」作分隔**(读起来是工具条的一部分,不是另起一块),**文案用主色高亮**(与运行中的工具名同色,一眼区分已成灰的那些)——三球(`WaveDots.vue`)依次上下跳动形成波浪(用 `animation-delay` 错开相位),取代原先文案前的单点呼吸;**转圈只留给正在执行的工具与正文输出**;徽标始终紧跟在工具调用条之后,不额外占一行;正在执行的那条工具名自己既是高亮又带转圈;三球与文字做**光学居中**(实测 8x 渲染像素:球直径 3.75px、中心偏差 0.19px)——转圈轨道改用状态色 30% 混合,原先的 `--border` 在深色主题下与背景几乎同色、只剩顶部一段蓝弧可见,看起来像「浮」在文字上方约 3.75px;
  - **独立状态行**(本块没有工具行可挂徽标、也还没有正文时,起兜底作用——保证流式中气泡内容区任何时刻都有内容):**等待**`正在等待回复` + 三球波浪(文案**不带省略号**——后面的三球本身就是「…」,两者叠加显得重复)、**思考中**(`思考中` + 三球波浪 + 已用时长)、**工具执行中**(工具名序列,正在执行的那个名称加下划线并带转圈,右侧 `5 个工具调用 · 58 秒`)、**输出中**;流式中「上一段已闭合、下一段还没到」的空档按**等待响应**展示(不会误报「已回复/已思考」),正文开始输出后由正文行接管(不再另占一行)。时长单位自适应(毫秒 → 秒 → 分秒 → 时分,统一走 `utils/duration.ts`),流式速率显示最近一分钟平均 tok/s(`utils/speed.ts`,按完成回复的真实 usage 校准「token/字符 比」,回复结束改用真实 usage 定格,该值只属于本条回复,不会串到历史气泡);
- **工具详情**:展开某块详情后,工具调用**按时间顺序逐条列出**(与上方工具条顺序一致),点开某条即看该次调用的参数 / 结果 / 附件 / 状态与用时;
- **权限模型**(`permissionDecide` + `command_policy.go`):只读工具默认放行;`ask` 写操作弹出确认条(`ToolAskBar`,可看参数、「拒绝/允许一次」);`auto` 直接执行(写操作限工作区内);`yolo` 全部直接执行——但 `run_command` 在 yolo 下仍走**命令级风险分类**:命中高危命令表(del/rm/format/shutdown 等)、敏感组合(git push --force、npm publish、docker rmi 等)、工作区外路径/重定向、或经 `cmd /c` / `bash -c` / `ssh` / `wsl` / `docker exec` 等包装器嵌套的(递归深度 ≤5)一律仍需确认;
- **流中断保护**(`agent/loop.go`):① **传输层失败自动重试**——流式请求报错(连接重置、空闲超时等),或**响应流提前断开且这一轮什么都没产出**(既没有 `[DONE]` 也没有 `finish_reason`,没有正文与工具调用,典型是上游/网关把连接直接关掉)时,同一轮最多重试 3 次(指数退避 1s/2s/4s,前端 toast「模型调用失败(…),正在重试(n/3)」);不吐 `[DONE]` 但给了 `finish_reason` 的实现不会被误判;② **有正文的截断走自动续跑**——设置里的「异常中断自动继续」(默认开)判定异常后把本轮正文回填进 messages、注入「请从中断处继续」指令,最多续 3 次;③ 重试用尽仍是空截断时**上报错误**,不再拿前面几轮累积的正文拼一个「正常结束」把中断藏掉;
- **循环检测**(`agent/loop.go` 的 `loopGuard`):只识别**完全重复**——必须是**连续**轮次的工具调用(工具名 + 参数**完全一致**)且**返回结果也完全一致**,连续 `loopRepeatTimes=4` 轮才弹窗;参数一致但结果在变(反复构建、读被改动的文件等正常重试)不弹;参数完全一致但结果变化时,只有连续 `loopSignatureTimes=8` 轮才兜底提示。中间出现任何不同的调用或无工具调用即计数归零;用户选「继续」后计数重置(真陷入死循环会再次提醒),不再有「同指纹跨轮次累计」和「连续 N 轮同名工具」这两类误报来源;
- **ask 确认流**:Go 端发 `tool_ask` 事件阻塞等待,前端 `ToolAskBar` 显示 → 前端调 `AnswerToolAsk` 回传;取消或 10 分钟超时视为拒绝。卡片布局为「头部(等待授权 + 工具名) → **代码块(要执行的内容:命令类给完整命令,其它工具给主参数,等宽字体、超长内滚动)→ 底部左说明(用途 / 可能后果 / 其余参数)、右审批按钮(拒绝 / 允许一次)**」。
- **自动批准**(输入区「对话导航」左侧复选框,仅当前对话生效,状态随对话持久化):勾选后不再逐项打断——`tool_ask` 直接回「允许一次」、`loop_detected` 直接选「继续」;`ask_user` 提问仍展示表单,但面板显示剩余倒计时,5 分钟未填写则自动跳过(回空,模型按「未获得回答」继续)。提交/取消/流式结束/取消勾选都会终止倒计时,**用户一旦在表单里操作(点击选项/输入文字/按键)也立刻停止该表单的倒计时**(人已经在填写就不该被跳过,toast 提示「已开始填写,自动跳过已取消」),之后按普通表单无限等待。设置「工具」分区的「自动批准模式」开关可让**新建对话**默认勾选这一项(改设置不影响已存在的对话)。
- **表单面板**(`FormPanel.vue`):标题栏可点击收起/展开(折叠态头部显示必填进度、卡片底部显示进度线),题干带序号 + 必填/题型/条件标签,选项为自定义圆点与勾选框(支持 `allowOther` 的「其他…」自由输入、非必填题的「清除」);`Ctrl+Enter` 提交、`Esc` 取消,必填未填时该题标红抖动并滚动定位;回传结构化 JSON(见 `formanswers.go`),取消也会带上已填内容并标记未确认。

### 内置工具一览(19 个)

| 工具 | 说明 | 代码 |
|---|---|---|
| `ls` | 列出目录条目(默认不递归;`depth` 递归层级,负数无限;按 `.gitignore` 过滤;隐藏 `.git`/对话快照;依赖目录 `node_modules`/`.cache`/`__pycache__` 只列自身不展开;达 200 项上限立即停止遍历) | tools.go |
| `read` | 读文件:默认全文(超 200KB 截断);`start_line/end_line` 行号区间读取并翻页大文件;图片文件只提示「这是图片」,看图走 `view_image` | tools.go |
| `write` | 整体写入文件(覆盖原内容,非局部编辑):传 `{path,content}` 写单个文件;自动建父目录;限工作区内;**原子写**(同目录临时文件 → fsync → rename),沿用目标原有权限位;写多文件可并行发起多个 `write` | tools.go + file_write.go |
| `grep` | 目录递归正则搜索(自动忽略大小写;跳过 .git/node_modules 等目录与二进制文件;单次最多扫描 32MB;上限 60 条) | tools.go |
| `run_command` | 执行命令(cmd/sh);必填 `command`/`purpose`/`impact`;`timeout` 默认 30s、上限 30min;`background:true` 后台启动;**捕获输出有上限**(头 256KB + 尾 32KB,溢出部分丢弃并提示),不会因日志刷屏撑爆内存;执行前需确认 | tools.go + command.go + command_policy.go + background.go |
| `glob` | 按 glob 模式递归找文件(支持 `**`;返回 ≤200 条) | tools_extra.go |
| `edit` | 精确文本替换:传 `{path,old,new,replace_all}` 替换单处;`old` 精确匹配(多处默认替换第一处,`replace_all` 全替换);**换行符/BOM 容错**:`old` 用 `\n` 或 `\r\n` 都能命中 CRLF 文件与 LF 文件,写回保持文件原有行尾风格(不产生混排),文件开头 UTF-8 BOM 不参与匹配且原样保留;多行 `old` 精确匹配失败时还会做一次「忽略行尾空白 + 整行对齐」的兜底匹配;**原子写并保留原权限**;非 UTF-8 文件(GBK/UTF-16)直接拒绝(写回会造成混合编码损坏,提示改用 `write` 整体覆盖);改多处以并行发起多个 `edit` | tools_extra.go + file_write.go |
| `ask_user` | 向用户提问收集信息(表单):传 `{title, questions:[{id,title,type,options,required,placeholder,default,allowOther,showIf}]}`;type 为 `single` 单选 / `multi` 多选 / `text` 输入框;`default` 预填默认值(文本/单选取该字符串,多选用逗号/顿号分隔多个选项,自动滤掉不在 `options` 里的项);`allowOther` 在选项末尾追加「其他…」自由输入行;`showIf={id,values}` 让该题只在父题选中指定值时出现(不满足则整题不渲染、不计必填);表单末尾**恒提供一个「补充说明」自由输入框**(可选)。前端回传结构化 JSON(`formanswers.go`:每题带 `id`/`values`,未展示的条件题标 `skipped`),宿主渲染成带 id 的可读文本交给模型;用户**取消/超时都不算工具失败**(回传取消说明 + 已填内容,模型可换问法或继续) | tools_extra.go + formanswers.go |
| `memory` | 维护记忆:`action=add` 追加一条事实、`action=remove` 按关键字删条目;`scope=project` 写工作区 `MEMORY.md`,`scope=global` 写全局 `global_memory.md`(所有对话共享,注入 system prompt) | memory.go |
| `use_skill` | 按名加载技能正文到当前回合 | skill.go |
| `background` | 管理后台任务:`action=read` 读输出(offset 续读 + filter 行过滤,任务结束后仍可读)、`action=wait` 阻塞等待结束(默认 60s,上限 600s)、`action=kill` 终止进程树(返回退出码)。**read / wait 视为只读免确认,kill 走写操作确认**(`Tool.ReadOnlyByArgs` 按参数判定) | background.go |
| `view_video` | 查看视频内容。两路输入:`path`(视频文件)或 `images`+`interval`(按时间顺序的一组连续帧与帧间隔);工具内部按 `fps`(0.1~10,默认 2)抽帧、压到 **480P**、必要时合成 mp4,再转 base64 送入视觉通道。当前模型支持视频输入(`VideoModels`)时直接附加进本轮上下文(单轮上限 1 条,用完降级为一行占位);不支持时必须传 `prompt`,由设置中的「视频代看模型」代看并回填文字结论。依赖本机 ffmpeg(设置里可指定路径) | view_video.go + video/ + video_helper.go |
| `web_fetch` | 抓取网页并转成 Markdown 正文(去导航/广告/脚本,相对链接与图片补绝对地址,表格/列表/代码块保留结构);`mode=auto` 先 HTTP 直取,正文疑似 JS 渲染(空挂载点 / HTML 大而正文少 / 加载中提示)或请求失败时自动改用**无头浏览器执行 JS 后重取**;`maxChars` 控制正文上限(默认 8000,最大 30000) | web_fetch.go + webdoc/ |

| `show_files` | 把**成果文件**作为交付物展示给用户(卡片**常驻「📂 打开所在位置」**,再按文件类型给查看/预览/打开,工作区内文件另有「另存为」),由模型按用户需求主动调用并附一句 `intro` 说明;写工具改过的文件**不再**自动罗列——那不是交付,用户要看改动可查 git 历史 | tools_extra.go |
| `desktop` | 操作本机 Windows 桌面 GUI,替代模型临时编写 PowerShell 桌面脚本。`action=windows` 列顶层窗口(hwnd/pid/进程/类名/标题/rect,前台与自身有标记)、`shot` 截全屏或指定窗口(`PrintWindow` 优先,被遮挡也能拍;截图落盘附件目录并进入视觉双模通道)、`wait` 等窗口出现/消失;`click`/`drag` 鼠标(坐标**只接受窗口客户区相对值**,拒绝纯屏幕坐标)、`type`/`key` 键盘(`{Ctrl}c`、`{F5}` 语法;`type` 走 Unicode 注入,绕开输入法)、`focus` 置前、`launch` 启动程序并登记 pid、`close` 先 `WM_CLOSE` 超时再 `taskkill /T /F`。读类动作 `ReadOnlyByArgs` 免确认,写类动作走确认(yolo 下放行)。实现只用 `golang.org/x/sys/windows`,不引入 cgo;进程内幂等设置 Per-Monitor-V2 DPI 感知 | desktop.go + desktop_windows.go(非 Windows 见 desktop_other.go) |

> 交付文件的按钮按**文件类型**分流,且第一颗「📂 打开所在位置」**常驻**(任何交付物本来就在用户磁盘上,资源管理器 `/select` 定位,`openpath.go` `RevealInExplorer`):文本类再给「👁 查看」(`.md` 走 markdown 渲染,其余原文带行号,2 万行 / 1MB 截断),HTML 再给「👁 查看源码」+「▶ 预览」(源码走文本预览,预览把相对资源内联后沙箱 iframe 渲染,`htmlpreview.go` `ReadInlineHtml`);「↗ 打开」(系统默认程序,复用气泡路径的 `openPath` 分流)只给**已识别类型**(文本/HTML),未知二进制(pptx/xlsx/pdf/图片等)不替用户启动默认程序,只留定位与另存;「另存为」只看位置:工作区内(含临时工作区)文件有,工作区外的文件本来就在用户磁盘上、后端也拒绝另存(不在影子仓库里),故不显示。**工作区外文件同样可以查看/预览**(用户主动点击自己磁盘上的交付物),HTML 预览此时把相对资源的内联边界从工作区收窄为该文件所在目录,`../` 越界引用仍被拒绝。

### MCP(接入入口)

应用是 MCP 客户端:设置界面配置 server,启动时后台连接已启用的 server(不阻塞界面),并启动**自动保活**(每 60s 心跳探测,断线自动重连);工具以 `mcp__<server>__<tool>` 暴露给模型。设置页里「MCP」分区的开关是唯一启停入口(工具分区不再提供二次启用),切换/新增/删除后立即调 `RefreshMCP` 重连(先等设置落盘再重连,重连期间该行开关禁用并显示转圈),工具随即对模型可见。连接超时 30s、调用超时 5min、结果截断 8000 字符;server/工具名含非法字符时在拼装工具名时自动 base64 编码(`b64_` 前缀),展示层还原原名(**配置落盘保留原始名**);启用但未连接的状态统一上报 `error`。MCP 工具的只读性按其 `Annotations.ReadOnlyHint` 参与权限判定。工具 schema 在连接成功时构建一次并缓存;心跳 Ping 在全局锁外执行,避免每轮对话组装工具时被心跳窗口卡住。

#### 内置 server(`builtinmcp/`,进程内运行)

除用户配置的外部 server,应用还内置 **DeepSeek 网页搜索**(`type=builtin`):根包用 `client.NewInProcessClient` 连接本进程内构造的 mcp-go server,因此**无需安装任何东西**,握手/工具列表/调用/状态/权限判定与外部 server 完全同一套链路。工具名 `mcp__deepseek__search`(只读,默认放行)。

- **接口**:`POST <base>/v1/tools/search`(默认 `https://api.deepseek.com`),Bearer 鉴权;参数 `query`(1~128 字符,支持 `site:` / `-site:` / `"精确短语"` / `lang:zh,en` / `after:2025` 等语法)、`count`(1~50,默认 8)、`ori_question`、`need_content`;结果排版成「标题 + 链接 + 站点·日期·评分 + 摘要」列表。
- **配置**:设置 → MCP 的「DeepSeek 网页搜索」行填写**搜索密钥**(服务地址固定为 DeepSeek 官方、无需填写,与对话密钥分开,同样 DPAPI 加密落盘);开关可关闭(按成功请求计费,约 5 元 / 1000 次)。密钥/地址在**每次工具调用时读取**,改完即时生效,不需要重连;只有开关需要 `RefreshMCP`。
- **不写入 `settings.json` 的 `mcpServers`**:内置 server 由 `mergeBuiltinServers` 合并进连接与状态汇总,避免被误删;用户若自行配置了同名 `deepseek` server,则不重复添加。
- **上下文策略**:内置 MCP 工具的搜索结果在 `feedResult` 里与 `web_fetch` 同等对待——阈值(4000 字符)内全文回填,超过则落盘成结果文件(`%AppData%\Felix\toolcache\`)并只回填头部预览,模型需要原文时按路径 `read`。

### Skill(用户提供的可复用能力)

扫描优先级从低到高:默认目录(AppData,永远扫描)→ 用户添加目录 → 工作区 `skills/`(同名后者覆盖前者);`DisabledSkills` 过滤停用。扫描结果以「名称 + 描述」一行式索引注入 system prompt(≤4000 字符,正文永不进前缀),模型用 `use_skill` 按需加载正文到当前回合。

内置技能(`builtinSkills`,内容来自 `assets/skills/<名称>/`(经 `//go:embed` 嵌入整个目录),启动时落地到默认目录)。落地规则:**未编辑才升级**——文件不存在则创建;内容等于某个历史内置版本(用户从未编辑)则覆盖为新版;用户改过的一律保留。历史正文记在 `skill_builtin_legacy.go`(`builtinSkillLegacy`),每次改内置正文都要把旧版追加进去,否则老用户本机那份永远停在旧版。

同目录下除 `SKILL.md` 外的文件是**附属资源**(如 `coding/ANALYSIS.md`):不进技能索引、也不会被 `use_skill` 加载,只在正文里用占位符 `{{SKILL_DIR}}` 引用——`loadSkillBody` 加载正文时把它展开成该技能所在目录的绝对路径,源文件因此保持路径无关、可随二进制分发,模型拿到的则是可直接 `read` 的现成地址。

- `coding`:编程循环(需求登记 → 逐条实现 → 每步验证 → 签收 → 收尾复检);开口即要求**无条件**把用户原话拆成 `plan.md` 清单,细则(参考物消歧、原子切分、依赖排序、需人工确认项)放在附属文件 `ANALYSIS.md`,仅首次拆分时读取;

> **`explore` 已退役**(2026):其纪律改为**常驻 system prompt**(见下方「记忆」段的探索纪律),技能本体移入 `retiredBuiltinSkills`。理由来自 promptlab 实测:纪律常驻后若仍保留技能,`prompt tokens +2.5%`、**首动作合规率从 100% 掉到 50%**(一半会话把首个动作花在 `use_skill` 上),等于重复计费。退役清理只删除「内容与历史内置正文完全一致」的文件(用户从未编辑),用户改过的一律保留、可在设置界面手动停用。

> 探索纪律是「子代理收益」的提示词实现:要解决的真实痛点是「回答一个问题需要读十几个文件,而答案只有几百字」。这些文件细节若留在主上下文里会持续占用后续每一轮的预算,子代理通过独立上下文隔离它们;而探索纪律用「工具调用留过程、回复只留结论」达到同样的**信息压缩**效果,不引入嵌套循环、独立用量口径与事件隔离等复杂度。
>
> 相比之下,子代理的独有收益只剩「并行多个子任务」——在单人桌面、串行对话、用户盯着气泡的使用形态下,暂不引入。

### 网页抓取(web_fetch + webdoc/)

`web_fetch` 是唯一的**本地网页抓取**工具(只读、默认放行,与 `grep`/`ls` 一致;另一条出网通道是内置 MCP 的 DeepSeek 搜索,见上文),抓取实现独立成包 `webdoc/`,便于单独维护与测试:

- **两层抓取**:① HTTP 直取(带浏览器 UA/请求头、按 `Content-Type` 与 `meta charset` 嗅探编码,GBK/Big5 等自动转 UTF-8);② 无头浏览器渲染(本机 Edge/Chrome,`--headless=new` + 反自动化指纹参数,通过最小 CDP 客户端执行 JS 后取 `outerHTML`)。
- **auto 回退判定**(`shouldRender`):HTTP 请求失败 / 正文为空 / 正文只有「加载中·需要 JS」提示 / 命中 JS 挂载点空壳(`<div id="root"></div>` 等)/ 正文 <400 字但 HTML >20KB(疑为 JS 渲染)。命中才启动浏览器,避免每个短页面都等几秒。
- **正文提取**(`markdown.go`):按标签转 Markdown(标题/段落/列表/表格/代码块/引用/链接/图片,相对地址补全绝对地址);噪音剪枝按 `class`/`id`/`role` **分词后精确匹配**(`blogindex` 不会命中 `login`)+ `nav`/`aside`/`footer` 语义标签;主体定位优先 `<article>`/`<main>`/`role=main`/命中线索的容器(占全页文本 ≥35% 才采用)。
- **渲染等待**:`readyState=complete` 后固定等 1s 再检测正文长度稳定(连续 3 次不变),兼顾首屏脚本与「不白等」。
- **结果体积**:`maxChars` 默认 8000(最大 30000)截断并提示;`feedResult` 把 `web_fetch` 与搜索类结果同等对待——阈值(4000 字符)内全文回填,超过则落盘成结果文件 + 头部预览,需要原文时模型按路径 `read`。

### 提示词编辑(用户可改的内置提示词)

内置提示词不再硬编码,统一抽成**片段**(设置 → 提示词):

- **出厂默认**:`prompts/*.md`(宿主侧)与 `agent/prompts/*.md`(引擎侧:identity / judge / auto_continue),`//go:embed` 打进二进制,随版本更新;
- **用户覆盖**:`%AppData%\Felix\prompts\<片段名>.md`,同名即覆盖,「重置为默认」删除文件即还原;
- **模板语法**:`text/template`,变量由调用点提供(`{{.Language}}` / `{{.Workspace}}` / `{{.Reason}}` / `{{.Text}}` / `{{.Conversation}}` / `{{.Images}}`);未提供的变量渲染为空,不会产生 `<no value>` 噪音;
- **安全回落**:覆盖文件语法错误、渲染失败或内容为空时一律回落出厂默认并记日志——写坏一个模板不会让对话不可用;保存时前端会先用样例变量预渲染校验;
- **工具描述**:内置工具的 `description` 也可整段覆盖(片段名 `tool.<工具名>`,纯文本替换,直接进发给模型的 schema);
- **缓存**:片段内容参与 system prompt 稳定前缀,改动会让已有对话的提示词缓存失效一次(下一轮生效)。

### 提示词行为实验室(promptlab)

提示词与技能是概率性软约束,常规测试(全部 `httptest` 模拟模型)只能验证「链路通」,验证不了「行为对」。`promptlab_test.go` / `promptlab_metrics_test.go` 靠 build tag `promptlab` 隔离,打真实模型跑行为实验,用法与实测数据见 `docs/promptlab/README.md`。

核心结论(deepseek-flash,n=6,temperature 0):

- **技能正文的成本 = 正文长度 × 轮数**,不是「长度 × 1」——1800 字正文在 3 轮里累计约 5400 token,而它省下的 `read` 字节只值约 500 token;
- **`use_skill` 的加载本身要多一次完整往返**(约 4k token),这是按需加载技能的隐性成本,在中小探索任务上会吃掉全部收益;
- **「短正文 + 常驻」优于「长正文 + 按需加载」**:把纪律直接放进 system prompt(常驻)后,`prompt tokens −6.3%`、`read` 字节 −22%、答案字数 −27%、引用数 +62%、耗时 −11%,调用点召回率保持 100%;
- **常驻后必须退役技能**:同一纪律既常驻又保留技能时,`prompt tokens +2.5%`、首动作合规率 100% → 50%(重复计费)。已据此把 `explore` 从内置技能移除并改为常驻。


### 记忆

- 工作区 `AGENTS.md`(常驻指令)与 `MEMORY.md`(持久事实,`memory` 工具的 `action=add`/`remove` 维护)作为 system prompt 的**稳定前缀**注入——前缀字节不变 + 工具 schema 顺序固定,利于供应商侧 prompt-cache 命中。
- 记忆段末尾恒常追加一条**记忆约定**提示(固定措辞 + 固定位置,参与前缀缓存;工作区为空时不注入):要求用 `memory(action=add)` 只记「代码里读不到、且能阻止未来一次错误决策」的长期结论(用户的明确要求与偏好、外部环境/平台约束、非显然的设计取舍缘由)——上下文压缩与滑动窗口会把早期回合整体移出,只靠上下文记不住。
- **记忆体积有硬上限**:记忆是全量注入的固定成本(不是按需检索),所以 `appendMemoryFile` 按文件设预算——`MEMORY.md` 8KB、`global_memory.md` 4KB(全局记忆进每个对话,更严);超限直接**拒绝写入**并提示「先用 `memory(action=remove)` 精简再用 `action=add`」,由模型自己合并/删除,避免无限追加到几十 KB。约定措辞同步加了「只记长期稳定结论;同类内容合并为一条;优先修订旧条目」,**并显式禁止流水账**——「某功能怎么实现、动了哪些文件/函数/常量、本次修了什么 bug、分支与提交」这类代码与 git log 里现读即得的内容一律不记(判据:这条能否阻止未来一次错误决策?不能则不写);早期版本只写了「不记代码细节」而正面清单里又列「关键文件位置/踩过的坑」,结果记忆全变成开发流水账、把 8KB 预算占满。见 `memory_budget_test.go`(`TestMemoryConventionBudgetHint`、`TestMemoryConventionBansChangelog`)。
- `MEMORY.md` 是**随使用变化的本地状态**(每次 `memory` 写入/删除都会重写),已在 `.gitignore` 中排除、不纳入版本控制——否则记忆每次变动都会产生一个纯记忆提交,污染历史;`AGENTS.md` 是人工维护的项目约定,仍正常入库。
- 记忆约定之后**恒常追加探索纪律**(同样固定措辞,构成稳定前缀):需要读多个文件才能回答时先用 `grep`/`glob` 定位、再 `read` 传 `start_line`/`end_line` 只读命中区间(禁止整读文件);回复只写结论(≤10 行)、每条带「文件:行号」、不复述代码原文、不列举读过的文件。**常驻而非 `use_skill` 按需加载**的依据见 promptlab 实测(按需加载要多一次约 4k token 的完整往返;常驻只需正文 token × 轮数,且几乎全命中前缀缓存)。

### 上下文管理(context.go / toolcache.go)

手动上下文管理已移除(画布弹层 / 「发送起点」/ 发送预览收益太小):发给模型的上下文为**全部历史中过滤后的非空消息**,并在此基础上做两层瘦身:
- **旧气泡只留结论**:上一轮(最后一条用户提问及其之后的全部消息)**整条原样发送**——上一轮回复里的过程旁白对「接着往下干」有价值(模型能看到最后做了哪些步骤、结论怎么来的),所以不做裁剪;更早的 AI 气泡**只保留最后一段正文**(工作完成后的结论/概要);「我先读一遍现有文档」「现在用脚本逐处改写」「替换已全部完成」这类阶段性过程正文一律不进上下文——它们对后续对话没有价值,留着只会让模型继续模仿「用叙述代替执行」(把该调工具的动作写进正文,一个工具都不调);结论正文超过 4000 字符时按「首部 70% + 尾部 30%」截断;
- **请求内旧工具往返瘦身**:工具循环里超过最近 15 轮的调用,长结果换成一行占位(见下方「摘要压缩」①),并把这些调用的**参数**一并瘦身为 `{}`——`write`/`edit` 一次携带整个文件正文,上百轮下来是几十万字符级,而工具名与参数摘要已留在占位文本里;
- **工具描述引导「先定位后精读」**:`ls`/`glob`/`grep`/`read` 的 description 统一写明「先看结构 → 筛候选文件 → 定位符号 → 区间精读」,并明确禁止「为了解结构而通读整个文件」——不改动任何执行逻辑,只靠工具说明降低「探索式通读」造成的上下文污染(与常驻的探索纪律叠加生效);
- **工具结果价值分级回填**:命令失败 → 完整保留或落盘+头尾预览(错误在尾部);`grep`/`ls`(已摘要化)→ 全文回填;安装/构建类命令成功、大量重复行(噪音)→ 只回填一行状态,完整输出落盘;常规结果 ≤4000 字符直接回填,超限**落盘到 `%AppData%\Felix\toolcache\<对话id>\`**(工作区外,不污染 git;同名同参幂等去重)并回填「已保存路径 + 预览」,模型需要全文时用 `read` 自行翻页;
- **摘要压缩**(窗口守卫,低频触发):每轮调用前按「当前实际输入(固定开销 + 消息估算)占**完整上下文窗口**的比例」判定,达到 `压缩阈值%` 即压缩(不再以扣掉输出预留/10% 余量/估算偏差后的消息预算为分母;窗口仍需留输出预留,故另设兜底:消息量先超出可发送预算时也强制压缩一次):① 免费裁剪旧工具结果(就地占位化:保留 tool_calls 结构与 tool_call_id,只把正文换成一两行「体积 + 开头一行 + 落盘路径」,不调模型)→ ② 仍超预算才调标题模型把最旧完整回合摘要化(保底保留最近 2 个回合,摘要块永不再压缩;摘要改为「旧摘要原文保留 + 新段追加」的拼接式,拼接后超过 3000 字符才整体重写——压缩不再把 system 之后的缓存前缀整体打穿)→ ③ 摘要失败降级直接丢弃;另设 clear_at_least 门槛:免费裁剪已把占用压到阈值线 95% 以内时不再重写摘要;压缩进度(`compactedSummary`/`compactedCount`)由前端回传,下次请求直接复用摘要;
- **上下文超窗自救**:模型返回「超出上下文窗口」类错误时(估算没到阈值、上游却判定超窗,常见于用户填的窗口偏大或网关裁剪),强制压到消息预算的 50% 后重试同一轮一次,不再整轮失败;
- **工具结果预览随压力缩放**:引擎每轮把「本轮估算 / 消息预算」压成 0~1 的压力值,回填预览从 4000 字符线性收紧到 800 字符——上下文越紧,工具结果回填越短,越依赖模型按需 `read` 取回;
- **工具 schema 固定开销治理**:工具 schema 每轮整份携带且压不掉。估算其固定开销超过窗口 12% 时,自动把各工具 description 截短到首句(名字与参数不变,工具仍可正常调用);
- **上下文埋点**(默认开启,设置里可关):每轮把预算口径、估算与真实 usage 偏差、压缩原因与收益、工具回填体积比写成 JSONL(`%AppData%\Felix\logs\ctx-*.jsonl`,只记数值不记对话正文);`go run ./cmd/ctxreport` 汇总为报告(占用分布、估算偏差、压缩收益、回填节省率、缓存命中率与可疑信号);
- **状态栏与后端同口径**:引擎每轮下发 `ctx_budget` 事件(窗口/固定开销/消息预算/触发点/本轮估算),状态栏进度条 = 实际输入 ÷ 完整窗口,阈值刻度 = 设置值本身(判定口径与显示一致),不再出现「设 70% 却显示 33%」的错位;

### 版本管理(go-git,git.go)

内置回退 git 采用「影子仓库」:git 元数据在 `%AppData%\Felix\git\<对话id>\`,工作区目录本身不生成 `.git`(与用户自身的版本管理完全隔离)。对话完成(有工作区文件改动)时,前端调用 `CommitWorkspace` 把工作区文件改动提交一次;无改动跳过,不产生空提交(此时返回当前 HEAD 的完整 hash,仍记到该条回复上)。提交后对比父提交生成本轮文件变更 diff(仅用于提交记录,前端不再在回复末尾渲染变更卡片)。**回退入口在气泡上**:AI 回复操作行的回旋箭头「回退到此回复」——`RevertWorkspaceCode` 把工作区硬回退到该回复完成时的版本(只动代码、不改写对话快照),对话截断由前端按消息完成。聊天头部的「历史」按钮、版本历史弹层与提交级快照(`snapshots\<hash>.json`)已随该功能一起移除,`ListWorkspaceCommits` / `RevertWorkspace` / `GetWorkspaceStatus` 等无人调用的 Go 接口也已删除。**忽略规则以用户自己的 git 配置为准**:工作区里的 `.gitignore`(含子目录)由 go-git 按 git 语义自动读取,用户级排除文件按 `core.excludesFile` 定位(读 `$XDG_CONFIG_HOME/git/config` 与 `~/.gitconfig`,后者优先;未配置时用默认位置 `$XDG_CONFIG_HOME/git/ignore`,Windows 上即 `%USERPROFILE%\.config\git\ignore`),程序不内置任何「依赖/缓存目录」清单——哪些目录该进历史由用户决定,程序只额外排除自身内容(记忆文件与粘贴落盘目录)。消息正文另经 `SaveConversation` 频繁落盘到 `%AppData%\Felix\conversations\<对话id>.json`(localStorage 只存轻量索引,启动时 `LoadConversation` 后台补全)。

## 对话特性

- **流式回复**:Go 端 SSE 流式调用,`chat:stream` 段事件逐块推送(思考段/正文段每轮独立);前端数据到多少收多少,回复按**句子/短句分批**出现(不是逐字打字机,批内不出现半句),节奏跟随本次输出的实时速率;实时 markdown 渲染——段落 / 列表 / 引用 / 代码块 / **表格** / 分割线,代码块默认折叠 5 行、可全屏查看;
- **回复定位与滚动**:发送后把 AI 气泡**对齐到视口左上角**,回复自上而下生长;流式期间内容长高由 `ResizeObserver` 在同一帧跟随到底(无延迟);「滚动到底部」按钮用**收敛式滚动**(长对话里未渲染消息按估算高度会让一次性滚动到不了位),连续多帧校正后一步到底;用户上滑(滚轮 / 触摸)即取消跟随,滚回底部自动恢复。**打开对话即到底**:尝试「对齐顶部」用的是父组件发送时设置的**显式信号**(`alignTarget = {id, seq}`),不再靠「消息数组变长且含 user 消息」推断——历史对话由启动后**后台异步批量注入**,那时同样满足该判据,会把视口顶到对话第 2 条(第一条 AI 回复)上,表现为「有些对话打开没到底」;历史注入一律滚到底。**长对话虚拟滚动**:消息数超过 12 条时只挂载视口上下 900px 内的消息,其余用占位块撑起滚动高度(滚动条长度、滚动到底、跳转定位仍然正确),气泡多时不再卡顿;跟随底部时渲染窗口**锚定尾部**(从末尾往前累加凑够一屏 + 900px),与「底部在哪」的估算误差解耦,打开/切换对话首帧就是最终形态,不再「先渲染一批中间消息再纠正」;未实测消息的高度按正文量估算(`64 + 行数 × 22px`,工具段按一行计,夹在 72–6000),滚动条长度不再因统一常数而失真;
- **思考过程**:思考在气泡里只有两种形态(`RoundBlock` + `ThinkingStep`):模型**正在思考**时,展开的折叠卡片落在**气泡最下方**——它此刻就是最新发生的动作,时间顺序(思考 → 正文 → 工具)随着内容一路往下长,想过什么就显示什么(灰字、限高 200px 内滚动并自动跟随到底,不挤占正文);**思考一结束(开始吐正文)**卡片自动收起,变成本块**正文首行左侧的一枚小灯泡图标**——它浮动在首行左侧、与正文第一行同排,不带摘要文字、不额外占一行(正文第二行起照常顶格,左缘与工具条对齐);点开才在原位展开全文(头部显示字数与完成态),再点收起。灯泡的垂直位置按 `2px + 0.875em` 算(气泡首段自带 12px 上边距 + 行高 1.75 的半行距 − 灯泡半高),字号改了仍然对齐。块内还没有正文时(正文尚未开始)那枚灯泡暂落块尾——那段推理紧挨着工具调用发生,插到工具条上方会把时间顺序倒过来。一块内的多段思考合并成同一枚灯泡(块按正文切分,一段正文对应它之前的那批推理),不让气泡被一列灯泡切碎。折叠态**不把思考正文留在 DOM 里**(历史气泡的思考动辄几万字,长对话几十个气泡全挂上会明显抬高内存与首帧渲染成本),收起时等 240ms 折叠过渡走完再卸载;工具条的展开详情里同样逐条列出本轮的**思考段**(与工具调用一样**默认收起**成一行头部,点开才对该段展开全文——详情区是时间线,全铺开会把工具调用挤散)与工具调用;「只有思考、没有正文与工具」的块也照常显示(不再被当成空气泡过滤掉)。**思考段不参与播放排队**(整段透传,`streamModel.buildPlayView`):若让它占用播放队列,一次长思考(动辄几万字)会把排在它后面的正文全部挡住——表现为工具调用条已经刷了好几条、上方的正文却迟迟不出来。气泡每块 = 正文前一枚思考灯泡 + 正文行 + 一行工具调用条(正在思考时块尾还有展开的思考卡片,块内还没有正文时折叠态的那枚灯泡也落在这里);**工具条一展开,块尾那张思考卡片就让位给详情区**——详情区里思考与工具本就按发生顺序交替排列,再在外面挂一份就成了「工具条 → 思考卡片 → 详情区」,时间顺序全乱,折叠态没别的地方可放才落在这里;思考开关按模型自动映射参数(deepseek/qwen/kimi/glm 系与 o1–gpt-5 系各有对应字段,见 stream.go `thinkingParamRules`;纯推理模型如 reasoner 不注入);
- **用量指标**:每条回复气泡下方显示 `↑输入token · ↓输出token · 缓存命中% · 速度 t/s`(速度 = 输出字符 ÷ 总时长),思考 token 单独计入;流式请求显式带 `stream_options.include_usage` 索取用量块(OpenAI 兼容接口默认不在流里返回 usage),缓存命中数兼容各家字段命名(`prompt_cache_hit_tokens` / `prompt_tokens_details.cached_tokens` / 顶层 `cached_tokens` / `cache_read_input_tokens`,以及本地转发网关附带的 `opencode.tokens.cache_read`),未命中数缺失时按「输入 − 命中」推算,状态栏与气泡的命中率不再恒为 0;个别网关不认 `stream_options`(400)时自动去掉该字段重试一次,对话不受影响;
- **自动标题/摘要**:配置标题模型后,首条消息发出即异步生成会话标题与摘要(`GenerateMeta`);
- **显示顺序控制**:工具调用发生时,前方正文立即渲染完成再显示工具条,避免「工具调用被前方文字推着走」;
- **附件展示(交付文件)**:模型调用 `show_files` 交付的文件以附件卡片插入正文流,支持单文件「另存为」、多文件「另存为整个文件夹」(整文件夹另存与「N 个文件」统计位于卡片标题栏右侧,与文件夹名同一行);多文件分组默认只列**前 3 个**文件,其余折叠在底部「展开其余 N 个文件 / 收起」按钮里(文件不多于 3 个时该按钮不出现);**每个文件都能看到内容**:文本类「👁 查看」(`.md` 走 markdown 渲染,其余原文带行号,2 万行截断,读的是 `ReadTextPreview` 通路、不限工作区),HTML 交付物**「👁 查看源码」与「▶ 预览」两个按钮并存**(源码走同一文本预览,预览由 Go 端把相对 script/css/img/url 资源内联为独立文档,`ReadInlineHtml`,沙箱 iframe 不含 same-origin),二进制的 pptx/xlsx/pdf/图片给「↗ 打开」走系统默认程序(`openPath` 分流,exe 仍二次确认);**工作区外的文件**(用户自己的现有文件)同样可查看/预览,另给「📂 打开所在位置」而不给「另存为」——它本来就在用户磁盘上,资源管理器 `/select` 直接定位;工作区外的 HTML 预览把内联边界收窄为文件所在目录,`../` 越界资源仍被拒绝;
- **气泡路径点击**:输出中的路径可点击,按类型分流——目录→资源管理器、exe→二次确认后执行、文本(≤1MB)→自带预览层、其他→默认程序;裸 URL 用系统浏览器打开(`BrowserOpenURL`);
- 无预置假模型与示例消息,模型列表由用户在设置中自行配置。

## 数据与安全

- 数据目录:`%AppData%\Felix\` — `settings.json`(密钥 DPAPI 加密)、`window.json`(窗口状态)、`uistate\`(UI 状态:对话索引 + 界面偏好)、`workspace\`(对话工作区,仅供 agent/用户使用 + index.json 映射)、`git\`(内置回退 git 元数据与提交快照)、`conversations\`(对话消息快照)、`toolcache\`(工作区外工具结果缓存);
- 工作区所有权:写工具经 `secureWriteTarget` 校验(词法 + symlink/符号链接真实路径双重防逃逸);目标在工作区外时**不再直接拒绝**,而是由引擎强制弹一次确认条(`agent/loop.go` 的 `OutsideWriteTarget`,任何权限模式下都要问;对话开启「自动批准」时前端自动应答),允许后本次调用写入放行(`agent.OutsideWriteKey`),拒绝则回填错误给模型;`ls` 拒绝列出 git 内部目录;MCP 工具名非法字符自动清洗,防上游网关 400;
- 命令执行:隐藏窗口、超时强杀进程树、GBK→UTF-8 输出容错、输出捕获有上限(头 256KB + 尾 32KB,溢出提示省略字节数,stdout/stderr 并发写加锁)、临时批处理写系统 %TEMP% 不进工作区;危险命令静态分类(黑名单 + 敏感组合 + 路径/重定向越界 + 包装器递归),解析不了一律按高危确认;
- 后台任务按对话隔离(跨对话不可操控),应用退出统一清理;输出环形缓冲 200K 字符。

## 验证

```powershell
cd frontend; npm run build   # TypeScript 类型检查 + 前端生产构建
go vet ./...                 # Go 静态检查
go test ./...                # Go 测试(httptest 模拟 API,无需真实 key)
go test -tags promptlab -run TestLabExplore -v   # 提示词行为实验(需 LAB_KEY,打真实模型)
wails doctor                 # 检查 WebView2 / Node / 工具链
wails build                  # 完整构建
```

提示词/Skill 的行为验证需真实模型,`promptlab` 靠 build tag 隔离、不参与常规测试:
`$env:LAB_KEY` / `LAB_BASE` / `LAB_MODEL` / `LAB_N`(采样次数),用法与实测数据见 `docs/promptlab/README.md`。

## 与设计稿的一致性

- 视觉:深/浅双主题 CSS 变量、圆角(4/8/999px)、间距(8px 基准)、字号层级,均按 `UI设计规范.md` 复刻;
- 交互:搜索会话、新建/删除对话、侧栏拖拽调宽(220–400px)、侧栏折叠(Ctrl+B,状态持久化)、Enter 发送 / Shift+Enter 换行、输入自动增高、字符计数、思考模式开关、模型切换、启动自动聚焦输入框、Toast 通知、全局快捷键(Ctrl+B/N/,及自定义设置快捷键 Ctrl+Alt+K);
- 窗口:关闭时记忆位置/尺寸/最大化状态,下次启动恢复;若上次位置落在显示器外部则自动居中回主屏(`window_state.go`);
- 持久化:对话索引与界面偏好(`wrc-*` key,如 `wrc-chat-index-v1`/`wrc-chat-model`)存后端 UI 状态(`%AppData%\Felix\uistate\`,启动时预热进内存镜像),**不依赖 WebView2 的 localStorage**——后者按 exe 文件名隔离,换 exe 名会丢数据;首次升级会自动把旧 localStorage 里的 `wrc-*` 迁移过去。消息正文磁盘化(`%AppData%\Felix\conversations\`,工作区外)保证长会话性能。
