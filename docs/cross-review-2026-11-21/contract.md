# 前后端契约 审查发现

审查范围:wails.d.ts/types.ts/App.vue/useConversations.ts/uiStore.ts 与 app.go/stream.go/agent/types.go/agent/stream.go/agent/loop.go/settings.go/uistate.go/perf_setup.go/prompts_api.go/host_adapter.go/tools.go/background.go,并按需追溯 git.go、formanswers.go、tools_extra.go、parallel.go、streamModel.ts、useStreamPlayer.ts、useChatStore.ts、useSettings.ts、main.go 与 `frontend/wailsjs/go/main/App.d.ts`。

已核对、未发现问题的项(不计入发现):
- 事件名全量比对:Go 侧只有 `chat:stream`(stream.go:32)与 `app:close-confirm`(closeguard.go:59)两个 topic;前端分别有 `EventsOn('chat:stream')`(App.vue:938)与 `EventsOn('app:close-confirm')`(App.vue:343),一一对应。
- `StreamEvent.Kind` 的 21 个取值与 `WailsStreamEvent.kind` 联合类型逐项覆盖,无缺失。
- 工具/表单回传:`tool_ask`(agent.go:75)、`tool_form`(agent.go:122)、`conclusioncelled` 载荷(FormPanel.vue:232-243 的 `{cancelled,answers}`)与 Go `renderFormAnswers`(formanswers.go:89)结构一致;拒绝态字符串 `"用户拒绝"`(loop.go:898)与前端 `ev.error === '用户拒绝'`(streamModel.ts:205)逐字一致。
- 快照/结果结构体字段(ConvSnapshot、CommitResult、MCPStatus、SuggestInput、WorkspaceOpenResult、UIStateSnapshot 等)json tag 与 TS 一致。

## F1 设置 `startMode` 只存在于前端类型,Go 端无此字段:保存被丢弃,「启动时恢复上次会话」永久失效

- 位置: frontend/src/types.ts:490; frontend/src/composables/useSettings.ts:84; settings.go:458、settings.go:500
- 类别: contract
- 严重度: P1;置信度: high
- 证据:
  - 前端 Settings 声明了该偏好:`frontend/src/types.ts:490` → `  startMode: 'new' | 'last';`,默认值与归一化在 `useSettings.ts:32`、`useSettings.ts:84` → `  if (base.startMode !== 'last') base.startMode = 'new';`
  - Go 的 `Settings`(settings.go:38-103)字段集里没有 StartMode:结构体最后两个字段是 `settings.go:97` 的 `SearchBaseURL` 与 `settings.go:102` 的 `	AutoApproveDefault bool \`json:"autoApproveDefault"\``,第 103 行即 `}`。
  - 保存是整份覆盖:`settings.go:500` → `	data, err := json.MarshalIndent(cfg, "", "  ")`;`suming` 前对前端入参 `cfg Settings` 做 JSON 反序列化,Wails 会把未知键 `startMode` 直接丢掉,写回 settings.json 时不再包含它。
  - 消费点在 `App.vue:459` → `      settings.value.startMode === 'last' &&`,但该值每次启动只能来自归一化默认值。
- 触发条件: 设置面板选「启动时恢复上次会话」(SettingsModal.vue:1047-1048 的 `:value="draft.startMode"` / `set('startMode', ...)`),任意改动触发 `props.onSave` → `persistSettings`(useSettings.ts:167-180) → `SaveConfig`;随后重启应用。
- 影响: 该选项 100% 不生效——下次启动 `GetConfig` 返回的 JSON 里无 startMode,前端回落 'new'(useSettings.ts:84),App.vue 的恢复分支永不进入,用户每次启动都被丢到一个新对话。同一根因还会重置 Go 侧所有「TS Settings 未声明」的字段:每次保存都会把 `codeCollapsed`(settings.go:60,默认 true)写回 false、把 `searchBaseURL`(settings.go:97)写回空串。属死字段的部分暂无 UI 影响,startMode 则是稳定可复现的用户功能失效。
- 建议: 二选一——(a) Go `Settings` 增加 `StartMode string \`json:"startMode"\`` 并在 normalize 里收敛到 new/last;(b) 明确 startMode 是纯前端偏好,改存 uistate(`wrc-start-mode`)而不是塞进 Settings 再交给 SaveConfig。同时给两端字段集加一条对账测试(把 Settings 的 tag 列表与 TS interface 比对),避免下次再加字段时重演。
- 验证方法: 读 settings.go:38-103 确认无 startMode;`grep -rn "startMode" --include=*.go .` 无 Go 命中;实际操作为设置里切「恢复上次会话」→ 关闭重开 → 观察仍进新对话;或看 `%AppData%\Felix\settings.json` 内容里始终没有 `"startMode"`。

## F2 UI 状态存储把「错误字符串」当成功:写盘失败永久静默丢偏好,读取失败还会关掉 localStorage 回退

- 位置: uistate.go:181-184; frontend/src/utils/uiStore.ts:76-78、uiStore.ts:121-126
- 类别: contract
- 严重度: P2;置信度: high
- 证据:
  - Go 侧用**返回值**报告失败(不是 reject):`uistate.go:181-184` →
    ```
    	if err := uiStateWrite(uiStateFilePath(dir, key), data); err != nil {
    		return err.Error()
    	}
    	return ""
    ```
  - 前端只处理 Promise 拒绝,不检查 resolve 出来的错误串:`uiStore.ts:76-78` →
    ```
        void Promise.resolve(a.UIStateSave(key, value))
          .then(() => undefined)
          .catch(() => dirty.add(key)); // 失败下次 flush 重试
    ```
    `dirty.delete(key)` 在发请求前已执行(uiStore.ts:75),所以「返回错误字符串」这一支既不重试也不回写——注释宣称的重试只覆盖异常。
  - 读取侧同样忽略 `error` 字段:`uiStore.ts:121-126` → `    const snap = await a.UIStateLoad();` … `    backend = true;`,只要没有抛异常就把后端视为可用;而 `UIStateSnapshot.Error`(uistate.go:50)表示「读取目录失败」时 `values` 是空 map。
- 触发条件: `%AppData%\Felix\uistate\` 下的单键文件被杀软/索引器/别的进程占用导致 `os.Rename` 或 `os.CreateTemp` 失败(uistate.go:109-131),或目录不可写、磁盘满;以及读取阶段 `uiStateDir()`/`os.ReadDir` 失败。
- 影响: 界面偏好(侧栏宽度、主题镜像、历史栏模式)以及**对话索引 `wrc-chat-index-v1`**(useChatStore.ts:16、140-146)会静默写失败且不再重试;重启后侧栏对话列表为空、偏好回默认(消息正文仍在 conversations\ 目录,但索引丢了前端不列出)。读取失败时 `backend=true` 反而使 `getItem` 彻底不再回退 localStorage(uiStore.ts:140-148),首次启动即表现为「什么偏好都没了」且无任何提示。
- 建议: 前端 `flush()` 里 `const err = await a.UIStateSave(key, value); if (err) dirty.add(key)`(并对失败做指数退避,避免死循环刷盘);`initUIStore` 改为 `if (snap?.error) { backend = false; return; }`;`removeItem` 同样检查返回值。更彻底的做法是把 Go 侧签名改为返回 `error`,让 Wails 以 reject 表达失败,契约只有一种失败通道。
- 验证方法: 把 `%AppData%\Felix\uistate` 设只读或占用某个 `*_<crc>.json` 文件后改侧栏宽度,重启观察宽度回默认;或在 uiStore.flush 打断点看返回值被丢弃。对照 uistate.go:167、189 两个返回 string 的函数签名。

## F3 工具事件把未限幅的完整参数/结果整包过 IPC,而前端只用前 3000 字符并整段持久化

- 位置: agent/loop.go:910-911、loop.go:951-952; tools.go:248; frontend/src/streamModel.ts:214-217、streamModel.ts:418
- 类别: contract
- 严重度: P2;置信度: medium
- 证据:
  - `tool_begin` 直接带全量调用参数:`agent/loop.go:910-911` →
    ```
    			e.host.Emit(StreamEvent{Kind: "tool_begin", ConvId: req.ConvId, RequestId: req.RequestId,
    				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Args: tc.Function.Arguments, Round: round})
    ```
  - `tool_result` 直接带完整结果文本:`agent/loop.go:951-952` →
    ```
    			ev := StreamEvent{Kind: "tool_result", ConvId: req.ConvId, RequestId: req.RequestId,
    				CallId: callId, Tool: toolName, ToolLabel: e.host.ToolLabel(toolName), Result: result, Round: round}
    ```
    (引擎给模型的那份已经过 `FeedResult` 的价值分级/落盘/预览,见 context.go:170-207,但事件这一路没有任何上限。)
  - 结果规模: read 全量读取上限 `tools.go:248` → `			const limit = 200 << 10`(200KB,264 行把整段塞进返回值);write/edit 的 `Args` 含整段文件正文;一轮里 read/grep/glob/ls 会被 parallel.go:44-80 全部并发预取,事件侧无条数/字节上限。
  - 前端只用极小一段:`streamModel.ts:418` → `const RESULT_KEEP_CHARS = 3000;`,截断逻辑在 `streamModel.ts:214-217`;但 Seg.args 不截断(streamModel.ts:180、192),而 segments 会随 messages 写进对话快照(useChatStore.ts:164 调 `SaveConversation`;git.go:370-375 每次整份 `json.MarshalIndent` 后 `os.WriteFile`)。
- 触发条件: 模型 read 一个接近 200KB 的文本文件,或 write/edit 一个百 KB 级文件,或 run_command 输出很大;并发 read 多个文件时叠加。
- 影响(静态推断,未实测): 单条事件约 200KB 量级要过 Wails JSON 序列化 + WebView2 IPC + JS 反序列化,一轮 4 个并行 read 约 0.8MB 事件载荷,而界面上只显示前 3000 字符(完整内容其实已有 `[结果已保存] 路径` 的 toolcache 通道,streamModel.ts:210、225 就是按它取回)。同时 write 的整段正文作为 Seg.args 进入对话数据,每次 400ms debounce 的 `SaveConversation` 都要整份重写该快照,写盘体积与耗时随文件正文线性放大。
- 建议: 在 `loop.go` 发事件前对 `Args`/`Result` 统一截断(例如各 8~16KB,超限改为 `[已截断,完整内容见 toolcache 路径]` 前缀,与 context.go:206 的既有格式复用);前端 Seg.args 同样按上限截断后再入 segments(展示侧本来也只看摘要),避免持久化膨胀。
- 验证方法: 造 200KB 文本让模型 read,在 `emitStream` 里打印 `len(ev.Result)`;或 WebView DevTools Performance 看单条事件处理耗时;检查 `%AppData%\Felix\conversations\<convId>.json` 中 segments[].args 长度与文件总体积。

## F4 对话快照非原子写 + 解析失败静默当空快照:半截文件会导致单对话历史永久丢失

- 位置: git.go:375、git.go:387-390; file_write.go:21; frontend/src/composables/useChatStore.ts:90、useChatStore.ts:164
- 类别: contract
- 严重度: P2;置信度: medium
- 证据:
  - 快照写是直接截断重写,不是原子写:`git.go:375` → `	if err := os.WriteFile(snapPath, data, 0o644); err != nil {`;CommitWorkspace 同样 `git.go:429` 直接 `os.WriteFile`。仓库里已有原子写实现 `file_write.go:21` → `func atomicWriteFile(path string, data []byte, perm os.FileMode) error {`(uistate.go:95 的注释也说明「工具写工作区文件另走 atomicWriteFile」),但对话快照没用它。
  - 读侧把「文件损坏」和「没有快照」当同一种情况:`git.go:387-390` →
    ```
    	var snap ConvSnapshot
    	if data, err := os.ReadFile(snapPath); err == nil {
    		_ = json.Unmarshal(data, &snap)
    	}
    ```
    `json.Unmarshal` 的错误被丢弃,返回零值 `snap`,前端 `useChatStore.ts:90` 拿到空 messages 后按「该对话没有消息」处理。
  - 同一文件有两个写者,只有一个持锁:`CommitWorkspace` 取 `lockConvWrite`(git.go:410 → `	unlock := lockConvWrite(convId)`),而 `SaveConversation`(git.go:362-379)不取锁,但两者写同一个 `convSnapshotPath`(git.go:370 与 417)。
- 触发条件: (a) 应用在写快照的瞬间被强杀/断电/蓝屏——`os.WriteFile` 先截断再写,进程死在中间即留下半截 JSON;(b) 运行中 400ms debounce 的 `SaveConversation`(useChatStore.ts:129、164)与对话结束时 `CommitWorkspace` 几乎同时写同一文件(后者 120ms 延迟触发),无锁的一方可能与前一次写交错。
- 影响: 下次启动该对话显示为空;用户一旦在其中继续发消息,`persist` 会把「只含新消息」的快照整份覆盖旧文件(useChatStore.ts:159-169 只跳过 pending 与全新空对话),旧历史没有任何备份可恢复(settings.json 有 `.bak`,conversation.json 没有)。属低频但不可逆的数据丢失。
- 建议: 快照写入改用现成的 `atomicWriteFile`(temp + rename),`CommitWorkspace` 与 `SaveConversation` 都走 `lockConvWrite`;`LoadConversation` 在解析失败时把错误暴露给前端(ConvSnapshot 增加 `error` 字段),前端对「解析失败」不清空内存已有消息、提示用户并从 `.bak` 或 toolcache 侧尝试恢复,且不要用空快照覆盖。
- 验证方法: 读 git.go:362-392 与 file_write.go:21 对比;人为把某个 conversation.json 截断一半后启动应用,观察对话变成空、随后发一条消息再重启看旧历史是否被覆盖。

## F5 手写 `src/wails.d.ts` 与 Wails 实际生成的绑定两套并存:内部 Host 方法(含工具执行入口)被绑定并裸露,声明漂移不会被类型检查发现

- 位置: frontend/wailsjs/go/main/App.d.ts:43、App.d.ts:45; host_adapter.go:15、host_adapter.go:79; frontend/src/wails.d.ts(手写声明)
- 类别: contract
- 严重度: P2;置信度: medium
- 证据:
  - Wails 自动生成的绑定文件包含 App 上**所有**导出方法(共 80+ 个),其中包含引擎内部适配层:`frontend/wailsjs/go/main/App.d.ts:45` → `export function ExecuteTool(arg1:context.Context,arg2:string,arg3:jsontext.Value):Promise<string>;`,第 43 行 → `export function Emit(arg1:agent.StreamEvent):Promise<void>;`,另有 AskTool/AskForm/Compact/FeedResult/RegisterBgTask 等。
  - 这些方法的来源是 `host_adapter.go:15` → `var _ agent.Host = (*App)(nil)`,即 Host 接口直接实现在被 `Bind` 的 App 上:`host_adapter.go:79` → `func (a *App) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error) {`;main.go 里 `Bind: []interface{}{ app, }`。
  - 而前端用的是另一份**手写**的 `frontend/src/wails.d.ts`(第 1-5 行自称「Wails v2 runtime 类型声明」,手动列 App 方法约 60 个),其中没有 ExecuteTool/Emit/AskForm/Compact 等,`grep ExecuteTool frontend/src/wails.d.ts` 无命中;`vue-tsc` 只校验手写声明。
- 触发条件: 任何在 WebView 里执行的脚本(DevTools、将来引入的第三方前端代码、或任何 XSS)都可以直接调 `window.go.main.App.ExecuteTool(...)` / `RegisterBgTask(...)` / `Emit(...)`,这些方法没有出现在手写类型里但运行时存在(生成的 App.js 已把它们注册到 `window.go.main.App`);另外 Go 侧修改这些方法签名时不会触发 `npm run build` 的类型错误。
- 影响: 权限确认/工作区约束都实现在引擎循环里(agent/loop.go:873-907 的 `DecidePermissionArgs`/`AskTool`),而 `ExecuteTool` 是工具执行入口本身,前端直接调用即可跳过确认条(是否真能完成还取决于工具对 ctx 里 workspace/callId 的依赖,但攻击面确实扩大);同时两份声明并存,契约变更静默漂移。当前代码没有任何地方调用隐藏方法,所以这是「暴露面 + 维护性」问题,不是已发生的故障。
- 建议: 把 Host 适配层从被 `Bind` 的 App 上拆出去——例如 `type appHost struct{ app *App }` 实现 `agent.Host`,`NewApp` 里 `a.engine = agent.NewEngine(&appHost{a})`,`Bind` 仍然只传 `App`;App 上只保留真正的 UI 入口。前端则改用/校验生成的 `frontend/wailsjs/go/main/App.d.ts`(或在 CI 里 diff 手写声明与生成声明),避免再出现两套真相。
- 验证方法: 打开 `frontend/wailsjs/go/main/App.d.ts` 与 `frontend/src/wails.d.ts` 对比方法集;`grep -n "ExecuteTool\|Emit\|RegisterBgTask" frontend/wailsjs/go/main/App.d.ts frontend/wailsjs/go/main/App.js` 可见绑定存在;在应用 DevTools 里执行 `typeof window.go.main.App.ExecuteTool` 返回 'function'。

## F6 `WailsAttachment` 声明缺少 Go 侧实际发送的 `external` 字段,字段级契约已漂移

- 位置: frontend/src/wails.d.ts:130-136; agent/types.go:155-157; frontend/src/types.ts:237
- 类别: contract
- 严重度: P3;置信度: high
- 证据:
  - Go 的附件结构带区分工作区内外的 `external`:`agent/types.go:155-157` →
    ```
    	// External 文件在本轮对话工作区之外(如用户自己的现有文件):
    	// 前端据此把「另存为」换成「打开所在位置」——它本来就在用户磁盘上。
    	External bool `json:"external,omitempty"`
    ```
  - 而 Wails 载荷的 TS 声明只有五个字段:`frontend/src/wails.d.ts:130-136` →
    ```
    export interface WailsAttachment {
      path: string;
      name: string;
      size: number;
      group?: string;
      intro?: string;
    }
    ```
  - 渲染层用的 `Attachment`(frontend/src/types.ts:228-237)是带 `  external?: boolean;`(types.ts:237)的;`tool_result` 的附件目前是整体透传(`streamModel.ts:227` 附近的 `attachments: ev.attachments`),所以**运行时不丢**,但这层类型不允许读取该字段。
- 触发条件: 模型调用 show_files 交付工作区外的文件(Go 会置 external=true),前端若按 `WailsAttachment` 类型逐字段重建附件对象(如过滤/映射/序列化白名单),external 会被静默丢掉,「打开所在位置」会退化成「另存为」,对一个本来就在磁盘上的文件给出错误的保存语义。
- 影响: 当前代码路径下无功能故障(纯类型漂移),但它是「Go 发、TS 声明不认」的实证,任何按字段重建的改动都会踩;也说明 wails.d.ts 的手写声明没有随 Agent 侧结构体更新。
- 建议: 在 `WailsAttachment` 上补 `external?: boolean;`(或直接把 `types.ts` 的 `Attachment` 作为 `tool_result.attachments` 的载荷类型,只保留一处定义);修完后 `npm run build` 让 vue-tsc 覆盖到。
- 验证方法: 对照 agent/types.go:149-158 与 frontend/src/wails.d.ts:130-136;`grep -n "external" agent/types.go frontend/src/types.ts frontend/src/wails.d.ts` 可见 Go 与 types.ts 有、wails.d.ts 无。
