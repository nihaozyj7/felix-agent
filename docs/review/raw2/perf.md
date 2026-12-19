# 代码审查报告 — 性能(前端渲染热路径 + 后端热路径 + IO/启动/内存)

> 审查范围:全仓(基线 `5349b48`),重点前端 `frontend/src/{App.vue,composables/*,components/*,utils/*}` 与 Go 热路径(`agent/*`、`host_adapter.go`、`git.go`、`settings.go`、`promptstore.go`、`mcp.go`、`perfmon/`、`readcache.go`、`toolcache.go`)
> 审查者:性能维度审查员(只读,未修改任何源码)
> 审查时间:2026-12-19

## 0. 范围与方法

**覆盖并读完(按热路径优先级)**

- 对话提交每轮必跑(Go):`agent/loop.go`(350-760 轮循环主体:预算/阈值/微压缩/信号量/流式回调)、`agent/context.go`(156-582:预算与 token 估算)、`agent/stream.go`(全文件)、`agent/microcompact.go`(40-130)、`agent/token_bias.go`(80-112)、`host_adapter.go`(60-357)、`tool_schema_compact.go`(全文件)、`promptstore.go`(440-643)
- 流式每帧必跑(前端):`composables/useStreamPlayer.ts`(1-690)、`composables/useConversations.ts`(180-240)、`composables/useChatStore.ts`(全文件)、`components/MessageList.vue`(100-470)、`components/MessageItem.vue`(100-200)、`components/FinalAnswer.vue`(全文件)、`components/MdBlocks.vue`(全文件)、`components/ChatNavRail.vue`(全文件)、`utils/markdown.ts`(1-268)、`streamModel.ts`(405-440)、`utils/perfProbe.ts`(1-220)
- 用户操作触发:`components/SettingsModal.vue`(150-345 + 1085-1115)、`composables/useSettings.ts`(全文件)、`composables/useSettingsScan.ts`(全文件)、`utils/uiStore.ts`(全文件)、`utils/poller.ts`(全文件)、`composables/useBgTasks.ts` / `usePlanTasks.ts`、`perfmon/perfmon.go`(1-217)、`git.go`(40-140、440-545、600-810)、`settings.go`(376-480、540-720)、`skill.go`(238-445)、`mcp.go`(120-260、600-690)、`toolcache.go`、`readcache.go`、`workspace_dirty.go`、`workspace_commitlock.go`、`file_write.go`(1-60)、`htmlpreview_perf_test.go`
- 一次性启动:`app.go`(60-160)、`App.vue` `onMounted`(508-606)

**未覆盖/有意跳过**

- `collab*.go` 的信箱/等待路径只看了加锁点(`grep mu.Lock` 20 处均为小临界区),未逐行核对协同调度算法
- `webdoc/`、`ocr_*`、MCP 协议实现内部、`acp_*` 未做性能审查(不在本次热路径)
- 未运行 `wails build`、未起前端 dev server、未改任何源码;唯一运行过的测量是既有基准 `go test . -run '^$' -bench '^BenchmarkInlineHtmlAssets$' -benchtime 3x`

**方法**:源码阅读 + 数据流追踪(每帧 / 每轮 / 每次调用分别走到哪)+ `grep` 计数定位调用点数 + 对照 `AGENTS.md`/`docs/架构-*.md` 的既有约束;所有结论都给出 `文件:行号`;量级按「循环次数 × 单次成本 × 触发频率」估算并写明依据;上轮已修条目(`docs/review/修复记录.md` 一、已修)不重复报,只做复核(见 §3 与各条备注)。

## 1. 结论摘要

后端热路径这一轮明显比上轮健康:每轮必跑的「工具 schema 组装 / 设置读取 / 提示词模板」都已加了缓存与版本签名(`settingsCache`、`builtinSchemaCache`、`promptOverrideCache`),`EstimateMessagesTokens` 改成字节扫描,流式累积用 `strings.Builder`,MCP 的 `Close` 已移出锁——上轮 P2-4 与 P2-31 确认已修(§3),不宜再按旧结论施压。剩下的问题集中在**前端流式每帧的固定开销**与**回复收尾那一次整份对话快照的双写**两处:P2-28(内联箭头 props 导致整棵组件树每帧重渲染)仍在,其可量化部分已被 Fenwick 树修掉;新增两条同源问题——`ChatNavRail` 每帧给每根刻度重算整条消息标题(每帧几十次全文本 `replace`),以及一次回复收尾会把整份对话快照写两遍、且 `json.MarshalIndent` 把 `json.RawMessage` 里的 messages 整份重新缩进(2MB 对话约 2×10ms 前端序列化 + 2×(紧致化+缩进)+ 2 次 fsync)。上轮未修的 P2-30(设置逐键落盘)仍在:API 密钥框每敲一个字就是 2 次 fsync + 2 次 DPAPI 加密。最要紧的三件事按序是:每帧整树重渲染(P2)、每帧刻度标题重算(P2)、收尾双写快照(P2)。

## 2. 问题清单

### [P2] 流式每帧 `patchMsg` 触发整棵组件树重渲染，App 模板内联箭头 props 让子组件 props 身份每帧换新（上轮 P2-28 未修，本轮确认仍在）

- **位置**:`frontend/src/App.vue:2368-2404`、`frontend/src/App.vue:2415-2485`、`frontend/src/composables/useConversations.ts:194-209`、`frontend/src/composables/useStreamPlayer.ts:388-403`、`frontend/src/composables/useChatStore.ts:40`
- **分类**:性能(前端渲染热路径)
- **现象**:流式播放器每帧 `opts.patch()` → `patchMsg` 把 `conversations` 换成新数组、目标 `Conversation` 换成新对象 → `chat`(单个 `shallowRef`)整体替换 → App 重渲染一次;App 模板里给 `TopBar`/`Sidebar`/`ChatPane` 传了大量**内联箭头函数** props,每帧都是新函数身份,于是 Vue 的 `shouldUpdateComponent` 判定这些子组件的 props 变了 → 它们也每帧重渲染,并继续把新的内联闭包包给下层 —— `ChatPane` 给 `ChatNavRail` 传的 `:on-open-drawer="() => (navOpen = true)"` 即属此类。
- **证据**:

```vue
<!-- frontend/src/App.vue:2368-2404 -->
  <TopBar
    :theme="settings.theme"
    :workspace="workspaceName"
    :on-toggle-theme="toggleTheme"
    :on-settings="() => (settingsOpen = true)"
    :on-search="() => (searchOpen = true)"
  />
  ...
      <Sidebar
        :conversations="conversations"
        ...
        :on-open-folder="() => void openFolder()"
        :on-select="selectConv"
        ...
        :on-mode="(m: HistoryMode) => setHistoryMode(m)"
        :on-new-in-project="newConvInWorkspace"
      />
```

```ts
// frontend/src/composables/useConversations.ts:194-209(每帧 patch 造新对象)
  const patchMsg = (convId: string, msgId: string, patch: Partial<ChatMessage>) => {
    opts.setChat((s) => {
      const ci = s.conversations.findIndex((c) => c.id === convId);
      if (ci < 0) return s;
      const c = s.conversations[ci];
      const mi = c.messages.findIndex((m) => m.id === msgId);
      if (mi < 0) return s;
      const messages = c.messages.slice();
      messages[mi] = { ...messages[mi], ...patch };
      const conversations = s.conversations.slice();
      conversations[ci] = { ...c, messages };
      return { ...s, conversations };
    });
  };
```

```ts
// frontend/src/composables/useStreamPlayer.ts:388-403(每帧一次 patch)
  const scheduleRender = () => {
    if (renderDirty) return;
    renderDirty = true;
    renderRaf = requestAnimationFrame(() => {
      renderRaf = 0; renderDirty = false;
      perfMark('stream-patch');
      opts.patch({ segments: smodel.segments, view: buildPlayViewLocal(), streaming: !playCompleted });
    });
  };
```

- **为什么是问题**:流式期间(常见 10~120 秒、60fps)每帧要走「App → TopBar → Sidebar(全部会话条目建 VNode + 逐 prop 比对)→ ChatPane → MessageList」多条渲染链。我逐点核对过代价:**`StatusBar` 与 `Composer` 不受影响**(它们的 props 全是稳定引用,`Object.is` 判定不更新),`SidebarConvItem` 也不会逐帧重渲染(Sidebar 给条目传的是稳定 props);真正每帧白跑的,是 App/TopBar/Sidebar/ChatPane 四个 render 函数 + Sidebar 的 `timeGroups/projectGroups/sort` 重算(O(n log n),随会话条数增长)+ 数百个 VNode 分配与 props 比对。上轮点名「真正能量化」的 `itemH` 每帧 O(全历史) 那半已经修掉(见 §3),所以本条**从上轮的「O(n) 每帧劣化」降级为「固定的每帧常量开销」**,但内联箭头部分没动,仍是每帧必付。
- **置信度**:高(prop 身份每帧变化与 Vue 的 props 相等判定可直接读出;缺 devtools render 计数这一实证)
- **建议**:①把模板里的内联箭头全部提到 setup(它们大多本来就指向稳定函数,如 `:on-open-folder="openFolder"`、`:on-settings="openSettings"`、`:on-message-mode` 一类;确实要带参数的用 `useEventHandlers` 缓存或让子组件自己从 props 里取参数);②`ChatPane` 的同规格内联同样处理(`:on-open-drawer="() => (navOpen = true)"` 等);③若想彻底隔离,可把流式热点数据(`streaming` 标志、当前气泡 `view`)拆成独立的有状态子组件/store slice,避免整棵 App 因一次 `patchMsg` 重渲染。

### [P2] 右侧位置指示器每帧为每根刻度重算整条消息标题(`segmentsToText` + 全文本正则 + 双份 `title`/`aria-label`)

- **位置**:`frontend/src/components/ChatNavRail.vue:82-101`、`frontend/src/components/ChatNavRail.vue:119-134`、`frontend/src/streamModel.ts:418-424`
- **分类**:性能(前端流式每帧热路径)
- **现象**:`ChatNavRail` 的 props 是 `messages: ChatMessage[]`;流式每帧 `messages` 都是新数组 → `ticks` computed 重算 → 组件重渲染 → 模板对每根刻度的 `:title` 和 `:aria-label` 各调一次 `tickTitle(t.i)`;`tickTitle` 里对 AI 消息调 `segmentsToText(m.segments)`(过滤 + map + join 拼接**整条**正文),再做一次全文 `replace(/\s+/g, ' ')`(regex 扫全文并再产一份字符串),最后只 `slice(0, 60)`。
- **证据**:

```ts
// frontend/src/components/ChatNavRail.vue:82-101
const ticks = computed<Tick[]>(() => {
  const n = props.messages.length;
  if (!n) return [];
  const idx = new Set<number>();
  for (let i = 0; i < n; i += step.value) idx.add(i);
  idx.add(n - 1);
  if (props.activeIndex >= 0 && props.activeIndex < n) idx.add(props.activeIndex);
  return [...idx].sort((a, b) => a - b).map((i) => ({ i }));
});
const tickTitle = (i: number): string => {
  const m = props.messages[i];
  if (!m) return '';
  const head = m.role === 'user' ? '我' : 'AI';
  const raw = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
  const body = raw.replace(/\s+/g, ' ').trim();
  return `${head} · 第 ${i + 1}/${props.messages.length} 条${body ? `:${body.slice(0, 60)}` : ''}`;
};
```

```vue
<!-- frontend/src/components/ChatNavRail.vue:119-134 -->
    <button
      v-for="t in ticks"
      :key="t.i"
      class="nav-tick"
      :data-i="t.i"
      :class="{ 'is-passed': t.i <= activeIndex, 'is-active': t.i === activeIndex, ... }"
      :title="tickTitle(t.i)"
      :aria-label="tickTitle(t.i)"
      @click="onJump(messages[t.i].id)"
    />
```

- **为什么是问题**:触发条件是「有消息的对话正在流式」——`ChatNavRail` 在 `messages.length > 0` 时恒挂载(`ChatPane.vue:328-334`),用户不需要鼠标靠近(`is-visible` 只控制透明度,渲染照跑)。量级:`maxTicks = (railH - 46) / 16`,800px 高的消息区 ≈ 47 根,长对话按步长抽样后恒在 **~35~45 根**;每根每帧 2 次 `tickTitle` = 70~90 次/帧,每次成本 ≈ 单条正文长度的 `join` + `replace`(UTF-16 两趟 + 一次新串分配)。取常见形态(30~50 条消息、AI 正文均长 2~5KB):**每帧 70~90 × ~6KB ≈ 0.4~0.6MB 的字符串扫描与分配,60fps 即 25~35MB/s 的垃圾**;折算 ~0.5~1.5ms/帧。关键是**只有最后一条(正在流式那条)在变**,其余 34~44 根的标题在整轮回复里始终不变,却每帧重算一遍。
- **置信度**:高(机制确定;ms 数字是按单次 `replace` 吞吐反推的估算,未做 devtools profile)
- **建议**:①`tickTitle` 结果按 `(msgId, 该消息正文引用/长度)` 缓存(`const titleCache = new Map<string, {len:number; text:string}>()`,长度/引用未变直接返回缓存串);②`aria-label` 与 `title` 用同一份(取一个 `const t = tickTitle(t.i)`),或直接只留 `title`;③`ticks` 的依赖改成只跟 `messages.length` 与 `activeIndex`,避免整体数组身份变化触发重算;④更彻底:`ChatNavRail` 用 `v-memo`/`shallowRef` 只在「消息条数变化或 activeIndex 变化」时重渲染。

### [P2] 一次回复收尾把整份对话快照写两遍(前端序列化两遍 + Go 端 `MarshalIndent` 重缩进 + 两次 fsync)

- **位置**:`frontend/src/App.vue:1084-1104`、`frontend/src/composables/useChatStore.ts:184-188`、`frontend/src/composables/useChatStore.ts:216-241`、`git.go:461-503`
- **分类**:性能(收尾热路径 IO / 序列化;兼可维护性:同一份数据两条写盘路径)
- **现象**:回复播放结束时,`onPlayComplete` 先 `patchMsg(streaming:false)`(触发 `useChatStore` 的 400ms 防抖落盘 → `SaveConversation(整份 messages)`),同时 `finishDone` 再延 120ms 调 `CommitWorkspace(整份 messages)`,后者内部**也**调 `writeConvSnapshot` 写同一个 `conversations\<id>.json`。两条路径都把完整 `messages` 数组放进入参,经 Wails 绑定序列化成 JSON 传给 Go;Go 端 `writeConvSnapshot` 用 `json.MarshalIndent` 包一层 `ConvSnapshot`(`Messages` 是 `json.RawMessage`),等于对已经在内存里紧致化的整份消息 JSON 再做一次「紧致化 + 缩进」两趟全量扫描与放大。
- **证据**:

```ts
// frontend/src/App.vue:1090
        go.main.App.CommitWorkspace(convId, convNow.title, convNow.summary, messagesForDisk(convNow.messages))
```

```ts
// frontend/src/composables/useChatStore.ts:184-188 / 226-234
watch(chat, () => {
  if (!restored.value) return;
  window.clearTimeout(persistTimer);
  persistTimer = window.setTimeout(() => persist(chat.value), 400);
});
...
      go.main.App.SaveConversation(c.id, c.title, c.summary, snapshotStamp(c.updatedAt),
        messagesForDisk(c.messages || []) as unknown)
```

```go
// git.go:474-482(两条写盘路径共用)
	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: savedAt, Messages: messages}
	if snap.Time == "" {
		snap.Time = time.Now().Format(convSnapshotTimeLayout)
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(snapPath, data, 0o644)
```

- **为什么是问题**:触发频率=每条回复一次(工具循环轮次越多、消息越长越贵)。量级(2MB 紧致 messages,30 条左右长回复的历史):前端 `JSON.stringify` 2 次 ≈ 2×8~15ms **渲染进程主线程阻塞**(Wails v2 JS 侧调 Go 前要把参数序列化),Go 侧 `MarshalIndent` 的「紧致化 + 缩进」2 次 ≈ 2×(2MB 扫描 ×2 趟 + 产出 ~1.3~1.6× 体积)≈ 2×10~25ms CPU,再加 2 次 `atomicWriteFile` 的写盘 + fsync(每次写 ~3MB);也就是说同一份内容在 ~300ms 内被完整写盘两遍,`conversations\<id>.json` 大小还被缩进放大约 30~60%。流式期间轮询检查已屏蔽(`useChatStore.ts:221` 的 `streaming` 判断),所以这条只在收尾触发——是「每次回复末尾的一次可感知顿挫 + 双倍磁盘写放大」,不是每帧问题。
- **置信度**:中(机制与调用链已读实;ms 量级是按 JS `JSON.stringify`/Go `encoding/json` 常规吞吐估的,未实测)
- **建议**:①`writeConvSnapshot` 改 `json.Marshal` 拼装:只用 `MarshalIndent` 写外层 4 个短字段再手工拼 `"messages":` + 原始 `messages` 字节,避免重扫整份 messages(顺带能把落盘体积降回去);②收尾只留一条写盘路径——`CommitWorkspace` 已写快照,则 `finishDone` 后把 `lastSavedRef` 标记为「已保存为本条回复后的引用」,让 400ms 防抖那次 `SaveConversation` 跳过;或反过来让 `CommitWorkspace` 接受「快照已写」标志;③`messagesForDisk` 在两条路径上重复做一遍全量 `map`,可提到一次。

### [P2] 设置页文本字段逐键落盘:每敲一个字触发一次整份 `SaveConfig`(2 次 fsync 原子写 + 2 次 DPAPI 加密)（上轮 P2-30 未修，本轮确认仍在）

- **位置**:`frontend/src/components/SettingsModal.vue:308-313`、`frontend/src/components/SettingsModal.vue:1088-1111`、`frontend/src/App.vue:2520`、`frontend/src/composables/useSettings.ts:167-180`、`settings.go:600-658`
- **分类**:性能(IO 放大)/ 数据一致性(备份语义被逐键覆盖)
- **现象**:`SettingsModal` 的 `set()` 立即 `props.onSave(next)`;`onSave` 就是 `persistSettings` → 直接 `await SaveConfig(normalized)`(无任何去抖/节流)。`SaveConfig` 每次都要:DPAPI 加密 `APIKey` 与 `SearchAPIKey` 两个密钥 → `json.MarshalIndent` 整份设置 → 读旧文件 → `atomicWriteFile(settings.json.bak)` → `atomicWriteFile(settings.json)`(两次都是 tmp + fsync + rename)→ 失效设置缓存 → `pruneConvModels`。`@input` 绑定的字段有 `apiServer`、`apiKey`、`language`、`notifyVolume`(滑块)、`compressThreshold`(滑块)等。
- **证据**:

```ts
// frontend/src/components/SettingsModal.vue:308-313
/** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
  const next = { ...draft.value, [k]: v };
  draft.value = next;
  props.onSave(next);
};
// :1092 @input="set('apiServer', ...)"   :1109 @input="set('apiKey', ...)"
```

```go
// settings.go:632-652
	for _, p := range []*string{&cfg.APIKey, &cfg.SearchAPIKey} {
		enc, err := encodeSecret(*p)
		if err != nil {
			return err
		}
		*p = enc
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	...
	if old, rerr := os.ReadFile(path); rerr == nil && len(old) > 0 && json.Valid(old) {
		_ = atomicWriteFile(filepath.Join(dir, settingsBackupFile), old, 0o644)
	}
	if err := atomicWriteFile(path, data, 0o644); err != nil {
		return err
	}
	invalidateSettingsCache()
```

- **为什么是问题**:触发条件是「在设置页往 API 地址/密钥/语言框里打字,或拖动音量/阈值滑块」——键盘每字符一次(输入法组字期间还会多次),滑块每 `input` 一次。量级:粘贴一个 30 字符的密钥 = 30 次 RPC × (2 次 `CryptProtectData` + 2 次 fsync + 2 次 rename + 2 次整文件读写) = **60 次 fsync、60 次 rename**;fsync 在 Windows 单次实测常见 1~10ms(杀软/HDD 可达 10~30ms),即一次粘贴密钥就有 0.1~0.6s 的连续同步写与磁盘放大量。附带两个非性能后果:每次把上一版 `.bak` 覆盖成「上一个字符的版本」,`settings.json.bak` 作为「改坏了可回滚」的语义基本失效;多个并发 `SaveConfig` 会同时对 `.bak`/`settings.json` 做 rename(同内容值相同、危害有限但属于无谓竞态)。
- **置信度**:高
- **建议**:①在 `SettingsModal.set()` 层做 300~500ms 去抖(只在 `@input` 类字段上;`@change`/复选框可保持立即);②`SaveConfig` 内再兜一层「内容与上次落盘相同则直接返回」;③两者都加的话,`.bak` 只在「内容确有变化」时轮转一次。

### [P3] 每帧 `perfMark('stream-patch')` 会调用 `performance.mark`,而 `clearMarks` 从未被调用

- **位置**:`frontend/src/composables/useStreamPlayer.ts:396`、`frontend/src/utils/perfProbe.ts:101-110`
- **分类**:性能(资源增长,置信度待确认)
- **现象**:流式每帧 `scheduleRender` 的回调里 `perfMark('stream-patch')`;`perfMark` 除了往 24 项环形 `marks` 里推一条,还调 `performance.mark('felix:stream-patch')`。JS 侧环形数组有上限,但浏览器 Performance Timeline 里的 user timing 条目没有任何清理(全仓无 `clearMarks`/`clearMeasures`)。
- **证据**:

```ts
// frontend/src/utils/perfProbe.ts:99-110
const MARK_KEEP = 24;
const marks: { name: string; ts: number }[] = [];
export function perfMark(name: string): void {
  const now = performance.now();
  marks.push({ name, ts: now });
  if (marks.length > MARK_KEEP) marks.shift();
  try {
    performance.mark(`felix:${name}`);
  } catch {
    /* 不支持 performance.mark 时只留内存副本 */
  }
}
```

- **为什么是问题**:触发频率 = 流式帧率(60/s)。若 Chromium 对 user timing 条目不做上限丢弃(我倾向认为 Blink 的 PerformanceEntryBuffer 对 `mark` 不设 250 上限),则一次 10 分钟的重度流式会话会留下 3.6 万条条目(估每条 100~300B → 数 MB 常驻,应用可连续运行数天);即便 Chromium 在 250 条处丢弃,`performance.mark` 每帧那一次也是纯白开销,且 `markBefore` 归因在流式几秒后就已失效(marks 里只留最近 24 条,本来也只够看最近的)。
- **置信度**:低 —— 需确认:在长流式回复后用 `performance.getEntriesByType('mark').length` 看它是持续增长还是被截在 250 附近;若被截断,本条应降为「每帧一次无效 API 调用」的 P3 风格项。
- **建议**:①每帧路径不打 `performance.mark`,只保留环形 `marks`(归因只需要最近 24 条的时间戳,`performance.mark()` 对归因没有额外贡献,`markBefore` 读的是 `marks` 数组);②若确实要保留原生 mark,加一个「同秒内只打一条」的节流,并在 `marks` 滚动时 `performance.clearMarks('felix:...')`。

### [P3] 旧工具结果占位化对每条 tool 消息做 `len([]rune(content))`,整串转 `[]rune` 只为数长度

- **位置**:`agent/microcompact.go:89`、`agent/microcompact.go:99`、`agent/microcompact.go:129`
- **分类**:性能(内存分配)
- **现象**:`pruneOldToolResults` 里三处用 `len([]rune(s))` 判长度/算节省量;`[]rune(s)` 会为整串分配 4 字节/字符的 int32 数组,而这里只需要一个数。
- **证据**:

```go
// agent/microcompact.go:85-99
		content, _ := msgs[i]["content"].(string)
		if strings.HasPrefix(content, microCompactMark) {
			continue // 已清理过
		}
		if len([]rune(content)) <= microCompactMinRunes {
			continue
		}
		...
		ph := oldResultPlaceholder(label, content)
		cands = append(cands, cand{idx: i, text: ph})
		total += len([]rune(content)) - len([]rune(ph))
```

- **为什么是问题**:触发条件是「真实输入水位越过压缩阈值且历史里有 ≥1 条未占位的旧工具结果」(`agent/loop.go:545`),每次触发会把历史里所有候选 tool 消息各转一遍 `[]rune`。量级:100KB 的工具结果 → 400KB/条的临时分配;50 条 = 20MB 一次性垃圾 + GC 压力。已是「清到底」语义,所以不是每轮都跑(清理后这些消息带 `microCompactMark`,下轮在 86 行就被跳过),故只定 P3。
- **置信度**:高
- **建议**:换 `utf8.RuneCountInString(content)`(只需遍历字节、零分配);`ph` 的长度可直接用占位文本已知的常量或同样用 `RuneCountInString`。

### [P3] 两张按对话/路径索引的全局表只增不减(`convWriteLocks`、`readSeenCache`)

- **位置**:`workspace_commitlock.go:18-26`、`readcache.go:36-39`、`readcache.go:84-98`
- **分类**:性能(内存只增)
- **现象**:`convWriteLocks`(`convId → *sync.Mutex`)在 `lockConvWrite` 里懒创建,全仓没有任何 `delete`;`readSeenCache`(`{conv,path,rng} → {size,mtime}`)只在「该对话发生写操作」时由 `forgetReads` 清理,对话被删除时不清、对话被保留历史裁剪时也不清。
- **证据**:

```go
// workspace_commitlock.go:17-26
var (
	convWriteMu    sync.Mutex
	convWriteLocks = map[string]*sync.Mutex{}
)

func lockConvWrite(convId string) func() {
	convWriteMu.Lock()
	m := convWriteLocks[convId]
	if m == nil { m = &sync.Mutex{}; convWriteLocks[convId] = m }
	convWriteMu.Unlock()
	m.Lock()
	return m.Unlock
}
```

```go
// readcache.go:36-39 / 91-96
var readSeenCache = struct {
	sync.Mutex
	m map[readSeenKey]readSeenStamp
}{m: make(map[readSeenKey]readSeenStamp)}
...
	readSeenCache.Lock()
	for k := range readSeenCache.m {   // 每次写操作都全表扫
		if k.conv == conv { delete(readSeenCache.m, k) }
	}
	readSeenCache.Unlock()
```

- **为什么是问题**:两条都是「每多一个对话/每多一次 read 就永久多一项」,只增不回收;量级小(每项几十~一百字节字节,几百个对话也就几十 KB),但属于资源不回收一类,且 `forgetReads` 的全表扫描成本随「读过的 (文件,行区间) 对」总数线性增长。触发路径:删除对话(`DeleteWorkspace`)不清 `readSeenCache`,也不清 `convWriteLocks`。
- **置信度**:高
- **说明**:该条与上轮已报的 P2-29(裁剪对话留下磁盘孤儿目录)同源但对象不同(这里是进程内 map,不是磁盘目录),故不重复。
- **建议**:①在删除对话的 `DeleteWorkspace` 里顺手 `forgetReads`(按 conv 清)+ `delete(convWriteLocks, convId)`;②`readSeenCache` 可改成 `map[convId]map[readSeenKey]…`,这样按对话清理是 O(1) 且 `forgetReads` 不必全表扫。

## 3. 值得肯定的设计

1. **虚拟滚动的高度布局已从「每帧 O(n)」换成 Fenwick 树**:`MessageList.vue:113-226`(注释写明「流式时高度每帧只变末尾一条,增删改与查询都是 O(log n),不再每帧重建 O(n) 的 itemH/offsets」),`measure()` 先读完所有 `offsetHeight` 再统一写(`:331-349`)、`activeIndex` 用二分(`:295-303`)。**这同时确认上轮 P2-28 里被点名的「itemH 每帧对全部未实测消息跑 contentChars」已修**,故本轮不再把它算在 P2-28 里。
2. **上轮 P2-31(热路径反复读盘)确认已修,两条都到位**:①`settings.go:377-471` 的 `settingsCache` 用 `settings.json` / `.bak` 的 `mtime+size` 双签名判失效 + `cloneSettings` 深拷贝,`loadSettings` 命中缓存时只做两次 `os.Stat`(不再是「读盘 + JSON 解析 + 两次 DPAPI 解密」);②`host_adapter.go:63-84` 的 `builtinSchemaCache`(键含 `promptCacheVersion()`)让每轮 `toolSchemasFor` 只做一次 map 命中,`tools.go:859` 的 `toolDescription`(每工具读提示词文件)不再每轮每工具跑,配合 `promptstore.go:500-536` 的 `promptOverrideCache`(stat 签名)把「一轮约 70 次读盘」压到 0。建议给这两处补一条「mtime 不变时不触发读盘/解密」的用例(目前 `*_test.go` 里没有任何覆盖缓存路径的用例,无法防止将来回退)。
3. **上轮 P2-4(MCP 锁内 Close)确认已修**:`mcp.go:181-256` 三段式(`refreshMu` → 短锁摘除 → **锁外** `closeMCPConn` → 锁外逐个 `connectServer` → 短锁汇总),`mcpToolSchemas` (`:645-667`) 也只做连接快照后在锁外排序。
4. **流式前端的两处关键降级已有**:Markdown 走 `markdownToBlocksIncremental`(`utils/markdown.ts:235-264`,前缀增长时只重解析最后一个块、前面块对象引用不变 → 跳过子组件重渲染),超长正文(>2 万字或 >120 块)在 `FinalAnswer.vue:33-73` 按块折叠挂载(注释记录了实测 13530 DOM / 136ms 的场景);`MdBlocks` 子组件因 block 引用不变而不更新,流式每帧的 DOM 写入量被压到「最后一个块」。
5. **后端流式与埋点没有同步落盘**:`agent/stream.go` 的正文/思考/工具参数累积全用 `strings.Builder`,工具参数增量按 `argFlushChars`/`argFlushEvery` 节流上报(`agent/loop.go:680-745`);`perfmon` 异步队列 + 队列满丢弃(`perfmon/perfmon.go:88-119`);`poller.ts` 把 3s 轮询合并成一条定时器且 `document.hidden` 时停表(`utils/poller.ts:20-45`)。既有基准 `BenchmarkInlineHtmlAssets` 实测 95.9ms/op(`go test . -run '^$' -bench '^BenchmarkInlineHtmlAssets$' -benchtime 3x`,本机 0.34MB / 400 `<img>` 页面),是用户单次点击触发、不在热路径上,可接受(注释称修复前 235ms,已从 O(每资源 EvalSymlinks) 降到目录级缓存)。

## 4. 复核请求(给二次校验者)

1. **「ChatNavRail 每帧重算刻度标题」的量级**(§2 第 2 条):复核「流式期间它确实每帧重渲染、且 `ticks` 恒在 35~45 根」。最快验证:流式回复时用 devtools Performance 录 10s,在火焰图里找 `tickTitle` / `RegExp` / `replace` 的占比(应能看到每帧一次);或复核阶段在 `ChatNavRail.vue` 的 `tickTitle` 首行临时插 `console.count('tick')`,10 秒的计数应在 1.5 万次量级(≈ 帧数 × 35~45 × 2)。
2. **「每帧整树重渲染」的实测影响**(§2 第 1 条):看完本条后请在 devtools 里确认「App/TopBar/Sidebar/ChatPane 每帧 render 一次、StatusBar/Composer/SidebarConvItem 不 render」——若不成立(比如 Vue 对 inline handler 有额外优化,或 `shallowRef` 的更新没有触发 App),本条应从 P2 降级为 P3。最快验证:Vue devtools 的 component render 计数,或在 `Sidebar` 的 render 里临时打 `console.count`(只读复核阶段可改)。
3. **「收尾双写 + MarshalIndent 放大」**(§2 第 3 条):最快验证:打开一个 1~2MB 的中长对话发一条消息,回复结束后 1 秒内观察 `%AppData%\Felix\conversations\<id>.json` 的「最后修改时间」是否被刷新两次(用 `pwsh -c "Get-ChildItem $env:APPDATA\Felix\conversations\*.json | Select Name,Length,LastWriteTime"` 在回复结束后连看两次),并用 `pwsh` 在 `%AppData%\Felix\logs\perf-*.jsonl` 里筛 `"kind":"git.commit"` 的记录看 `msSnap` 字段与 `msgBytes`(注意 `Start` 的 `minMS=200`:只有整个提交超过 200ms 才会落这条记录,这本身也是个判据——未超过就说明这条只值 P3)。
4. **「设置逐键落盘」**(§2 第 4 条):最快验证:打开设置 → 基本 → 在「API 密钥」框连续键入 10 个字符,期间用 Process Monitor 过滤 `settings.json`(或只看 `Get-ChildItem $env:APPDATA\Felix\settings.json* | Select LastWriteTime` 的变化次数);10 次 = 20 次原子写(含 .bak)。同时看 `settings.json.bak` 是否变成「上一个字符」的版本。
5. **「`performance.mark` 是否累积」**(§2 第 5 条,置信度低):最快验证:让一条长回复流式输出 2~3 分钟,然后 devtools 控制台执行 `performance.getEntriesByType('mark').length`;若数值上千且随流式线性增长 → 确认为内存增长(P3 升 P2);若停在 250 附近 → 按「每帧一次无效 API 调用」保持 P3。
6. **「上轮 P2-31 两条缓存是否真的生效」**(§3 第 2 条,只做验证不改代码):停在一个正常对话上连续跑两轮不修改设置/提示词,看 `%AppData%\Felix\logs\perf-*.jsonl` 中是否出现 `loadSettings` 类慢事件,或统计 `%APPDATA%\Felix\settings.json` 的 `LastAccessTime` 是否在对话期间变化(命中缓存时只 `os.Stat`,不读内容);提示词文件同理看 `prompts\` 下文件的访问。若发现某条路径仍每轮读盘,应把 P2-31 改判「部分已修」。
7. **「`convWriteLocks`/`readSeenCache` 不回收」**(§2 第 7 条):最快验证:读 `workspace.go` 的 `DeleteWorkspace`(`:610` 附近)确认只调 `clearToolCache` 而未清 `readSeenCache`/`convWriteLocks`;或跑 `go test ./... -run TestDeleteWorkspace` 时打印两个 map 的 len(需要临时插桩)。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 0 |
| P2 | 4 |
| P3 | 3 |
