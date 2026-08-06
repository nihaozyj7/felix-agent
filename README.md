# NyaaChat · 大模型对话应用

基于 Open Design 项目设计稿对话界面实现的桌面应用,名「NyaaChat」(喵喵聊天工具,界面昵称保留「喵 ~」)。

## 技术栈

| 层 | 技术 |
|---|---|
| 桌面壳 | **Go + WebView2**(Wails v2.13,frameless 自定义标题栏) |
| 前端 | React 18 + TypeScript + Vite |
| 样式 | 纯 CSS 变量主题(复刻 `UI设计规范.md`:VS Code 深色工作台,#007ACC 强调色,深浅双主题) |
| 对话 | Go 后端调用 OpenAI 兼容大模型(缺省本地模拟回复,开箱即用) |

## 目录结构

```
.
├── main.go            # Wails 入口:窗口配置(frameless 自定义标题栏)
├── app.go             # Go 后端:Chat 方法(大模型调用 / 本地模拟 fallback)
├── wails.json         # Wails 配置(前端构建接入)
├── go.mod
└── frontend/          # React 前端(Vite)
    ├── src/App.tsx          # 状态与交互逻辑(会话/主题/模型/思考模式/拖拽)
    ├── src/components/      # TopBar / Sidebar / ChatPane / MessageList / Composer / StatusBar / Toast
    ├── src/data/seed.ts     # 预置会话 + 关键词回复池
    ├── src/utils/markdown.ts# 真实模型回复的 Markdown 轻量渲染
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

设置面板采用**页签导航**(当前为「基本」「模型」两组,后续扩展时在 `SET_TABS` 追加即可):

- **外观**:主题(深色/浅色)、全局字号(14–24px,下拉选择)、字体(宋体/黑体/楷体/仿宋/微软雅黑/等线/思源宋体/思源黑体/系统默认;仅作用于聊天气泡与历史对话列表,UI 控件保持系统默认字体);
- **模型服务**(OpenAI 兼容):API 地址、API 密钥(可切换明文)、
  「获取模型列表」拉取 `/models` 候选、候选一键添加、手动输入模型 ID、
  模型列表管理(添加/删除/点击设为默认)、**默认模型下拉**(对话界面未显式选择时使用)、
  **标题模型**(用于自动生成对话标题与摘要,建议选低成本模型,如 deepseek-chat);
- **即时生效**:所有设置项变更立即生效并自动持久化(无保存/取消按钮),顶栏主题快捷切换同样即时保存。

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
