# 代码审查复核报告 — 持久化 / 数据一致性 / 配置·记忆·技能·ACP

> 复核对象:`docs/review/raw/persist.md`(审查者:persist-reviewer,协同 agent)
> 复核者:独立复核员(不参与原报告撰写)
> 复核时间:2026-12-12
> 复核方式:**只读源码 + 隔离实验**。未修改任何源码与报告,未跑 `wails build`,未跑 `go test ./...`,未在本项目工作区或任何用户项目目录里执行过 revert。
> 隔离实验两处,均建在 `%TEMP%` 下、完毕后连目录一起删除:`felix-revert-lab`(go-git v5.19.2 的 HardReset 语义)、`felix-index-lab`(workspace/index.json 半截文件的放大效应)。
> 唯一的运行时读取:只读统计 `%AppData%\Felix` 下的目录与文件(不写入)。

## 0. 复核范围与方法

- 回源码重读:`git.go`(全文)、`workspace.go`(55-330、575-700)、`workspace_dirty.go`(全文)、`workspace_commitlock.go`(全文)、`git_candidates.go`(全文)、`git_scale.go`(全文)、`acp_bridge.go`(130-175、345-385、550-620、700-746)、`acp/rpc.go`(90-145)、`appdir.go`(全文)、`settings.go`(40-175、300-530)、`memory.go`(60-250)、`skill.go`(100-210、330-430)、`skill_builtin_legacy.go`(1-40)、`promptstore.go`(455-530)、`uistate.go`(50-140)、`file_write.go`(全文)、`paste_text.go`(20-131)、`plan.go`(88-120)、`agent/loop.go`(925-960)、`app.go`(250-264)、`ctxlog/ctxlog.go`;前端 `frontend/src/App.vue`(655-700、1010-1075、1740-1810)、`frontend/src/types.ts`(530-594)
- go-git v5.19.2 依赖源码:`worktree.go`(276-530、1085-1130)、`worktree_status.go`(120-210)、`utils/merkletrie/difftree.go`(1-200)、`utils/merkletrie/filesystem/node.go`
- 键集检索:`CommitWorkspace`/`RevertWorkspaceCode` 的全部调用点(前后端)、`collabOwnerConv`、`ConvIdKey`、`ctxConvId`、`os.Stdout`/`Stdout`、`.bak`、`window-state`、`migrateLegacyPromptOverride`/`ensureBuiltinSkills()`/`initCtxLog`、`registerTool`、`loadSettings()`、`promptText(`、`ToolSchemas(`、文件锁痕迹
- 判定口径:`确认` / `确认但需修正`(机制对、细节或后果错) / `夸大` / `误判` / `无法验证`。表里给的行号一律是我自己读到的位置;与报告不一致的在第 2 节说明。
- 抽检比例:P0 全部(1/1)、P1 全部(2/2)、P2 全部(14/14)、P3 全部(5/5,其中 R22 的 7 个子项逐项核对)。判定为**确认** 26 条(其中 R1/R3 需改写细节或后果)、**夸大** 1 条(R4)、**未验证** 1 条(R22-6)。

## 1. 复核结论表

| 编号 | 标题(摘要) | 判定 | 我的证据行号(亲自读到 / 实验观察到) | 严重度建议 |
| --- | --- | --- | --- | --- |
| **R1(P0)** | 回退到此回复用 HardReset 删掉所有未跟踪文件(含被 .gitignore 忽略的) | **确认**(数据丢失属实;三处细节须改写) | `git.go:900-911`(无 Excludes、无安全引用、无 stash);`git.go:638`(提交侧设了 Excludes,回退侧没设);go-git `worktree.go:325-329`→`446-447`(`diffStagingWithWorktree(true, false)`)→`487-507`(`Delete` → `rmFileAndDirsIfEmpty`)→`1093-1094`(`util.RemoveAll` 递归删);`worktree_status.go:158-161`、`164-170`(只有 `excludeIgnoredChanges=true` 才用 `w.Excludes` 过滤);`utils/merkletrie/difftree.go:75-78`(from 有、to 无 ⇒ `DeleteRecursively`)。**隔离实验结果见 §2.1** | **维持 P0,建议立即热修**。但报告的「用户 `.git` 一起没了」「设 Excludes 能保住依赖目录」「删几千文件卡十几秒到几分钟」三条须删改(§2.1) |
| R2(P1) | `workspace\index.json` 非原子写 + 读侧吞错 ⇒ 登记永久消失 | **确认** | `workspace.go:85-87`(`_ = json.Unmarshal`)、`94-102`(`os.WriteFile` 截断重写)、`111-123`/`129-147`/`149-164`(锁内 load→改→整份写回)。**隔离实验:35 条登记 → 截断一半 → 一次 `set` 后磁盘只剩 1 条,且文件重新变成合法 JSON、无任何日志**(§2.2) | P1 恰当 |
| R3(P1) | 协同 agent 脏路径记在 `cl-*` 桶,主对话提交取不到 | **确认** | `collab_run.go:462-469`(`ConvId: v.ID`);`agent/loop.go:365`(`ConvIdKey = req.ConvId`);`workspace_dirty.go:91-96`→`noteDirtyPath(convId…)`;`git.go:648-662`(主对话 id 取 dirty,非空且无 unknown ⇒ 只提交精确路径);`collabOwnerConv` 只用在 `workspace.go:620`、`660`(写脏记录处**没有**映射,是遗漏而非设计) | P1 恰当,但**后果比报告写的更重**(漏提交 → 长期未跟踪 → 下一次回退按 R1 被删,见 §2.3) |
| R4(P2) | 孤儿数据从不回收(227 个 go-git 仓库 / 18.1MB) | **夸大**(机制成立,实测数据几乎全错) | 机制:`App.vue:669-678`(裁剪只切前端数组)、`workspace.go:286-310`(`deleteWorkspaceData` 唯一清理入口)、`acp_bridge.go:146-156`(每个 `session/new` 永久登记)。**实测** `%AppData%\Felix\git\`:仓库目录 **4 个、全部已登记**;18.9MB 全属于这 4 个活对话;**「227」是 `.disabled`/`.scale` 标记文件数**(236 个文件 / 6.8KB),其中 223 个的对话已被删。真实孤儿:`collab\` 7 个目录共 182KB、`conversations\` 1 份快照 0.04MB、标记文件 6.8KB(§2.4) | **降为 P3**(附「删除对话不清理标记文件」这一条保留 P3,见 N3);「无上限 18MB 对象库」不成立 |
| R5(P2) | 记忆写盘非原子(4 处 `os.WriteFile`)+ 全局记忆无锁 | **确认** | `memory.go:108-114`、`118-126`、`157-160`、`231-238`;`memoryBudget` 只按字节拒绝写入(`memory.go:68-82`);全局记忆路径经 `settingsDir()`(`memory.go:128-135`) | P2 恰当 |
| R6(P2) | 快照 `.bak` 回读是死路径 | **确认** | `git.go:507-514`(读 `.bak`);全仓生产代码里 `.bak` 的写点只有 `settings.go:515`、读点只有 `settings.go:329` 与 `git.go:510`;`git.go:426-428`(快照损坏时 `snapshotHasMessages` 返回 false) | P2 恰当 |
| R7(P2) | ACP 客户端不支持 `request_permission` 时全放行 | **确认** | `acp_bridge.go:589-605`(尤其 `598-599` `case acp.IsMethodNotFound(err): return true`);`agent/loop.go:937-947`(`outside` 与 `ask`/`always` 共用 `host.AskTool` 这一个漏斗)⇒ 注释里「工作区层面风控仍在」不成立 | P2 恰当(报告的行号与推理都对) |
| R8(P2) | ACP `Prompt` 断连后忙循环 | **确认**(静态验证,未插桩) | `acp_bridge.go:357-382`,`365-368` 命中 `ctx.Done()` 后既未置空 channel 也未 break/continue 到别的分支 | P2 恰当;实际功耗取决于 `StopStream` 传播延迟,降 P3 也可接受 |
| R9(P2) | 读帧上限在整行读入后才检查 | **确认** | `acp/rpc.go:106-121`:先 `br.ReadBytes('\n')`,再在 `109` 判上限 | P2 恰当(本地可信客户端,可降 P3) |
| R10(P2) | ACP 模式不走 `startup`,内置技能不落地 / legacy 提示词不迁移 | **确认** | `acp_bridge.go:700-736`(只有 `NewApp`+`SetBaseContext`+`RefreshMCP`);对照 `app.go:115-119`(`initCtxLog`/`ensureBuiltinSkills`/两处 Sweep);`migrateLegacyPromptOverride` 只被 `promptstore.go:578`(`ConsumeStartupNotice`)调用 | P2 恰当 |
| R11(P2) | 提示词覆盖文件在热路径被反复读盘+解析(约 70 次/轮) | **确认**(机制与量级都对) | `promptstore.go:506-517`(每次 `promptText` 必调 `readPromptOverrideDocs`→`461-478` 读盘+解析);`tools.go:856-859`(23 个内置工具逐个 `toolDescription`);`agent/loop.go:332`、`389`、`465`(`ToolSchemas` 一轮 3 次)⇒ 23×3=69 次 + `promptText` 另有 10 个调用点 | P2 恰当 |
| R12(P2) | `loadSettings` 无缓存,每次读盘+DPAPI | **确认** | `settings.go:341-367`(ReadFile→Unmarshal→全量 normalize→两次 `decodeSecret`);生产调用点 26 处(`loadSettings()` 检索) | P2 恰当 |
| R13(P2) | 前后端 Settings 契约已漂移(`searchBaseURL`、`codeCollapsed`) | **确认**(逐字段比对过) | Go 结构体 37 个 json tag(`settings.go:41-106`)vs `types.ts:540-594` 的 35 个字段:**仅 Go 有** = `codeCollapsed`、`searchBaseURL`,**仅 TS 有** = 空;`SaveConfig` 从传入结构体直接序列化(`settings.go:467-524`);本机 `settings.json` 实测 `"codeCollapsed": false` 而默认是 `true`(`settings.go:142`) | P2 恰当 |
| R14(P2) | 数据目录迁移一次失败即永久放弃 | **确认** | `appdir.go:19-33`(`25` 调迁移、`26` 随后无条件 `MkdirAll`)、`35-49`(`46` rename 失败只 `log.Printf`) | P2 恰当 |
| R15(P2) | 影子仓库损坏无自愈 | **确认** | `git.go:84-101`(只有 `ErrRepositoryNotExists` 分支)、`git.go:627-630`(错误直接变成 `CommitResult.Message`) | P2 恰当 |
| R16(P2) | revert 不保留安全引用 | **确认** | `git.go:876-915` 全函数无 `SetReference`/`stash`;`cmd/`外全仓无 `refs/felix` 类锚点 | P2 恰当(与 R1 合并修更合理) |
| R17(P2) | 双实例(GUI + `--acp`)时进程内锁失效 | **确认** | `workspace.go:73-77`、`workspace_commitlock.go:24-27` 全是 `sync.Mutex`;全仓 `LockFileEx`/`flock`/独占 `CreateFile` 检索命中 **0** | P2 恰当(先修 R2 的原子写,危害即降为「丢一条登记」) |
| R18(P3) | 记忆 `remove` 子串删行、多行条目被删半截 | **确认** | `memory.go:145-153`(Contains 删所有命中行,无命中数保护)vs `memory.go:217-229`(`replace` 有 `hits>1` 中止) | P3 恰当 |
| R19(P3) | 其余非原子写点 | **确认** | `promptstore.go:492`、`skill.go:185`、`paste_text.go:52`、`window_state.go:147` | P3 恰当 |
| R20(P3) | `lockConvWrite` / `dirtyStates` 只增不减 | **确认** | `workspace_commitlock.go:29-39`(永不 delete);`workspace_dirty.go:75-87`(`takeDirty` 才删,而 `cl-*`/`acp-*` 永不 take) | P3 恰当 |
| R21(P3) | 内置技能升级依赖人工 legacy 快照;子技能 0 快照 | **确认** | `skill.go:164-188`(`writeBuiltinFile` 靠「等于某个 legacy」判未编辑);`skill_builtin_legacy.go:10-14`(只有 `coding`;子技能注释自认「暂无历史快照」)、`24-26`(附属只有 `ANALYSIS.md`) | P3 恰当,但建议提 P2(见 N5:它会静默吞掉一次技能正文升级,且无日志) |
| R22-1(P3) | `skillIndexText` 用字节数比 rune 上限 | **确认** | `skill.go:400`(`sb.Len()+len([]rune(line))+1 > maxSkillIndexRunes`,右侧常量叫 Runes=4000,`skill.go:379-381`)⇒ 中文实际阈值 ≈1300 字 | P3 恰当 |
| R22-2(P3) | 解析错误响应缺 `id` | **确认** | `acp/rpc.go:138-142`(`frame{Error:…}` 无 ID) | P3 恰当 |
| R22-3(P3) | `acpSession.ws` 死字段 | **确认** | `acp_bridge.go:157` 唯一出现处(赋值),全文件无读取 | P3 恰当 |
| R22-4(P3) | `ExportPrompts` 把全部出厂片段写进覆盖文件 | **确认** | `prompts_api.go:220-243`(`docs[key]=tpl` 遍历 `builtinPromptDocs()` 后 `writePromptOverrideDocs`) | P3 恰当 |
| R22-5(P3) | `OpenWorkspaceFolder` 忽略 `idx.set` 错误 | **确认** | `workspace.go:606-612`(`_ = idx.set(convId, abs)` 后照常返回成功) | P3 恰当 |
| R22-6(P3) | `uniqueFilePath` 的 Stat→WriteFile TOCTOU | **未验证**(未读该函数实现,不影响总体结论) | — | 保持 P3 |
| R22-7(P3) | `cleanupFinishedPlan` 在共享工作区误删别人 plan.md | **确认** | `plan.go:97-116`(只看工作区 + 全部勾选,不判断「这份 plan 属谁」;`workspacePathSharedExcept` 已有但未用) | P3 恰当 |

统计:28 行(原报告 R1~R22 共 22 条,R22 拆成 7 个子项逐项判)→ **确认 26 条**(其中 R1/R3 需改写细节或后果)、**夸大 1 条**(R4)、**未验证 1 条**(R22-6)。原报告这一维度没有一条是凭空臆造——这点值得肯定;它的问题集中在「两个数字读错了对象」(R4)与「三处后果/建议说反了」(R1)。

## 2. 逐条详情(只展开「夸大 / 误判 / 无法验证 / 后果需改写」)

### 2.1 R1(P0):确认数据丢失,但报告有三处必须改写

**核心结论(维持 P0)**:`RevertWorkspaceCode` 走 `wt.Reset(HardReset)`,而 go-git 的 hard reset **不做任何忽略过滤**,工作区里凡是「不在影子仓库索引里」的文件/目录都会被**递归删除**。影子仓库只跟踪「被提交过的非忽略文件」,所以被 `.gitignore`/内置清单排除的依赖、构建产物、本地机密文件永远不在索引里 —— 一次点击即永久失去。**我用隔离实验把这条钉死了**。

**实验(在 `%TEMP%\felix-revert-lab` 里跑,完事删除)**:照搬 `git.go:900-911` 的三步(取 worktree → `snapshotMemoryFiles`/`snapshotPasteFiles` → `Reset(HardReset)`),工作区放 22 个条目:`src/tracked.txt`(唯一提交的)、`.gitignore`、`.env`、`debug.log`、`secrets/token.txt`、`node_modules/dep/index.js`、`dist/bundle.js`、`.venv/lib/site.py`、`notes/untracked.md`、`.git/HEAD`、`.git/config`、`AGENTS.md`、`MEMORY.md`。

观察到的结果(回退后仍在的只有 5 项):

```
保留: .git/ .git\HEAD .git\config      src/ src\tracked.txt
删除: .env  .gitignore  .venv/  AGENTS.md  MEMORY.md  debug.log
      dist/  node_modules/  notes/  secrets/token.txt
```

同一实验的第二种配置(`wt.Excludes = shadowRepoExcludes()`)**结果完全一致**。原因在依赖源码里写得很清楚:`worktree.go:447` 传的是 `false`,`worktree_status.go:158-161` 只有 `excludeIgnoredChanges=true` 才走 `164-170` 的 `w.Excludes` 过滤,而 `resetWorktree` 永远是 `false` —— **回退路径根本不过忽略规则**。

**必须改写的第一处:「用户自己的 `.git` 连历史一起没了」不成立。** go-git 在遍历工作区时对**任何层级**名为 `.git` 的条目光滑跳过(`utils/merkletrie/filesystem/node.go:17` `var ignore = map[string]bool{".git": true}`、`158` `if _, ok := ignore[file.Name()]; ok { continue }`),所以 `.git` 既不会进入 diff 也不会被删。我的实验里 `.git/HEAD`、`.git/config` 完整保留。危害面因此应改为:**依赖/构建产物/虚拟环境 + 被忽略的不可再生文件 + 未提交的普通文件**,不含用户版本库。

**必须改写的第二处:报告建议②「至少 `wt.Excludes = shadowRepoExcludes()`」是无效建议**(实验已证伪,见上)。把它写进修复方案会浪费一次改动。真正能收口的只有两条路:不再用 HardReset(按 `HEAD..target` 的 `object.DiffTree` 逐路径写回/删除),或在 reset 前把所有「将被删的未跟踪路径」显式列出来问用户。

**必须改写的第三处:性能后果被夸大,且机制说错。** go-git 对**整个缺失的目录**只产生一条 dir 级 `Delete`(`difftree.go:75-78` 的「D. From was deleted ⇒ DeleteRecursively」),随后一次 `util.RemoveAll` 递归删(`worktree.go:1093-1094`),**不读文件内容**。实测:

| 实验 | 结果 |
| --- | --- |
| 3000 个 4KB 未跟踪文件放在工作区根部新增目录(`node_modules/…`) | HardReset **109ms** |
| 3000 个 4KB 未跟踪文件放在**已跟踪目录 `src/` 内部** | HardReset **6.47s** |

差别的原因在 `node.go:200-228`:只有「索引里有该路径」才能用元数据短路,否则 `doCalculateHashForRegular()` **把文件全文读出来算 SHA-1**(`node.go:271`)。所以真正慢的形状是「未跟踪文件和已跟踪文件混在同一目录树里」——很不幸,这正是本仓 `frontend/node_modules` 的形状。结论:**不要用「删几千文件会卡几分钟」当论据,要用「混在同一目录树时按文件全文哈希,3000 个 4KB 文件 = 6.5s」当论据**;顺带说明这是为什么「先打安全引用再 reset」的成本也可观。

**另外三处报告没写、但会显著放大现实危害的路径**(建议并入 R1 的「为什么是问题」):

1. **回退侧不检查规模熔断标记**。提交侧在 `git.go:621-626` 先查 `.disabled` 熔断再决定是否建仓;`RevertWorkspaceCode`(`git.go:876-915`)**完全不查**。于是「工作区膨胀 → 熔断 → 从此不再提交」之后,索引冻结在很久以前,用户/agent 期间新增的一切都是未跟踪 ⇒ 一次回退全删。
2. **不只是「被忽略的文件」会被删:未被任何一轮提交扫到的普通文件同样会被删**。提交只在 `len(dirty)==0 || unknownChange` 时才走全量 mtime 扫描(`git.go:648-662`),而「本轮只用了 write/edit」时只提交精确路径。用户在编辑器里手工新建/改过的文件、以及协同 agent 写的文件(见 R3),都可能长期停留在未跟踪状态。
3. **`.gitignore` 本身若未跟踪也会被删**(实验实证),后果是级联的:忽略口径丢了 → 下一次 `commitCandidates` 会把 `node_modules` 当源码遍历/入索引(`git_candidates.go:70-112` 的 `walk` 逐层只读磁盘上的 `.gitignore`) → 触发规模熔断(`git_scale.go:142`) → 「回退到此回复」对该对话彻底失效。

**反证报告结论的一个细节(值得写进修复注释)**:代码已经给 `AGENTS.md`/`MEMORY.md`(`git.go:905`)和 `.felix/pastes`(`paste_text.go:82-108`,上限 32MB,`paste_text.go:34`)做了「reset 前暂存、reset 后写回」。也就是说**作者早就知道 HardReset 会删未跟踪文件**,只是把保护名单限定在了「程序自己的输入材料」上,把「用户的项目文件」留在了射程内。这个不对称本身就是 R1 是 bug 而非设计的证据。

**触发路径与定级**:任意 AI 气泡操作行 →「回退到此回复」→ 确认浮层(`App.vue:1762-1774`、`2386-2415`)→ `RevertWorkspaceCode`(`App.vue:1788-1796`)。确认浮层的文案是「这条回复之后的 N 条消息会被删除 / 工作区文件同时回退到这条回复完成时的状态,**之后的文件改动无法恢复**」(`App.vue:2394-2408`)——它只提醒「之后的改动」,对「工作区里未被版本管理的文件与目录(`.env`、`node_modules`、构建产物、从未被提交过的文件)会被整目录删除」**零提示**,而后者恰恰是用户不会预期的那部分。不可逆(无 reflog/安全引用,R16),且是本产品的常规按钮 —— **维持 P0,建议立即热修**。

### 2.2 R2(P1):确认;补充一条实验证据(原报告 §4 第 3 条要求的复现)

在 `%TEMP%\felix-index-lab` 里照搬 `workspace.go:79-123` 的三段逻辑(load 吞错 / save 用 `os.WriteFile` / set 锁内 load→改→整体写回):

```
完好文件: 35 条登记, 949 字节
已把 index.json 截断到一半(模拟非原子写被打断)
   [load] Unmarshal 错误被丢弃: unexpected end of JSON input
set 之后磁盘上的登记数: 1 -> [id-new-99]
文件现在是合法 JSON 吗: true
```

三个要点:①丢失是**静默**的(`workspace.go:86` 连日志都没有);②丢失**不可自愈**——改写后的文件语法合法,下一次启动也不会再报错;③放大动作是任何一次 `set`(新建对话懒创建、`ReuseWorkspace`、`OpenWorkspaceFolder`、ACP `session/new`)。报告对后果的推理(`workspaceIfRegistered` 全 false → 读路径显示无工作区 → `workspaceFor` 给旧对话懒建空临时工作区)我逐行核对过 `workspace.go:615-682`,**完全成立**。P1 恰当。

### 2.3 R3(P1):确认;后果比报告写的更重

机制链条我逐环验证过:`collab_run.go:463` `ConvId: v.ID`(`cl-*`)→ `agent/loop.go:365` 把它塞进 `ConvIdKey` → 工具执行成功后 `noteToolWorkspaceChange`(`workspace_dirty.go:91-96`)用 `ctxConvId(ctx)` 取到 `cl-*` → 脏路径落 `dirtyStates["cl-…"]`;而提交侧 `git.go:648` 用主对话 id 取。`collabOwnerConv`(`collab.go:220-232`)只被 `workspace.go:620`、`660` 用来映射**工作区**,脏记录路径上没有映射 —— 这与 AGENTS.md 里「凡共享同一工作区的写者都该归一化」的既有纪律不符,判为遗漏而非设计。

**比报告更重的一点**:报告说「下轮 `commitCandidates` 的 `base = since - 2s`,那些文件 mtime 更早 → 再也不会被扫到」。我核对 `git_candidates.go:130-145`(`base := since.Add(-candidateMtimeSlack)`,slack=2s 见 `git_candidates.go:32`)后确认这段成立,并且**它直接连着 P0**——长期未跟踪的文件正是 R1 的回退删除对象。也就是说 R3 的真实后果是「漏提交 → 长期未跟踪 → 下一次点回退被静默删掉」,而报告只写到「静默缺席版本历史」。建议修复时把「`takeDirty` 之后清掉 `cl-*` 桶」与 R1 的修复一并做,并在 R1 的回归测试里加一条「协同 agent 写的文件」用例。

### 2.4 R4(P2):判为夸大——机制成立,报告引用的「实测数据」几乎全错

报告的关键论据是「本机 `git\` 227 个仓库目录、18.1MB,绝大多数 id 已不在 index.json 中」。我逐项统计了同一目录:

| 报告说法 | 实测(只读统计 `%AppData%\Felix`) |
| --- | --- |
| `git\` 227 个仓库目录 | `git\` 下的**目录只有 4 个**,且 4 个**全部在 `index.json` 里**(未登记 0 个)。`git\` 共 240 个条目 = 4 个目录 + 236 个 `.disabled`/`.scale` **标记文件**;`227` 是去重后的标记文件 id 数 |
| `git\` 18.1MB 多是孤儿 | 18.9MB 全在 4 个目录里(9.86MB + 7.37MB + 1.70MB + 43B),**都属于活对话**;标记文件合计 **6.8KB**,其中 223 个 id 的对话确实已删 |
| 其他孤儿 | `collab\` 7 个目录共 **182KB**、`conversations\` 1 份快照 **0.04MB**、`toolcache\` 13 个 `cl-*` 目录(属协同 agent,按设计不在 index) |

所以「盘占用单调增长且无上限(每对话一份 go-git 对象库)」这个结论目前**没有证据支撑**:真正的清理入口 `deleteWorkspaceData`(`workspace.go:286-310`)确实清掉了 `git\<id>`、快照、toolcache、attachments、compact。剩下的真实泄漏只有**标记文件**(`git\<id>.disabled`/`.scale` 不在清理清单里,见 N3)。机制部分(`historyLimit` 裁剪只切前端、ACP 会话永久登记)我确认成立,且隐私面成立(collab 目录含对话正文片段,用户删了对话却留在盘上)。

**建议改判 P3**,并重写这一条:去掉「227 / 18.1MB / 对象库无上限」,改成「裁剪与 ACP 不回收 + 标记文件与 collab 目录残留(实测 ~190KB)」。

### 2.5 R11 / R12(R11 数量确认为 69+,R12 调用点确认为 26)—— 只需补两点口径

- R11 的「约 70 次/轮」我按代码数了一遍:内置工具 23 个(`registerTool(&Tool` 检索),`builtinToolSchemasFor` 每个都调 `toolDescription`(`tools.go:856-859`)→ `promptText`;一轮里 `ToolSchemas` 被调 3 次(`agent/loop.go:332`、`389`、`465`)⇒ 69 次,再加 `promptText` 另外 10 个调用点。**报告的量级是对的**,可以放心写「≥69 次读盘+解析/轮」。
- R12 的「22 处生产调用点」实测为 **26 处**。单次成本(ReadFile + Unmarshal + 5 个 normalize + 2 次 DPAPI)未实测,故「影响量级」仍是估计——这一点报告已经自评「单次成本未实测」,口径诚实,保留 P2。

### 2.6 未验证项

R22-6(`uniqueFilePath` 的 Stat→WriteFile TOCTOU)我没有读该函数实现,不做判定。它不影响本维度任何结论。

## 3. 复核新增问题(原报告漏掉的持久化问题)

### N1【P1·与 R1 合并修】回退侧不检查「规模熔断」标记,熔断后的一次回退删除面最大

`git.go:618-626`(提交侧)会先查 `shadowRepoDisabledReason(convId)` 与 `checkShadowRepoScale`,超限即整体关闭自动快照;`RevertWorkspaceCode`(`git.go:876-915`)一行都没有查。熔断的语义是「从此不再提交」,于是索引冻结、`.disabled` 里的原因还写着「工作区规模超出上限」—— 而恰恰在这种工作区里,用户后续产生的所有文件(包括 agent 本轮写出的成果)都处于未跟踪状态,一次「回退到此回复」的删除面比正常情况大得多。修复 R1 时顺手在回退入口加一条:`shadowRepoDisabledReason(convId) != ""` 时直接拒绝并说明原因(或至少强制二次确认)。

### N2【P1·R1 的级联后果】`.gitignore` 被回退删除后会触发「忽略口径丢失 → 规模熔断」

实验实证 `.gitignore` 在工作区里未跟踪时会被 HardReset 删除(§2.1)。删掉之后,影子仓库的忽略规则只剩「内置清单 + 用户级排除文件」(`git.go:204-214` 的 `shadowRepoExcludes`),而 `commitCandidates` 的遍历用的正是这份规则 + 磁盘上的 `.gitignore`(`git_candidates.go:61-96` 的 `walk` 逐层读 `.gitignore`)。用户项目里那些**只能靠项目 `.gitignore` 识别**的目录(如 `frontend/dist`、`**/generated`、`*.local`)会立刻被当源码:遍历变慢 → 文件数超 20000 → `checkShadowRepoScale` 熔断 → 该对话的「回退到此回复」永久失效(`git.go:621-626` 每轮直接返回原因)。所以「删 `.gitignore`」不是丢一个配置文件,而是**顺手关掉了这个对话的版本功能**。保护名单应把 `.gitignore`、`.gitattributes` 这类 VCS 配置一起纳入(reset 前暂存),或干脆按 §2.1 的方案改掉 HardReset。

### N3【P3】删除对话不清理 `git\<id>.disabled` / `.scale` 标记文件(实测 223 个孤儿 / 6.8KB)

`deleteWorkspaceData`(`workspace.go:286-310`)清了 `git\<id>`、快照、toolcache、attachments、compact,但两个标记文件在 `git\<id>` **同级**(`git_scale.go:40-47` 的 `gitDir + ".disabled"`、`git_scale.go:49-56` 的 `gitDir + ".scale"`),不在 `os.RemoveAll(gitDir)` 覆盖范围内。实测 `git\` 下 236 个标记文件里 223 个的对话已被删除。单条代价极小(几十字节),但它是「孤儿回收」这条链上唯一真实可考的证据,顺手在 `deleteWorkspaceData` 里加两行 `os.Remove` 即可。附带说明:`markScaleChecked` 在**每次**提交都会写一次 `.scale`(`git_scale.go:71-83`),所以这份残留随对话数线性增长。

### N4【P3】`%AppData%\Felix\window-state.json` 是一份代码里零引用的死文件

实际磁盘上有两份窗口状态:`window.json`(82B,12-12 最后更新)与 `window-state.json`(170B,停在 12-10 21:07)。代码只认 `window_state.go:31` 的 `const windowStateFile = "window.json"`(写 `:147`,读 `:157`),全仓(含前端)检索 `window-state` **零命中**。它不是 bug,但属于典型的「历史重构留下的死文件」:命名极易误导后来人(以为窗口状态在该文件里),且用户永远不会知道可以删。建议要么在 `appdir` 迁移里清掉,要么至少别让它在读代码时冒充「当前实现」。

### N5【P3,建议并入 R21】内置技能「用户编辑过一半」的判定是**永久性**的,而且子技能一个 legacy 快照都没有

`writeBuiltinFile`(`skill.go:164-188`)的判据是「磁盘内容 == 当前内置 或 == 某个历史快照」,否则一律视为「用户编辑过」并永久跳过升级。这带来两个报告没点透的后果:①`os.WriteFile`(`skill.go:185`)非原子,一次中断留下的半截文件**既不等于内置也不等于任何快照** → 该文件从此永远不再升级,而用户以为那是自己的改动;②`builtinSkillLegacy` 只有 `coding` 一个键(`skill_builtin_legacy.go:10-14`,注释自认「子技能……暂无历史快照」),而落地时会写 `coding/new-project`、`coding/existing-project` 两个子技能(`assets/skills/coding/existing-project/SKILL.md`、`assets/skills/coding/new-project/SKILL.md`)。也就是说**今天改一次子技能正文,所有老用户就静默停在旧版**,既无报错也无日志。这一条在「技能正文还会继续演进」的前提下是**静默失效**,建议从 P3 提到 P2,并在改技能正文的同一提交里补快照 + 加一条表驱动测试(遍历 `loadBuiltinSkills()` 的 key,断言快照非空或显式登记为「新建无历史」)。

### N6【P3】`logs\ctx-*.jsonl` 与 `perf-*.jsonl` 没有任何保留策略

`ctxlog/ctxlog.go:140` 只做 `O_CREATE|O_WRONLY|O_APPEND` 按天追加,全文件无删除/轮转逻辑(检索 `Remove|retention|prune|Sweep` 仅此一处 OpenFile)。实测 `%AppData%\Felix\logs\`:`ctx-2026-12-12.jsonl` 单日 **4.7MB**(12-06 那份 5.6MB),6 天累计 **13.9MB**,整个 logs 目录 15.8MB。按每日几 MB 估,一年量级 1~2GB,且是**只增不减**。好消息:内容不含对话正文(抽查 `tool_result` 事件只有 `fedChars`/`rawChars`/`tool`/`ms` 等尺寸耗时字段),所以不是隐私面问题,纯磁盘问题。建议按大小/天数保留(例如只留最近 7 天)。

### 3.1 反向检查:任务 D 点名要看的五处,复核结论

| 关注点 | 复核结论 |
| --- | --- |
| **uistate 写入时机与体积** | 体积没有问题:`uistate\` 12 个键,最大 5.8KB(`wrc-token-ratios`)、次大 5.6KB(`wrc-ai-speeds`),其余 ≤2.4KB;写入是「一 key 一文件 + temp+rename、故意不 fsync」(`uistate.go:95-133`),取舍在注释里写清并给了实测(1028ms)。**不构成问题**,原报告「LGTM」的口径成立。 |
| **内存裁剪切断 UTF-8** | **不成立**。记忆超预算是**拒绝写入并把条目清单回填给模型**(`memory.go:108-110`、`232-234`),不做裁剪;而通用 `truncate` 是 rune 实现(`app.go:258-264`)。报告的肯定项(§3.4)成立。 |
| **技能升级在用户编辑过一半时的行为** | 见 N5:判据是「字节等于某个快照」,半截文件被永久当成用户编辑;子技能无快照 ⇒ 一次正文升级可静默丢失。**成立且比报告写得更严重**。 |
| **`acp_bridge` 的 stdout 纯净性** | 未发现泄漏点:`log.SetOutput(os.Stderr)`(`acp_bridge.go:701`);`acp.Serve` 独占 `os.Stdout`(`:723`);命令工具把 stdout/stderr 收进内存 buffer(`command.go:490-491`),不会直通进程 stdout。全仓 `fmt.Print*` 只出现在 `cmd/ctxreport`(独立程序)。**无问题**。 |
| **settings 并发保存** | `SaveConfig` 无锁(`settings.go:467-524`),但每次是「整份覆盖 + 原子写」,而前端只有一个 settings 对象且总是整份下发(`useSettings.ts:164-166`)⇒ **未发现丢字段的路径**。唯一副作用是并发时 `.bak` 可能被写成「新的这一版」而非「上一版」(`settings.go:514-516` 的读-写不在同一临界区),使「回滚到上一版」的语义偶尔不生效(P3,不值得单独修)。**真正该修的是 R13 的契约漂移**,那条才是「保存一次就回默认值」的机制。 |

## 4. 一句话总结

**原报告这一维度的判断方向是对的,没有一条是凭空捏造;但它的两条最重论断需要改写口径:P0(R1)的数据丢失完全成立(隔离实验已复现,连 `.gitignore`/`.env`/`node_modules` 一起删),而报告里「用户 `.git` 一并被删」「设 Excludes 能保住依赖目录」「删几千文件卡几分钟」三条是错的;P2(R4)的「227 个仓库 / 18.1MB 孤儿」是误读标记文件,真实孤儿不足 200KB,应降 P3。**

**P0 的最终定级与处置**:

- **定级:P0,维持不变。** 它是「点一次常规按钮 → 不可逆地删除工作区里的未跟踪文件(含 `.env`、依赖、构建产物、未提交成果)→ 无任何备份与安全引用 → 确认框对此零提示」,而且删除面会因「规模熔断后停止提交」「协同 agent 的脏路径不被记录(R3)」「`.gitignore` 自己也进了删除名单」三重叠加而变大。
- **需要立即热修:是。** 热修的最小集(建议一次提交,附回归测试):
  1. 回退入口先查 `shadowRepoDisabledReason`(N1)与「将被删的未跟踪路径数」,非零时**拒绝并把数量和样例路径回给前端**(前端已有确认浮层,可原地加一段「将删除 N 个未被版本管理的文件/目录」);
  2. reset 前打安全引用 `refs/felix/pre-revert/<ts>`(顺带解决 R16);
  3. 不再用 HardReset 删未跟踪文件 —— 改「按 `HEAD..target` 的 `object.DiffTree` 逐路径写回/删除」,语义从「工作区 == 某提交」收紧成「被跟踪文件回到该提交」;
  4. 保护名单补 `.gitignore`/`.gitattributes`(N2),否则修完仍然会通过「删 `.gitignore` → 熔断 → 版本功能失效」绕回来。
  **不要**按原报告建议②去设 `wt.Excludes`(实验已证伪,无效)。
- 与 P0 同一批修:R3(脏路径归一化到主对话)、R2(`index.json` 改 `atomicWriteFile` + 解析失败不返回空表)。R4 与 N3/N4/N6 可以排进常规清理批次。
