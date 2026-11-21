# 前后端契约分域 · 独立复核报告

- 复核对象: `docs/cross-review-2026-11-21/contract.md` 中的 6 条发现(G1–G6)
- 复核人: agent-18(独立验证者)
- 方式: 只读核对;一律先按证据代码打开双端(Go / 前端)引用位置前后 ≥40 行,再 grep 真实调用点与消费方;未修改任何文件
- 时间: 2026-11-21
- 仓库: `C:\Users\Easecat\Desktop\项目合集\bee-llm-chat`,HEAD `e524ff4`

## 结论总表

| id | 原判定 | 复核判定 | 原严重度 | 复核严重度 | 核对后位置 | 摘要 |
|----|--------|----------|----------|------------|-----------|------|
| G1 | startMode 仅前端有、SaveConfig 丢弃 | **confirmed**(副结论需纠正) | P1 | **P2** | `frontend/src/types.ts:490`;`frontend/src/composables/useSettings.ts:84,167-180`;`settings.go:38-103,458-510`(`:500`);`App.vue:454-467`;`SettingsModal.vue:1039-1055` | Go 端 `Settings` 无 startMode,整份覆盖写回后该键永久丢失,「恢复上次会话」选项 100% 不生效;但「同一根因重置 codeCollapsed/searchBaseURL」不成立(运行时多余键会被原样回传) |
| G2 | UIStateSave 用返回字符串报错,前端不检查 | **confirmed** | P2 | **P2** | `uistate.go:181-184`;`frontend/src/utils/uiStore.ts:76-78,120-130,178-179` | 写失败只以 resolve 返回错误字符串,前端 `.then(() => undefined)` 不检查;读失败(snap.error)仍置 `backend = true` 关闭 localStorage 回退。方向与代码事实准确;「永不重试」略绝对(同一键下次 setItem 会重新入队) |
| G3 | 工具事件全量过 IPC、前端只显示 3000 字却整段持久化 | **partial** | P2 | **P3** | `agent/loop.go:910-911,951-961`;`tools.go:248`;`frontend/src/streamModel.ts:169-198,209-217,418` | 全量 Args/Result 过 IPC 属实且两端均无截断;但 Result 在入库前已被截到 3000 字,「整段持久化」只对 **Args** 成立。IPC 成本无实测,且大结果已有 toolcache 通道 |
| G4 | 快照非原子写 + 解析失败静默当空 + 无写锁 | **confirmed**(同批重复:backend-io B5/B6) | P2 | **P2** | `git.go:362-392`(`:375`、`:387-390`);`git.go:410,429`;`file_write.go:21-59`;`frontend/src/composables/useChatStore.ts:87-107,158-170` | 代码事实全部准确;`SaveConversation` 无原子写、无 `lockConvWrite`,读侧吞解析错误。与 backend-io.md 的 B5(非原子+静默解析)、B6(无锁并发写)为同一问题的跨域重复 |
| G5 | 手写 wails.d.ts 与生成绑定两套声明并存,Host 方法裸露 | **confirmed** | P2 | **P3** | `frontend/wailsjs/go/main/App.d.ts:43,45`;`frontend/wailsjs/go/main/App.js`(Emit/ExecuteTool/RegisterBgTask);`host_adapter.go:15,79`;`main.go:56-58`;`frontend/src/wails.d.ts:286-419`;`frontend/tsconfig.json:include:["src"]` | 运行时确实注册了全部 App 导出方法,手写声明只覆盖约 60 个 UI 入口且 `vue-tsc` 不校验生成文件。属暴露面/维护性问题:前端是受信代码、无外部脚本注入路径、当前 src 无任何隐藏方法调用 → 降为 P3 |
| G6 | WailsAttachment 缺 external 字段 | **confirmed** | P3 | **P3** | `frontend/src/wails.d.ts:130-136`;`agent/types.go:148-158`(`:157`);`frontend/src/types.ts:237`;`frontend/src/components/Attachments.vue:35,199` | Go 发 `external`,types.ts 有、wails.d.ts 无;当前 tool_result 附件整体透传(未逐字段重建),运行时不丢,属契约漂移的隐患点 |

未发现 6 条与历史**已修复**项重复;G4 与同批 `backend-io.verify.md` 已确认的 B5/B6 是同一缺陷的跨域重复(见 G4 段)。

---

## G1 逐条核对(confirmed / P2)

**代码事实(全部命中):**

- Go `Settings`(`settings.go:38-103`)字段集无 startMode:结构体最后两个字段是 `SearchBaseURL`(`:97`)与 `AutoApproveDefault`(`:102`),`:103` 即 `}`。全仓 `grep -rn "startMode|StartMode|start_mode" --include=*.go` **零命中**。
- 写入侧:`SaveConfig(cfg Settings)`(`settings.go:458`)是把前端对象反序列化成 Go 结构体(未知键被 Wails/encoding/json 丢弃),`:500` `json.MarshalIndent(cfg, "", "  ")` 后 `:509` 整文件写回 → settings.json 永远不含 `startMode`。
- 读取侧:`GetConfig`(`settings.go:423`)返回同一 `Settings` 结构 → 前端拿不到该键。
- 前端唯一能提供该值的路径是 `normalizeSettings` 的默认值:`useSettings.ts:32` `startMode: 'new'`,`:84` `if (base.startMode !== 'last') base.startMode = 'new';`。
- 消费点:`App.vue:454-467` 的 watch 以 `settings.value.startMode === 'last'` 为恢复条件;首帧 `activeId` 恒为 null(`useChatStore.ts:71-74`),故该分支永不进入。
- UI 入口确实存在:`SettingsModal.vue:1039-1055` 的「启动时 / 打开新对话或恢复上次的对话」下拉,`set('startMode', ...)` → `{...draft.value, startMode}` → `onSave`(persistSettings)→ `SaveConfig`。
- 旁证:主题有 `writeThemeMirror` 这类镜像兜底(`useSettings.ts:171`),startMode **没有**任何 uistate/localStorage 镜像(全仓仅上列命中)。

**需要纠正的副结论:** 「同一根因会把 Go 侧所有 TS 未声明的字段(codeCollapsed、searchBaseURL)在每次保存时重置」不成立:
`normalizeSettings` 是 `{ ...DEFAULT_SETTINGS, ...(cfg || {}) }`(`useSettings.ts:62`)——对象展开不剔除运行时多余键;`GetConfig` 的 JSON 里带 `codeCollapsed`/`searchBaseURL`,`SettingsModal` 的每个 `next` 都是 `{ ...draft.value, ... }`(`:310,323,635,648,674,715,726,770,779,798,812,821`),因此正常「GetConfig → 改设置 → SaveConfig」路径会把这两个键原样回传。只有 GetConfig 尚未返回(settingsLoaded 前)就保存,才会写入 false/空。且 `codeCollapsed` 全仓无消费者(仅 `settings.go:60,140` 的声明与默认值,死字段),`SearchBaseURL` 仅 `app.go:75` 读取,label 本身也说「属死字段的部分暂无 UI 影响」。故**不影响主结论,但影响范围比原文小**。

**严重度:** 单选项静默失效、无数据丢失/无安全影响 → P1 偏高,复核为 **P2**。

## G2 逐条核对(confirmed / P2)

- Go:`UIStateSave` 签名 `(key, value string) string`,`uistate.go:181-183` `if err := uiStateWrite(...); err != nil { return err.Error() }`,成功 `:184` `return ""`。=> 失败走 **resolve 一个错误字符串**,不是 reject。
- 生成绑定确认:`frontend/wailsjs/go/main/App.d.ts:173` `export function UIStateSave(arg1:string,arg2:string):Promise<string>;`。
- 前端 `uiStore.ts:76-78`:
  `void Promise.resolve(a.UIStateSave(key, value)).then(() => undefined).catch(() => dirty.add(key));`
  —— `.then(() => undefined)` 丢弃返回值,`.catch` 只接 RPC 层 reject(Go 返回 error 时),故**写失败被静默吞掉**且本次写不再重试(键已从 `dirty` 删除,`:75`)。`removeItem` 同样只 `.catch`(`:179`)。
- 读侧 `initUIStore`(`:120-130`):`const snap = await a.UIStateLoad()`,只取 `snap?.values`,随后 `:126` `backend = true;`,**未检查 `snap.error`**。而 Go `UIStateLoad` 在 `uiStateDir()`/`os.ReadDir` 失败时返回 `{Values: {}, Error: err.Error()}`(`uistate.go:138-147`)。=> 读失败也标记后端可用,`getItem`(`:143` `if (backend) return null;`)不再回退 localStorage。
- 现实性:`uiStateWrite` 是 tmp+rename 原子写,失败面是目录不可建/文件被独占/磁盘满(`uistate.go:107-133` 注释本身写明「Windows 上目标被其他进程独占时会失败」)。
- **纠正:** 「永不重试」略绝对——同一 key 之后只要再 `setItem`,就会重新 `dirty.add` 并再次 flush;真正长期丢失的是「之后用户不再改动该键」的偏好(例如侧栏宽度)以及对话索引在静默期后的旧值。影响方向与代码事实成立。
- 严重度:P2 维持(静默持久化失败,失败时表现为偏好/索引回退且无提示;触发依赖磁盘/占用异常,非日常路径)。

## G3 逐条核对(partial / P3)

- 全量过 IPC 属实:`agent/loop.go:910-911` 的 `tool_begin` 带 `Args: tc.Function.Arguments`(未经截断);`:951-952` 的 `tool_result` 带 `Result: result`(工具原始返回);`Emit` → `emitStream` → `runtime.EventsEmit`(`stream.go:21-32`)也无截断。
- 体量上限:`tools.go:248` `const limit = 200 << 10`;read 一个 200KB 文件时事件里的 Result 可达约 200KB。这一侧描述准确。
- 前端:**Result 在入库前已截断**——`streamModel.ts:209-217` 取 `rawResult`,超过 `RESULT_KEEP_CHARS = 3000`(`:418`)时 `slice(0, 3000)` 后才写进 Seg;`resultChars` 只记长度。=> 原文「只展示前 3000 字符却整段持久化」对 **Result 不成立**(持久化的就是 3000 字 + resultPath)。
- **Args 的持久化成立**:`tool_begin` 的 `args` 全量进 Seg(`streamModel.ts:180,192`),Seg 随 `ChatMessage.segments`(`types.ts:152`)被 `SaveConversation` 整份重写(`useChatStore.ts:158-170` → `git.go:375`),write/edit 的整文件正文因此进快照。但这是「对话快照体积」问题,与 backend-perf F4(模型消息里 write/edit 参数不瘦身)相邻而非同一处。
- 原文自己标明「静态推断,未实测」:200KB JSON 经过序列化+WebView2 IPC+反序列化的实际耗时没有任何日志/测量;且大结果本来就有 toolcache(`[结果已保存]`)通道,前端展示侧已经收敛。属可优化的 IPC 冗余,未见可感知的用户影响。
- **判定 partial,严重度 P3**。修正:影响描述应改为「Result 只影响 IPC 瞬时开销;真正进入持久化的是未限幅的 **Args**」。

## G4 逐条核对(confirmed / P2;与 backend-io B5/B6 重复)

- `git.go:375` `if err := os.WriteFile(snapPath, data, 0o644); err != nil {` —— 非原子(先截断再写);`CommitWorkspace` 同样在 `:429` 用 `os.WriteFile`。
- `git.go:387-390` `if data, err := os.ReadFile(snapPath); err == nil { _ = json.Unmarshal(data, &snap) }` —— 解析错误被丢弃,返回零值 `ConvSnapshot`(空 messages)。
- 仓库已有原子写 `atomicWriteFile`(`file_write.go:21-59`,tmp+Sync+Chmod+Rename),快照未使用 —— 属实。
- 写锁:`CommitWorkspace` 在 `:410-411` `unlock := lockConvWrite(convId)`,`SaveConversation`(`:362-379`)全程无锁,两处写同一 `convSnapshotPath(convId)`(`:363` 与 `:422`)。
- 前端链路:`useChatStore.ts:87-107` 把 `snap.messages` 非数组时当空数组,`pending` 只在「尚未从磁盘读回」期间保护(`:159`),读回完成(含解析失败返回空)后即允许后续写盘覆盖;`:164` 每次变更 400ms 防抖整份 `SaveConversation`。=> 「半截 JSON → 打开为空 → 继续发消息把空+新消息覆盖旧文件」链路成立(旧文件无 `.bak`,settings.json 有备份而快照没有)。
- **重复:** 同批 `docs/cross-review-2026-11-21/backend-io.md` 的 **B5**(快照/settings 非原子 + 解析失败静默)与 **B6**(SaveConversation 未取 lockConvWrite)已在 `backend-io.verify.md` 判 confirmed/P2,行号与根因一致。本条是同一缺陷在「契约」域的重复记录,`duplicate_of: B5/B6`。严重度 P2 维持(低频但不可逆的历史丢失)。

## G5 逐条核对(confirmed / P3)

- 生成绑定确实存在且包含 Host 适配方法:`frontend/wailsjs/go/main/App.d.ts:45` `export function ExecuteTool(arg1:context.Context,arg2:string,arg3:jsontext.Value):Promise<string>;`、`:43` `export function Emit(arg1:agent.StreamEvent):Promise<void>;`;`App.js` 中同名 `export function` 均转调 `window['go']['main']['App'][...]`。
- 来源:`host_adapter.go:15` `var _ agent.Host = (*App)(nil)`,`:79` `func (a *App) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (string, error)`;`main.go:56-58` `Bind: []interface{}{ app }` → Wails 把 App 全部导出方法注册为 `window.go.main.App.*`。
- 手写声明 `frontend/src/wails.d.ts` 的 `Window.go.main.App`(`:286-419`)只列 UI 入口约 60 个,无 ExecuteTool/Emit/AskForm/Compact/FeedResult/RegisterBgTask;`frontend/tsconfig.json` `include: ["src"]`,生成的 `frontend/wailsjs/**` 不参与 `vue-tsc` => 生成绑定签名漂移**不会**被 `npm run build` 发现。`grep ExecuteTool frontend/src` 无命中(当前无调用)。
- 权限确认位置核对:`DecidePermissionArgs`/`AskTool` 在引擎循环(`agent/loop.go:876`)与被并发预取(`agent/parallel.go:62`)里;`executeTool`(`agent.go:165`)内部无权限判定。=> 若 `ExecuteTool` 可被 JS 直接调用,确实绕过确认条。
- 需要修正/降级的两点:① `ExecuteTool` 首参是 `context.Context`,生成绑定要求前端传该参数,ctx 缺失/为 nil 时工具内部依赖的 workspace/callId 上下文会缺失,实际可利用性受限(原文也已注明);不带 ctx 的 `Emit`/`RegisterBgTask`/`ToolSchemas` 等才是无门槛暴露。② 前端是受信应用代码,`htmlpreview` 预览层沙箱未给 `allow-same-origin`(`HtmlPreview.vue:65` 注释),没有已存在的外部脚本注入路径,且当前无任何调用 → 暴露面/维护性问题,原 P2 偏高,复核 **P3**。

## G6 逐条核对(confirmed / P3)

- Go:`agent/types.go:148-158` 的 `Attachment` 含 `External bool `json:"external,omitempty"``(`:157`),注释明确「前端据此把『另存为』换成『打开所在位置』」。
- 前端两处定义:`frontend/src/types.ts:237` `external?: boolean;` 有;`frontend/src/wails.d.ts:130-136` `WailsAttachment` 只有 path/name/size/group/intro,**无 external**。
- 消费方确认真实生效:`Attachments.vue:35` `const isExternal = (a: Attachment) => !!a.external;`,`:199` 按该值决定「另存为 / 打开所在位置」。
- 运行时不丢:`WailsStreamEvent.attachments` 作为整体透传(Seg 的 `attachments` 字段直接赋 `ev.attachments`,`streamModel.ts:227`),未按 `WailsAttachment` 逐字段重建 → 当前功能正常;风险只在「未来按声明类型重建/序列化白名单」时丢字段,以及 `external` 无法从该接口读出。
- 严重度 P3 维持(契约漂移隐患,当前无功能故障)。

---

## 复核方法备注

- 只读命令:`git log/status`、`grep`(startMode / codeCollapsed / SearchBaseURL / ExecuteTool / WailsAttachment / external / RESULT_KEEP_CHARS / convSnapshotPath / lockConvWrite 等)、`tsconfig` 与生成 `App.js/App.d.ts` 对照;未运行写操作,未修改仓库文件。
- 未采信审查员行号,所有引用均按证据代码重新打开确认;发现的行号偏差已在上表逐条修正(实际均基本准确,仅 G6 的 `agent/types.go` 段建议记作 `:148-158`)。
