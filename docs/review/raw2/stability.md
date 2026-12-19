# 代码审查报告 — 稳定性

> 审查范围:HEAD `5349b48` 的 Go 后端(根包 + `agent/`、`acp/`、`webdoc/`、`perfmon/`、`ctxlog/`、`compact/`)
> 审查者:stability(独立协同 agent,只读)
> 审查时间:2026-12-19

## 0. 范围与方法

**读完的根包文件**:`panic_guard.go`、`closeguard.go`、`app.go`、`agent.go`、`stream.go`、`collab.go`、`collab_run.go`、`collab_wait.go`、`collab_tools.go`、`collab_api.go`、`background.go`、`command.go`、`proc_windows.go`、`mcp.go`、`compact_run.go`、`compact_api.go`、`compact_oneshot.go`、`compact_progress.go`、`compact_segments.go`、`host_adapter.go`、`settings.go`、`workspace.go`、`workspace_commitlock.go`、`workspace_dirty.go`、`uistate.go`、`promptstore.go`、`readcache.go`、`toolcache.go`、`prune.go`、`tempfiles.go`、`attachments.go`、`window_state.go`、`appdir.go`、`plan.go`、`plan_tool.go`、`tool_schema_compact.go`、`ocr_install.go`、`ocr_native.go`、`ocr_tool.go`、`view_image.go`、`file_write.go`、`acp_bridge.go`

**分页读完关键段**:`agent/loop.go`(1-1116 全)、`agent/stream.go`(全)、`agent/context.go`(150-260、330-400)、`agent/prompt.go`、`agent/parallel.go`、`agent/host.go`、`agent/engine.go`、`agent/guidance.go`、`git.go`(380-560、606-810、910-1150)、`vision_budget.go`(120-260)、`tools.go`(150-300)、`skill.go`(150-230)、`acp/server.go`、`acp/rpc.go`、`webdoc/browser.go`、`webdoc/browser_close.go`、`webdoc/browser_slot.go`、`webdoc/webdoc.go`、`perfmon/perfmon.go`、`perfmon/sampler.go`、`ctxlog/ctxlog.go`、`ctxlog_setup.go`、`perf_setup.go`

**未覆盖 / 有意跳过**:`memory.go`、`git_candidates.go`、`git_scale.go`、`compaction_merge.go`、`compact_digest.go`、`compact/`(整个子包)、`tools_extra.go`、`mcp_*.go`(内置搜索等)、`htmlpreview.go`/`file_preview.go`/`filedrop.go`/`clipboard*`、`command_policy.go`、`labels_api.go`、`selftest.go`、`acp_*.go` 其余、以及全部 `_test.go`。原因:上一轮(`docs/review/raw/*.md`,基线 `0d49b23`)已逐条覆盖这些文件且结论未变,本轮只对上一轮有改动、或本轮新增特性的文件重查(`9c5d1df`、`b2b6b6f`、`ee65024`、`0527daa`、`5349b48`)。前端只读了 `SettingsModal.vue:612-660` 与 `useSettingsScan.ts:30-95`,用于确认 `RefreshMCP` 的调用时机。

**方法**:全量 `grep` 扫裸 `go`/`recover()`/`os.WriteFile`/`.bak`/`time.After`/`time.NewTicker`/`recover()` 落点 → 按模块顺读 → 对上一轮「已修」条目回源码验证(重点是 `R27` 原子写+坏文件回读);未跑 `go test`、未构建、未改任何源码(唯一写入是本文件)。

## 1. 结论摘要

稳定性整体健康度:**中上**。上一轮几处最要命的问题确实修到位了(我逐条回源码验证过:`mcp.mu` 锁内不再做 `Close()`、`workspace\index.json` 已是「原子写 + `.bak`」、`CommitWorkspace` 的候选集已改成按对话精确路径 + 忽略规则复筛),「锁外做 IO」的意识在 `mcp.go`/`host_adapter.go`/`collab*.go` 里都能看到痕迹。本轮 5 条 P2 里有 3 条是新特性带进来的(OCR/`view_image` 的像素上限、`collabStart` 的运行权守卫顺序、`refreshMu` 持锁做网络 IO),基本面没有退化。

最要紧的三件事:

1. **`R27` 只修了一半**:设置与工作区索引都真的留了 `.bak`,但**对话快照的 `.bak` 全仓没有任何地方写** —— `LoadConversation` 里那段「解析失败回读备份」是**不可达代码**,AGENTS.md 里「损坏回落 `.bak`」的承诺不成立。快照一旦损坏就是「当空对话」→ 下一次保存永久覆盖历史。
2. **协同 `collabStart` 把未读来信销账的时机早于「抢到运行权」**:并发唤醒时,输掉竞争的那次已经把来信标记为已读并落盘,内容却既没进模型输入也没进 `Turns` —— 静默丢消息,`hasUnread` 也不会再触发唤醒。
3. **新增的图片解码路径(OCR 工具 + `view_image` 的 GIF/网格分支)只按文件字节数设限,没有像素总数上限**:20MB 的 PNG/GIF 头就能声明 65535×65535,`image.Decode` 直接按声明分配十几 GB,进程 OOM 即闪退(是上一轮 P2-37 `decodeDIB` 的同类问题在新代码里重现)。

## 2. 问题清单

### [P1] 对话快照的 `.bak` 备份从未被创建,`LoadConversation` 的「损坏回读备份」是不可达代码

- **位置**:`git.go:461-483`(`writeConvSnapshot`)、`git.go:534-541`(`LoadConversation`)、对照 `settings.go:648`、`workspace.go:201`、`snapshot_atomic_test.go:123`
- **分类**:数据一致性(兼:文档不符 / 测试缺口)
- **现象**:主文件用 `atomicWriteFile` 写,但写完不保留上一版;全仓只有 `LoadConversation` 读 `snapPath+".bak"` 这一处引用(另外两处 `.bak` 都是别的东西:设置、工作区索引)。`snapshot_atomic_test.go` 用 `os.WriteFile` 手工造了 `.bak` 才让回读用例通过。
- **证据**:
  ```go
  // git.go:461-482 writeConvSnapshot(节选):唯一的落盘动作就是写主文件
  	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
  		return err
  	}
  	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: savedAt, Messages: messages}
  	data, err := json.MarshalIndent(snap, "", "  ")
  	if err != nil {
  		return err
  	}
  	return atomicWriteFile(snapPath, data, 0o644) // 没有 .bak

  // git.go:534-541 LoadConversation
  	var snap ConvSnapshot
  	if err := json.Unmarshal(data, &snap); err != nil {
  		ctxlog.Emit(convId, "conv_snapshot_corrupt", map[string]any{"bytes": len(data), "err": err.Error()})
  		log.Printf("对话快照 %s 解析失败(%v),尝试回读备份", filepath.Base(snapPath), err)
  		if bak, ok := readConvSnapshotFile(snapPath + ".bak"); ok {
  			ctxlog.Emit(convId, "conv_snapshot_recovered", map[string]any{"from": "bak"})
  			return bak
  		}
  		return ConvSnapshot{} // 生产路径必然走到这里
  	}
  ```
- **为什么是问题**:`git blame` 显示 `git.go:480-482`(改成原子写)与 `git.go:534-541`(回读 `.bak`)都出自 `49226f8 fix(io): 快照与设置原子写、同对话写锁与坏文件回读（R27）`。同一个提交里,设置侧(`settings.go:648`)与索引侧(`workspace.go:201`)都补上了「写前先把旧文件拷一份 `.bak`」,快照侧只补了读。后果链:快照损坏(磁盘满、杀软占用、断电、手工编辑)→ `LoadConversation` 记一条 ctxlog 后返回空快照 → 前端把它当空对话展示 → 用户随便做一次操作触发 `SaveConversation`/`CommitWorkspace` → `snapshotHasMessages` 对损坏文件返回 `false`(解析失败),**空快照守卫也不生效** → 新内容覆盖掉唯一的历史文件。**本来「可恢复的损坏」变成「永久丢对话」**。而且 AGENTS.md 里明写着「损坏回落 `.bak`」,`49226f8` 的提交信息也自称「快照…坏文件回读」,`snapshot_atomic_test.go:110-135` 又用手工造的 `.bak` 把这条保证测成了绿的 —— 三处都让人以为它已经生效。顺带:`deleteWorkspaceData` 删快照时若真存在 `.bak` 也不会清(孤例,一并处理)。
- **置信度**:高(全仓 `grep '\.bak'` 只有 37 条,生产侧写点只有 settings / workspace 索引两处;`git blame` 确认两段代码同属 R27)。
- **建议**:在 `writeConvSnapshot` 里 `atomicWriteFile` 之前加三步:主文件存在 → 复制到 `snapPath+".bak"`(或直接把上一版 rename 过去);`.bak` 只在主文件**解析成功**时才更新,避免把损坏内容备份成「上一版」;`deleteWorkspaceData` 一并删 `.bak`。同时把 `TestLoadConversationCorruptFallsBackToBak` 改成先调 `writeConvSnapshot` 两次产生真实 `.bak`,再破坏主文件 —— 否则用例永久失去意义。

### [P2] 协同:`collabStart` 先销账未读来信、后抢运行权,并发唤醒时静默丢消息

- **位置**:`collab_run.go:444-462`
- **分类**:数据一致性 / 并发安全
- **现象**:`m.unreadFor()`(把该 agent 的未读来信标记 `Read=true` 并落盘)在 `m.beginRunGuarded()`(带状态守卫的运行权获取)之前执行;而 `beginRunGuarded` 失败时函数直接 `return false, nil`。
- **证据**:
  ```go
  // collab_run.go:444-462
  	// 取走未读来信作为本轮的输入;没有来信时首轮用派单原话,之后的轮次无事可做
  	msgs := m.unreadFor(mainConv, agentId)      // ① 已标记已读并写盘
  	prompt := renderCollabInbox(m, mainConv, msgs)
  	if prompt == "" {
  		if len(v.Turns) == 0 {
  			prompt = v.Task
  		} else {
  			return false, nil
  		}
  	}
  	if !m.beginRunGuarded(mainConv, agentId, "开始分析") { // ② 可能抢不到
  		if cur, ok := m.get(mainConv, agentId); ok && cur.Status == collabStatusStopped {
  			return false, fmt.Errorf("协同 agent %s 已销毁", cur.Name)
  		}
  		return false, nil   // ③ 来信已被销账,但从未进入 Turns/模型输入
  	}
  ```
- **为什么是问题**:`collabStart` 的调用点分散在多个 goroutine —— `agent_send`/`agent_retry` 工具(主对话的工具循环 goroutine)、`agent_spawn`、`collabRun` 收尾的 `hasUnread → collabStart`、前端 `CollabSendUser` → 全部可能在毫秒级窗口内并发进入。①→②之间还要读设置、解析工作区、写盘(⚠️含一次磁盘写),窗口不小。输掉竞争的那次已经把消息销账,赢的那次拿不到(它可能在 ① 之前就取走了空列表,于是只能用 `v.Task` 起首轮),而且 `hasUnread` 此后为 false,收尾不会再唤醒 → **用户/主对话发出的来信(尤其是 `agent_send` 的引导)对模型永久不可见,面板上还显示「已读」**。与上一轮 P2-1(引导注入成功后 `markRead`)不是同一处,但同属「销账时机早于交付成功」这一类。
- **置信度**:中(代码顺序确切无误;需复核的是「两条触发路径能否真在同一窗口内并发」——最快办法是把 ① 移到 ② 之后再看是否有用例变红,或直接在 `unreadFor` 与 `beginRunGuarded` 之间插 `time.Sleep(50ms)` 后并发调两个 `CollabStart`,看是否丢信)。
- **建议**:把顺序改成「先 `beginRunGuarded` 抢到运行权 → 再 `unreadFor` 取信 → 取不到信且 `Turns` 非空时回滚状态并返回」。若担心「抢到运行权却无话可说」的空跑,可在 `beginRunGuarded` 成功后立刻在同一把锁内复查 `hasUnread || len(Turns)==0`,再决定是否 `unreadFor`,失败则把状态退回原值。

### [P2] `RefreshMCP` 与后台心跳共用 `refreshMu`,但心跳**全程持锁做网络 IO**:打开设置页/启停 MCP 会挂住几十秒到两分钟

- **位置**:`mcp.go:181-183`(`RefreshMCP`)、`mcp.go:397-482`(`ensureConnections`,持锁到 399 的 `defer`)、`mcp.go:363`(ping 10s)、`mcp.go:505`(connect 30s);前端触发点:`frontend/src/composables/useSettingsScan.ts:82-85`(打开设置页 → `autoScan(true)`)、`frontend/src/components/SettingsModal.vue:624-639`(启停/增删 MCP → `reconnectMCP`,期间 `mcpBusy` 把开关置灰)
- **分类**:并发安全 / 挂起
- **现象**:注释明确说「连接过程在锁外执行(每 server 最长 30s),不阻塞 agent 工具循环」—— IO 确实挪出了 `mcp.mu`,但整段 Ping 循环 + 逐个 `connectServer` 仍整体持 `refreshMu`;而前端可调的 `RefreshMCP` 取的正是同一把锁。
- **证据**:
  ```go
  // mcp.go:181-183
  func (a *App) RefreshMCP() []MCPStatus {
  	a.mcp.refreshMu.Lock()
  	defer a.mcp.refreshMu.Unlock()

  // mcp.go:397-399 + 444-473
  func (a *App) ensureConnections() {
  	a.mcp.refreshMu.Lock()
  	defer a.mcp.refreshMu.Unlock()
  	...
  	// 心跳阶段(锁外网络 IO)—— 只是不持 mcp.mu,仍持 refreshMu
  	for _, t := range targets {
  		pingCtx, cancel := context.WithTimeout(context.Background(), mcpPingTimeout)
  		err := t.conn.client.Ping(pingCtx)
  		...
  	}
  	for _, task := range toReconnect {
  		conn := a.mcp.connectServer(context.Background(), task.sc) // 30s/个
  ```
- **为什么是问题**:`autoReconnectLoop` 每 60s 调一次 `ensureConnections`。只要有一个 HTTP/stdio server 处于「连不上」或「半死不响应」状态,这个后台 goroutine 就会持锁 `N×30s`(已连上的还要各 `10s` ping)。前端**打开设置页**就调 `autoScan(true)` → `RefreshMCP`(`useSettingsScan.ts:66-85`),启停任一 MCP server 也会走同一条链路(`SettingsModal.vue:633-639`,期间 `mcpBusy` 把开关置灰);该 RPC 没有超时、不可取消,只能干等。N=3 且全部不可达时最坏 ≈ 2 分钟,界面停在「重连中」。注意同页的定时静默扫描走的是 `MCPStatusList`(只取 `mcp.mu`、不做 IO,`mcp.go:260-273`),不受影响 —— 所以现象是「一开设置页就卡一次,之后轮询正常」。
- **置信度**:高(代码路径确定;实际等待时长取决于 server 数量与健康度)。
- **建议**:把 `ensureConnections` 的锁拆成两段:锁内只做「快照 + 摘除」,IO 阶段不持 `refreshMu`(用 per-server 的 `connecting` 标志防重复连接);或给后台心跳用 `TryLock`,`拿不到就跳过本轮`(心跳错过一轮无害),保证前端 `RefreshMCP` 永远能立刻拿到锁。另外给 `RefreshMCP` 加 ctx 超时。

### [P2] 新增/改造的图片解码路径只限字节数、没有像素上限:一张 20MB 内的小图就能让进程 OOM 闪退

- **位置**:`ocr_tool.go:97-121`(新增 OCR 工具)、`vision_budget.go:186-207`(`view_image` 的 GIF/网格分支)、常量 `imageattach.go:23`(`maxImageBytes = 20 << 20`);同类问题上一轮已记为 P2-37(`clipboard_bitmap.go` 的 `decodeDIB`)
- **分类**:输入校验 / 崩溃
- **现象**:两处都只检查「文件字节数 ≤ 20MB」,然后直接 `image.Decode()`;OCR 还会再开 `image.NewNRGBA(w,h)` + `make([]uint32, w*h)` 两份全尺寸缓冲。没有用 `DecodeConfig` 的 `cfg.Width×cfg.Height` 做事前否决。
- **证据**:
  ```go
  // ocr_tool.go:97-121
  	if info.Size() > maxImageBytes {
  		return "", fmt.Errorf("图片超过 %d MB 上限", maxImageBytes>>20)
  	}
  	f, err := os.Open(full)
  	if err != nil {
  		return "", err
  	}
  	img, _, decErr := image.Decode(f)   // 按文件头声明的宽高分配
  	_ = f.Close()
  	...
  	b := img.Bounds()
  	w, h := b.Dx(), b.Dy()
  	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h)) // 再 4B/px
  	pix := make([]uint32, w*h)                      // 再 4B/px

  // vision_budget.go:186-207
  	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
  	...
  	sw, sh := cfg.Width, cfg.Height
  	if sw <= 0 || sh <= 0 {
  		return preparedImage{}, fmt.Errorf("图片尺寸无效")
  	}
  	if mt == "image/gif" || grid.Enabled {
  		img, _, err := image.Decode(bytes.NewReader(data)) // 只用 cfg 拿尺寸,不做上限判定
  ```
- **为什么是问题**:GIF 的 10 字节头就能声明 65535×65535,一张纯色大尺寸 PNG 压缩后在 20MB 限额内不过几百 KB。`image.Decode`(标准库 `image/gif`、`image/png` 解码器)会按声明尺寸 `NewRGBA` 分配 65535×65535×4 ≈ 17GB 缓冲,Go 运行时直接 `fatal error: runtime: out of memory` —— 桌面应用的表现为**毫无提示的闪退**(`safeGo` 兜不住 OOM,它不是 panic)。OCR 路径更敏感:即使尺寸合法(如 20000×20000 的海报 PNG)也要 `解码图 + NRGBA + []uint32` 三份,约 2.4GB。注意上一轮已经因为 `decodeDIB` 记过同类问题(P2-37),说明「图片入口必须有像素上限」应当成为一条统一约束,而不是逐处补。
- **置信度**:中(机制确定;触发需要「尺寸异常大而体积小」的图片进到工作区并被模型/用户交给 `ocr`/`view_image`。正常截图/照片不会触发。)
- **建议**:在 `imageattach.go` 旁边定义一个 `maxImagePixels`(建议 ≤ 50M 像素,**解码前**用 `DecodeConfig` 判定,`sw*sh > maxImagePixels` 直接拒绝并给出「请先缩小图片」的可操作提示),`ocr_tool.go`、`vision_budget.go`、`clipboard_bitmap.go`(已有字节上限的同族输入)统一走这个 helper。OCR 侧还可以把 `pix` 换成复用缓冲,避免同一张图峰值三份。

### [P2] ACP:`conn.notify` 被请求 goroutine 无同步写、读循环无同步读(数据竞争)

- **位置**:`acp/rpc.go:156-164`
- **分类**:并发安全
- **现象**:处理 `prompt` 这类请求的 goroutine 在回包失败时直接 `c.notify = nil`;读循环(同一 `conn`)在 `case f.Method != ""` 分支读 `c.notify` 两次(判空 + 调用),两者之间没有任何同步手段(没有 mutex、没有 atomic)。
- **证据**:
  ```go
  // acp/rpc.go:146-164
  		c.wg.Add(1)
  		go func() {
  			defer c.wg.Done()
  			var result any
  			var rpcErr *RPCError
  			if c.handler == nil { ... } else {
  				result, rpcErr = c.handler(ctx, f.Method, f.Params)
  			}
  			if err := c.reply(f.ID, result, rpcErr); err != nil {
  				// 回包失败通常意味着对端已断开,读循环随后也会退出
  				c.notify = nil        // ← 写:请求 goroutine
  			}
  		}()
  	case f.Method != "":
  		if c.notify != nil {          // ← 读:读循环 goroutine
  			go c.notify(f.Method, f.Params)
  		}
  ```
- **为什么是问题**:Go 内存模型下这是无同步的跨 goroutine 读写,`-race` 必报;func 值是两个 word,撕裂读在极端情况下会让 `go c.notify(...)` 拿到不配对的 code/closure 指针 → 调用即崩(ACP 模式下等于直接断连)。另外语义上也不对:一次回包失败就把 `notify` 整个清空,之后**所有** `session/cancel` 通知都不再被处理(那个 agent 回合停不下来)。
- **置信度**:高(代码即证据;需要回包失败才触发,所以实际概率低 —— 但「ACP 客户端下无法取消」这条后果本身独立成立)。
- **建议**:给 `conn` 加一把 `sync.RWMutex`/`atomic.Pointer` 保护 `notify`(以及 `handler`,虽然它只在 serve 之前赋值);判空与调用之间取值一次存局部变量。回包失败时如需快速停止,应该改成一个 `closed atomic.Bool` 让读循环退出,而不是把通知入口置空。

### [P2] 用户自定义提示词等写点仍是非原子写(上一轮归入 P3,本轮建议提级)

- **位置**:`promptstore.go:553`(用户提示词 `prompts/default.md`)、`skill.go:192`(技能落地)、`memory.go:111/125/158/235`(上一轮 P2-6)、`compact_segments.go:233/250`
- **分类**:数据一致性
- **现象**:这些写点都是裸 `os.WriteFile`(先截断再写),没有 tmp+rename,也没有 `.bak`;`file_write.go:21` 的 `atomicWriteFile` 已经存在却没被它们使用。
- **证据**:
  ```go
  // promptstore.go:540-558 writePromptOverrideDocs(节选)
  func writePromptOverrideDocs(docs map[string]string) error {
  	path, err := promptOverridePath()
  	if err != nil {
  		return err
  	}
  	...
  	if err := os.WriteFile(path, []byte(serializePromptDoc(docs)), 0o644); err != nil {
  		return fmt.Errorf("写入自定义提示词文件失败: %v", err)
  	}
  	invalidatePromptOverrideCache()
  	return nil
  }
  ```
- **为什么是问题**:`prompts/default.md` 是**用户自己写的全部提示词**。上一次审查把它归进 P3「其余非原子写盘点」,但它与 `paste_text.go`/`window_image.go` 这类临时文件不同:这是用户数据、体量在几十 KB 量级、写入时会先 truncate(此时文件长度为 0),杀进程/断电落在这一瞬间就整份丢掉,且回落逻辑只能回落到内置默认(`promptText` 解析失败即回落),用户自写的所有内容从此没有了、也没有任何备份。设置与索引都已经是「原子写 + `.bak`」,这里的差距是被漏掉而不是取舍。
- **置信度**:高(写点与后果都确定;定级可在 P2/P3 之间讨论,我按「用户数据 + 无备份 + 已有原子写工具」「与已修项同批次被漏掉」定 P2)。
- **建议**:`writePromptOverrideDocs` / `skill.go` 的落地写点直接换 `atomicWriteFile`(一行改动);`prompts/default.md` 建议同时复用设置的 `.bak` 模式(它只有一份,损坏后连手工恢复的素材都没有)。`compact_segments.go:250` 的 `segments.json` 同理。

### [P3] 合并流式事件时持**全局** `streamBatchMu` 调用 `runtime.EventsEmit`

- **位置**:`stream.go:63-78`、`stream.go:89-101`、`stream.go:105-117`
- **分类**:并发安全 / 挂起(置信度低)
- **现象**:`flushStreamDeltas` 与 `emitStream` 都是「先拿全局 `streamBatchMu`,在锁内循环 `emitStreamNow`」;`emitStreamNow` 里调 `runtime.EventsEmit`。这把锁同时是 `bufferStreamDelta` 的入口,跨所有对话、所有请求共享。
- **证据**:
  ```go
  // stream.go:63-77
  func (a *App) flushStreamDeltas(reqId string) {
  	streamBatchMu.Lock()
  	b := streamBatches[reqId]
  	if b == nil { streamBatchMu.Unlock(); return }
  	delete(streamBatches, reqId)
  	if b.timer != nil { b.timer.Stop() }
  	for i := range b.items {
  		a.emitStreamNow(b.items[i])   // → runtime.EventsEmit(锁内)
  	}
  	streamBatchMu.Unlock()
  }
  ```
- **为什么是问题**:如果 `EventsEmit` 在 WebView 未就绪/前端主线程卡死时会阻塞(Wails v2 的具体行为需复核),这把全局锁会把**所有对话**的 `text_delta` / `done` / `error` 全部堵住,`bufferStreamDelta`(增量入口)也一起堵,引擎的发事件协程随之停摆 —— 表现为整个界面卡死且无法自愈。上一轮同类的 `mcp.mu` 锁内 `Close()` 就是被定为 P2 的;这里我只给 P3 + 低置信度,因为**没有验证 Wails `EventsEmit` 是否真的会阻塞**。
- **置信度**:低(需确认:① Wails v2.15 `runtime.EventsEmit` 在 WebView 未加载 / 前端不消费时是阻塞还是投递即返回;② 有无锁内重入 `emitStream` 的路径 → 若有,sync.Mutex 非重入即死锁。)
- **建议**:把顺序改成「锁内只做 `delete + 取走 items`,锁外发事件」(`flushStreamDeltas` 已经在锁内 `delete` 了,只需把 `for` 循环挪到 `Unlock()` 之后;顺序性由 `emitStreamNow` 里的 `seqMu` + 全局递增 seq 兜住,不影响现有「seq 单调」的不变式)。

### [P3] ACP `Prompt`:`ctx.Done()` 之后 select 不再阻塞,退化为 100% CPU 忙等

- **位置**:`acp_bridge.go:357-369`
- **分类**:资源利用 / 边界
- **现象**:三路 select 里 `case <-ctx.Done()` 一旦就绪就是永远就绪(已关闭 channel),循环每一轮都会随机命中它,反复调 `StopStream` 并空转;没有 `break loop` 也没有 `default` 限速。
- **证据**:
  ```go
  // acp_bridge.go:357-369
  loop:
  	for {
  		select {
  		case ev := <-sink:
  			if reason, terminal := h.handleEvent(s, c, ev); terminal { stopReason = reason; break loop }
  		case <-ctx.Done():
  			// 连接断开:停掉这一轮,继续把事件排空,否则引擎会卡在发事件上
  			h.app.StopStream(reqId)
  			canceled = true
  		case <-done:
  ```
- **为什么是问题**:ctx 只在 serve 读到 EOF/关停时取消,之后 `serve` 最多再等 `wg` 10s(`acp/server.go`)就返回并退出进程,所以最坏是「退出前空转 10 秒、占满一核」。不影响正确性(事件仍在被排空)。属于边界瑕疵。
- **置信度**:高(逻辑确定;严重度低是因为被 10s 上限兜住)。
- **建议**:`ctx.Done()` 分支加一个局部标志(`if !canceled { StopStream; canceled = true; ctxDone = nil }` 把该 case 变成永不就绪,即经典「nil channel 禁用一个 case」写法),既保留排空语义又消除忙等。

### [P3] `PayloadBytes` / `estimateJSONSize` 漏算 JSON 的 HTML 转义,20MB 体量护栏最多低估 6 倍

- **位置**:`agent/context.go:339-365`、`agent/context.go:368-389`
- **分类**:错误处理 / 边界
- **现象**:`jsonStringSize` 只把 `" \ \n \r \t \b \f` 与 `<0x20` 按转义后长度算,其余字节一律 1 字节;而 `json.Marshal` 默认 `SetEscapeHTML(true)`,会把 `<` `>` `&` 各写成 `\u003c` 这类 6 字节序列。`maxRequestPayloadBytes = 20MB` 就建立在这个估算上。
- **证据**:
  ```go
  // agent/context.go:349-365
  func jsonStringSize(s string) int {
  	n := 2 // 两侧引号
  	for i := 0; i < len(s); i++ {
  		b := s[i]
  		switch b {
  		case '"', '\\', '\n', '\r', '\t', '\b', '\f':
  			n += 2
  		default:
  			if b < 0x20 {
  				n += 6 // \u00XX
  			} else {
  				n++
  			}
  		}
  	}
  	return n
  }
  ```
- **为什么是问题**:工具结果/文件内容是 HTML、JSX、XML、含大量 `&&` 的代码时,估算值只有真实值的一半乃至六分之一 → 本该在 20MB 触发的「内联媒体护栏」不触发,真实请求体可能到上百 MB 才被上游 413 拒绝。不是崩溃,但这条护栏的效力在这个场景下基本失效,而它存在的唯一理由就是防上游拒收。
- **置信度**:高(byte-level 计算与 `encoding/json` 行为都确定)。定级 P3 是因为后果只是「护栏漏放」。
- **建议**:给 `jsonStringSize` 的 `default` 分支补 `case '<', '>', '&': n += 6`(与 `json.Marshal` 的默认行为对齐),或统一改用 `json.Marshal` 后取 `len`(只在确实要判定上限时,不塞进每轮热路径)。

## 3. 值得肯定的设计

1. **`atomicWriteFile` + `.bak` + 空快照守卫这条组合本身是对的**:`writeConvSnapshot` 拒绝「空载荷覆盖非空快照」,`settings.go:322-345` 用「先拷 defaults 再 unmarshal」回读 `.bak` 以保住缺字段(不是简单返回零值),`workspace.go:98-201` 的索引也走严格解析 + `.bak`。问题只是快照侧漏了写 `.bak`,机制本身值得保留。
2. **「锁内不做 IO」的收敛趋势明显**:`ensureConnections` 把 Ping/connect 挪到 `mcp.mu` 外、`closing`/`doomed` 连接统一锁外 `closeMCPConn`、`collab.go` 的 `inject`/`logHook`/`save` 都安排在线外 —— 上一轮的 P2-4 修得很干净;只剩 `refreshMu` 粒度没一起拆(见上 P2)。
3. **协同运行的收口很扎实**:`collabRun` 用 `closed` 标志 + `defer` 保证「无论正常结束/panic/被 stop」都能 `endRun` 并落 `error` 态;`beginRunGuarded` 把「运行态先落、再宣告 status」的顺序写进注释(`collab_run.go:454-457`);`safeGo` 带 scope 名字,panic 日志能直接定位到哪个 agent。
4. **`plan` 工具的读-改-写有互斥 + 原子落盘 + 宽容解析**:`planToolMu` 串行化 `set/check` 的读改写(`plan_tool.go:116-117`),落盘走 `atomicWriteFile`(`plan_tool.go:195/235`);`plan.go` 的解析器对半角/全角冒号、粗体、无编号条目都做了容错,并明确「认不出就跳过,不报错」—— 面板不该比对话本身更容易坏,这个取向是对的;`renderPlanMarkdown` 还专门处理了「手工编辑出的无编号条目不能被写成 `1: …`,否则多次勾选后文本不断变长」这种二次污染。
5. **流式事件有全局单调 `seq` + 增量合批但保序**:`emitStream` 对非增量事件「先冲出同请求的累积增量再发本事件」(`stream.go:89-101`),`emitStreamNow` 统一分配全局 `seq`,使得合批后的重放顺序仍可重建;`emitHook` 存在时自动退回逐条即时派发,测试可观测性没被性能优化破坏。

## 4. 复核请求(给二次校验者)

1. **P1 `.bak` 死代码** — 复核点:生产代码里是否真有地方给 `conversations\<id>.json` 造备份(我 `grep '\.bak'` 全仓只有 37 条命中,生产侧写点只落在 `settings.go:648` 与 `workspace.go:201`)。最快验证:`git grep -n 'snapPath' -- '*.go'`,若 `snapPath+".bak"` 只出现在读侧即成立;若要实证后果,把 `appDir` 指到临时目录,写两份对话后手工截断主文件,再走一次 `LoadConversation` → `SaveConversation`,看历史是否被覆盖(别在真实 `%AppData%\Felix` 上做)。
2. **P2 collab 未读销账时机** — 复核点:两条 `collabStart` 触发路径能否真在同一窗口并发,以及我描述的丢信后果是否成立。最快验证:在 `collab_run.go:445` 与 `457` 之间临时插 `time.Sleep(50*time.Millisecond)`,同时开两个 goroutine 各调一次 `collabStart(mainConv, agentId)`(agent 里先留一条未读来信),看是否出现「消息 Read=true 但 Turns 里没有它」。
3. **P2 `refreshMu` 长阻塞** — 复核点:超时数值与持锁范围(10s ping / 30s connect 是否就是实际路径),以及前端触发链(我已确认是「打开设置页 → `autoScan(true)` → `RefreshMCP`」与「启停 MCP → `reconnectMCP`」两条)。最快验证:配一个 `type: "http"` 指向不可达端口的 MCP server,打开设置页计时看 `mcpStatus` 何时落地(`mcpBusy` 置灰期间就是持锁时长)。
4. **P2 图片像素上限** — 复核点:`image.Decode` 是否真按文件头声明分配(标准库 `image/gif`/`image/png` 行为),以及是否已有我没找到的全局像素护栏。最快验证:`go doc image/png` 无相关限制;造一张 `65535×1` 的 GIF 看 `DecodeConfig` 返回值;再搜一遍 `Width*Height` / `cfg.Height`(我搜出来只有 `vision_budget.go` 的网格绘制用)。
5. **P2 ACP `notify` 竞争** — 复核点:`c.notify` 的写点是否只有 `acp/rpc.go:158`(我 grep 到两处读、一处写)。最快验证:`go test -race ./acp` + 造一个 `reply` 失败的 conn(把 writer 换成立即返回 error 的 io.Writer),并发投一行通知,看 race detector 是否报。
6. **P3 全局 `streamBatchMu` 内 `EventsEmit`** — 复核点:**Wails v2.15 `EventsEmit` 会不会阻塞**。最快验证:读 `go doc`/源码 `wails/v2/pkg/runtime.EventsEmit`,看它是同步写 WebView2 还是投递到 channel;若无阻塞语义,这条可以直接降为「不需要改」。
7. **上一轮修复的复核口子(我顺手验证到位的几项)** — `mcp.mu` 内不再有 `Close()`(已挪到 `closeMCPConn` 锁外,`mcp.go:440-466`)、索引已「原子写 + `.bak`」(`workspace.go:194-205`)、`commitDirty` 已变成按对话精确路径 + 忽略规则复筛(`git.go:675-689`)。这三项我确认修到位,可以回填修复记录的验证状态。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 1 |
| P2 | 5 |
| P3 | 3 |
