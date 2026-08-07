# NyaaChat · 大模型对话应用

基于 Open Design 项目设计稿对话界面实现的桌面应用,名「NyaaChat」(喵喵聊天工具,界面昵称保留「喵 ~」)。

## 技术栈

| 层 | 技术 |
|---|---|
| 桌面壳 | **Go + WebView2**(Wails v2.13,frameless 自定义标题栏) |
| 前端 | React 18 + TypeScript + Vite |
| 样式 | 纯 CSS 变量主题(复刻 `UI设计规范.md`:VS Code 深色工作台,#007ACC 强调色,深浅双主题) |
| 对话 | Go 后端调用 OpenAI 兼容大模型(缺省本地模拟回复,开箱即用) |
| Agent | 工具调用循环 + 内置文件工具 + MCP 客户端(mcp-go)+ Skill 加载 + go-git 版本管理 |

## 目录结构

```
.
├── main.go            # Wails 入口:窗口配置(frameless 自定义标题栏)
├── app.go             # App 根对象:Chat/ChatStream 方法、LLM 调用、启动时后台连 MCP
├── agent.go           # Agent 引擎:工具调用循环、权限(只读放行/auto/ask/yolo)、ask 确认流
├── tools.go           # 内置工具:list_dir / read_file / write_file / grep / show_files
├── command.go         # run_command 工具:命令执行与结果收集
├── command_policy.go  # 命令权限策略(危险命令识别 / 高危确认)
├── memory.go          # 工作区记忆:AGENTS.md 指令 + MEMORY.md 事实 + remember/forget 工具
├── skill.go           # Skill 加载:扫描 */SKILL.md + use_skill 工具 + 目录管理
├── mcp.go             # MCP 客户端:stdio/http/sse 连接、工具暴露(mcp__server__tool)
├── workspace.go       # 工作区:对话专属文件夹、打开文件夹分叉、路径安全、index.json 映射
├── git.go             # 版本管理:go-git 自动提交(对话快照+代码)、历史查看、回退
├── settings.go        # 设置持久化(含 agents/mcp/skills/permissionMode、密钥 DPAPI 加密)
├── stream.go          # SSE 流式对话:chat:stream 事件推送(agent 工具循环全过程)
├── wails.json         # Wails 配置(前端构建接入)
├── go.mod
└── frontend/          # React 前端(Vite)
    ├── src/App.tsx          # 状态与交互逻辑(会话/主题/模型/agent 流式处理/附件)
    ├── src/components/      # TopBar / Sidebar / ChatPane / MessageList / Composer / StatusBar
    │                        # / SettingsModal / ToolAskBar / WorkspaceHistoryModal
    │                        # / CodeBlock / HtmlPreview / TextPreview(附件预览)/ …
    ├── src/utils/           # markdown 渲染 / 行内样式 / 工具名映射
    └── src/wails.d.ts       # window.runtime / window.go 类型声明
```

## 运行(开发模式,热重载)

```powershell
wails dev
```

Wails 会自动启动前端 Vite dev server 并打开 WebView2 窗口,前端改动即时生效。

## 构建(发布 exe)

```powershell
wails build
```

产物:`build/bin/nyaachat.exe`(Windows x64,内嵌前端资源,无需外置 web 服务器)。
wails 默认构建已去除符号表;如后续需要进一步压缩体积,可安装 UPX 后使用 `wails build -upx`(11.5MB → 约 4MB,注意杀软误报的极小概率),或安装 garble 后使用 `wails build -obfuscated`(再减 20–30%,构建变慢且存在绑定兼容风险,不建议默认启用)。

## 单独预览前端(纯浏览器,不启动桌面窗口)

```powershell
cd frontend
npm install
npm run dev        # 浏览器打开 http://localhost:5173
```

浏览器模式下无 `window.runtime`/`window.go`,聊天走本地模拟回复,其余功能完整。

## 接入真实大模型(可选)

两种方式(设置面板优先):

**① 界面配置(推荐)**:点击顶栏 ⚙ 设置按钮,在设置面板填写 API 地址与密钥 →
点「获取模型列表」从 `{API 地址}/models` 拉取可用模型 → 选择/手动输入模型加入
模型列表 → 指定默认模型 → 保存。配置持久化在 `%AppData%\nyaachat\settings.json`。

**② 环境变量**(不打开设置面板时兜底):

```powershell
$env:WRITING_CAT_API_KEY = "sk-xxxx"        # 必填,才走真实模型
$env:WRITING_CAT_BASE_URL  = "https://api.deepseek.com/v1"  # 默认即此
$env:WRITING_CAT_MODEL     = "deepseek-chat"    # 普通/极速档
$env:WRITING_CAT_MODEL_DEEP= "deepseek-reasoner"# 深度思考版
wails dev
```

未配置 API Key 时,应用自动回退到本地关键词模拟回复,保证开箱即用。

## 设置面板功能

设置面板采用**页签导航**(「基本」「模型」「MCP」「技能」「工具」五组,后续扩展时在 `SET_TABS` 追加即可):

- **外观**:主题(深色/浅色)、全局字号(14–24px,下拉选择)、字体(宋体/黑体/楷体/仿宋/微软雅黑/等线/思源宋体/思源黑体/系统默认;仅作用于聊天气泡与历史对话列表,UI 控件保持系统默认字体);
- **模型服务**(OpenAI 兼容):API 地址、API 密钥(可切换明文)、
  「获取模型列表」拉取 `/models` 候选、候选一键添加、手动输入模型 ID、
  模型列表管理(添加/删除/点击设为默认)、**默认模型下拉**(对话界面未显式选择时使用)、
  **标题模型**(用于自动生成对话标题与摘要,建议选低成本模型,如 deepseek-chat);
- **MCP**:管理外部能力服务器(添加/编辑/启用/删除/刷新连接)。三种传输:
  `stdio`(本地子进程,command/args/env)、`http`(Streamable HTTP,url/headers)、
  `sse`(旧版 HTTP+SSE)。已连接 server 的工具以 `mcp__<server>__<tool>` 命名暴露给模型,
  启用即授权其全部工具(权限只由全局 permissionMode 与工作区所有权约束);
- **技能**:管理 skill 目录(添加/浏览/移除),扫描 `<目录>/*/SKILL.md`(frontmatter:
  `name`/`description`),应用只提供加载机制,技能由用户自行提供;
- **工具**:对话自身即 agent,无需定义 agent。可配置**工具权限模式**(`auto` 自动执行、
  `ask` 写操作前询问、`yolo` 全部直接执行)与**工具开关**(内置工具与已连接 MCP 工具
  逐个启用/禁用,禁用的工具不会暴露给模型);
- **即时生效**:所有设置项变更立即生效并自动持久化(无保存/取消按钮),顶栏主题快捷切换同样即时保存。

## Agent 能力(工作区 / 工具 / MCP / Skill / 记忆 / 版本)

对话自身即 agent:不需要单独的 agent 定义,所有对话都具备工具调用能力。

- **工作区**:每个对话在 `%AppData%\nyaachat\workspace\<对话id>\` 拥有专属文件夹
  (对话对文件夹拥有所有权,agent 写入类工具默认只能落在此范围内)。
  点击聊天头部 📁 可手动打开一个文件夹 → 自动分叉一个新对话并把该文件夹设为工作区;
  对话所属工作区显示在**状态栏左侧**;
- **工具调用**:模型可调用内置工具(`list_dir`/`read_file`/`write_file`/`grep`
  /`remember`/`forget`/`use_skill`/`show_files`/`run_command`)与 MCP 工具,
  执行结果回填后继续,直到给出最终回复(单轮最多 12 次工具循环);
  连续多个工具调用**合并显示**在气泡上的摘要条(如 `工具调用 · list_dir → read_file`),
  **点击弹出层展开**为**纵向时间线**查看:每个项目展示工具名称 / 起始时间 / 调用用时
  及单行输入输出摘要,点击项目展开完整参数与结果;
- **展示附件**:`show_files` 工具把工作区文件以**附件卡片形式插在工具调用处的正文流中**
  (其工具条调用本身不显示),一批文件一张卡片,支持单文件「另存为」、多文件「另存为整个文件夹」;
  文本类文件(代码/配置/md 等)带「预览」按钮弹出查看:`.md` 走 markdown 渲染,其余显示原文并带行号;
- **命令执行**:`run_command` 工具要求模型必须提供 `command`(命令)、`purpose`(用途)、
  `impact`(可能后果)三个必选参数,执行前需用户确认(auto/ask 模式),
  结果插入工具调用步骤中展示;
- **权限**(参考 reasonix permissions):只读工具默认放行;`ask` 模式下写操作弹出确认框,
  `auto` 直接执行(写操作限工作区内),`yolo` 全部直接执行;
- **MCP**(参考 reasonix mcp):应用是 MCP 客户端,设置界面配置 server,启动时后台连接,
  不内置任何 MCP server;
- **Skill**:扫描用户提供的 skill 目录,索引注入 system prompt,模型用 `use_skill` 按需加载;
- **记忆与缓存**(参考 reasonix memory/cache):工作区 `AGENTS.md`(常驻指令)与 `MEMORY.md`
  (持久事实,`remember`/`forget` 维护)作为 system prompt 的**稳定前缀**注入——前缀字节
  不变可提高供应商侧 prompt-cache 命中率;
- **版本管理**(go-git):工作区即 git 仓库,agent 对话完成自动提交(对话快照
  `conversation.json` + 全部文件改动);点聊天头部 🕐 查看提交历史,可回退到任一版本
  (同时恢复当时的代码与对话消息);
- **删除对话**:同步删除其**自动工作区**文件夹(`workspace\<id>`);
  用户手动打开的外部文件夹只移除登记,绝不删除用户数据。

## 对话特性

- **流式回复**:Go 端 SSE 流式调用,`chat:stream` 事件逐块推送,前端实时 markdown 渲染(段落/列表/引用/代码块)+ 闪烁光标动画;
- **用量指标**:每条模型回复气泡右下方显示
  `↑输入token · ↓输出token · 缓存命中% · 速度 t/s`(速度 = 输出 token ÷ (结束时间 − 首次响应时间));
- **自动标题/摘要**:配置标题模型后,首条消息发出即异步生成会话标题与摘要;
- 已移除内置假模型与预置示例消息,模型列表由用户在设置中自行配置,无预置对话数据。

## 验证

```powershell
cd frontend; npm run build   # TypeScript 类型检查 + 前端生产构建
go vet ./...                 # Go 静态检查
wails doctor                 # 检查 WebView2 / Node / 工具链
wails build                  # 完整构建
```

## 与设计稿的一致性

- 视觉:深/浅双主题 CSS 变量、圆角(4/8/999px)、间距(8px 基准)、字号层级,均按 `UI设计规范.md` 逐条复刻;
- 交互:搜索会话、新建/删除/清空对话、侧栏拖拽调宽(220–400px)、侧栏折叠(Ctrl+B,状态持久化)、Enter 发送 / Shift+Enter 换行、输入自动增高、字符计数、思考模式开关、模型切换、启动自动聚焦输入框、Toast 通知;
- 窗口:关闭时记忆位置/尺寸/最大化状态,下次启动恢复;若上次位置落在显示器外部(被拖出屏幕/分辨率变化/显示器移除)则自动居中回主屏,避免窗口无法操作;
- 消息:用户蓝色气泡、AI 弱底气泡、可折叠思考块、打字等待三点动画、空状态快捷提问;
- 持久化:localStorage(key 与原型一致),刷新不丢数据。
