# 代码审查报告 — 持久化、数据一致性与配置/记忆/技能/ACP

> 审查范围:`settings.go`、`uistate.go`、`appdir.go`、`labels_api.go`、`window_state.go`(含 `window_state_other.go`);`memory.go`、`memory_api.go`、`workspace.go`、`workspace_commitlock.go`、`workspace_dirty.go`、`workspace_files.go`、`plan.go`;`git.go`、`git_candidates.go`、`git_scale.go`;`file_write.go`(atomicWriteFile)、`attachments.go`、`paste_text.go`、`pasteimage.go`、`imageattach.go`、`tempfiles.go`、`prune.go`;`skill.go`、`skill_builtin_legacy*.go`、`assets/skills/`;`promptstore.go`、`prompts_api.go`;`acp/server.go`、`acp/rpc.go`、`acp/types.go`、`acp_bridge.go`;连带读了 `host_adapter.go`(SystemContext/ToolSchemas)、`tools.go`(builtinToolSchemasFor)、`agent.go`(requestToolAsk)、`app.go`(App/startup/NewApp)、`main.go`、`ctxlog/ctxlog.go`、`collab_run.go`(RunWith 的 ConvId)、`frontend/src/types.ts`、`frontend/src/composables/useSettings.ts`、`frontend/src/composables/useConversations.ts`、`frontend/src/App.vue`(historyLimit watch)
> 审查者:persist-reviewer(协同 agent)
> 审查时间:2026-12-12

## 0. 范围与方法

读取情况:

| 文件 | 是否读完 | 备注 |
| --- | --- | --- |
| `settings.go` | 读完(全部 24.9KB) | 结构体字段逐个与 `frontend/src/types.ts:540-594` 对表 |
| `uistate.go` | 读完 | 原子写取舍注释与实测 perf 结论一致 |
| `appdir.go` / `window_state.go` / `window_state_other.go` / `labels_api.go` | 读完 | 迁移与窗口状态持久化 |
| `memory.go` / `memory_api.go` | 读完 | 4 处 `os.WriteFile` 逐一核对 |
| `workspace.go` | 读完 | 只看登记/索引/持久化与只读/写路径划分;路径安全(symlink/junction 解析)由其它维度覆盖 |
| `workspace_commitlock.go` / `workspace_dirty.go` / `workspace_files.go` | 读完 | |
| `plan.go` | 读完 | 解析宽容度与清理时机 |
| `git.go` | 读完 | 影子仓库、忽略规则、候选集、diff 闸、revert |
| `git_candidates.go` / `git_scale.go` | 读完 | |
| `skill.go` / `assets/skills/`(7 项) | 读完 | 落地/升级/退役/优先级 |
| `skill_builtin_legacy.go`(前 70 行 + 键表)、`skill_builtin_legacy_coding_plan.go`、`skill_builtin_legacy_coding_split.go`(抽查) | 读相关段 | 只关心快照覆盖面与维护约定 |
| `promptstore.go` / `prompts_api.go` | 读完 | 读写/备份/迁移/渲染 |
| `acp/server.go` / `acp/rpc.go` / `acp/types.go` / `acp_bridge.go` | 读完 | 分帧、错误处理、会话与工作区耦合、降级路径 |
| `file_write.go` / `attachments.go` / `paste_text.go` / `pasteimage.go` / `imageattach.go` / `tempfiles.go` / `prune.go` | 读完 | `prune.go` 实际是上下文占位化,不是文件清理(见 §0.2) |
| `frontend/src/types.ts`(380-594)、`useSettings.ts`、`useConversations.ts`、`App.vue:630-720` | 读相关段 | 前后端契约与裁剪路径核对 |
| go-git v5.19.2 依赖源码 `worktree.go` / `worktree_status.go` | 读相关段 | 只为确认 `HardReset` 对未跟踪/被忽略文件的语义 |

有意跳过:`agent/` 内部实现(其它维度)、`compact*`(已有独立报告)、`mcp.go` 细节、各 `*_test.go` 内容(只在需要判断"是否已有断言兜住"时按文件名检索)、`scripts/e2e-*.mjs`。

方法:全文阅读 + 写盘点清单(逐条核对 `os.WriteFile` / `atomicWriteFile` / `CreateTemp+Rename`)+ 数据流追踪(前端 UI 状态 → RPC → 磁盘 → 启动回读 → 注入 system prompt)+ 前后端字段对表 + 只读检查本机真实数据目录 `%AppData%\Felix`(仅读)。未执行 `wails build`、未跑 `go test ./...`、未写入任何文件(除本报告)。

### 0.1 写盘点清单(重点问题 1 的直接回答)

生产代码里所有落盘点,以及「原子性 / fsync / 读侧回退」三项实况:

| 落盘对象 | 写入点 | 原子写 | fsync | 读侧损坏回退 | 结论 |
| --- | --- | --- | --- | --- | --- |
| `settings.json` | `settings.go:517` | ✅ `atomicWriteFile` | ✅ | ✅ 回读 `.bak`(`settings.go:316-339`) | 合格(唯一做全套的) |
| `settings.json.bak` | `settings.go:515` | ✅ | ✅ | — | 合格 |
| `uistate\*.json` | `uistate.go:107-133` | ✅ temp+rename | ❌ 有意省略(`uistate.go:107-126` 注释:fsync 实测峰值 1028ms,界面卡顿) | ✅ 单键损坏跳过,不影响其它键 | 合格(取舍有据) |
| `workspace\index.json` | `workspace.go:101` | ❌ `os.WriteFile` | ❌ | ❌ `_ = json.Unmarshal` 吞错(`workspace.go:86`),无 `.bak` | **不合格 → R2** |
| `conversations\<id>.json` | `git.go:456` | ✅ `atomicWriteFile` | ✅ | ⚠️ 读侧会尝试 `<snap>.bak`,但**没有任何代码写这个 .bak** | **半合格 → R6** |
| 工作区文件(`write`/`edit` 工具) | `file_write.go:21` | ✅ | ✅ | — | 合格 |
| `MEMORY.md` / `AGENTS.md` / `global_memory.md` | `memory.go:111`、`memory.go:125`、`memory.go:158`、`memory.go:235` | ❌ `os.WriteFile` ×4 | ❌ | ❌ | **不合格 → R5** |
| `prompts\default.md`(用户提示词) | `promptstore.go:492` | ❌ `os.WriteFile` | ❌ | ✅ 解析失败整份回落内置默认(有降级,静默) | 不合格 → R19 |
| `skills\<名>\SKILL.md` | `skill.go:185` | ❌ `os.WriteFile` | ❌ | ❌ 半截文件会被永久当成「用户编辑过」 | 不合格 → R19 |
| `.felix\pastes\*.md` | `paste_text.go:52` | ❌ | ❌ | ❌ | 见 R19 |
| `attachments\<conv>\<图>` | `pasteimage.go:43` | ❌ | ❌ | ❌ | 见 R19 |
| `window.json` | `window_state.go:147` | ❌ | ❌ | ✅ 解析失败当无状态(窗口居中) | 可接受(P3) |
| `git\<id>.disabled` / `.scale` | `git_scale.go:108`、`git_scale.go:79` | ❌(内容无关紧要) | ❌ | ✅ | 可接受 |
| `collab\<conv>\*.json` | `collab.go:297` | ✅ `atomicWriteFile` | ✅ | — | 合格 |
| `plan.md` | 由 `write`/`edit` 工具写 → `atomicWriteFile`;宿主只删(`plan.go:115`) | ✅ | ✅ | — | 合格 |
| `git\<id>\**(影子仓库)** | go-git 自管 | 依赖库实现 | ❌ | ❌ 仓库损坏无自愈 | 见 R15 |

### 0.2 重点问题索引

| 必答问题 | 对应结论 |
| --- | --- |
| 1 写盘原子性 / fsync / 半截 JSON | §0.1 表 + R2(最严重)、R5、R6、R19、R15 |
| 2 前后端契约(Settings / UIState) | R13(UIState 无 schema、天然不漂移,结论:LGTM) |
| 3 并发写 | R2(索引)、R5(记忆)、R3(脏路径)、R17(跨进程)、R20(锁表/状态表无界) |
| 4 迁移与升级 | R14(应用目录迁移)、R19(技能/提示词半截文件)、R21(技能快照覆盖)、R10(ACP 不迁移) |
| 5 git 子系统 | R1(最严重)、R3、R15(损坏自愈)、R16(无安全引用) |
| 6 记忆预算 | R18(预算本身成立、不切 UTF-8;命中/删除口径的毛病在 remove/replace) |
| 7 ACP | R7(降级放行)、R8(忙循环)、R9(帧上限)、R10(初始化)、R22(杂项口径) |
| 8 清理 / 孤儿 | R4(主要)、R20 |

## 1. 结论摘要

这一维度的整体骨架是对的:设置读写是全项目唯一做满「原子写 + fsync + 版本备份 + 损坏回读」的模块;UI 状态用「一 key 一文件 + 原样值」巧妙避开了前后端 schema 漂移;工作区登记有 `workspaceIdxMu` + `setIfAbsent`,把「懒创建覆盖显式登记」这类经典事故挡在门外;技能升级有「未编辑才升级 + 退役快照」,提示词有「旧语法整份备份而不是静默失效」。这些都是踩过坑之后留下的正确约束,**不能碰**。

但有三件事必须马上处理:

1. **`RevertWorkspaceCode` 用 go-git 的 `HardReset` 会删掉工作区里所有未跟踪文件,而且因为 `resetWorktree` 传的是 `excludeIgnoredChanges=false`,被忽略的也算在内**——在真实项目工作区里点一次「回退到此回复」,`node_modules/`、`dist/`、`.venv/`,甚至用户自己的 `.git/` 都会被逐个文件删掉。代码只给 `AGENTS.md`/`MEMORY.md`/`.felix/pastes` 做了暂存写回。这是本维度唯一的 P0。
2. **工作区登记的「唯一真相」`workspace\index.json` 是非原子整份覆盖写,读侧又吞掉解析错误**;一旦留下半截文件,`loadWorkspaceIndex` 返回空表,下一次任何懒创建都会拿空表合并后写回,**全部登记永久丢失**,于是所有项目对话静默改道到临时目录——恰好是 AGENTS.md 反复警告的那个后果。
3. **孤儿从不回收**:`historyLimit` 裁剪只切前端数组(`App.vue:669-678`),不调后端 `DeleteWorkspace`;本机数据目录实测 `git\` 227 个仓库目录、`workspace\index.json` 35 条登记、前端索引只剩 5 个对话,`conversations\` 6 个文件——两三年的对话删了,影子仓库和缓存目录全留在盘上,而且每个都是可被 `ReuseWorkspace`/`DeleteWorkspace` 语义误触的活数据。

其次值得说清的两点:ACP 客户端不支持 `session/request_permission` 时工具授权**全放行**(含工作区外写与任意 shell),这是文档写明的取舍但现在风险面比文档描述的大;协同 agent 的脏文件记录落在 `cl-*` 桶里,主对话提交永远取不到,同轮既写工具又派单时协同 agent 改的文件会静默缺席版本历史。

## 2. 问题清单

### [P0][R1] 「回退到此回复」用 go-git HardReset:删掉工作区所有未跟踪文件,且包含被忽略的文件(含用户自己的 `.git`、`node_modules`)

- **位置**:`git.go:876-915`(关键行 `git.go:905`、`git.go:906`、`git.go:907`、`git.go:900`);依赖源码 `go-git v5.19.2 worktree.go:446-447`、`worktree.go:506-507`;`paste_text.go:95-97`(团队已观察到「未跟踪文件会被删」)
- **分类**:数据一致性
- **现象**:`RevertWorkspaceCode` 取到 worktree 后只暂存了记忆文件与粘贴目录,然后直接 `wt.Reset(HardReset)`;且它**没有**像 `CommitWorkspace` 那样给 worktree 设 `Excludes`(`git.go:638` 设了,`git.go:900` 没设)。go-git 的 `resetWorktree` 用 `diffStagingWithWorktree(true, false)` 生成变更集——`excludeIgnoredChanges=false`,即把工作区里**每个**不在索引中的文件都算进来;对这类变更 `checkoutChange` 走 `merkletrie.Delete` 分支的 `rmFileAndDirsIfEmpty`,直接 `Remove` 文件并删空父目录。影子仓库的索引里只有「被跟踪的源码」,所以 `node_modules/**`、`dist/**`、`.venv/**`、用户 `.gitignore` 命中的 `.env`/`*.log`/本地数据库,以及工作区里用户自己的 `.git/**` 全部属于未跟踪 → 全部被删。
- **证据**:
  ```go
  // git.go:900-915
  wt, err := repo.Worktree()
  if err != nil {
      return RevertResult{Error: err.Error()}
  }
  // 记忆文件与粘贴材料不参与回退:HardReset 会删掉/覆盖目标版本里没有的它们,先暂存、reset 后原样写回
  saved := snapshotMemoryFiles(ws)        // 905:只保护 AGENTS.md / MEMORY.md
  savedPastes := snapshotPasteFiles(ws)   // 906:只保护 .felix/pastes(且总量上限 32MB)
  if err := wt.Reset(&git.ResetOptions{Commit: *target, Mode: git.HardReset}); err != nil {
      restoreMemoryFiles(ws, saved)
      restorePasteFiles(convId, ws, savedPastes)
      return RevertResult{Error: "回退失败:" + err.Error()}
  }

  // 依赖源码 go-git v5.19.2 worktree.go:446-447(深层原因)
  func (w *Worktree) resetWorktree(t *object.Tree, files []string) error {
      changes, err := w.diffStagingWithWorktree(true, false) // false = 不排除被忽略的变更
  // worktree.go:506-507
  case merkletrie.Delete:
      return rmFileAndDirsIfEmpty(w.Filesystem, ch.From.String())
  ```
- **为什么是问题**:触发路径就是产品主功能:任意 AI 气泡操作行的「回退到此回复」→ 前端调 `RevertWorkspaceCode`。工作区是用户的项目目录时(本机把本仓库当工作区,里面就有 `frontend/node_modules` 和 `.git`),一次点击即可造成:①依赖/构建产物/虚拟环境被逐文件删除,恢复需重新 `npm i`/`uv sync`;②用户 `.gitignore` 里那些**只存在本地、不可再生**的东西(`.env`、数据库文件、上传目录、日志、证书)**永久丢失**;③工作区若含用户自己的 `.git/` 目录,本地版本库连历史一起没了。附带代价:几千上万文件的删除会让这次 RPC 卡十几秒到几分钟(`Reset` 还得先整树遍历建 root node)。测试没兜住:`git_revert_code_test.go`、`git_external_test.go`、`git_memory_protect_test.go` 都只断言「被跟踪文件恢复」与「记忆不被复活」,没有一条断言未跟踪/被忽略文件仍在。
- **置信度**:高(未跟踪文件会被删:团队注释 `paste_text.go:95` 已实测确认;「被忽略的也被删」这一层由 `excludeIgnoredChanges=false` 直接推出,机制无歧义)。仍需现场复核一次:见 §4 第 1 条。
- **建议**:
  1. 不再用 `HardReset`。改成「只处理索引与目标树的差异」:遍历 `HEAD..target` 的 `object.DiffTree`,对每个变更路径从目标 blob 写回(用现成的 `atomicWriteFile`),对目标树里不存在的**曾跟踪**路径才删除。这样语义从「工作区 == 某个提交」收紧成「被跟踪文件回到该提交」,是回退功能真正想要的。
  2. 若短期保留 `HardReset`,至少:①`wt.Excludes = shadowRepoExcludes()`(和提交侧同一份规则,至少能保住依赖目录);②reset 前把当前索引/HEAD 打一个 `refs/felix/pre-revert-<ts>` 安全引用;③对「将删除的未跟踪文件数」先统计,非零时在返回结果里报数并让前端二次确认;④`.git` 等目录必须显式排除。
  3. 补测试:工作区放 `node_modules/x.js`、`dist/a.js`、`.git/HEAD`、一个被 `.gitignore` 命中的 `.env`,提交一个被跟踪文件后 revert,断言这四者仍在。

### [P1][R2] `workspace\index.json` 非原子写 + 读侧吞解析错误:半截文件会让全部工作区登记永久丢失

- **位置**:`workspace.go:79-92`(`loadWorkspaceIndex`)、`workspace.go:94-102`(`save`)、`workspace.go:111-127`(`set`)、`workspace.go:129-147`(`setIfAbsent`)
- **分类**:数据一致性 / 并发安全
- **现象**:读侧 `os.ReadFile` 成功后 `_ = json.Unmarshal(data, idx)`,解析失败被完全吞掉并继续用空 map;写侧是全项目唯一没用 `atomicWriteFile` 的关键索引(`os.WriteFile` 直接截断重写)。而 `set`/`setIfAbsent`/`remove` 都是「锁内重新 load 盘上最新状态 → 改一条 → 整体写回」,于是半截文件会被当成「空表」参与合并,再写回磁盘。
- **证据**:
  ```go
  // workspace.go:79-92
  func loadWorkspaceIndex() (*workspaceIndex, error) {
      root, err := workspaceRoot()
      ...
      if data, err := os.ReadFile(idx.path); err == nil {
          _ = json.Unmarshal(data, idx)   // 86:损坏 = 静默空表(无日志、无 .bak)
      }
      if idx.Workspaces == nil {
          idx.Workspaces = map[string]string{}
      }

  // workspace.go:94-102
  func (idx *workspaceIndex) save() error {
      idx.mu.Lock()
      defer idx.mu.Unlock()
      data, err := json.MarshalIndent(idx, "", "  ")
      ...
      return os.WriteFile(idx.path, data, 0o644)   // 101:截断 + 写,非原子、无 fsync
  }

  // workspace.go:111-127 set:锁内以「盘上最新」为基线合并
  latest, err := loadWorkspaceIndex()
  latest.Workspaces[convId] = path
  return latest.save()
  ```
- **为什么是问题**:①写入频率不低——每次新建对话的懒创建、`ReuseWorkspace`、`OpenWorkspaceFolder`、ACP `session/new` 都会整份重写这个文件,断电/蓝屏/磁盘满/杀软占用都落在窗口里;②一旦损坏,**后果被 set 放大成永久**:`loadWorkspaceIndex` 返回空表 → `set` 拿空表写回 → 磁盘上只剩刚加的这 1 条,其余 34 条(本机实测)永久消失,而且**没有任何日志**;③丢失后 `workspaceIfRegistered` 全部返回 false,读路径(`ReadPlanTasks`/`ListWorkspaceFiles`/`GetMemories`/状态栏)显示「无工作区」,写路径 `workspaceFor` 给每个旧对话懒创建**新的空临时工作区**——用户以为对话还在项目里干活,实际模型在空目录里新建同名文件;④`workspaceIdxMu` 只保护进程内,两个实例(GUI + `felix --acp`,或用户双击两次)同时写就是互相覆盖(见 R17)。
- **置信度**:高
- **建议**:`save()` 改用 `atomicWriteFile`;`loadWorkspaceIndex` 解析失败时 `ctxlog.Emit("", "workspace_index_corrupt", …)` 并回读 `index.json.bak`(保存前留一份,与 `settings.go` 完全同构);解析失败**不要**返回空表参与合并——宁可让 `set` 返回错误(让上层 `CreateWorkspace` 返回 "" 而不是写坏数据)。同时把「读→改→写」改成全程持 `workspaceIdxMu` 且只 load 一次(现在是 load 两次:调用方 load + 锁内 load,虽然正确但白读一次盘)。

### [P1][R3] 协同 agent 写过的文件不会进入版本历史:脏路径落在 `cl-*` 桶,主对话提交取不到

- **位置**:`workspace_dirty.go:91-127`(`noteToolWorkspaceChange`)、`git.go:648-661`、`collab_run.go:462-469`(`ConvId: v.ID` 即 `cl-*`)
- **分类**:数据一致性
- **现象**:引擎在 `actx` 里注入的 `ConvIdKey` 是本次请求的 `ConvId`;协同 agent 的 `agent.StreamRequest{ConvId: v.ID}` 是 `cl-*`,于是它执行 `write`/`edit` 后,脏路径被登记在 `dirtyStates["cl-…"]`。主对话收尾时前端调 `CommitWorkspace(mainConvId,…)`,取的是 `takeDirty(mainConvId)`。两者永不相等。而 `takeDirty` 是「取出并清空」,`cl-*` 那份从此没人取 → 既漏提交,又永久占内存。
- **证据**:
  ```go
  // workspace_dirty.go:91-96
  func (a *App) noteToolWorkspaceChange(ctx context.Context, name string, args json.RawMessage) {
      convId := ctxConvId(ctx)          // 协同 agent 这里是 cl-*
      if convId == "" { return }
      if name == shellToolName() { noteDirtyUnknown(convId); return }
  // ... workspace_dirty.go:127
          noteDirtyPath(convId, rel)    // 记到 cl-* 桶

  // git.go:648-661(提交侧只认主对话 id)
  dirty, unknownChange := takeDirty(convId)
  if len(dirty) > 0 && !unknownChange {
      for _, p := range dirty { ... }           // 精确路径分支
  } else {
      changed, removed = commitCandidates(ws, since, tracked)   // 全量 mtime 兜底
  }
  ```
- **为什么是问题**:两条后果。①**兜底分支不出错**,所以「只有协同 agent 改过文件」时靠 mtime 扫描还能提交上;②但只要**主对话同轮也写过文件**(很常见:主对话先写脚本、再派单让协同 agent 改另一批文件),`dirty` 非空且 `unknownChange=false` → 走精确路径分支,协同 agent 改的那批文件**不会进这次提交**。而这次提交推进了 HEAD,`since` 随之前移,下轮 `commitCandidates` 的 `base = since - 2s`,那些文件的 mtime 更早 → **再也不会被扫到**;它们因此长期停留在「未跟踪」状态,一旦用户点「回退到此回复」,按 R1 会被当作未跟踪文件删掉。也就是:漏提交 + 后续被删,静默完成。
- **置信度**:中高(机制确定;需确认「主对话与协同 agent 在同一个提交窗口里都写过」的实际频率)
- **建议**:`noteToolWorkspaceChange` 里把 `convid` 归一化——复用现成的 `collabOwnerConv(convId)` 映射回主对话(与 `workspaceFor`/`CurrentModel` 完全同构),或直接在 `noteDirtyPath/noteDirtyUnknown/takeDirty` 入口做一次映射,保证「凡共享同一工作区的写者都登记在同一个桶」。另外 `takeDirty` 之后应把 `cl-*` 桶一并清掉(或干脆不再产生它们)。

### [P2][R4] 孤儿数据从不回收:historyLimit 裁剪只切前端数组,影子仓库/快照/缓存永久留在盘上

- **位置**:`frontend/src/App.vue:668-678`(裁剪逻辑)、`frontend/src/composables/useConversations.ts:107-116`(只有显式删除才调 `DeleteWorkspace`)、`workspace.go:334-372`(`deleteWorkspaceData`,唯一的清理入口)、`acp_bridge.go:139-166`(`session/new` 登记即永久)
- **分类**:资源泄漏
- **现象**:`deleteWorkspaceData` 是唯一会清 `git\<id>`、`conversations\<id>.json`、`toolcache\<id>`、`attachments\<id>`、`compact\<id>`、工作区登记的地方,它只由前端「删除对话」经 `DeleteWorkspace` 触发。而「历史保留条数」超限时的自动裁剪是纯前端 `setChat` 切片,不调任何后端方法;ACP 会话(`acp-<ts>-<n>`)登记后也没有任何 `session/close` 之类回收点。
- **证据**:
  ```ts
  // frontend/src/App.vue:668-678
  watch([() => settings.value.historyLimit, () => conversations.value.length], () => {
    const limit = settings.value.historyLimit;
    if (!limit || limit <= 0) return;
    setChat((s) => {
      if (s.conversations.length <= limit) return s;
      const keep = s.conversations.slice(0, limit);   // 只动内存
      ...
  ```
  本机数据目录实测(只读统计):`%AppData%\Felix\git\` 227 个仓库目录、`workspace\index.json` 35 条登记、`conversations\` 6 个快照、前端 UI 索引里只剩 5 个对话、`toolcache\` 12 个目录、`attachments\` 1 个目录。`git\` 下绝大多数 id 已不在 `index.json` 中。
- **为什么是问题**:①盘占用单调增长且无上限(每对话一份 go-git 对象库,本机 `git\` 18.1MB,大工作区可到 GB 级);②这些残留是**活数据**:`workspaceIfRegistered` 对「未登记但 `workspace\<id>` 目录存在」的老对话仍然返回路径,`ReuseWorkspace(fromConvId)` 也能被一个残留 id 命中;③`compact\<id>`/`toolcache\<id>` 里的内容含对话正文片段,用户删了对话却还留在盘上,是隐私面的意外留存。
- **置信度**:高
- **建议**:①宿主增加一个「孤儿回收」:`DeleteWorkspace` 之外,提供一个 `PruneOrphans(keepConvIds []string)` 由前端在启动/裁剪后调用(或后端在 startup 时按 `workspace\index.json` + `conversations\` 目录做一次对账,只清理「既不在 index、也没有对应快照」的 `git/toolcache/compact/attachments` 目录);②ACP 会话改成「同一 cwd 复用同一个 convId」或进程退出时清理自己登记的 id;③给回收加日志与 `dry-run` 结果数,避免误删(务必先确认目标 id 不在任何索引里)。

### [P2][R5] 记忆写盘非原子(4 处 `os.WriteFile`),且全局记忆被多对话并发读改写,无锁

- **位置**:`memory.go:111`、`memory.go:125`、`memory.go:158`、`memory.go:235`;`memory.go:139-160`(`removeMemoryLines`)、`memory.go:209-240`(`replaceMemoryLine`)
- **分类**:并发安全 / 数据一致性
- **现象**:四条写路径都是「读全量 → 内存拼 → `os.WriteFile` 整份覆盖」,既没有临时文件+rename,也没有任何互斥。`global_memory.md` 位于 `%AppData%\Felix\`,**所有对话共享**,而协同 agent、多个后台对话、ACP 会话都是并发 goroutine 执行工具。
- **证据**:
  ```go
  // memory.go:104-113(appendMemoryFile)
  if limit := memoryBudget(name); limit > 0 && len(out) > limit { ... }
  if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
      return prev, err
  }
  // memory.go:209-240(replaceMemoryLine,同样 读全量 → 改一行 → 整份写)
  out := strings.Join(lines, "\n")
  ...
  if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
  ```
- **为什么是问题**:①丢更新:A 读 8KB → B 读 8KB → A 删一行写回 → B 加一行写回,B 的写覆盖 A 的删(或反之),一次 `memory(action=remove)` 静默失效,而模型以为成功;②写盘非原子:进程被杀/磁盘满时留下半截 `MEMORY.md`,而它每轮无条件注入 system prompt,半截内容是**结构上合法但语义残缺**的记忆(不会被任何校验拦下);③`AGENTS.md` 走 `rewriteMemoryFile`(`memory.go:125`)同罪——它是「项目规范」,坏一次影响该工作区所有后续对话。
- **置信度**:高(机制确定)。并发窗口:协同 agent 是产品主路径,两个 agent 同时 `memory add` 完全可能。
- **建议**:①四条写路径改 `atomicWriteFile`(已存在,`file_write.go:21`);②加一把包级 `memoryMu sync.Mutex`,把「读→改→写」整体串起来(记忆写入是低频动作,串行代价可忽略);③`removeMemoryLines` 的返回值已经带剩余内容,顺手按预算复核一次(目前 remove 不校验上限——虽然只会变小,但多行条目删半截会留下结构残缺)。

### [P2][R6] 对话快照的 `.bak` 回读是死路径:没有任何代码写 `conversations\<id>.json.bak`

- **位置**:`git.go:494-522`(`LoadConversation`),对照 `git.go:438-456`(`writeConvSnapshot`)、`git.go:420-431`(`snapshotHasMessages`)
- **分类**:文档不符 / 数据一致性
- **现象**:`LoadConversation` 在快照解析失败时记 `ctxlog` 并尝试 `readConvSnapshotFile(snapPath + ".bak")`,注释写「尝试回读备份(上一份有效文件)」。全仓检索 `.bak` 只有三处写盘:`settings.json.bak`(`settings.go:515`)、测试里手写的假 `.bak`(`snapshot_atomic_test.go:123`),以及这个**只读不写**的地方。
- **证据**:
  ```go
  // git.go:509-514
  var snap ConvSnapshot
  if err := json.Unmarshal(data, &snap); err != nil {
      ctxlog.Emit(convId, "conv_snapshot_corrupt", map[string]any{"bytes": len(data), "err": err.Error()})
      log.Printf("对话快照 %s 解析失败(%v),尝试回读备份", filepath.Base(snapPath), err)
      if bak, ok := readConvSnapshotFile(snapPath + ".bak"); ok {   // 510:永远读不到
          ...
  // 对照 git.go:420-431:空快照守卫对「损坏文件」不保护
  func snapshotHasMessages(snapPath string) bool { ... if err := json.Unmarshal(data, &snap); err != nil {
      return false   // 快照本身已损坏时不保护:让新数据覆盖掉坏文件
  ```
- **为什么是问题**:快照损坏(磁盘问题、外部工具写坏、跨版本残留)时,①「回读备份」这条路走不通;②`snapshotHasMessages` 对损坏文件返回 false,于是空快照守卫失效 → 前端拿到空对话后**下一次保存就把损坏文件覆盖掉**,真历史彻底没了。也就是说 `writeConvSnapshot` 的原子写是唯一的防线,注释里承诺的第二道防线并不存在。10MB 量级的快照也意味着这类损坏一旦发生就不可重建。
- **置信度**:高
- **建议**:要么在 `writeConvSnapshot` 里保留上一版(与 settings 同构:覆盖前把当前有效文件 `atomicWriteFile` 到 `.bak`),要么删掉 `LoadConversation` 里的 `.bak` 分支与注释,别留假承诺。倾向前者(清单里快照是唯一不可再生的对话正文)。

### [P2][R7] ACP 客户端不支持 `session/request_permission` 时工具授权全放行——含工作区外写入与任意 shell

- **位置**:`acp_bridge.go:554-604`(关键行 `acp_bridge.go:598-599`)、`agent.go:63-69`(`requestToolAsk` 是唯一漏斗)、`agent/loop.go:931-947`(工作区外写确认与 ask 模式确认都走同一个漏斗)
- **分类**:安全边界(数据一致性相关:放行即任何路径可写)
- **现象**:`askTool` 在客户端回 `-32601` 时 `return true`,即「允许」。而 `requestToolAsk` 是**所有**需要用户表态的工具调用的唯一出口:包括 `permissionMode=ask` 的工具确认、以及「写入目标逃逸工作区」时引擎强制的确认条(`why=="outside"`)。
- **证据**:
  ```go
  // agent/loop.go:935-947(确认条的唯一来源)
  // 工作区外写入:任何权限模式下都要用户确认一次
  outsideTarget := host.OutsideWriteTarget(toolName, argsRaw, ws)
  if outsideTarget != "" && !confirmed {
      allowed, why = false, "outside"
  }
  if !allowed && (why == "ask" || why == "always" || why == "outside") {
      allowed = host.AskTool(ctx, StreamEvent{...}, toolName, tc.Function.Arguments)   // → requestToolAsk → acpHooks.askTool

  // acp_bridge.go:594-604
  switch {
  case err == nil:
      if opt == "allow-always" { ... }
      return opt == "allow-once"
  case acp.IsMethodNotFound(err):
      return true // 客户端不支持授权请求:放行(风控仍在工具与工作区层面)
  case errors.Is(err, acp.ErrCancelled) || errors.Is(err, context.Canceled):
      return false
  ```
- **为什么是问题**:注释里「风控仍在工具与工作区层面」并不成立——「工作区层面」的风控正是通过同一个 `requestToolAsk` 弹确认条实现的(`agent/loop.go:935-947`:目标逃逸工作区时先置 `why="outside"` 强制不允许,再由 `host.AskTool` 问用户;ACP 下这里被无条件回答「允许」)。放行 = 连这条也放行。而 ACP 的典型用法恰恰是「编辑器把 agent 接进来跑长任务」,客户端实现 `request_permission` 的并不普遍(Zed 等客户端的支持是逐步加的)。风险不是理论:一个提示注入(比如 read 到一个恶意 README)就能直接 `pwsh -c ...` 或写 `%USERPROFILE%\.ssh\authorized_keys`。
- **置信度**:高(放行路径已按 `agent/loop.go:941-947` 逐行确认;风险等级取决于用户的客户端,故列 P2 而非 P1)
- **建议**:把「无授权能力」降级为更窄的放行策略:①客户端不支持 `request_permission` 时只放行**工作区内**的写工具,逃逸工作区的写入与命令工具一律拒绝并在结果里说明「当前客户端不支持授权,已拒绝;请在 Felix 设置里改 yolo 或用支持授权的客户端」;②或者要求显式开关(启动参数 `--acp-yolo` 或设置项)才允许全放行;③无论如何,`AlwaysAsk` 类工具不应被这一路径绕过。

### [P2][R8] ACP `Prompt` 在连接断开后进入忙循环:每次循环都调一次 `StopStream`

- **位置**:`acp_bridge.go:357-382`(关键行 `acp_bridge.go:365-368`)
- **分类**:性能 / 资源泄漏
- **现象**:`select` 的 `case <-ctx.Done()` 分支里 `StopStream(reqId)` + `canceled=true`,但**没有把 ctx.Done 置空也没有 break**。ctx 被取消后该 channel 永久就绪,而 `sink` 通常为空、`done` 尚未关闭 → 下一轮 `select` 又会立刻选中它,形成紧循环,直到 `StartStream` 返回。
- **证据**:
  ```go
  // acp_bridge.go:357-370
  loop:
  for {
      select {
      case ev := <-sink:
          if reason, terminal := h.handleEvent(s, c, ev); terminal { stopReason = reason; break loop }
      case <-ctx.Done():
          // 连接断开:停掉这一轮,继续把事件排空,否则引擎会卡在发事件上
          h.app.StopStream(reqId)      // 367:每轮循环都调一次
          canceled = true
      case <-done:
  ```
- **为什么是问题**:客户端断开(编辑器关窗、管道断)是最常见的收尾路径,此时引擎还在被 StopStream 取消的过程中(可能要几十毫秒到几秒:工具调用要等 ctx 传播)。这段窗口里该 goroutine 会以每秒几十万次的频率调 `StopStream`(内部还要拿引擎的停止表锁),烧一个核并拖慢取消传播本身。
- **置信度**:高
- **建议**:引入局部变量 `ctxDone := ctx.Done()`,命中后 `h.app.StopStream(reqId); canceled = true; ctxDone = nil`(nil channel 永不就绪),即标准的「一次性 cancel 处理」写法。

### [P2][R9] ACP 读帧上限在整行读入之后才检查:单行超长输入可撑爆内存

- **位置**:`acp/rpc.go:104-116`(关键行 `acp/rpc.go:107`、`acp/rpc.go:109`)
- **分类**:资源泄漏 / 输入校验
- **现象**:用 `bufio.Reader.ReadBytes('\n')` 一次读完整行再判断 `len(trimmed) > maxFrameBytes`;`ReadBytes` 内部按需扩容且无上限,所以「没有换行符的一亿字节」会先被完整读进内存,然后才被拒绝。
- **证据**:
  ```go
  // acp/rpc.go:105-113
  for {
      line, err := br.ReadBytes('\n')
      if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
          if len(trimmed) > maxFrameBytes {          // 109:此时已经分配完了
              readErr = fmt.Errorf("acp: 单条消息超过 %d 字节上限", maxFrameBytes)
              break
          }
          c.dispatch(ctx, trimmed)
      }
  ```
- **为什么是问题**:客户端(或中间管道里的错误程序)吐一个无换行的超长流 → 进程内存暴涨到 OOM,而这是「本该被上限挡住」的输入。虽然 ACP 只接本地可信客户端,但 32MB 常量表明作者本意是有界的,当前实现没有兑现。
- **置信度**:高
- **建议**:改用 `bufio.Scanner` + `scanner.Buffer(buf, maxFrameBytes)`(超限时 `ErrTooLong`),或手写 `io.LimitedReader` + 逐块累积,在超过上限时立刻断开并报错。

### [P2][R10] ACP 模式不走 `startup`:内置技能不落地、legacy 提示词不迁移、临时文件不清扫、埋点不初始化

- **位置**:`main.go:19-22`、`acp_bridge.go:713-746`(`runACPAgent`)、对照 `app.go:109-119`(`startup`)
- **分类**:数据一致性 / 可维护性
- **现象**:GUI 走 `app.startup`,里面 `ensureBuiltinSkills()`(落地 + 退役清理)、`initCtxLog()`、`initPerfLog()`、`webdoc.SweepLeftoversAsync()`、`SweepTempImagesAsync()`。`runACPAgent` 只设 `ctx`/`SetBaseContext` + 起 MCP 连接,上面五件事一件都没做。
- **证据**:
  ```go
  // acp_bridge.go:715-722
  log.SetOutput(os.Stderr)
  app := NewApp()
  ctx, cancel := context.WithCancel(context.Background())
  defer cancel()
  app.ctx = ctx
  app.engine.SetBaseContext(ctx)
  // 之后直接 newACPHost / RefreshMCP / acp.Serve —— 没有任何 initCtxLog/ensureBuiltinSkills/Sweep
  ```
- **为什么是问题**:①只用 ACP 的用户(从没开过 GUI)机器上不会有 `%AppData%\Felix\skills\coding`,于是 `use_skill("coding")` 直接失败——技能索引里也看不到它(skillIndexText 只扫已存在的目录),这是「按文档该能用却用不了」;②退役技能清理(`retireBuiltinSkillsIn`)永不执行,老技能残留继续进索引、诱导模型多跑一次 `use_skill`;③`migrateLegacyPromptOverride` 只由前端 `ConsumeStartupNotice` 触发,纯 ACP 用户手里若还是旧语法提示词文件,会**每轮**解析失败→回落默认(日志 spam,自定义全失效);④`temp` 目录不清理。这些都是「换个入口就少一半初始化」的典型耦合。
- **置信度**:高
- **建议**:把 `startup` 里与窗口无关的部分抽成 `app.initCommon()`(技能落地、ctxlog/perf 初始化、两处清扫),GUI 与 ACP 各调一次;`migrateLegacyPromptOverride` 挪进 `initCommon`(它本来就是幂等的,靠 `sync.Once` 只是为了避免前端重复拉)。

### [P2][R11] 提示词覆盖文件在热路径上被反复整份读盘+解析:每轮模型请求约 70 次

- **位置**:`promptstore.go:506-527`(`promptText`)、`promptstore.go:461-479`(`readPromptOverrideDocs`)、`promptstore.go:561-563`(`toolDescription`)、`tools.go:856-859`(`builtinToolSchemasFor`)、`host_adapter.go:44-59`、`agent/loop.go:332`/`389`/`465`
- **分类**:性能
- **现象**:`promptText` 每次都调 `readPromptOverrideDocs()`——`os.ReadFile` + `parsePromptDoc`(逐行正则 + 建 map)。而工具描述走 `toolDescription → promptText`,`builtinToolSchemasFor` 对**每个**内置工具(共 23 个 `registerTool`)调用一次;`ToolSchemas` 在引擎的一轮里被调 3 次(常规 / 压缩 schema / 又是一次),`SystemContext`、`base` 片段、`attach_note`、`meta` 各再读一遍。
- **证据**:
  ```go
  // promptstore.go:506-517
  func promptText(key string, vars map[string]any) string {
      if override, err := readPromptOverrideDocs(); err != nil {   // 每次调用都读盘 + 解析
          log.Printf("读取自定义提示词失败(本次使用内置默认): %v", err)
      } else if tpl, ok := override[key]; ok && strings.TrimSpace(tpl) != "" {
  ...
  // tools.go:856-859
  for _, t := range builtinTools {
      desc := toolDescription(t.Name, view)   // → promptText → readPromptOverrideDocs
  ```
- **为什么是问题**:每轮对话 60~70 次「打开 + 读 + 正则切分 + 建 map」,叠加在流式请求的同步路径上(用户感知为「点了发送到第一个 token 之间的延迟」),并且制造大量短命对象给 GC。文件通常不存在(`os.ReadFile` 直接 ENOENT)时开销还小,一旦用户做了任何提示词自定义(本机 `%AppData%\Felix\prompts\default.md` 实测存在,2026 字节),每次都是整份解析。这与项目自己的「提交卡顿」排查口径(perfmon + 避免热路径重复 IO)是矛盾的。
- **置信度**:高(调用次数可数);影响量级取决于磁盘与文件大小,故 P2。
- **建议**:给 `readPromptOverrideDocs` 加 mtime+size 缓存(照抄 `git.go:288-306` 的 `userExcludePatterns` 做法,连字段都一样),或在 `promptText` 层用 `sync.OnceValue`-风格的原子快照 + 失效时间;另外 `builtinToolSchemasFor` 可以对 `desc` 做一次 memo(它只依赖 `toolDescKey` 与 `agent.ToolView`,而 view 在一轮里不变)。

### [P2][R12] `loadSettings` 在 22 处生产调用点被反复调用(全仓 47 处含测试):每次读盘 + JSON 解析 + 两次 DPAPI 解密

- **位置**:`settings.go:341-377`(`loadSettings`)、`settings.go:316-339`(`loadSettingsFromDir`)、`settings.go:597-610`(`decodeSecret`);调用点如 `host_adapter.go:52`(`ToolSchemas`)、`host_adapter.go:208`(`ContextOverrides`)、`host_adapter.go:286`、`stream.go:51`、`stream.go:101`、`vision_helper.go:22`、`app.go:88`(内置 MCP 每次工具调用读一次)
- **分类**:性能
- **现象**:没有任何缓存。每次调用都是 `os.ReadFile(settings.json)` + `json.Unmarshal` + 一整套 normalize(`normalizeModels`/`normalizeVisionModels`/`normalizeModelContexts`/`normalizeDisplaySettings`/`normalizeAgentSettings`,其中 `normalizeAgentSettings` 还建 map、遍历 MCP 列表)+ `decodeSecret` 对 `apiKey` 与 `searchAPIKey` 各做一次 Windows DPAPI 解密。
- **证据**:
  ```go
  // settings.go:354-366
  func (a *App) loadSettings() Settings {
      cfg := defaultSettings()
      dir, err := settingsDir()
      if err == nil {
          cfg = loadSettingsFromDir(dir, cfg)   // 每次:ReadFile + Unmarshal + 全部 normalize
      }
      cfg.APIKey = decodeSecret(cfg.APIKey)        // 每次:DPAPI CryptUnprotectData
      cfg.SearchAPIKey = decodeSecret(cfg.SearchAPIKey)
  ```
- **为什么是问题**:`ToolSchemas`/`ContextOverrides`/`agentConfig` 每轮多次调用,`app.go:88` 的内置 MCP 配置是**每次工具调用**一次,`vision_helper.go` 每次 view_image 一次。DPAPI 是系统调用(毫秒级),ReadFile+Unmarshal 在盘冷时更贵。用户直接感知为每轮首个 token 的固定延迟,也和 perfmon 的 `ui.loopLag`/慢 RPC 归因混在一起。
- **置信度**:中高(调用点数量确定;单次成本未实测)
- **建议**:加一层「mtime + size 变化的进程内快照」(`atomic.Value` 存 `Settings`),`SaveConfig` 成功后主动刷新;DPAPI 解密只在这层缓存里做一次。注意:缓存必须按文件 mtime 失效,否则外部手改 `settings.json` 的行为会变(现在的「改完即生效」是个有用特性)。

### [P2][R13] 前后端 Settings 契约已漂移:`searchBaseURL` 只在 Go 侧,`codeCollapsed` 只在 Go 侧且实测被静默重置;且没有自动化契约校验

- **位置**:`settings.go:50-107`(结构体)、`frontend/src/types.ts:540-594`;证据数据 `%AppData%\Felix\settings.json`
- **分类**:数据一致性 / 文档不符
- **现象**:逐字段对表结果:TS 的 35 个字段 Go 全有;**Go 有、TS 没有**两个:`SearchBaseURL`(`settings.go:96`,注释「搜索服务地址(空 = 官方默认)」,但 TS 侧注释断言「服务地址固定为 DeepSeek 官方」)与 `CodeCollapsed`(`settings.go:58`,前端全文检索 `codeCollapsed` 零命中,Go 侧也没有任何读取点——纯死字段)。`SaveConfig` 是整文件覆盖写,前端传来的 JSON 里没有这两个键 → 反序列化成零值 → 落盘被抹平。
- **证据**:
  ```go
  // settings.go:55-58
  FontFamily        string `json:"fontFamily"`
  CodeCollapsed     bool   `json:"codeCollapsed"` // 代码块默认折叠
  // settings.go:95-96
  SearchBaseURL        string `json:"searchBaseURL"`        // 搜索服务地址(空 = 官方默认)
  // settings.go:142(默认 true)
  CodeCollapsed:     true,
  ```
  本机真实 `settings.json` 里是 `"codeCollapsed": false`(默认值是 `true`)——即某次前端保存已经把它从 `true` 静默改成了 `false`,而它根本没有任何读取者,写证了这条通路的存在。`searchBaseURL` 在文件里恒为 `""`(`app.go:89` 把它当内置搜索的 BaseURL 用,`mcp_builtin_test.go:95` 会写它):任何真实设置过自定义搜索地址的用户,只要点一次「保存设置」就被抹掉。
- **为什么是问题**:AGENTS.md 把「前端 `Settings` 的每个字段都必须在 Go 结构体里有对应字段」写成硬约束,但这条约束目前**只靠自觉**,没有测试。方向反过来(Go 有、前端没有)同样致命且更难发现:字段值在 UI 上根本不可见,用户改完保存一次就回到默认值——`StartMode` 当年就是这样丢的。`UIState` 侧没这个问题:后端只做 key→string 的原样存取,不解析 schema,天然不会漂移(这一条值得写进文档,免得后人给它加类型化)。
- **置信度**:高
- **建议**:①删掉 `CodeCollapsed`(死字段)或把前端开关补回来;②`SearchBaseURL` 要么进 TS 接口与设置面板,要么从结构体删掉(它只有测试在用);③加一个 Go 测试:读 `frontend/src/types.ts` 里 `interface Settings {...}` 的字段名集合,与 `Settings` 结构体的 json tag 集合做双向差集,任一方向多出字段即失败(纯文本解析,不需要 Node);同样的表驱动测试可以扩展到 `WindowState`、`MemorySnapshot` 等跨语言结构。

### [P2][R14] 应用数据目录迁移是一次性赌博:rename 失败一次之后永远不再尝试

- **位置**:`appdir.go:22-30`(`appDir`)、`appdir.go:35-49`(`migrateLegacyAppDir`)
- **分类**:数据一致性 / 错误处理
- **现象**:迁移只在「新目录不存在」时执行;而 `appDir` 在迁移尝试之后**无条件** `os.MkdirAll(dir)`。于是 rename 失败(旧目录里某个文件被杀软/旧进程占用、权限不足、旧目录里有正在写的日志)时:这次启动记一行日志,紧接着创建出空的新目录 → 以后每次启动都因「新目录已存在」直接 return,`%AppData%\bee\` 从此成为孤儿,用户表现为「设置、对话、工作区全丢」。
- **证据**:
  ```go
  // appdir.go:22-30
  func appDir() (string, error) {
      base, err := os.UserConfigDir()
      ...
      dir := filepath.Join(base, appDirName)
      migrateLegacyAppDir(base, dir)          // 失败只 log
      if err := os.MkdirAll(dir, 0o755); err != nil {   // 然后无条件造出新目录 → 迁移永久放弃
  // appdir.go:35-49
  if _, err := os.Stat(dir); err == nil {
      return // 新目录已存在,已迁移过
  }
  ...
  if err := os.Rename(old, dir); err != nil {
      log.Printf("迁移旧数据目录失败(%s → %s): %v", old, dir, err)
  }
  ```
- **为什么是问题**:升级(改名 Bee→Felix)只发生一次,一旦那一次碰到占用就永久失败,且「静默」(只有一行日志,界面上什么都没有)。而且迁移失败后新目录里很快会写入新设置,用户再想手工合并也分不清哪些是新的哪些是旧的。
- **置信度**:高(逻辑确定);触发概率取决于升级那一刻的占用情况。
- **建议**:①把「迁移未完成」做成持久标记:rename 失败时不创建新目录(先 `return` 错误让上层降级为只读默认设置),或写一个 `.migrate-pending` 标记,下次启动见到标记就再试;②迁移失败必须冒泡到前端(用现成的 `ConsumeStartupNotice` 机制,像 legacy 提示词那样明确告诉用户「旧数据在 %AppData%\bee,自动迁移失败,请关闭占用程序后重启」);③迁移成功后顺手删掉空壳旧目录?不必要,但应在旧目录里放一个 `MIGRATED.txt` 说明去向。

### [P2][R15] 影子仓库损坏没有自愈路径:一旦 `git\<id>` 坏掉,该对话每轮都报「初始化失败」

- **位置**:`git.go:88-113`(`openWorkspaceRepo` / `ensureGitRepo`)、`git.go:604-616`(`CommitWorkspace` 的错误返回)、`git.go:893-899`(`RevertWorkspaceCode`)
- **分类**:错误处理
- **现象**:`ensureGitRepo` 只在 `git.ErrRepositoryNotExists` 时初始化;其它错误(HEAD 指向不存在的对象、objects 目录被清、索引文件损坏、`refs` 缺失)一律原样返回。调用方 `CommitWorkspace` 把它变成一个 `CommitResult{Message:"git 仓库初始化失败:…"}` 返回,不重试、不隔离、不提供「重建仓库」入口。
- **证据**:
  ```go
  // git.go:99-113
  repo, err := openWorkspaceRepo(ws, gitDir)
  if err == git.ErrRepositoryNotExists {
      s := filesystem.NewStorage(osfs.New(gitDir), cache.NewObjectLRUDefault())
      if _, err := git.Init(s, nil); err != nil {
          return nil, err
      }
      return openWorkspaceRepo(ws, gitDir)
  }
  return repo, err      // 其它错误直接冒泡:没有「损坏 → 备份并重建」的分支
  ```
- **为什么是问题**:仓库损坏的现实触发点不少(磁盘问题、`git\<id>` 被外部工具动过、进程在 `git init` 中途被杀——`ensureGitRepo` 先 `MkdirAll` 两次再 `git.Init`,中途崩溃会留下半个仓库且下次 `openWorkspaceRepo` 不返回 `ErrRepositoryNotExists`)。此后该对话的「回退到此回复」永久失效,用户看到的只是一句每次都要关掉的提示,没有自救手段。
- **置信度**:中高(机制确定;损坏频率未知)
- **建议**:①`ensureGitRepo` 增加「健康检查 + 修复」:打不开时把 `git\<id>` 改名成 `git\<id>.broken-<ts>`(保留取证)并重新 `git.Init`,同时在 `CommitResult.Message` 里明确说明「版本历史已重置」;②`git init` 建议先建在临时目录再 rename,避免留半个仓库;③给设置界面一个「重建版本历史」的手动入口。

### [P2][R16] revert 不保留任何安全引用:未提交的已跟踪改动被静默丢弃

- **位置**:`git.go:876-915`(`RevertWorkspaceCode`)
- **分类**:数据一致性
- **现象**:`wt.Reset(HardReset)` 之前只有 R1 里那两个「非 VCS 内容」快照,没有 `stash`/`ref` 之类的安全锚点,reset 后旧 HEAD 也没有被记住(除了前端记在消息上的 hash)。已跟踪文件里「提交之后、回退之前」的改动被直接覆盖。
- **证据**:
  ```go
  // git.go:905-913(同 R1 那段)
  saved := snapshotMemoryFiles(ws)
  savedPastes := snapshotPasteFiles(ws)
  if err := wt.Reset(&git.ResetOptions{Commit: *target, Mode: git.HardReset}); err != nil {
  ```
- **为什么是问题**:「回退到此回复」的语义是「代码回到那条回复」,丢掉之后的改动是预期行为,**但一旦用户点错气泡、或者方案本身想反悔,就没有任何还原路径**(影子仓库里旧 HEAD 的提交对象还在,但没有任何 ref 指过去,go-git 也不做 gc,命中率靠运气)。这类不可逆操作至少应留一个可回退的锚点。
- **置信度**:高
- **建议**:reset 前后各做一件事:reset 前 `repo.Storer.SetReference(plumbing.NewHashReference("refs/felix/pre-revert/"+ts, oldHead))`,并在 `RevertResult` 里把该 ref 名返回给前端提示「原版本已保存为 refs/felix/pre-revert/…」;若担心 ref 膨胀,只保留最近 N 个。

### [P2][R17] 双实例(GUI + `felix --acp`,或双击两次)时所有进程内锁失效:索引与设置互相覆盖

- **位置**:`workspace.go:68-76`(`workspaceIdxMu`)、`workspace.go:111-127`(`set`)、`workspace_commitlock.go:25-42`、`settings.go:495-522`(`SaveConfig`);第二实例的入口在 `main.go:17-22` → `acp_bridge.go:713+`
- **分类**:并发安全
- **现象**:全部互斥都是进程内的 `sync.Mutex`;而「ACP 模式」是产品里合法的第二个进程,它同样会 `loadWorkspaceIndex`/`idx.set`(`acp_bridge.go:149-156`)、同样会读设置。两者各自「load 最新 → 改一条 → 整份覆盖写」,后写者抹掉前者新增的条目。
- **证据**:
  ```go
  // workspace.go:68-76
  var workspaceIdxMu sync.Mutex   // 只串行化本进程
  // workspace.go:111-115
  func (idx *workspaceIndex) set(convId, path string) error {
      workspaceIdxMu.Lock()
      defer workspaceIdxMu.Unlock()
      latest, err := loadWorkspaceIndex()   // 另一进程可能刚整份重写过这个文件
  ```
- **为什么是问题**:典型场景是「编辑器里跑着 ACP 会话 + 用户开着 GUI」:ACP 每开一个会话就 `idx.set` 写一次 `index.json`,GUI 此刻新建对话也写一次,两个非原子整份覆盖写交叉 → 丢登记(后果同 R2:对话被静默改道到临时目录)。影子仓库侧的互踩风险较低(ACP 会话 id 是 `acp-*`,不与 GUI 对话共用一个 `git\<id>`),但如果 GUI 里的对话复用了同一个用户项目目录,两个进程仍会对**同一个工作区目录**做 diff/候选扫描(读为主,危害有限)。
- **置信度**:中(机制确定;需要确认 ACP 模式在真实使用中与 GUI 并发的频率)
- **建议**:①数据目录里放一个跨进程锁(`%AppData%\Felix\.lock` 用 `LockFileEx` 独占),至少包住 `index.json` 的「读-改-写」与 `SaveConfig`;②先落 R2 的原子写,保证最坏情况是「丢条目」而不是「文件损坏」;③把这条限制写进 AGENTS.md 或 README,免得日后当成灵异 bug 重查一遍。

### [P3][R18] 记忆的 `remove` 是子串删行,多行条目会被删半截 / 改半截

- **位置**:`memory.go:139-166`(`removeMemoryLines`)、`memory.go:209-240`(`replaceMemoryLine`)、`memory.go:255-277`(`memoryEntryList`)
- **分类**:输入校验 / 数据一致性
- **现象**:`remove` 删除**所有**包含 keyword 的行,不做「恰好命中几条」的保护;`replace` 恰好命中 1 行时把该行整行替换成 `"- " + note`。记忆文件虽然约定「一条一行」,但面板(`SaveMemory`)允许用户自由编辑,多行条目完全可能出现。
- **证据**:
  ```go
  // memory.go:145-156
  for _, ln := range lines {
      if strings.Contains(ln, keyword) {      // 子串匹配,删所有命中行
          removed++
          continue
      }
      kept = append(kept, ln)
  }
  // memory.go:222-229(replace 的匹配与改写)
  lines[idx] = "- " + strings.TrimSpace(note)   // 整行替换:多行条目的后续行留在原地
  ```
- **为什么是问题**:①`remove` 用宽关键字(如「版本号」)会一次删掉 3~5 条,结果里只报「已删除 N 条」,模型通常不会意识到删多了;`replace` 有「命中 >1 就中止」的保护,`remove` 没有,两个动作对同一份数据的保护口径不一致;②多行条目被 `replace` 时只换第一行、后面几行原样留下,会产出「新正文 + 旧尾巴」的混合条目;被 `remove` 时则留下没有头的孤立行。这些内容下一轮全量进 system prompt。
- **置信度**:高
- **建议**:`remove` 也做命中数保护(或加 `all: true` 显式参数);两条路径都加「按行块」识别:以 `- ` 开头的行是条目边界,命中行属于哪个条目就整块处理。

### [P3][R19] 其余非原子写盘点(不在 R1/R2/R5 里的写点)

- **位置**:`promptstore.go:492`(用户提示词文件)、`skill.go:185`(内置技能落地)、`paste_text.go:52`、`pasteimage.go:43`、`window_state.go:147`、`workspace.go:429`/`479`(附件另存)、`clipboard.go:120`
- **分类**:数据一致性
- **现象**:这些写点都是 `os.WriteFile`(截断+写),没有临时文件+rename。其中提示词文件与技能文件的后果最微妙:半截的 `prompts\default.md` 会被 `readPromptOverrideDocs` 判成格式错误 → **全部片段静默回落内置默认**(日志里只有一行 `log.Printf`);半截的 `SKILL.md` 既不等于当前内置正文、也不等于任何 legacy 快照 → `writeBuiltinFile` 判成「用户编辑过」,**永久不再升级**(用户还以为是自己的改动)。
- **证据**:
  ```go
  // promptstore.go:490-495
  if err := os.WriteFile(path, []byte(serializePromptDoc(docs)), 0o644); err != nil {
      return fmt.Errorf("写入自定义提示词文件失败: %v", err)
  }
  // skill.go:183-187
  if err := os.WriteFile(path, data, 0o644); err != nil {
      log.Printf("写入内置技能失败 %s: %v", path, err)
  }
  ```
- **为什么是问题**:项目已经有 `atomicWriteFile` 这个现成工具,且在别处(设置/快照/工作区文件/collab)坚持使用;这些"配置类资产"反而是裸写。半截文件不会崩,但会造成「配置看起来在、其实不生效」的静默错。
- **置信度**:高
- **建议**:统一改成 `atomicWriteFile`(这些路径的写入频率都很低,fsync 成本无感)。附件/粘贴位图这类可再生的落盘可以维持裸写,但至少要保证失败时不留半截(可以先写 `.part` 再 rename)。

### [P3][R20] `lockConvWrite` / `dirtyStates` 两张按 id 的表只增不减

- **位置**:`workspace_commitlock.go:24-42`、`workspace_dirty.go:29-33`、`workspace_dirty.go:75-87`
- **分类**:资源泄漏 / 可维护性
- **现象**:`convWriteLocks[convId]` 一旦创建永不删除;`dirtyStates[convId]` 只在 `takeDirty` 时删除,而 `cl-*`(协同)与 `acp-*`(ACP)的桶**永远不会被 take**(见 R3,以及 ACP 会话从不提交的 `acp-*` 桶),于是这两类 id 每出现一次就常驻一份。
- **证据**:
  ```go
  // workspace_commitlock.go:29-39
  func lockConvWrite(convId string) func() {
      convWriteMu.Lock()
      m := convWriteLocks[convId]
      if m == nil {
          m = &sync.Mutex{}
          convWriteLocks[convId] = m     // 只增不删
      }
  ```
- **为什么是问题**:长期运行的桌面应用里,每次 ACP `session/new`、每个协同 agent 都会留下条目。单条几十字节,亿级不会到,但这类「无界 map + 无清理」在排障时会被误当成泄漏源,而且 `dirtyStates` 里的陈旧路径一旦哪天被别的代码以相同 id 读出,就是错数据。
- **置信度**:高
- **建议**:`takeDirty` 已在删除,补上 R3 的归一化即可;`lockConvWrite` 用 `sync.Map` 或在 `DeleteWorkspace` 里顺手 `delete(convWriteLocks, convId)`(注意要先确保没有等待者,或干脆接受它不删但加注释说明为什么可以接受)。

### [P3][R21] 内置技能升级依赖人工维护 legacy 快照;子技能目前一个快照都没有

- **位置**:`skill.go:160-190`(`writeBuiltinFile`)、`skill_builtin_legacy.go:10-14`、`assets/skills/coding/existing-project/SKILL.md`、`assets/skills/coding/new-project/SKILL.md`
- **分类**:可维护性
- **现象**:「未编辑才升级」靠「磁盘内容 == 某个历史快照」来判;快照表 `builtinSkillLegacy` 只有 `"coding"` 一个键(再加 `builtinSkillExtraLegacy` 的 `ANALYSIS.md`),而落地时会写 `coding/new-project`、`coding/existing-project` 两个子技能——它们的 key 在快照表里不存在。
- **证据**:
  ```go
  // skill_builtin_legacy.go:10-14
  var builtinSkillLegacy = map[string][]string{
      "coding": {codingSkillV1, ..., codingSkillV7},
      // 子技能是新拆出来的:首次落地即当前版本,暂无历史快照。
      // 以后修改 assets/skills/coding/<子技能>/SKILL.md 时,在此按 key 追加旧正文。
  }
  // skill.go:143-148(每个内置文件的写入都按 name 取快照)
  for name, content := range builtinSkills {
      dir := filepath.Join(root, filepath.FromSlash(name))
      writeBuiltinFile(filepath.Join(dir, "SKILL.md"), []byte(content), builtinSkillLegacy[name])
  ```
- **为什么是问题**:下一步只要有人改了 `assets/skills/coding/new-project/SKILL.md` 而忘了补快照,所有老用户的该子技能就**永久停在旧版**,且没有任何报错或日志(这正是 `builtinSkillLegacy` 注释里描述的那个坑)。这类「靠提交纪律维持的不变式」必须有测试兜住。
- **置信度**:高
- **建议**:加一个表驱动测试:遍历 `loadBuiltinSkills()` 的每个 key,断言 `builtinSkillLegacy[key]` 非空(或显式登记在「新建,无历史」白名单里并在下次改正文时被提醒);更彻底的做法是给每个内置技能落地一份 `.felix-builtin-sha` 摘要文件,用「摘要与当前内置一致 → 未编辑」替代快照比对,彻底摆脱人工维护 legacy 正文。

### [P3][R22] `skillIndexText` 用字节长度比较 rune 上限;ACP 与几个小口径问题

- **位置**:`skill.go:352-378`(`skillIndexText`,`maxSkillIndexRunes` 在 `skill.go:335`)、`acp/rpc.go:139-141`(解析错误响应)、`acp_bridge.go:58`(`acpSession.ws`)、`prompts_api.go:236-256`(`ExportPrompts`)、`workspace.go:592-611`(`OpenWorkspaceFolder`)、`attachments.go:63-79`(`uniqueFilePath`)、`plan.go:97-116`(`cleanupFinishedPlan`)
- **分类**:可维护性 / 边界情况
- **现象**(逐条):
  1. `skillIndexText` 里 `if sb.Len()+len([]rune(line))+1 > maxSkillIndexRunes` —— 左边是**字节**、右边常量叫 **runes**(4000),中文描述占 3 字节/字,实际截断阈值约 1300 字。
  2. 解析失败的 JSON-RPC 错误响应 `frame{Error: ...}` 没有 `id` 字段(`frame.ID` 是 `json:"id,omitempty"`),而 JSON-RPC 2.0 要求 parse error 响应带 `"id": null`;严格的客户端会当成非法响应。
  3. `acpSession.ws` 赋值后无人读取(go: unused 字段),读代码的人会以为工作区是从这里取的。
  4. `ExportPrompts` 把**全部**出厂默认片段写进用户覆盖文件,此后所有内置升级都被这份覆盖挡住,而写出的文件头仍然写着「只写需要修改的片段即可」。
  5. `OpenWorkspaceFolder` 忽略了 `idx.set` 的错误(`_ = idx.set(convId, abs)`)仍然返回成功 + convId;写盘失败就等于「对话在项目里」但后端没有任何登记 → 落回临时工作区。
  6. `uniqueFilePath` 是 `Stat` 后 `WriteFile` 的 TOCTOU;并发粘贴同一名字时后者覆盖前者(位图/截图,概率低)。
  7. `cleanupFinishedPlan` 在**共享工作区**里由任一对话触发:工作区被多条对话复用(`ReuseWorkspace`)时,对话 A 的全部勾选会删掉对话 B 正在用的 `plan.md`。
- **证据**:
  ```go
  // skill.go:368-372
  if sb.Len()+len([]rune(line))+1 > maxSkillIndexRunes {
      sb.WriteString("- …(更多技能未列出,可直接 use_skill 尝试名称)\n")
  // acp/rpc.go:139-141
  if err := json.Unmarshal(line, &f); err != nil {
      _ = c.writeFrame(frame{Error: &RPCError{Code: CodeParseError, Message: "无法解析的 JSON-RPC 消息"}})
  // workspace.go:607-609
  convId := fmt.Sprintf("ws-%d", time.Now().UnixNano())
  _ = idx.set(convId, abs)
  ```
- **为什么是问题**:都是「不影响主流程但会让排查走弯路」的小口径不一致;导出提示词那条最实际:用户点一次「导出并编辑」,以后每次版本升级的提示词改进都到不了他(且他会以为自己在用默认+自己的改动)。
- **置信度**:高
- **建议**:见上逐条——①统一成 rune 或把常量改名 `maxSkillIndexBytes`;②parse error 分支显式写 `ID: json.RawMessage("null")`;③删字段;④`ExportPrompts` 只导出**已被自定义**的片段,或在文件头明确「本文件是快照,整份覆盖会让后续版本的内置改进不再生效」;⑤检查 `set` 错误并回错误;⑥用 `O_CREATE|O_EXCL` 循环创建;⑦`cleanupFinishedPlan` 只在工作区未被其它对话复用时删除(已有 `workspacePathSharedExcept` 可用)。

## 3. 值得肯定的设计

1. **`settings.json` 的持久化是全项目的样板**:原子写(tmp+fsync+rename)、覆盖前留 `.bak`、读侧「先拷 defaults 再 unmarshal」+ 损坏回读 `.bak` + `ctxlog` 记录、`isBlankShellSettings` 空壳覆盖守卫、密钥 DPAPI 加密失败即拒绝保存。R2/R5/R6 全都是「没有照它做」的后果。
2. **工作区登记的两条铁律被正确实现**:`setIfAbsent`(懒创建永不覆盖显式登记)+ 只读路径统一走 `workspaceIfRegistered` + 启动用 `RegisteredWorkspaces()` 无条件回填前端镜像,并且代码里每一处都留了「为什么不能用 workspaceFor」的注释。这是本项目最容易出玄学 bug 的地方,现在是有纪律的。
3. **UI 状态存储的 schema 取舍**:后端只做 key→原样字符串存取、一 key 一文件、文件名=净化 key+crc32,并且明确写下「为什么不 fsync」(实测 1028ms 的交互卡顿)。既躲开了前后端模型漂移,也躲开了「一个偏好写坏拖垮整个状态」。
4. **记忆预算走「拒绝并回填条目清单」而不是静默裁剪**:超限时把「当前条目清单(字节数|正文)」交给模型自己收敛,比截断安全得多——截断会切断条目结构,而拒绝写入让模型必须显式合并。配合 `truncate()` 的 rune 实现,不存在切 UTF-8 的问题(重点问题 6 的答案是:预算成立,裁剪不切字节)。
5. **提示词/技能的升级策略都是「可识别才动」**:技能靠 legacy 快照比对「未编辑」,退役技能只在内容完全等于历史内置时才删;提示词旧语法整份改名备份成 `.legacy-bak` 而不是静默失效。两者都把「用户资产优先于新版本」放在第一位。

## 4. 复核请求(给二次校验者)

1. **R1(回退删未跟踪/被忽略文件)**:最快验证法——新建临时工作区,放 `node_modules/x.js`、`dist/a.js`、`.git/HEAD`、被 `.gitignore` 命中的 `.env`,再放一个被跟踪文件并 `CommitWorkspace`,然后 `RevertWorkspaceCode`;断言这四个仍在(预期会失败)。或者直接读 go-git:确认 `worktree.go:447` 传的是 `false`、`worktree.go:507` 的 `rmFileAndDirsIfEmpty`。我要确认的是「`w.Filesystem` 的 root node 不应用 excludes」这一点。
2. **R3(协同 agent 脏路径落在 cl-*)**:确认 `collabRun` 传给引擎的 `ConvId` 是 `cl-*`(`collab_run.go:463`),以及引擎确实把它注入 `ConvIdKey`(`agent/loop.go:365`);再确认没有别处把 `cl-*` 映射回主对话再调 `noteDirty*`。若成立,顺手确认「主对话同轮也写过」时精确路径分支是否真的跳过了协同 agent 的文件。
3. **R2(index.json 丢失放大)**:手工把 `workspace\index.json` 截断一半(在临时 APPDATA 下),调一次 `CreateWorkspace` 或 `workspaceFor`,观察磁盘上是否只剩 1 条登记、且没有任何日志。这是 30 秒可复现的证据。
4. **R4(孤儿规模)**:用本机数据目录交叉核对:统计 `git\` 目录名集合 − `workspace\index.json` 的 key 集合,数量应远大于 0(我数到 227 vs 35)。同时确认 `historyLimit` 裁剪路径确实不调后端。
5. **R7(ACP 全放行)**:我已确认唯一漏斗是 `agent/loop.go:941-947 → host.AskTool → host_adapter.go:28 → requestToolAsk`(`why` 含 `"outside"`),需要别人复核的是「ACP 客户端不支持 `request_permission` 有多普遍」以及这条放行是否该收紧到「只放行工作区内写」。若认为现有取舍可接受,至少应把它写进 README 的安全说明(现在只在 AGENTS.md 里有一句)。
6. **R6(快照 .bak 死路径)**:全仓 grep `.bak`,确认除 settings 与测试外没有写入点;再确认 `snapshotHasMessages` 对损坏文件返回 false(即空快照守卫失效)。
7. **R8(忙循环)**:在 `runACPAgent` 里给 `StopStream` 加一个计数器,客户端中途断开一次,观察单次断开的调用次数(预期远大于 1)。
8. **R13(契约漂移)**:检查 GO 的 `Settings` 是否还有我漏掉的「只有一边存在」的字段(我比的是 `settings.go:50-107` 与 `types.ts:540-594`);另外确认 `searchBaseURL` 在设置界面里确实没有入口。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 1 |
| P1 | 2 |
| P2 | 14 |
| P3 | 5 |

(另有 §0.1 的写盘清单与 §0.2 的必答问题索引作为附件内容,不单独计条;总条数 22 = R1~R22。)
