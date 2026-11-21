# 后端 IO、并发与安全 —— 交叉复核（backend-io.verify）

- 复核对象：`docs/cross-review-2026-11-21/backend-io.md` 的 B1–B8（8 条）
- 方式：只读复核。逐条 `read` 引用位置 ±40 行确认代码，`grep` 确认真实调用路径（非死代码/未注册），性能类核对触发频次与量级；**未修改任何源码**
- 结论：8 条全部**成立**（confirmed），其中 2 条（B2/B7）描述的推导细节需修正、但根因与影响成立；未发现与历史已修复项重复（`docs/performance-review-2026-11-20.md`、`性能审查报告-2026-11-20.md`、`docs/cross-review-2026-11-21/context.md` 中的已修复项均不覆盖这 8 条；uistate 原子写已修复，但 B5 指的是 settings.json 与对话快照，不是同一文件）

## 判定总表

| ID | 判定 | verified_severity | 位置修正 | 一句话理由 |
|----|------|-------------------|----------|-----------|
| B1 | confirmed | P1 | `command_policy.go:517-519`、`:380-384`、`:549-557`；生产路径 `host_adapter.go:173-178`（非仅测试用的 `runCommandYoloSkipConfirm`） | 分类只看段首 token；`call`/`%ComSpec%`/`(del` 均不在包装器表 → 判 Low；yolo 下 `CommandYoloSkip` 直接放行，README:200 承诺被绕过；workdir 允许绝对越界且分类不读 workdir |
| B2 | confirmed | P2 | `git.go:466-472`、`:487-495`；忽略只在 `git_candidates.go:95/101` 的遍历分支生效 | go-git `Add(path)` 内部以空 ignore 列表调 `doAdd`，状态映射里被忽略文件缺条目 → `Status.File` 造出 `Untracked` → 照常加索引；实测语义推导自 go-git v5.19.2 源码。但「永久 tracked、后续每轮改动都被提交」不准确（见修正） |
| B3 | confirmed | P2 | `background.go:96-116`（`carry` 定义 :98、append :105、切行 :106-114）；环形缓冲上限在 `:37`、`:52-70` | `carry` 无任何上限，只由 `\n` 驱动移交；无换行输出内存随输出量线性增长。触发需大体积无换行输出，属低频但真实 |
| B4 | confirmed | P2 | `app.go:114-123`、`mcp.go:326`（`ensureConnections`）、`mcp.go:93-109`、`:117`、`:540-548`；前端 `useSettingsScan.ts:66-69` | 启动仅在「用户 MCP 已启用数 > 0」时 `RefreshMCP`；内置 `deepseek` 由 `mergeBuiltinServers` 合并、只在 `RefreshMCP` 里连接；保活与工具 schema 都只覆盖已连接项 |
| B5 | confirmed | P2 | `git.go:429-431`、`settings.go:500-509`；读取侧 `git.go:388-390`、`settings.go:302-309` | 两处都是 `os.WriteFile` 截断覆写（无 tmp+rename）；解析失败被 `_ = json.Unmarshal` 吞掉；`atomicWriteFile`（`file_write.go:21`）已存在但只用于工具写文件；`settings.json.bak` 会写（:504-508）但从不回读 |
| B6 | confirmed | P2 | `git.go:362-379`（写 :375）、`git.go:410-411`（`lockConvWrite`）、`:429`（同路径写） | `SaveConversation` 全程无锁，`CommitWorkspace` 持锁写同一 `convSnapshotPath`；前端 `useChatStore.ts:155-170` 400ms 防抖 fire-and-forget 与 `App.vue:917-920`（+120ms）可重叠。与 B5 根因不同（原子性 vs 串行化），判断成立 |
| B7 | confirmed | P2 | `htmlpreview.go:31-34`、`:119-121`、`:141`、`:182-193`、`:195-206`；前端 `Attachments.vue:65-78` → `HtmlPreview.vue:95`（srcDoc） | 仅单资源上限（图 10MB/文本 1MB），无累计字节/数量闸；`<img>` 与 CSS `url()` 逐个内联并整体作为字符串经 RPC → srcDoc。修正：复杂度是「4 趟 O(n) 重建」而**不是** O(n²) |
| B8 | confirmed | P3 | `frontend/src/App.vue:916-935`（:921-933）、`git.go:493` 等失败返回 | 前端只消费 `hash`/`committed`/含「自动版本快照」的 message，`.catch(() => undefined)`；`CommitResult.Ok` 在提交路径未被读取，git 失败（add/commit/仓库初始化）对用户完全静默 |

---

## 逐条证据

### B1 yolo 下命令风险分类可被间接调用绕过（confirmed / P1）

- 分类入口 `command_policy.go:504-545`：`cmdName, args := tokenizeSegment(seg)`（:513）→ `name := normalizeCmdName(cmdName)`；`if isHighRiskCommand(name)`（:517-519）只看**段首 token**；随后 `if shellWrappers[name]`（:523）递归，`shellWrappers`（:380-384）不含 `call`/`start`。
- `classifyCommandArgs`（:549-557）只解析 `command` 字段，**不读** workdir；而 `resolveWorkdir`（`command.go:266-293`）明确「绝对路径原样使用（允许指向工作区外）」。
- 逐案推演（按同一套 tokenize 规则）：
  - `call del /q *` → name=`call`，非高危、非包装器、无敏感规则；args `del`/`/q`/`*` 均无路径形态 → `CommandRiskLow`
  - `%ComSpec% /c del /q *` → name=`%comspec%`（`%VAR%` 只在**路径参数**里被 :312-313 拦），args `/c` 被当开关跳过 → Low
  - `(del /q *)` → tokenize 得 name=`(del` → Low（cmd 的括号分组会真的执行 del）
- 真实生效路径：`agent/loop.go:883-887` 在 `why=="always"`（run_command 是 `AlwaysAsk`，`loop.go:135-139`）时调用 `e.host.CommandYoloSkip`；`host_adapter.go:173-178` = yolo 且 `classifyCommandArgs==Low` → `allowed=true`，**不弹确认条**。注意：`runCommandYoloSkipConfirm`（`command_policy.go:559-578`）只被测试引用，不是生产入口，但其分类逻辑与生产入口相同，结论不变。
- 可用性：`command_policy_test.go:71-148` 的 low/high 用例均未覆盖 `call`/`%ComSpec%`/括号分组，属测试盲区。
- 影响复核：yolo 模式下 run_command 的唯一安全闸就是该分类器；默认 workdir=工作区（`command.go:274-278`），`del /q *` 至少能无确认清空工作区，配 `workdir` 绝对路径可删工作区外文件。README:200 明确承诺「yolo 仍走命令级风险分类、高危仍需确认」，与本实现不符 → P1 成立。

### B2 write/edit 脏文件快捷路径绕过忽略规则（confirmed / P2，两处推导需修正）

- `git.go:456` `wt.Excludes = shadowRepoExcludes()`；`:466-472` `dirty, unknownChange := takeDirty(convId)`，`if len(dirty) > 0 && !unknownChange { changed = dirty }`；`:487-495` 对每个 changed 调 `wt.Add(p)`。dirty 来自 `workspace_dirty.go:91-125`（write/edit 的路径，不判忽略）。
- go-git v5.19.2 源码确认（`%GOMODCACHE%\github.com\go-git\go-git\v5@v5.19.2\worktree_status.go`）：
  - `Add(path)` → `doAdd(path, make([]gitignore.Pattern,0), false)`（:289-292）——**ignore 列表为空**；
  - `doAdd` 里 `w.Status()` 的 walk 会剔除忽略项（`excludeIgnoredChanges`，:164-198），于是映射里没有该路径；`doAddFile` 的 `s.File(path)`（`status.go:18-24`）为缺失路径**造出 `Worktree: Untracked`**，`!= Unmodified`（:451）→ 继续 `copyFileToStorage` 并加索引。
  - 即：`.gitignore`/`core.excludesFile`/记忆与粘贴排除在 `Add(path)` 这一路径上确实不生效；`git_candidates.go:95/101` 的遍历分支才过 matcher。
- 影响复核与**修正**：
  1. 「永久纳入版本历史」不完全准确：若之后某一轮执行过 run_command（走遍历分支），`trackedPaths` 里有、walk 因忽略看不到 → 进 `removed` → `wt.Remove`（`git.go:496-499`），该文件会被「删除」提交；只有一直走 dirty 分支且再次被 write/edit 时才反复刷新。
  2. 记忆文件有兜底：`dropTrackedMemoryFiles`（`git.go:311-327`）在 :457 每轮调用，但它在 Add **之前**，本轮 dirty 里若有 `AGENTS.md`/`MEMORY.md` 仍会被重新加回该次提交；回退侧 `snapshotMemoryFiles/restoreMemoryFiles`（:329-355）会暂存并写回，故「HardReset 删改记忆」被缓解（`.felix/pastes` 在工作区内，理论上也可能被 dirty 加回，实际由专用写盘函数落盘、不经 write 工具）。
  3. 真正成立的核心影响：被忽略的产物/敏感文件（`.env`、`dist/`、二进制）会进影子仓库历史（`%AppData%`，无 gc/prune），造成历史污染与不可控磁盘增长，且「回退到此回复」对这些文件的效果偏离设计。P2 保留。

### B3 后台任务行缓冲 carry 无上限（confirmed / P2）

- `background.go:96-116`：`carry []byte`（:98）只在 `Write` 里 `append`（:105），仅当找到 `\n` 才切走（:106-114）；`Flush`（:119-126）只在进程退出时清空。环形缓冲上限 `bgBufMaxChars = 200*1024`（:37）只作用于解码后的 `bgOutput.buf`（:52-70）。
- 真实路径：`run_command background:true` → `startBackgroundTask`（:268-338）把 `cmd.Stdout/Stderr = &bgLineWriter{...}`（:287-289），无其他上限。
- 量级判断：触发需要「大体积且长时间无换行」的输出（单行 minified JSON/base64、`-NoNewline`、二进制污染、只回 `\r` 的进度输出）。这类输出在后台长驻进程里不常见，但一旦出现内存与输出同阶（`carry` + 切行时 `string`+`[]rune` 峰值），且 99.9% 内容随后被 200K 环形缓冲丢弃。缺陷本身确定、修复成本极低，P2 保留。

### B4 内置 DeepSeek 搜索 MCP 启动不连接、保活不覆盖（confirmed / P2）

- `app.go:114-123`：`enabled` 只统计 `cfg.MCPServers` 中 `Enabled` 的项，`if enabled > 0 { a.RefreshMCP() }`。
- `mcp.go:93-109`：内置 server 不进 settings.json，由 `mergeBuiltinServers` 在 `DisableBuiltinSearch=false`（默认，`settings.go` 默认值未置 true）时追加 `deepseek`；而真正连接它的唯一入口是 `RefreshMCP`（:117 `servers := mergeBuiltinServers(cfg)`）。
- `ensureConnections`（:308-346）在 `:326` 直接遍历 `cfg.MCPServers`，**不含**内置项 → 60s 保活永不 Ping/重连内置 server（`startAutoReconnect` → `autoReconnectLoop` :260-271 只调 `ensureConnections`）。
- `mcpToolSchemas`（:540-562）只遍历已连接 conns；未连上时 `mcp__deepseek__search` 不出现。
- 前端唯一补救：设置页打开时 `useSettingsScan.ts:66-69`（`startAutoScan` → `autoScan(true)`）才调 `RefreshMCP`；`App.vue:2231` 只把它作为 props 传给 `SettingsModal`，启动时不调用。
- 影响：默认（无任何用户 MCP server）配置下，重启后内置搜索工具整轮不可用、异常后不自愈；配置了搜索密钥的用户同样受影响。P2 成立。

### B5 快照与 settings.json 非原子覆写 + 解析失败静默（confirmed / P2）

- 写侧：`git.go:429-431` `os.WriteFile(snapPath, data, 0o644)`；`settings.go:500-509` marshal 后先写 `.bak`（:504-508）再 `return os.WriteFile(path, data, 0o644)`。两处均无 tmp+fsync+rename；项目已有 `atomicWriteFile`（`file_write.go:20-…`）但只被 `tools.go:304`、`tools_extra.go:378`、`uistate.go` 使用。
- 读侧：`git.go:388-390` `_ = json.Unmarshal(data, &snap)`；`settings.go:302-309` `_ = json.Unmarshal(data, &cfg)`，失败即静默用默认值；`settings.json.bak` 从不被 `loadSettings` 回读（仅 `SaveConfig` 写）。
- 影响成立：截断/半截文件 → 设置回默认且无日志、无回滚；快照解析失败 → `LoadConversation` 返回空快照。触发需写盘瞬间被杀/断电/磁盘满，但后果是配置或单条对话历史丢失，P2 成立。

### B6 快照两处并发整文件写，SaveConversation 无锁（confirmed / P2）

- `SaveConversation`（`git.go:362-379`）全程未取 `lockConvWrite`，`:375` 直接 `os.WriteFile(snapPath, …)`；`CommitWorkspace` 在 `:410-411` 取 `lockConvWrite(convId)` 并在 `:429` 写**同一** `convSnapshotPath(convId)`（:422）。
- 并发可达：`useChatStore.ts:124-171` 每次 chat 变更 400ms 防抖后 fire-and-forget 调 `SaveConversation`（未 await）；`App.vue:916-935` 在回复结束 +120ms 调 `CommitWorkspace`（含慢提交长尾）。同对话两个全文件写可重叠：`O_TRUNC` 后两次 write 的典型交错会留下上一次写的尾部字节 → 非法 JSON，`LoadConversation` 静默返回空；即便改原子替换也仍有旧内容覆盖新内容的丢更新（与 B5 的原子性不是同一根因）。P2 成立（数据完整性；触发需写盘交错，概率低但代码事实确定）。

### B7 HTML 预览内联只有单资源上限（confirmed / P2，复杂度需修正）

- 上限定义 `htmlpreview.go:31-34`：`inlineTextMax=1MB`、`inlineImgMax=10MB`，均**单资源**；`fileDataURI`（:114-132，判定 :119-121）与 `readInlineText`（:135-149，:141）只比单文件大小。
- `inlineHtmlAssets`（:153-208）：`<img>`（:182-193）与 CSS `url()`（:195-206）对每个匹配无条件内联，无累计字节/数量计数，也无「资源过多」降级。
- 前端：`Attachments.vue:65-78` 点击预览 → `onReadInlineHtml` → `HtmlPreview.vue:95` 以 `srcdoc` 渲染，无体积校验。
- **修正**：`regexp.ReplaceAllStringFunc` 是单趟扫描 + 增长缓冲区（摊还 O(n)），全函数共 4 趟（script/link/img/css），不是「逐个 ReplaceAll 的 O(n²) 拷贝」；但 20×8MB 图会产生约 213MB base64 字符串，叠加 4 趟重建与 Wails JSON 序列化，Go/WebView 侧数百 MB 峰值与界面卡死的结论成立。P2 保留（用户主动点预览，但截图类交付物天然多图）。

### B8 提交/快照失败在前端静默（confirmed / P3）

- `App.vue:916-935`：`CommitWorkspace(...).then(res => { if (res.hash) …; if (res.committed) toast; if (res.message && res.message.includes('自动版本快照') && !scaleWarned) toast }).catch(() => undefined)`——其余分支完全无提示，`res.ok === false` 未被消费。
- 后端失败面：`git.go:414/420/424/427/430/436/448/452/493/519` 都返回 `CommitResult{Message: …}` 且 `Ok` 为零值 false（`git.go:493` 为「git add 失败」；唯一显式 `Ok:true` 在成功 :525 与熔断 :441/:444）。因此 git 目录不可写/索引损坏时，版本历史静默停止推进；气泡的「回退到此回复」仍在（`headCommit` 记的是上一次 hash），点下去才暴露无历史。P3 成立。

---

## 复核注记

- 未发现与历史已修复项重复：`docs/performance-review-2026-11-20.md`/`性能审查报告-2026-11-20.md` 的已修复项（uistate 落盘、diff/Add 规模上限、git.commit 长尾分段、影子仓库熔断等）不覆盖以上 8 条；`context.md`（F1–F8）属上下文管理域，无交集。
- B1 的 `runCommandYoloSkipConfirm` 实际只被 `command_policy_test.go` 调用，生产经 `host_adapter.go:173-178`；两者判据相同，不影响结论，但引用位置应补生产入口。
