# NyaaChat · 大模型对话应用

基于 Wails v2 的桌面大模型聊天应用(Go 后端 + React 前端),界面昵称保留「喵 ~」。**对话自身即 agent**:内置工具调用循环、MCP 客户端、Skill 加载、工作区记忆与 go-git 版本管理,所有对话开箱即具备自主执行能力。

## 功能亮点

- 🖥️ **桌面原生**:Wails v2(frameless 自定义标题栏 + WebView2),单 exe 发布,无需外置服务器
- 🤖 **对话即 agent**:模型可自主调用工具(MCP + 内置),循环执行直到给出最终答复
- 🧰 **11 个内置工具**:文件读写 / 搜索 / 精确替换 / 命令执行 / 记忆 / 技能加载 / 附件展示 / JS 执行
- 🔌 **MCP 客户端**:stdio / HTTP / SSE 三种传输,外部能力即插即用
- 💾 **工作区记忆**:`AGENTS.md` 常驻指令 + `MEMORY.md` 持久事实,作为 system prompt 稳定前缀注入
- 🕐 **版本管理**:go-git 自动提交(对话快照 + 文件改动),支持历史查看与一键回退
- 🎨 **深浅双主题**:纯 CSS 变量,按 `UI设计规范.md` 复刻 VS Code 深色工作台视觉

## 技术栈

| 层 | 技术 |
|---|---|
| 桌面壳 | Go + WebView2(Wails v2.13,frameless 自定义标题栏) |
| 前端 | React 18 + TypeScript + Vite |
| 样式 | 纯 CSS 变量主题(#007ACC 强调色,深/浅双主题) |
| 对话 | Go 后端调用 OpenAI 兼容大模型(缺省本地模拟回复,开箱即用) |
| Agent | 工具调用循环 + 内置文件工具 + MCP 客户端(mcp-go)+ Skill 加载 + go-git |

## 目录结构

```
.
├── main.go            # Wails 入口:窗口配置(frameless 自定义标题栏)
├── app.go             # App 根对象:Chat/ChatStream 方法、LLM 调用、启动时后台连 MCP
├── agent.go           # Agent 引擎:工具调用循环(默认 ≤50 轮)、权限判定、ask 确认流
├── tools.go           # 内置工具:list_dir / read_file / write_file / grep / replace_in_file / show_files / run_command
├── js_tool.go         # run_js 工具:沙箱执行 JavaScript(长耗时任务计时)
├── command.go         # run_command 工具:命令执行与结果收集
├── command_policy.go  # 命令权限策略(危险命令识别 / 高危确认)
├── memory.go          # 工作区记忆:AGENTS.md 指令 + MEMORY.md 事实 + remember/forget 工具
├── skill.go           # Skill 加载:扫描 */SKILL.md + use_skill 工具 + 目录管理
├── mcp.go             # MCP 客户端:stdio/http/sse 连接、工具暴露(mcp__server__tool)
├── workspace.go       # 工作区:对话专属文件夹、路径安全、index.json 映射
├── git.go             # 版本管理:go-git 自动提交(对话快照+代码)、历史查看、回退
├── settings.go        # 设置持久化(agent/mcp/skills/permissionMode 等)
├── dpapi_windows.go   # 密钥 DPAPI 加密(Windows)
├── stream.go          # SSE 流式对话:chat:stream 事件推送(agent 工具循环全过程)
├── wails.json         # Wails 配置(前端构建接入)
├── go.mod
└── frontend/          # React 前端(Vite)
    ├── src/App.tsx          # 状态与交互逻辑(会话/主题/模型/agent 流式处理/附件)
    ├── src/components/      # TopBar / Sidebar / ChatPane / MessageList / Composer / StatusBar
    │                        # / SettingsModal / ToolAskBar / WorkspaceHistoryModal
    │                        # / CodeBlock / HtmlPreview / TextPreview(附件预览)/ …
    ├── src/utils/           # markdown 渲染 / 行内样式 / 工具名映射 / 工具占位符(toolTokens)
    ├── src/styles/          # theme.css(双主题 CSS 变量)
    └── src/wails.d.ts       # window.runtime / window.go 类型声明
```

## 快速开始

**开发模式(热重载,推荐)**:Wails 自动启动 Vite dev server 并打开 WebView2 窗口,前端改动即时生效。

```powershell
wails dev
```

**构建发布 exe**:

```powershell
wails build        # 产物:build/bin/nyaachat.exe(内嵌前端资源)
```

如需压缩体积,可安装 UPX 后 `wails build -upx`(约 11.5MB → 4MB),或 `wails build -obfuscated`(再减 20–30%,构建变慢且存在绑定兼容风险,不建议默认启用)。

**纯浏览器预览前端**(无桌面窗口,聊天走本地模拟回复,其余功能完整):

```powershell
cd frontend
npm install
npm run dev        # 浏览器打开 http://localhost:5173
```

## 接入真实大模型(可选)

两种方式(设置面板优先):

**① 界面配置(推荐)**:顶栏 ⚙ 设置 → 填写 API 地址与密钥 → 「获取模型列表」从 `{API 地址}/models` 拉取 → 选择/手动输入模型加入列表 → 指定默认模型 → 保存。配置持久化在 `%AppData%\nyaachat\settings.json`。

**② 环境变量**(未打开设置面板时兜底):

```powershell
$env:WRITING_CAT_API_KEY = "sk-xxxx"        # 必填,才走真实模型
$env:WRITING_CAT_BASE_URL  = "https://api.deepseek.com/v1"  # 默认即此
$env:WRITING_CAT_MODEL     = "deepseek-chat"    # 普通/极速档
$env:WRITING_CAT_MODEL_DEEP= "deepseek-reasoner"# 深度思考版
wails dev
```

未配置 API Key 时自动回退到本地关键词模拟回复,保证开箱即用。

## 设置面板(页签导航)

「基本」「模型」「MCP」「技能」「工具」五组,全部**即时生效并自动持久化**(无保存/取消按钮):

- **外观**:主题(深/浅)、气泡字号、字体(仅作用于聊天气泡与历史列表,UI 控件保持系统默认);
- **模型服务**(OpenAI 兼容):API 地址 / 密钥(可切明文)/ 获取模型列表 / 模型管理(添加、删除、设默认)、默认模型下拉、标题模型(自动生成对话标题与摘要,建议选低成本模型);
- **MCP**:管理外部能力服务器(添加/编辑/启用/删除/刷新连接)。三种传输:`stdio`(本地子进程)、`http`(Streamable HTTP)、`sse`(旧版 HTTP+SSE);已连接 server 的工具以 `mcp__<server>__<tool>` 暴露给模型;
- **技能**:管理 skill 目录(添加/浏览/移除),扫描 `<目录>/*/SKILL.md`(frontmatter:`name`/`description`),应用只提供加载机制,技能由用户自行提供;
- **工具**:工具权限模式(`auto` 自动执行 / `ask` 写操作前询问 / `yolo` 全部直接执行)+ 内置工具与 MCP 工具逐个启用/禁用(禁用的不暴露给模型)。

## Agent 能力(工作区 / 工具 / MCP / Skill / 记忆 / 版本)

对话自身即 agent:不需要单独定义 agent,所有对话都具备工具调用能力。

- **工作区**:每个对话在 `%AppData%\nyaachat\workspace\<对话id>\` 拥有专属文件夹(对话对文件夹拥有所有权,写类工具默认只能落在此范围)。点击聊天头部 📁 可手动打开文件夹 → 自动分叉新对话并设为工作区;所属工作区显示在状态栏左侧;
- **工具调用**:模型可调用 11 个内置工具与 MCP 工具,执行结果回填后继续,直到给出最终回复(单轮默认上限 **50** 次,设置可调 1–1000);
- **内联工具条**:工具调用以**内联工具条**形式出现在正文对应位置(点击展开纵向时间线详情)。工具条展示**参数摘要与动态计时**,如 `写入文件(65字)`、`替换内容(↓56,↑580)`、`执行命令(6s)`——执行中计时每秒跳动,可实时观察任务推进状态;连续工具调用合并显示(`list_dir → read_file`);
- **工具详情时间线**:点击工具条弹出层查看:工具名称 / 起始时间 / 调用用时 / 单行输入输出摘要,点击项目展开完整参数与结果;
- **展示附件**:`show_files` 以附件卡片插入工具调用处正文流(其工具条调用本身不显示),支持单文件「另存为」、多文件「另存为整个文件夹」;文本类文件带「预览」(`.md` 走 markdown 渲染,其余原文带行号);
- **命令执行**:`run_command` 要求模型必须提供 `command` / `purpose` / `impact` 三参数,执行前需用户确认(auto/ask 模式),结果插入工具步骤展示;
- **权限**:只读工具默认放行;`ask` 写操作弹出确认框,`auto` 直接执行(写操作限工作区内),`yolo` 全部直接执行;危险命令(如删库/格式化)强制确认;
- **MCP**:应用是 MCP 客户端,设置界面配置 server,启动时后台连接,不内置任何 MCP server;
- **Skill**:扫描用户提供的 skill 目录,索引注入 system prompt,模型用 `use_skill` 按需加载;
- **记忆与缓存**:工作区 `AGENTS.md`(常驻指令)与 `MEMORY.md`(持久事实,`remember`/`forget` 维护)作为 system prompt 的**稳定前缀**注入——前缀字节不变可提高供应商侧 prompt-cache 命中率;
- **版本管理**(go-git):工作区即 git 仓库,agent 对话完成自动提交(对话快照 `conversation.json` + 全部文件改动);点聊天头部 🕐 查看提交历史,可回退到任一版本(同时恢复当时的代码与对话消息);
- **删除对话**:同步删除其**自动工作区**文件夹;用户手动打开的外部文件夹只移除登记,绝不删除用户数据。

## 对话特性

- **流式回复**:Go 端 SSE 流式调用,`chat:stream` 事件逐块推送;前端打字机渐进渲染(动态速率跟随真实输出),实时 markdown 渲染——段落 / 列表 / 引用 / 代码块 / **表格**(表格解析对工具锚点占位符健壮,工具调用前后输出的表格均正常渲染);
- **显示顺序控制**:工具调用发生时,前方正文立即渲染完成再显示工具条,避免"工具调用被前方文字推着走";
- **用量指标**:每条回复气泡下方显示 `↑输入token · ↓输出token · 缓存命中% · 速度 t/s`(速度 = 输出字符 ÷ 总时长);
- **自动标题/摘要**:配置标题模型后,首条消息发出即异步生成会话标题与摘要;
- **思考过程**:可折叠思考块,流式中展开、完成后自动折叠;
- 无预置假模型与示例消息,模型列表由用户在设置中自行配置。

## 验证

```powershell
cd frontend; npm run build   # TypeScript 类型检查 + 前端生产构建
go vet ./...                 # Go 静态检查
go test ./...                # Go 测试(httptest 模拟 API,无需真实 key)
wails doctor                 # 检查 WebView2 / Node / 工具链
wails build                  # 完整构建
```

## 与设计稿的一致性

- 视觉:深/浅双主题 CSS 变量、圆角(4/8/999px)、间距(8px 基准)、字号层级,均按 `UI设计规范.md` 复刻;
- 交互:搜索会话、新建/删除/清空对话、侧栏拖拽调宽(220–400px)、侧栏折叠(Ctrl+B,状态持久化)、Enter 发送 / Shift+Enter 换行、输入自动增高、字符计数、思考模式开关、模型切换、启动自动聚焦输入框、Toast 通知;
- 窗口:关闭时记忆位置/尺寸/最大化状态,下次启动恢复;若上次位置落在显示器外部则自动居中回主屏;
- 持久化:localStorage(key 与原型一致),刷新不丢数据。
