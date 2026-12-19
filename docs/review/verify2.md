# 代码审查报告 · 二次校验(第二轮)

> 工作区:`C:\Users\Easecat\Desktop\Projects\bee-llm-chat`,基线 HEAD `5349b48`
> 校验对象:`docs/review/raw2/stability.md`(1 P1 / 5 P2 / 3 P3)、`docs/review/raw2/ui.md`(4 P2 / 13 P3)、`docs/review/raw2/perf.md`(4 P2 / 3 P3)
> 校验方式:全部 P1 与全部 P2(共 14 条)逐条重新打开源码独立核实;P3 抽查 3 条;另复核主线机械检查 2 条
> 只读:除本文件外未新建/修改任何文件;未执行 `wails build`、未启动 dev server、未改源码

## 0. 方法与本轮新增的核实手段

- 所有「位置」都是我**自己**在当前工作树里读到的行号,不沿用原报告的行号(有差异已在条目里指出)。
- 除静态阅读外本轮额外做了三件只读取证:
  1. **构建产物反证**:直接统计 `frontend/dist/assets/index-DmZk6oHU.css`(2026-12-19 09:32 构建)里是否存在对应选择器(`.text-danger{` 0 次 / `.bg-app{` 0 次 / `.bg-input{` 0 次,而 `.text-status{` 与 `.text-success{` 各 1 次)。
  2. **标准库/OOM 取证**:读本机 `GOROOT = C:\Users\Easecat\Application\Go`(go1.27.0)的 `image/png/reader.go:457/487`(按 IHDR 声明尺寸 `image.NewRGBA/NewRGBA64`)、`image/gif/reader.go:490-520`(按帧描述符 `image.NewPaletted`),确认「解码前就按声明尺寸分配」。
  3. **Wails 源码取证**:读 `go.mod` 指定的 `wails/v2@v2.15.0` 与 `go-webview2@v1.0.22`,确认 `EventsEmit` 的阻塞语义(见 §3 第 2 条,推翻了原 P3)。
  4. **门禁实测**:按 `scripts/check.ps1` 的 LF 归一化口径重跑 gofmt 比对(结果只有 1 个文件)、直接跑 `golangci-lint run ./...`(1 issue)。
  5. **量级实测**:用 node 复刻 `tickTitle` 的成本(见 PF2),不再依赖估算。

## 1. 裁定汇总表

| 编号 | 原标题(截短) | 原定级 | 我的裁定 | 建议定级 |
| --- | --- | --- | --- | --- |
| S1 | 对话快照 `.bak` 从未被创建,损坏回读是死代码 | P1 | **确认** | P1 |
| S2 | `collabStart` 先销账未读来信、后抢运行权 | P2 | **确认** | P2 |
| S3 | `RefreshMCP`/心跳共用 `refreshMu` 且全程持锁做网络 IO | P2 | **确认** | P2 |
| S4 | 新增图片解码路径无像素上限(OOM 闪退) | P2 | **确认** | P2 |
| S5 | ACP `conn.notify` 无同步写/读(数据竞争) | P2 | **部分成立**(竞争成立;"func 值撕裂崩溃"不成立) | P3 |
| S6 | 用户提示词等写点仍是非原子写 | P2 | **确认** | P2(下沿) |
| U1 | 5 个 Tailwind 颜色类指向不存在的令牌 | P2 | **确认** | P2 |
| U2 | `Toast` 用 `watch` 比对文案:重复文案不弹 | P2 | **确认** | P2 |
| U3 | 「忙」有两套口径:队列头文案为假、停止无入口 | P2 | **部分成立**(「队列头文案为假/点发送仍卡在队列」不成立) | P3 |
| U4 | 导航刻度列 `opacity:0` 但可被 Tab 聚焦 | P2 | **确认** | P2 |
| PF1 | 模板内联箭头 props 导致每帧整棵组件树重渲染 | P2 | **部分成立**(内联箭头只额外拖累 TopBar;App/Sidebar/ChatPane 每帧重渲染另有原因) | P3 |
| PF2 | 位置指示器每帧为每根刻度重算整条消息标题 | P2 | **确认**(实测 ~2.2ms/帧,40 刻度) | P2 |
| PF3 | 一次回复收尾把整份快照写两遍 | P2 | **确认** | P2(下沿) |
| PF4 | 设置页逐键 `SaveConfig`(2 fsync + 2 DPAPI/键) | P2 | **确认**(上轮 P2-30 未修,非本轮新发现) | P2 |
| M1 | 机械检查:settings.go gofmt 不合规 | — | **确认**(全仓唯一) | 门禁项 |
| M2 | 机械检查:`fillMissingPromptVars` 未使用 | — | **确认**(lint 仅此 1 条) | 门禁项 |

**计数**:确认 11 / 部分成立 3 / 降级 0(另 3 条「部分成立」均建议降为 P3)/ 升级 0 / 推翻 0;14 条里**没有**一条被整体推翻,但有 3 条的核心论断须改写(见 S5、U3、PF1)。

## 2. 逐条裁定(P1 + P2)

---

### S1 [原 P1] 对话快照的 `.bak` 备份从未被创建,`LoadConversation` 的「损坏回读备份」是不可达代码

**裁定:【确认】,建议定级 P1。** 原报告的事实链我逐环复核,全部成立;唯一需要补的是「触发概率」这一层。

- **我核对的代码**:
  - `git.go:461-483` `writeConvSnapshot`:唯一落盘动作是 `atomicWriteFile(snapPath, data, 0o644)`(:482),**没有任何地方把上一版拷成 `.bak`**;`os.MkdirAll` 在 :471。
  - `git.go:534-541` `LoadConversation`:解析失败 → `ctxlog.Emit("conv_snapshot_corrupt")` → `readConvSnapshotFile(snapPath + ".bak")`(:537)→ 失败 `return ConvSnapshot{}`(:541)。
  - 全仓 `git grep '\.bak' -- '*.go'` 的**写点**只有两处:`settings.go:648`(`atomicWriteFile(filepath.Join(dir, settingsBackupFile), old, …)`)、`workspace.go:201`(`atomicWriteFile(idx.path+".bak", old, …)`)。快照侧只有读点(`git.go:537`),**没有对应写点**。
  - `snapshot_atomic_test.go:110-138` 用 `os.WriteFile(snapPath+".bak", valid, …)`(:123)手工造备份,所以这条用例永远绿、永远测不到「生产路径不产备份」。
  - `git.go:431-444` `snapshotHasMessages`:主文件解析失败即 `return false`(`:439-441`),**空快照守卫在损坏场景下不生效**。
  - `workspace.go:606-608` 删对话只 `os.Remove(snapPath)`,不会清 `.bak`(所以真加了 `.bak` 还记得补这里)。
- **依据**:`git blame` 确认 `git.go:482`(改原子写)与 `git.go:534-541`(加回读)同属 `49226f8 fix(io): …（R27）`,而同一提交里设置/索引两侧都补了「写前留存 `.bak`」,只有快照侧补了读。即 R27 是**半修**,`AGENTS.md` 写的「损坏回落 `.bak`」目前不成立。
- **对原报告的补充/校正(两点)**:
  1. 报告说「用户随便做一次操作触发 `SaveConversation` 就覆盖」——**启动时不会自动覆盖**:`useChatStore.loadOne` 在纯读盘恢复分支登记 `lastSavedRef.set(id, loadedConv)`(`useChatStore.ts:157`),所以「启动即把空对话写回磁盘」这条链**已被前一轮的 `lastSavedRef` 机制挡掉**。真正会丢数据的动作是「用户在该对话里发一条消息 / 触发 `CommitWorkspace`」——可见性差,但链条仍然成立。
  2. 触发概率因 `atomicWriteFile`(tmp + fsync + rename,`file_write.go:21-58`)**大幅下降**:磁盘满、杀软占用、断电都不再过半截文件。剩下的是磁盘/FS 损坏、外部工具改坏、手工编辑。所以这条的严重度主要落在「**承诺的安全网是死代码 + 测试给出虚假保障**」,而不是「高频数据丢失」。据此我仍建议维持 P1(数据不可逆 + 一行修复 + 测试会立刻变红),但应把上面这句写进修复说明,免得下一轮误判「P1 靠概率支撑」。
- **最快验证方法**:`git grep -n 'snapPath' -- '*.go'` 看 `.bak` 是否只出现在读侧;要实证后果,在 `isolateAppData` 的测试环境里先 `SaveConversation` 两次、`Truncate(snapPath, 10)`、再 `LoadConversation` → 必得空对象(不会回读,因为根本没有 `.bak` 文件)。

---

### S2 [原 P2] 协同:`collabStart` 先销账未读来信、后抢运行权,并发唤醒时静默丢消息

**裁定:【确认】,建议定级 P2。**

- **我核对的代码**:`collab_run.go:444-462`。顺序确实是 `unreadFor`(:445)→ `renderCollabInbox`(:446)→ `beginRunGuarded`(:457)→ 失败则 `return false, nil`(:461)。`unreadFor` 是「取走即销账」:`collab.go:573-591` 里 `msg.Read = true`(:582)并 `m.saveLocked`(:588)。`beginRunGuarded` 已在 `collab.go:639-663` 校验 `stopped/done/running`(:648)。
- **并发可达性(我补的证据)**:`collabStart` 的入口彼此**不在同一 goroutine**——Wails RPC `CollabSendUser`(`collab_api.go:48`)、`CollabRetryAgent`(:70)每次调用各起一个 goroutine;`collabRun` 收尾的再唤醒(`collab_run.go:562`)在引擎回调 goroutine;工具层的 `CollabStart`(:567)。所以「用户连点两次给 agent 发消息」+「本轮恰好跑完触发 :562 再唤醒」就足以重叠,窗口里还有 `loadSettings`/`workspaceFor`(纯 IO)。
- **后果成立**:输掉竞争的那次已经把 `Read=true` 落盘,内容既没进 `Turns` 也没进模型输入;`hasUnread`(`collab.go:594-604`)此后为 false,`collab_run.go:561` 的再唤醒也不会再触发。面板里那条消息仍可见但显示「已读」——用户会以为 agent 看见了。
- **与上轮的关系**:此段来自 `f3d23afb`(2026-12-12,晚于上轮基线),是本轮新代码带进来的,不是上轮的未修项。
- **最快验证方法**:在 `collab_run.go:445` 与 `:457` 之间临时插 `time.Sleep(50*time.Millisecond)`,两个 goroutine 同时调 `collabStart`(信箱里先留一条未读),断言是否出现「`Mail[i].Read == true` 但 `Turns` 里没有它」。

---

### S3 [原 P2] `RefreshMCP` 与后台心跳共用 `refreshMu`,而心跳全程持锁做网络 IO

**裁定:【确认】,建议定级 P2。**

- **我核对的代码**:
  - `mcp.go:181-183`:`RefreshMCP` 一进门 `a.mcp.refreshMu.Lock()` + `defer Unlock()`;锁内 `a.mcp.connectServer(context.Background(), sc)`(:230),`connectServer` 自带 30s 超时(`mcp.go:503-506`)。
  - `mcp.go:397-399`:`ensureConnections` 同样整段持 `refreshMu`;锁内先 `detachLocked` 快照(:417-439),然后**锁外但仍在 `refreshMu` 内**逐个 `Ping`(`:445-448`,`mcpPingTimeout = 10s`,`mcp.go:363`),再逐个 `connectServer`(`:472-482`,30s/个)。
  - 前端触发点核对无误:`useSettingsScan.ts:66-86`(`startAutoScan` → `autoScan(true)` → `onRefreshMCP()`)、`SettingsModal.vue:276`(打开即 `startAutoScan()`)、`SettingsModal.vue:624-631`(`reconnectMCP`:置 `mcpBusy=true` → `autoScan(true)`)、`:633-639`(启停 MCP 先 `onSave` 再 `reconnectMCP`)。
- **依据**:后台 60s 心跳由 `autoReconnectLoop`(`mcp.go:344-355`)驱;只要有一个 server 处于「已连接但不响应」或「连不上」,`ensureConnections` 就要持锁 `N×10s + M×30s`。期间前端任何一次 `RefreshMCP` 都只能干等(该 RPC 无超时、无取消)。`MCPStatusList`(`mcp.go:260-273`)只取 `mcp.mu`,不受影响——所以现象正是「一开设置页就被挂住一次,之后 5s 轮询正常」。原报告的量级(3 个 server 全不可达 ≈ 2 分钟)与代码一致。
- **补充**:`RefreshMCP` 自身在锁内连 30s×N 是它的本职(手动刷新即可感知),真正的「白等」来自心跳占锁这一段;修法(min 锁内只做快照 + per-server connecting 标志,或心跳用 `TryLock`)确实能让前端 RPC 立刻返回。
- **最快验证方法**:在设置里加一个 `type:"http"` 指向 `http://127.0.0.1:1`(立即 ECONNREFUSED 不算)或指向一个**接受 TCP 但永不响应**的端口,等 60s 心跳进入后打开设置页计时;或直接在 `mcp.go:398` 前后各打一条 `time.Since` 日志看占锁时长。

---

### S4 [原 P2] 新增/改造的图片解码路径只限字节数、没有像素上限

**裁定:【确认】,建议定级 P2(并且必须一次覆盖全部解码点,不止报告列的 2 处——见 §5 新增问题 N1)。**

- **我核对的代码**:
  - `ocr_tool.go:97-121`:只判 `info.Size() > maxImageBytes`(:97,`imageattach.go:23` = 20MB),然后 `image.Decode(f)`(:104),再 `image.NewNRGBA(image.Rect(0,0,w,h))`(:115)+ `make([]uint32, w*h)`(:117)——三份全尺寸缓冲。
  - `vision_budget.go:172-174` 只限字节数;`:187` 用 `DecodeConfig` 拿了 `sw, sh`(:200)**但只做 `<= 0` 校验**(:201-203),`:206-210` 在 `mt == "image/gif" || grid.Enabled` 分支直接 `image.Decode(bytes.NewReader(data))`(:207),没有任何 `sw*sh` 上限判断。
  - 全仓 `git grep 'maxImagePixels|cfg.Width'` 只有 `message_image.go:86/101`(用于 `fitWithin` 缩放参数)与 `vision_budget.go:200`,**没有任何像素总数护栏**。
- **依据(我补的硬证据)**:本机 go1.27 的 `image/png/reader.go:457/487` 在读完 IHDR 后直接 `image.NewRGBA/NewRGBA64(image.Rect(0,0,width,height))`,`image/gif/reader.go:490-520` 按帧描述符 `image.NewPaletted`(只校验帧不超出逻辑屏)。即**分配发生在解码数据之前**,一张几百字节、IHDR 声明 65535×65535 的「PNG」就足以触发 4~17GB 分配 → `fatal error: runtime: out of memory`,不是 panic,`safeGo` 的 `recover` 兜不住,进程直接消失。
- **定级**:维持 P2(需要异常尺寸图片才触发,正常截图/照片不会;但后果是闪退且无提示)。同意原报告「应作为统一约束」的结论——现在有 **3 个** 解码点(见 N1),不是 2 个。
- **最快验证方法**:写一个 100 字节左右的 PNG(魔数 + IHDR 宽高 = 0xFFFF、无 IDAT),放进工作区,在测试里直接调 `runOCRTool`/`prepareViewImageWithGrid`(带 grid)看是否 OOM/`DecodeConfig` 返回值;或在 `go doc image/png` 之外直接看 `GOROOT/src/image/png/reader.go:457`。

---

### S5 [原 P2] ACP:`conn.notify` 被请求 goroutine 无同步写、读循环无同步读

**裁定:【部分成立】——数据竞争成立,但「func 值两个 word、撕裂读会崩溃」的说法不成立,建议从 P2 降为 P3。**

- **我核对的代码**:`acp/rpc.go:146-164`。请求 goroutine 里 `if err := c.reply(...); err != nil { c.notify = nil }`(:156-159,写);读循环 `dispatch` 里 `if c.notify != nil { go c.notify(...) }`(:161-164,读)。`conn` 结构体(`acp/rpc.go:70-91`)里没有任何互斥量/原子量保护这两个字段。全仓写点只有两处:`acp/rpc.go:158` 与该连接建立时的 `acp/server.go:65`(后者在 `serve` 之前,无并发)。
- **成立的部分**:Go 内存模型下这就是无同步的跨 goroutine 读写,`-race` 必报;语义上也确实不对——一次回包失败就永久清空通知入口,之后 `session/cancel` 之类通知全被忽略。
- **不成立/说偏的部分**:报告写「func 值是两个 word,撕裂读可能拿到不配对的 code/closure 指针 → 调用即崩」。Go 的函数值实现是**单字指针**(指向 funcval,code 与闭包环境都在 funcval 里),所以在 amd64 上这次写是单指针写,读到的只可能是「旧值」或 `nil`,**不会**拼出不配对的可调用体;真实的失败形态是「竞争 + 语义丢失」,不是崩溃。
- **建议定级 P3**:写点只在回包失败时进入(对端已断),真实危害是数据竞争标记 + 通知入口被清掉;修法也只要一个 `atomic.Pointer`/`RWMutex` 或把 nil 赋值换成 `closed atomic.Bool`。
- **来源**:`git blame` 显示这段来自 `1df22110`(2026-12-06),早于上一轮审查但上轮报告未列——属「既存缺陷、首次报出」,不是回归。
- **最快验证方法**:`go test -race ./acp`,再写一个 `reply` 失败的对端(`w` 换成立即返回 error 的 `io.Writer`),同时喂一行通知——race detector 会直接报;不改代码也能验:只看 `acp/rpc.go:158` 与 `:162-163` 是否在同一把锁下。

---

### S6 [原 P2] 用户自定义提示词等写点仍是非原子写

**裁定:【确认】,建议定级 P2(下沿)。** 事实全部核实;但我建议把「哪一处最值得修」讲清楚,别把三类写点混成一个定级。

- **我核对的代码**(`git grep -n 'os\.WriteFile' -- '*.go' ':!*_test.go'` 全量清单里挑出报告点的几处):
  - `promptstore.go:541-558`:`writePromptOverrideDocs` 在 `:553` 用 `os.WriteFile(path, …, 0o644)` 直接覆盖用户自写的提示词片段文件(单文件、无 `.bak`)。
  - `memory.go:111`、`:125`、`:158`、`:235`:记忆写点全是 `os.WriteFile`。
  - `skill.go:171-195`:内置技能落地 `os.WriteFile`(:192)。
  - `compact_segments.go:233`/`:250`:`segments.json` 与段正文 `os.WriteFile`。
  - 同仓已有 `atomicWriteFile`(`file_write.go:21-58`,tmp + fsync + rename),且设置与工作区索引已在用。
- **与上轮的关系需要更正一句**:`memory.go` 那 4 处**不是**上轮「P3 其余非原子写盘点」,而是上轮 **P2-6**(`docs/review/代码审查报告.md:166`),且 `修复记录.md` 把它列在「未修(P2-6~P2-23)」。真正从 P3 升到 P2 的只有 `promptstore.go:553`(用户自写提示词,丢了没有任何恢复素材)与 `skill.go:192`(内置技能文件,只写「用户未编辑过」的路径,风险最低)。
- **定级理由**:`os.WriteFile` 的窗口是「truncate → write」之间,对几十 KB 文件只有微秒级,比 10MB 快照小得多;所以这条的说服力应建立在「**用户数据 + 无备份 + 一行改法**」上,而不是概率。据此给 P2 下沿是合理的,不必再往上抬。
- **最快验证方法**:`git grep -n 'os\.WriteFile' -- '*.go' ':!*_test.go'` 对照 `file_write.go` 是否被调用;要实证窗口,可在 `promptstore.go:553` 前临时插 `time.Sleep(2*time.Second)` 再 `WriteFile`,期间杀进程,重启后看自定义提示词是否整份丢失(回落内置默认)。

---

### U1 [原 P2] 5 个 Tailwind 颜色类指向不存在的令牌

**裁定:【确认】,建议定级 P2。** 这是我这轮取证最硬的一条。

- **我核对的代码**:
  - `frontend/src/styles/tailwind.css:9-48` 的 `@theme inline` 令牌清单共 28 个(`bg/sidebar/border/text/text-secondary/status/error/success/warning/…`),**没有** `danger`、`input`、`app`;`theme.css` 里也搜不到 `--input`/`--app`/`--danger` 变量(只有 `.btn-danger` 组件类,`tailwind.css:101-115`)。
  - 用法逐处核对(与报告行号略有出入,以下是我读到的):
    - `CollabPanel.vue:77`(`'text-danger border-danger/40 bg-danger/10'`,state==='error' 分支)
    - `CollabPanel.vue:223`(`activityClass`)、`:238`(`logClass`)、`:340`(错误条 `text-danger`)、`:391`(`hover:text-danger`)、`:516`(`bg-input`)
    - `BgTasksPanel.vue:81`(`text-danger`)、`:107`(`hover:text-danger`)
    - `PlanPanel.vue:68`(`text-danger`)
    - `SendQueue.vue:67`(`bg-app`)
  - **构建产物反证**(`frontend/dist/assets/index-DmZk6oHU.css`,2026-12-19 09:32):`.text-danger{` 0 次、`.bg-app{` 0 次、`.bg-input{` 0 次、`.border-danger` 0 次、`.bg-danger` 0 次;同一份 CSS 里 `.text-status{` 1 次、`.text-success{` 1 次。→ Tailwind v4 **确实没为这些类生成任何规则**,不是「回落到某个默认色」。
- **依据**:后果与报告一致,但有一处可精确化:协同面板「出错」胶囊的文本色会退到继承色(`text-text`),而底/边框在 `border-danger/40`、`bg-danger/10` 缺失后是透明——**出错态与待命态在视觉上确实分不开**;`CollabPanel.vue:516`(插话输入框)与 `SendQueue.vue:67`(改排队消息的 textarea)都只剩 `border-border`,靠边框勉强可辨,底色缺失。
- **顺带**:按同样口径扫了全库颜色类,除这 5 个名字外没有发现其它「用了但 `@theme` 没定义」的 Tailwind 颜色令牌(其余命中都是 Tailwind 内置色或 CSS 原生属性名)。
- **最快验证方法**:已用只读方式做完(`Select-String`/`[regex]` 统计 `dist` CSS);要复现请跑 `cd frontend; npm run build` 后在 `dist/assets/*.css` 里搜 `.text-danger{`,零命中即成立(不要跑 dev server)。

---

### U2 [原 P2] `Toast.vue` 用 `watch` 比对文案:同一条提示第二次触发时完全不弹

**裁定:【确认】,建议定级 P2。**

- **我核对的代码**:`Toast.vue:12-29`(`watch(() => props.message, …)`,值未变则不触发;`:20-24` 的 `t2` 到点只把内部 `state` 置 null,**不通知宿主**);`useUiDialogs.ts:17-25`(`const toast = ref<string | null>(null)`;`toastMsg = (msg) => { toast.value = msg }`);`App.vue:2512` `<Toast :message="toast" />`。全库 `toast.value = …` 的赋值点只有 `useUiDialogs.ts:24` 这一处,没有人把 `toast` 置回 `null`(`SettingsModal` 里的 `setToast` 是另一套局部变量)。
- **依据**:同文案连续触发 → `ref` 值前后相等 → Vue 的 `watch` 不跑 → **这次操作没有任何反馈**。真实重复点我核到两处(报告列的 4 处我抽验了其中 2 处):`useSendQueue.ts:114` 的 `'已移出排队'`(连点两条排队项的 `×`)、`App.vue:1294` 的 `` `自动批准:已同意${toolLabel(ev.tool)}` ``(同一工具连续自动批准两次,`toolLabel` 只依赖工具名)。而且因为宿主永不置 null,这条「死文案」会一直有效,直到出现一条不同文案。
- **最快验证方法**:连点两条排队消息的 `×`(两次都是 `'已移出排队'`),看第二次有无提示;或只看 `useUiDialogs.ts:24` 与 `Toast.vue:13`(两行代码即证据,不需要运行)。

---

### U3 [原 P2] 「忙」的两套口径:队列头文案为假、发送按钮承诺的动作与实际不符、「停止」在播放期无入口

**裁定:【部分成立】——第 1 条(队列头文案为假 / 点「发送」仍卡在队列)说错了;第 2、3 条成立。建议从 P2 降为 P3。**

- **成立的部分(我核对的代码)**:
  - 判据 A = `App.vue:328-330` 的 `activeConvStreaming`(`streamingConvIds.has(activeId)`),它驱动 `ChatPane.vue:351-353` 的 `:busy="streaming"` → 队列头(`SendQueue.vue:52-53`)与输入区三态(`Composer.vue:1163-1182`);
  - 判据 B = `useSendQueue.ts:70-74` 的 `convBusy`(A ∪ 任一消息 `streaming`),它驱动 `App.vue:1668` 的入队决策与 `flushQueue`/`guideQueued`;
  - `done` 一到就 `markConvStreaming(convId,false)`(`App.vue:1234`),而气泡的 `streaming` 要等播放器 `onPlayComplete` 才置 false(`useChatStore.ts:221` 的 `if (c.messages?.some(m => m.streaming)) continue` 就是这条态的存在证据)。所以 A=false、B=true 的窗口真实存在。
  - 因此**输入区**那个按钮此刻显示「发送」(`:1176-1177` 的 `:aria-label="streaming ? '排队发送' : '发送消息'"`),点下去 `sendMessage`(`App.vue:1668`)按 B 判定**入队**并弹「已加入排队(第 N 条),本轮回复结束后自动发送」——按钮承诺与结果不符,成立。
  - `App.vue:1231-1233` 的注释「此时用户『立即发送』排队消息或点停止,仍需能把这条消息瞬间收尾」确实与现状不符:此时 Composer 的停止按钮 `v-if="streaming && !trimmed"`(`Composer.vue:1164`)不渲染。**补充一条报告没提到的**:因为同一条件里有 `!trimmed`,**只要输入框里有字,流式期间也看不到停止按钮**(注释把三态写成有意的设计取舍,所以这不是 bug,但它让「点停止」这条路径的可用面比报告描述的更窄)。
- **不成立的部分(报告的误判)**:报告说「`SendQueue.vue:53` 头部写『上一轮已结束,可直接发出』,但点『发送』走 `guideQueued` → 没有在跑的请求 → 退回排队(仍卡在队列里);文案与行为直接矛盾」。实际链路是:`SendQueue` 的按钮 → `onGuide` → `guideQueued`(`useSendQueue.ts:139-155`)→ `takeQueued` 已把该项取出 → `onGuide` 返回 null(`App.vue:1577-1592`,`InjectGuidance` 在没有运行中请求时返回 `("",false)`,`guidance.go:22-35`)→ **`if (convBusy) onStop(convId)` → `onDispatch(...)` 直接把消息发出去**(`useSendQueue.ts:152-153`)。也就是说:此刻队列头的「可直接发出」与按钮行为**是一致的**,消息不会卡在队列里。报告的依据看起来是没读到 `guideQueued` 里 `onStop + onDispatch` 这两行。
- **建议定级 P3**:剩下的真实问题是「输入区按钮语义在 ≤1.5s 窗口内与实际不符(正常) / 后台暂停 rAF 时可达 3~15s」+「`App.vue:1231-1233` 注释过期」。窗口有界、结果正确(消息最终会发出),建议和「把 busy 收敛成一个 computed」一起做,但不必按 P2 排期。
- **最快验证方法**:把窗口切到后台 3~5 秒再切回来(让 rAF 暂停、`done` 已到),看队列头是否写着「上一轮已结束,可直接发出」而输入区发送按钮仍会入队;或对照读 `App.vue:328-330` 与 `useSendQueue.ts:63-67` 两处即可判定 A≠B。

---

### U4 [原 P2] 位置指示器(`ChatNavRail`)整列平时 `opacity:0`,但里面的按钮/刻度仍可被 Tab 聚焦

**裁定:【确认】,建议定级 P2。**

- **我核对的代码**:`ChatNavRail.vue:37-40`(`visible = hovered || scrolling`,只有 `mouseenter/mouseleave` 与 `document` 的 scroll 监听,:41-55);模板 `:107-134`:一个 `.nav-rail-btn`(`<button>`,`:116`)加 `v-for` 的 `.nav-tick`(`<button>`, `:119-133`),**都没有 `tabindex="-1"`、没有 `aria-hidden`**。样式 `tailwind.css:404-425`:`.nav-rail` `opacity:0`,`.nav-rail-inner` 常驻 `pointer-events-none`,只有 `.nav-rail.is-visible` 才 `pointer-events:auto`;全文**没有** `.nav-rail:focus-within` 这类规则(`Search-String 'focus-within'` 只命中 `tailwind.css:2405` 的 `.composer-focus`)。
- **依据**:`pointer-events:none` 不挡键盘焦点,`opacity:0` 只是不可见——全局 `:focus-visible` 轮廓画在不透明度 0 的父级里同样不可见。刻度数量按 `TICK_PITCH=16`、`HEAD_ROOM=46`(`:66-70`)推算,400px 高的消息区约 22 根、900px 约 53 根,与报告的量级一致。`ChatPane.vue:328-334` 确认它在 `messages.length > 0` 时恒挂载,不依赖鼠标靠近。
- **最快验证方法**:打开一条 30+ 消息的对话,只用 Tab 从侧栏按进消息区,数「焦点消失」的次数;或在 devtools 里选中 `.nav-rail` 后执行 `document.querySelector('.nav-tick').focus()` 看元素是否 `opacity:0` 且拿到焦点。

---

### PF1 [原 P2] 流式每帧 `patchMsg` 触发整棵组件树重渲染,App 模板内联箭头 props 让子组件 props 身份每帧换新

**裁定:【部分成立】——「每帧整棵树重渲染」是真的,但**不是内联箭头造成的**;内联箭头实际只额外拖累 TopBar。建议降为 P3。**

- **成立的部分**:
  - `useConversations.ts:194-209` 的 `patchMsg` 每帧造新 `messages`/`conversations`/state(`:203-207`);`useStreamPlayer.ts` 的 `scheduleRender` 每帧调一次 `opts.patch`(`perf.md` 引的 `:388-403` 属实)。
  - `App.vue:281-283` 的 `conversations`/`active` 是从 `chat.value` 派生的 computed → `chat` 每换一次引用,App 的渲染 effect 必须重跑(模板里读了 `conversations`)。所以 **App 每帧重渲染成立,但原因在 state 形状(`shallowRef` 整体替换),不在内联箭头**。
  - `App.vue:2368-2374`(TopBar 的 `:on-settings`、`:on-search` 是两个内联箭头)、`:2387-2404`(Sidebar 的 `:on-open-folder`、`:on-mode`)、`:2415-2485`(ChatPane 的 `:on-toggle-sidebar`、`:on-stop`、`:on-guide-queued`、`:on-update-queued`、`:on-remove-queued`、`:on-save-attachment`、`:on-reveal-attachment`、`:on-save-folder` 等十余处)——这些确实每帧换新,`shouldUpdateComponent` 会判定 props 变化。**TopBar 的 props 里除了这两条内联箭头其余全是稳定值(`theme`/`workspace`),它是唯一「只因为内联箭头」而每帧重渲染的组件。**
- **说偏的部分**:
  - **Sidebar 会每帧重渲染,即使把内联箭头全部提到 setup**:`App.vue:2388` 传的是 `:conversations="conversations"`,而 `patchMsg` 每帧换掉了 `conversations` 数组引用(`useConversations.ts:205`)。所以报告把「Sidebar 的 timeGroups/projectGroups/sort 重算」算在这条的账上是错的——它由数据流决定。
  - **ChatPane 同理**:`:messages="active ? active.messages : []"`(:2421)每帧换新,与内联箭头无关。
  - 因此把内联箭头提出来,收益只有「TopBar(品牌区 + 3~4 个按钮)不再每帧重渲染 + 每帧少分配十几个闭包」;真正的大头(整树每帧重渲染 + Sidebar 的 O(n log n) 分组)只能靠把流式热点数据拆出 App(独立子组件/store slice)解决,那是重构、不是「内联箭头」。
- **建议定级 P3**:本条作为「打字/流式期间每帧多余工作」的清理项保留,修的时候只改模板不解决主要问题;若要走彻底的方案,应单列一条「流式热点数据与 App 树解耦」的设计项。
- **最快验证方法**:Vue devtools 的 component render 计数,或临时在 `Sidebar` 的 render 里打 `console.count`——把 `App.vue:2395/2402` 的内联箭头换成稳定函数后它**仍然**每帧加一,即可证明归因。

---

### PF2 [原 P2] 右侧位置指示器每帧为每根刻度重算整条消息标题

**裁定:【确认】,建议定级 P2。量化我用 node 实测了一遍,落点在报告估算区间内。**

- **我核对的代码**:`ChatNavRail.vue:94-101`(`tickTitle`:AI 消息走 `segmentsToText(m.segments)`(`streamModel.ts:418-424` 是 filter+map+join 整条正文)再做一次全文 `replace(/\s+/g,' ')` + `trim()` + `slice(0,60)`);模板 `:119-133` 里 `:title="tickTitle(t.i)"` 与 `:aria-label="tickTitle(t.i)"` **各调一次**,即每刻度 2 次。挂载条件 `ChatPane.vue:328-330`(`v-if="messages.length > 0"`),与鼠标是否靠近无关(`is-visible` 只改 opacity)。`ChatPane.vue:330` 的 `:messages="messages"` 每帧是新数组 → `ticks`(`:82-93`)重算 + 组件重渲染。
- **实测**:用 node 复刻 `tickTitle`(40 条消息、AI 消息 3 个 text 段共 ~4.8KB、每帧 40 刻度 × 2 次)得到 **2.18 ms/帧**、单次 `tickTitle` 约 **27 µs**;折算到报告设想的 35~45 刻度,量级一致(报告估 0.5~1.5ms/帧,略偏低但同档)。60fps 下等于每帧 13% 的预算,是真实开销。
- **补充**:报告列的两个修法里「`:aria-label` 与 `:title` 用同一份局部变量」是**零风险且立刻减半**;`ticks` 的依赖改成 `messages.length` 能省掉一次 computed 重算(但组件仍会因 `messages` prop 变化而重渲染,要真正省下来得给子组件换 prop)。
- **最快验证方法**:流式期间在 `tickTitle` 首行临时 `console.count('tick')`,10 秒的计数应在 1.5 万量级;不改代码的话,node 复刻脚本即可复现 2ms/帧的量级(我已跑过)。

---

### PF3 [原 P2] 一次回复收尾把整份对话快照写两遍

**裁定:【确认】,建议定级 P2(下沿)。**

- **我核对的代码**:
  - `App.vue:1071-1105` 的 `finishDone`:先 `patchMsg(elapsedMs/startedAt)`(:1077),再 `setTimeout(…, 120)` 调 `CommitWorkspace(convId, title, summary, messagesForDisk(...))`(:1084-1090)。
  - `git.go:610-633` `CommitWorkspace` 内部**确实**调 `writeConvSnapshot(convId, title, summary, "", messages)`(:632),而 `"` 空 savedAt 会写成 now(`git.go:474-477`)。
  - `useChatStore.ts:184-188` `watch(chat, …)` 400ms 防抖 → `persist`;`persist` 里 `:221` 跳过 `streaming` 消息所在对话,播放结束 patch 掉 `streaming` 后再次触发 watch → `:226-235` `SaveConversation(...)`(内容是同一份 `messagesForDisk`)。
  - 关键是**两条路径互不登记**:`lastSavedRef.set` 只在 `SaveConversation` 成功回调里写(`useChatStore.ts:237`),`CommitWorkspace` 不更新它 → 400ms 那次不会因为「刚才已经写过」而跳过。
- **依据**:同一次回复收尾,`conversations\<id>.json` 会被完整写两次(~120ms 与 ~400ms 各一次),每次都是 `json.MarshalIndent(ConvSnapshot{…, Messages: json.RawMessage})`(`git.go:474-482`)。`MarshalIndent` 会对整段 `RawMessage` 再走一遍 compact+indent,所以 messages 被重扫两次并把落盘体积放大(缩进),再加上前端两次 `JSON.stringify` 与两次 fsync。报告的量级推断合理。
- **对原报告的一点校正**:报告写「`messagesForDisk` 在两条路径上重复做一遍全量 `map`,可提到一次」——对,但要注意两次调用发生在**不同的 tick**(120ms 与 400ms),不能简单共用一次结果,只能由其中一条路径让出。
- **最快验证方法**:发一条消息、等回复收尾,在 1 秒内连看 `Get-ChildItem $env:APPDATA\Felix\conversations\*.json | Select Name,Length,LastWriteTime` 是否出现两次「最后写入」;或看 `%APPDATA%\Felix\logs\perf-*.jsonl` 里 `git.commit` 的 `msSnap` 是否接近零(说明 `MarshalIndent` 那次很快则本条只值 P3)。

---

### PF4 [原 P2] 设置页文本字段逐键落盘:每敲一个字一次 `SaveConfig`(2 fsync + 2 DPAPI)

**裁定:【确认】,建议定级 P2。**(上轮 P2-30,未修;本轮不是新发现——见 `修复记录.md` 二、未修表。)

- **我核对的代码**:
  - `SettingsModal.vue:308-313` `set()`:改了 `draft` 就立即 `props.onSave(next)`,**没有去抖**;`:1088-1094` 的 `apiServer` 与 `:1103-1111` 的 `apiKey` 都是 `@input="set(...)"`;`:1042` 的 `notifyVolume` 滑块也是 `@input`;`:681-687` 的 `updateBuiltinSearchField` 同样逐键 `onSave`。
  - `App.vue:2520` `:onSave="persistSettings"` → `useSettings.ts:167-180` 里 `await go.main.App.SaveConfig(normalized)`(无合并、无串行化)。
  - `settings.go:600-658` `SaveConfig`:每次 2 次 `encodeSecret`(DPAPI,`:632-638`)→ `json.MarshalIndent`(:639)→ 读旧文件 → `atomicWriteFile(settingsBackupFile, old)`(:647-649)→ `atomicWriteFile(path, data)`(:650)。`atomicWriteFile` 内含 tmp + `Sync()` + rename(`file_write.go:21-58`)。
- **依据**:粘贴 30 字符密钥 = 30 次 RPC × 2 次 fsync + 2 次 DPAPI + 2 次 rename。附带的数据一致性问题也成立:`.bak` 被逐键轮转,「改坏了能回滚」退化成「回滚到上一个字符」。
- **最快验证方法**:打开设置 → 在 API 密钥框连打 10 个字符 → 同步用 `Get-ChildItem $env:APPDATA\Felix\settings.json* | Select LastWriteTime` 观察修改次数(应≈20);或只看 `SettingsModal.vue:312` 无 `setTimeout` 包装即可判定。

---

## 3. P3 抽查(3 条)

### 抽查-1 [stability P3] 合并流式事件时持全局 `streamBatchMu` 调用 `runtime.EventsEmit`

**裁定:【推翻】——「EventsEmit 会阻塞」这条前提在 Wails v2.15 + WebView2 上不成立,不必改。**

- 代码:`stream.go:63-78`(`flushStreamDeltas` 在锁内 `for … emitStreamNow`)、`:90-101`(`emitStream` 同样锁内 emit)、`:105-117`(`emitStreamNow` → `runtime.EventsEmit`)。锁确实是全局的(`bufferStreamDelta` 也用同一把)。
- 我查的调用链(`go.mod` 声明 `github.com/wailsapp/wails/v2 v2.15.0`):
  `runtime.EventsEmit` → `events.Emit` → `frontend.Notify`(`internal/frontend/desktop/windows/frontend.go:617-632`,`json.Marshal` + `f.ExecJS`)→ `ExecJS`(`frontend.go:946-950`,`f.mainWindow.Invoke(func(){ f.chromium.Eval(js) })`)→ `ControlBase.Invoke`(`winc/controlbase.go:427-435`)= **`w32.PostMessage` 投递后立即返回**,不是在 UI 线程同步执行 → `chromium.Eval`(`go-webview2@v1.0.22/pkg/edge/chromium.go:275-284`)→ `ICoreWebView2::ExecuteScript(script, nil)`(handler 传 nil,异步,不等脚本执行完)。
- 结论:整条路径**不做同步阻塞等待**,「WebView 未就绪/前端卡住 → 全局锁被挂住 → 全部对话的 delta 停摆」的机制不存在。残留的只是「锁住一把全局 mutex 做几次跨进程 COM 调用」的粒度问题(微秒级/次),属 nit 不属 P3。
- 若仍要改:把 `for` 循环挪到 `Unlock()` 之后(顺序性由 `streamSeq` 兜住)是一行的事,但**不必进修复清单**。
- 最快验证方法:只读——`go doc github.com/wailsapp/wails/v2/pkg/runtime.EventsEmit`,再顺着上面 4 个文件读 `Invoke`/`ExecuteScript`;或在 `flushStreamDeltas` 里临时打 `time.Since` 看单次 emit 是否在微秒级。

### 抽查-2 [stability P3] `PayloadBytes`/`estimateJSONSize` 漏算 JSON 的 HTML 转义

**裁定:【确认】,维持 P3。**

- 代码:`agent/context.go:349-365` 的 `jsonStringSize` 只对 `" \ \n \r \t \b \f` 记 2 字节、`<0x20` 记 6 字节,其余 1 字节;`<`/`>`/`&` 落在 `default` 里按 1 字节计。
- 依据:`encoding/json` 的 `Marshal` 默认 `SetEscapeHTML(true)`,把 `<`/`>`/`&` 写成 `\u003c`/`\u003e`/`\u0026`(各 6 字节)。所以对 HTML/JSX/含 `&&` 的代码可低估到 1/6,而 `maxRequestPayloadBytes = 20 << 20`(`:341`)正是挂在 `PayloadBytes`(`:345-347`)上的护栏 → 护栏在 HTML 内容为主的请求体上基本失效。另外非 UTF-8 字节被替换成 U+FFFD(3 字节)也被算成 1 字节(同一处低估,可一并修)。
- 最快验证方法:`go test ./agent -run TestPayloadBytes` 若有;不必跑——在 `go doc` 里看 `json.Marshal` 的 HTML 转义说明,或写一行 `len(mustMarshal("<a>"))==13`(6+1+1+1+… )即证。

### 抽查-3 [ui P3] 死代码 + 误导注释:`settingsShortcut` 的监听还在,设置面板里的录制入口已删除

**裁定:【确认】,维持 P3。**

- 代码:`App.vue:2212-2229` `onCustomKey`(注释「可在设置面板录制」),`:2241` 真的注册了 `window.addEventListener('keydown', onCustomKey)`(卸载在 `:2251`);`useSettings.ts:35` 默认 `{ctrl:true, alt:true, code:'KeyK'}`;`types.ts:583` 有字段。
- 对照:`SettingsModal.vue:1050-1073` 的「快捷键」小节只有 3 行(Ctrl+B / Ctrl+N / Ctrl+,),**既无录制控件也不显示 Ctrl+Alt+K**,也没有 Ctrl+Alt+P(性能埋点)。`git log -S 'settingsShortcut'` 里存在 `f2619f6 fix(settings): 移除自定义快捷键录制行…` —— 录制 UI 删了、监听没删。
- 依据:用户按 Ctrl+Alt+K 会开关设置,而界面上无处可查/可改(隐藏快捷键),注释是假的。维持 P3。
- 最快验证方法:启动应用按 Ctrl+Alt+K;或只读——`Select-String -Path frontend/src/App.vue -Pattern 'onCustomKey'` 与 `SettingsModal.vue:1050-1073` 对照。

## 4. 主线机械检查两项(复核)

| 编号 | 结论 | 我的实测 | 备注 |
| --- | --- | --- | --- |
| M1 | **确认**:`settings.go` 是唯一 gofmt 不合规文件 | 按 `scripts/check.ps1:20-38` 的「LF 归一化 + gofmt 逐文件比对」口径重跑 → 输出「不合规 1 个: `settings.go`」。差异在 `settings.go:90-100` 的 `Settings` 结构体字段对齐(`OCREnabled`/`CollabMaxAgents`/`DisabledSkills`/`MCPServers`/`SkillDirs` 五行的列宽没对齐)。**注意**:裸 `gofmt -l .` 会报 288 个文件(仓里 CRLF/LF 混存),别据此误判 | 修法:`gofmt -w settings.go` 会顺带把 CRLF 改成 LF,建议按 check.ps1 的口径只替换差异块 |
| M2 | **确认**:`agent/prompt.go:55` `fillMissingPromptVars` 未使用,且是全仓唯一 lint 问题 | 直接跑 `golangci-lint run ./...` → `1 issues: unused: 1`,指向 `agent\prompt.go:55:6`。`git grep fillMissingPromptVars` 只有定义(:55)、内部转发(:62)与另一函数 `fillMissingPromptVarsFrom`(:66,被 `RenderPromptTemplate` 在 :135 用) | 纯死代码(线上路径已改成 `compilePrompt` 缓存变量名列表 → `fillMissingPromptVarsFrom`),删掉即可;`check.ps1` 目前会因 M1+M2 失败 |

## 5. 新增问题(反向检查,只列确证项)

### N1 [P2] 同族第三个 OOM 解码点:`thumbDataURI` 也只看字节数,而它**不需要模型参与**就能触发

- **位置**:`message_image.go:56-117`(解码在 `:94`)、调用点 `message_image.go:48`(附件缩略图)、`file_preview.go:63-71`(气泡里的文件路径预览)与 `file_preview.go:93-99`(`ImagePreview` RPC,前端点图片路径直接调)。
- **事实**:`thumbDataURI` 同样只判 `info.Size() > maxImageBytes`(:64),`DecodeConfig` 只用来算 `longSide`/`dw,dh`(:78-101),没有像素上限;`longSide > maxSide` 就 `image.Decode`(:94)全解码再 `resizeImage`(:102)。→ 一张几百字节、IHDR 声明 65535×65535 的「PNG」放进工作区,用户点开那条路径(或它作为附件出现在气泡里)即 17GB 分配 → 进程闪退。**不经过模型、不依赖 OCR 是否下载**,入口比 S4 列的两个更近。
- **依据**:与 S4 同一根因(标准库按文件头声明分配,见 §2-S4 的 GOROOT 行号)。建议的 `maxImagePixels` 常量 + `DecodeConfig` 前置判定必须把这处一并纳入,否则「统一约束」还剩一个口子。
- **最快验证方法**:把 S4 的构造 PNG 放到工作区,在气泡里点它(`FilePreview`)或在测试里调 `thumbDataURI(png, 1024, 85)`;不改代码就看 `message_image.go:78-94` 是否在 `image.Decode` 前有任何像素判断(没有)。

### N2 [P3] 设置页常开时每 5s 一次全量技能扫盘

- **位置**:`frontend/src/composables/useSettingsScan.ts:12`(`AUTO_SCAN_MS = 5000`)、`:66-86`(`autoScan(false)` → `scanMCPQuiet` + `scanSkillsQuiet`);`scanSkillsQuiet` 调 `ListSkills`(`:42-51`)→ Go `skill.go:481-483` → `scanSkills`(`skill.go:276-318`):对 `skillRoots` 下每个目录与二级子目录 `os.ReadDir` + 读 `SKILL.md` front-matter。
- **事实**:只要设置弹窗开着,这里每 5s 做一次「技能目录全树枚举 + 逐技能读文件」;技能库大(几十上百个技能)或技能目录在网络盘上时是持续的同步磁盘 IO,而这次扫描的目的是「设置页里那张技能列表有没有变」。
- **定级 P3**(有界、且只在设置页打开时发生;`MCPStatusList` 走的是内存态,不受影响)。原 perf 报告把 `useSettingsScan.ts` 列进已覆盖文件但未提这一条。
- **最快验证方法**:打开设置停在「技能」页,用 Process Monitor 过滤对 `%APPDATA%\Felix\skills\*` 的读取,看是否每 5s 一批;或只读 `useSettingsScan.ts:85` 的 `setInterval(…, AUTO_SCAN_MS)` 与 `:78` 的 `scanSkillsQuiet()`。

### N3 [P3] `deleteWorkspaceData` 只删快照不删 `.bak`(若按 S1 补出 `.bak` 会立刻变成孤儿)

- **位置**:`workspace.go:605-608`;与 perf 报告 P3「`convWriteLocks`/`readSeenCache` 只增不减」同族但对象不同(磁盘文件 vs 进程内 map)。
- **事实**:删除对话时只 `os.Remove(snapPath)`;一旦 S1 补上「覆写前留存 `.bak`」,删对话就会把 `<convId>.json.bak` 永久留在 `conversations\` 下(里面是整份对话正文,既是隐私残留也是磁盘泄漏)。
- **依据**:S1 的修法建议里原报告提了一句「`deleteWorkspaceData` 一并删 `.bak`」,我把它单列是因为它**必须在同一次改动里落地**,不能只补写不补删。
- **最快验证方法**:读 `workspace.go:605-608`;或在测试里手工 `os.WriteFile(snapPath+".bak", …)` 后调删除流程,看 `.bak` 是否还在。

## 6. 统计

| 裁定 | 条数 | 条目 |
| --- | --- | --- |
| 确认 | 11 | S1 S2 S3 S4 S6 U1 U2 U4 PF2 PF3 PF4 |
| 部分成立 | 3 | S5(→P3) U3(→P3) PF1(→P3) |
| 降级(整体) | 0 | —— |
| 升级 | 0 | —— |
| 推翻(整体) | 0 | —— |

- P3 抽查 3 条:确认 2(抽查-2 `jsonStringSize`、抽查-3 `settingsShortcut`)、**推翻 1**(抽查-1 `streamBatchMu` 内 `EventsEmit`——Wails v2.15 经 `PostMessage` + 异步 `ExecuteScript`,不会阻塞)。
- 主线机械检查 2 条:**全部确认**(gofmt 仅 `settings.go`;golangci-lint 仅 `agent/prompt.go:55`)。
- 新增问题(反向检查):3 条(N1 P2、N2 P3、N3 P3)。
- 定级分布建议:P1×1、P2×10(S2 S3 S4 S6 U1 U2 U4 PF2 PF3 PF4)、P3×5(S5 U3 PF1 + N2 N3)。原报告的 13 条 P2 里 **3 条建议降为 P3**(S5、U3、PF1),没有一条需要升级。
- 需要强调的是 3 处「报告说错/说偏」的细节:①U3 的「队列头文案为假、点发送仍卡在队列」是误判(`guideQueued` 里 `convBusy → onStop → onDispatch` 会直接发出),②PF1 把「Sidebar/ChatPane 每帧重渲染」归因于内联箭头(实际是 `conversations`/`messages` 每帧换引用;内联箭头只影响 TopBar),③S5 的「func 值两 word、撕裂调用即崩」机制不成立(函数值是单字指针)。
