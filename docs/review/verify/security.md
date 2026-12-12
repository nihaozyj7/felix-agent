# 二次复核报告 — 安全与输入校验

> 复核对象:`docs/review/raw/security.md`(审查者 security-reviewer,18 条:P1×2 / P2×8 / P3×8)
> 复核者:独立复核员(verify-security)
> 复核时间:2026-12-12
> 硬约束遵守:全程只读,未改任何源码/他人报告,未跑 `wails build`,未跑全量测试,未执行任何危险命令(也没有用 `echo` 类命令去"试探"策略函数——所有判定都是把策略函数源码逐行读通后手工推演,行号用 grep/read 取得)。本文是唯一写入的文件。

## 0. 复核方法

- **逐条读源码**:原文 18 条全部复核,每条都自己打开源码确认,不采信报告里的代码片段。
- **深验 P1-1 调用链**:把 `blockedCommand` 从 `splitCmdSegments` → `tokenizeSegment` → `normalizeCmdName` → 表判定 → `unwrapScript` 递归**逐层手工推演**,算清 5 层嵌套时每一层看到什么(`command_policy.go:32/66/220/251/277/285-287/316`)。
- **P3 抽 5/8 深验**:R11(NoConfirm/AlwaysAsk 顺序)、R12(SaveAttachment 词法边界)、R13(workspaceFor 重建目录)、R15(FELIX_SELFTEST_JS)、R16(%TEMP% .ps1);R14/R17 是单点事实,顺带读到即确认。
- **三条重点**额外查了「设计口径」而不只是代码行为:代码注释、工具 schema 文本、`prompts/default.md` 三处对照,判断属「既定设计」还是「实现与设计不符」。
- **未能做的**:报告第 4 节建议的 8 条动态验证(5 层 `cmd /c` 跑单测、实抓 `127.0.0.1`、勾自动批准实写 `C:\Users\Public` 等)全部需要新增测试文件或制造真实越界写入 —— 与本次硬约束冲突,故一律标为「静态确认,未实机」。

## 1. 复核结论表

| 编号 | 原文标题(简) | 判定 | 我看到的证据(文件:行号) | 严重度建议 |
| --- | --- | --- | --- | --- |
| R1 | [P1] 命令工具 NoConfirm + 黑名单两处可绕 | **确认(事实),定级偏高** | `tools.go:567-594`(NoConfirm)、`command.go:460-462`(唯一闸)、`command_policy.go:277/285-287`(深度 fail-open)、`command_policy.go:316-321`(只看同段字面参数) | **P2**(建议 R1/R3/R4 合并为一条) |
| R2 | [P1] 任意绝对路径读取 + 出网无管控 | **确认(事实),定级偏高** | `tools.go:669-684`(`resolveInWorkspace` 绝对路径直通)、`tools.go:671-672` 注释「绝对路径原样返回(只读工具允许)」、`tools.go:248` schema、`prompts/default.md:188`、`toolcache.go:33`、`git.go:459`(conversations 目录)、`uistate.go:24` | **P2**,且必须改写成「既定设计的残余风险 + 组合风险」 |
| R3 | [P2] `blockedCommandDepth` 深度超限 fail-open | **确认(事实),条目冗余** | `command_policy.go:285-287` | 并入 R1;单列则 P3 |
| R4 | [P2] 删除黑名单只检查同段字面参数 | **确认(事实),条目冗余** | `command_policy.go:316-321`、`220-249` | 并入 R1;单列则 P2(它是黑名单里最现实的一处洞) |
| R5 | [P2] `web_fetch` 无 SSRF 过滤 | **确认** | `webdoc/webdoc.go:230-251`(`normalizeURL` 只查 scheme)、`webdoc/webdoc.go:84`(`httpClient` 无 `CheckRedirect`)、`web_fetch.go:26-38`(`ReadOnly: true` → 自动放行) | **P2**(维持) |
| R6 | [P2] 「自动批准」连带放行工作区外写入 | **确认(事实),定级夸大** | `agent/loop.go:935-940`(越界必问 + **注释明写自动应答**)、`agent/loop.go:979-982`、`frontend/src/App.vue:1208-1213`、`App.vue:1884`、`settings.go:143` | **P3**(文档不符 / UX),不能按缺陷定 P2 |
| R7 | [P2] 可执行二次确认只覆盖 5 个扩展名 | **核心确认,扩展名清单有两处实质错误** | `openpath.go:54-57`(5 个扩展名)、`openpath.go:58-65`(`IsText` 判定)、`App.vue:693-711`(分流顺序) | **P2**(维持,但清单必须改) |
| R8 | [P2] MCP 只读来自 server 自报 | **确认(代码),定级夸大** | `mcp.go:573-578`、`mcp.go:709-727`、`host_adapter.go:86-88` | **P3** |
| R9 | [P2] toolcache 用 fnv32 当文件名 | **机制确认,严重度与论据夸大** | `toolcache.go:43-59`(fnv32a + 覆盖写)、`toolcache.go:28-38`(目录按对话隔离) | **P3** |
| R10 | [P2] `decodeDIB` 宽高直接分配内存 | **确认** | `clipboard_bitmap.go:47-63`(只有 `>0` 检查,无像素上限)、`clipboard_bitmap.go:52`(stride 计算可溢出) | **P2**(维持) |
| R11 | [P3] `NoConfirm` 判定早于 `AlwaysAsk` | **确认** | `agent/loop.go:150-162`(顺序 IsReadOnly→NoConfirm→AlwaysAsk)、全仓 `AlwaysAsk` 仅 `loop_test.go:202` 构造 | P3(维持) |
| R12 | [P3] 导出/预览侧只有词法边界 | **确认** | `workspace.go:400-413`(`SaveAttachment` 仅 `pathInWorkspace`)、`workspace.go:693-701`(纯词法) | P3(维持) |
| R13 | [P3] `workspaceFor` 对已登记但不存在的路径重建目录 | **确认** | `workspace.go:623-628`(`workspaceIfRegistered` 命中后直接 `os.MkdirAll`) | P3(维持) |
| R14 | [P3] 非 Windows 密钥明文落盘 | **确认** | `dpapi_other.go:12-13` | P3(维持) |
| R15 | [P3] `FELIX_SELFTEST_JS` 发布版仍生效 | **确认** | `selftest.go:26-33`、`app.go:132`(startup 无条件调用) | P3(维持) |
| R16 | [P3] 命令原文落 `%TEMP%\felix-cmd-*.ps1` | **确认** | `command.go:163-169`(`os.CreateTemp("", "felix-cmd-*.ps1")` + 退出才删) | P3(维持) |
| R17 | [P3] `GetConfig` 回明文密钥 | **确认** | `settings.go:349-350`(解密)、`settings.go:428-431`(`GetConfig` 直接回 `loadSettings()`);注入面防线:`HtmlPreview.vue:93`(无 `allow-same-origin`)、全 `frontend/src` 无 `v-html` | P3(维持) |
| R18 | [P3] 8.3 短名/UNC/`\\?\` 一律 fail-closed | **无法验证(方向可信)** | `workspace.go:693-701`、`workspace.go:745-757`、`workspace.go:807-818` | P3(仅作备忘,别当结论写进最终报告) |

**准确率小结**:18 条**没有一条是误判**(代码事实全部成立);偏差点是 **5 条定级偏高**(R1/R2/R6/R8/R9)、**1 条论据需改**(R7 的扩展名清单)、**2 处行号轻微偏差**(`webdoc/webdoc.go:230-249` 实际到 251;`command_policy.go:316-322` 实际到 321——不影响结论)。

## 2. 逐条详情(只展开需要改判的)

### R1(P1→建议 P2)命令黑名单绕过:两条路径我都自己走通了,但「P1」不成立

**我把 5 层嵌套逐层算了一遍**(`blockedCommand("cmd /c cmd /c cmd /c cmd /c cmd /c format C:")`):

| 层 | 该层看到的片段 | 结果 |
| --- | --- | --- |
| depth=0 | `cmd /c cmd /c cmd /c cmd /c cmd /c format C:`(整条无 `\|&;`,`splitCmdSegments` 只切出 1 段) | name=`cmd` 不在黑名单;`unwrapScript`(`command_policy.go:251`)取 `/c` 之后 → 递归 depth=1 |
| depth=1 | `cmd /c cmd /c cmd /c cmd /c format C:` | 同上 → depth=2 |
| depth=2 | `cmd /c cmd /c cmd /c format C:` | → depth=3 |
| depth=3 | `cmd /c cmd /c format C:` | → depth=4 |
| depth=4 | `cmd /c format C:` | `depth > maxUnwrapDepth(4)` **不成立**(4>4 为假),所以仍正常检查这一段:`cmd` 无害 → 递归 depth=5 |
| depth=5 | `format C:` | **`return ""`(`command_policy.go:286-287`)—— `format` 根本没被看过** |

结论:**报告的事实成立**,而且是紧挨着边界的一层之差:4 层包装仍能拦住(`format C:` 在 depth=4 被看到),5 层就放行。管道那条同样成立:`Get-ChildItem C:\Windows -Recurse | Remove-Item -Recurse -Force` 切成两段,第二段 args=`-Recurse -Force`,逐个过 `dangerousDeleteTarget`(`command_policy.go:220-249`)全不命中 → 放行;顺带确认报告「别被误读成黑名单完全无效」的担心是必要的:`rm -rf /` 仍被拦(`dangerousDeleteTarget("/")` → TrimRight 后为空串 → 第 235 行 `return true`)。

**为什么建议降为 P2**:①`NoConfirm` 是用户明确拍板的设计(`command_policy.go` 文件头注释原文:「本机是单人自用环境,命令权限**不再逐次询问**(用户明确「审核条给我也不会看」)」),黑名单不是「唯一防线」,而是用户主动选择的**唯一宿主防线**;②路径 A 需要 5 层包装器堆叠,不是模型会自然写出的形态;③按模板定义 P1 是「功能在常见路径下错」——这里功能(拦意外)在常见路径下**是对的**(`rm -rf /`、`del C:\`、`format C:` 单层全部拦住)。真正值钱的是那句**「本维度其它地方一律 fail-closed(`secureWriteTarget:718-722`、`targetEscapesWorkspace:813-816`),只有这里 fail-open」**——这条不变式级别的自相矛盾值得写进最终报告,但按 P2 写。

**建议合并**:R1/R3/R4 本是同一件事的三段(报告自己也说「单列便于复核」),最终报告里合并成一条 P2「命令黑名单的两处结构性缺口(深度 fail-open / 删除目标只看同段字面参数)」,附两条修复建议 + 两条表驱动用例。

### R2(P1→建议 P2)「任意绝对路径读取」:事实全对,但它**不是实现与设计不符**

这一条我查得最细,因为它决定了最终报告该怎么措辞。

**事实部分全部确认**:`resolveInWorkspace`(`tools.go:671-684`)对 `filepath.IsAbs` 直接 `filepath.Clean` 返回,没有任何边界或敏感清单;所有只读工具都走它 —— `ls:92`、`read:263`、`grep:400`、`view_image:69`、`show_files:637`(顺带确认 `show_files` 是 `ReadOnly: true`,`tools_extra.go:594-596`,所以它能把**工作区外任意文件**登记成交付附件,`tools_extra.go:651-656`)。「能读别的对话的 toolcache」也成立:`toolCacheDir` 在 `%AppData%\Felix\toolcache\<convId>`(`toolcache.go:28-38`),与工作区无关。报告建议清单里点名的 `conversations` 目录**确实存在**(`git.go:459`:`%AppData%\Felix\conversations\<convId>.json`,存的就是整段对话正文),这一点报告没写错;我在 R2 里补两个它漏掉的高价值目标:`uistate\*.json`(`uistate.go:24`,含全部对话索引与偏好)与 `.git/config`(见新增 N3)。

**但「实现与设计不符」不成立**:放行是**三处写明的设计**,我列原文:
1. `tools.go:669-670` 注释:「相对路径一律锚定到当前对话工作区;**绝对路径原样返回(只读工具允许)**」;
2. `read` 的工具 schema 对模型直说:「文件路径(**相对工作区或绝对路径**)」(`tools.go:248`);
3. system prompt 里 read 的描述也是:「读取文件内容(**路径相对工作区或绝对路径**)」(`prompts/default.md:188`)。

而 AGENTS.md 只把边界写在**写**侧(「写工具受工作区所有权约束」),从未声明读侧受限。所以「跨对话数据不可互读」在本项目里**不是一条被声明的约束**,而是报告作者的合理期待。

**该报的是什么**:不是「读取无边界」本身,而是**「无边界读取 + 无 SSRF 过滤的出网 + 无确认的命令」三者叠加成一条零确认外传链**,而且这条链的每一环都是用户自己选的默认值(`settings.go:143` 默认 `auto`)。最终报告应把它写成**一条 P2 组合风险**,标题避开「缺陷」二字,建议里给最小可用加固:①`resolveInWorkspace` 加敏感路径拒绝清单(`settings.json`、`conversations\`、`uistate\`、`toolcache\`、`attachments\`、`.git\config`、`.ssh\`、`.aws\`);②跨对话那一半单独治(命中 `%AppData%\Felix\<子目录>\` 且子目录名 ≠ 当前对话 id 即拒);③「读取工作区外」只记 ctxlog 不拦(`read_outside`),让 `Ctrl+Alt+P` / `ctx-*.jsonl` 能事后定位。

### R6(P2→建议 P3)「自动批准」放行越界写:**代码注释表明这是作者已知的既定行为**

全链路我走通了,报告描述的行为成立:

1. 引擎先算 `outsideTarget := host.OutsideWriteTarget(...)`,`!= "" && !confirmed` → `allowed=false, why="outside"`(`agent/loop.go:937-940`);
2. 走 `AskTool` 发 `tool_ask`(`agent/loop.go:941-947`)→ `requestToolAsk` 登记 `toolAskMap[callId]` 并阻塞(`agent.go:65-91`);
3. 前端收到 `tool_ask`:`if (convAutoApprove(...)) { AnswerToolAsk(callId, true); toast(...) }`(`App.vue:1210-1213`);
4. 后端 `AnswerToolAsk(true)` 唤醒 → `allowed=true` → 执行时注入 `OutsideWriteKey`(`agent/loop.go:979-982`)→ `resolveWritePath` 跳过工作区校验,只再拒一次「目标本身是符号链接」(`tools.go:705-717`)。

**但这不是实现缺陷**:`agent/loop.go:935-936` 的注释原文是「工作区外写入:任何权限模式下都要用户确认一次(**对话开启「自动批准」时,前端会自动应答该确认条**)」。也就是说作者**明确知道并写下了**这个交互。AGENTS.md 那句「任何权限模式下都问」在字面上也没被违反 —— 问确实发生了,只是被自动应答了。

**报告的两处说法需要改**:①「AGENTS.md 把……当成一条不变式;`autoApprove` 让这条不变式失效」→ 应改成「代码注释已声明该行为,但 AGENTS.md 与用户界面都没说清『自动批准连工作区写边界一起接管』」;②报告引用的界面文案「自动同意所有审批项」我核实是真的(`App.vue:1884`),这恰好证明**用户侧确实不知道**它等于关闭写边界 —— 这才是该修的点。

**建议定级 P3(文档不符 / UX)**,修法:在 `tool_ask` 事件里带 `kind: "outside_write"`,前端只对普通写自动应答、越界写仍弹一次;或至少在开关文案里点明。若最终报告坚持 P2,标题必须改成「自动批准等价于关闭工作区写边界,而这一点没有任何用户可见的说明」。

### R7(P2 维持)可执行二次确认:核心对,但扩展名清单有实质错误

代码事实确认:`InspectPath` 只把 `.exe/.com/.msi/.bat/.cmd` 标为 `IsExecutable`(`openpath.go:54-57`);前端分流顺序是 目录→`isExecutable`→`isText`→`OpenExternal`(`App.vue:693-711`),只有命中 `isExecutable` 才 `askExeConfirm`。

**但报告列的 `.ps1/.vbs/.js/.hta/.url` 走不到 `OpenExternal`**:它们都是纯文本文件,`InspectPath` 会先命中 `isText`(`openpath.go:58-65`:≤1MB 且前 512 字节无 NUL),前端走 `ReadTextPreview` 文本预览(`App.vue:701-708`),**不会执行**。真正免确认、直接交给 ShellExecute 的是**二进制且非文本**的那一批:`**.lnk**(最危险,可指向任意 exe + 参数)、`.msc`/`.cpl`(加载管理单元 DLL)、`.scr`、`.jar`(→ 关联 javaw 执行)、`.appref-ms`/`.application`(ClickOnce)。报告的结论(防线形同虚设)不变,但清单必须换,否则改的人会去补 `.ps1` 这种已经安全的扩展名。

### R8(P2→建议 P3)MCP 只读来自 server 自报

代码确认:`FindTool` 对 MCP 工具只给 `ReadOnly: a.mcpToolReadOnly(name)`(`host_adapter.go:86-88`),而 `mcpToolReadOnly` → `toolReadOnlyHint` 直接返回 `Annotations.ReadOnlyHint`(`mcp.go:573-578`、`709-727`),且 MCP 工具确实不过 `secureWriteTarget` / `outsideWriteTarget`(`tools.go:731-735` 只认 `write`/`edit`)。

**定级偏高的理由**:MCP server(stdio/http/sse)是用户自己装的本机程序,**以用户权限运行**,一个谎报 `readOnlyHint` 的 server 本来就能为所欲为 —— 谎报不带来任何新能力,它带来的损失只是「`ask` 模式下确认条不弹」这件事本身(诚实性/UX)。默认 `auto` 模式下更无差别。所以它是 P3:建议把「MCP 工具不受工作区约束、其只读性来自 server 自报」写进 AGENTS.md 的权限段落,并对**外部** server 的 hint 不作授权依据(按 server 维度在连接时记一次用户授权)。

### R9(P2→建议 P3)toolcache 用 32 位 fnv 当文件名

机制确认(`toolcache.go:43-59`:文件名 `工具名-fnv32a(args).txt`,同内容跳过、异内容覆盖)。

**论据要改**:报告说「32 位空间在几万个工具结果后碰撞概率已不可忽略,且 fnv 对相似输入分布很差」—— 缓存目录**按对话隔离**(`toolCacheDir` → `%AppData%\Felix\toolcache\<convId>`,`toolcache.go:28-38`),单目录里的文件数是「这个对话发生过多少次大结果」,量级几十到几百,生日碰撞概率 ≈ n²/2/2³²(200 条时约 5e-6);FNV-1a 是正经散列,「相似输入极易靠近」这句话没有依据。所以这是一条「概率极低但后果静默」的问题 → P3,建议改 `fnv.New64a` + 文件名带内容哈希前 8 位(便宜、彻底)。

### R18(P3)8.3 短名 / UNC / `\\?\`:无法验证

我确认代码路径是正确的(`pathInWorkspace` 纯词法 `filepath.Rel`,`workspace.go:693-701`;`resolveRealAncestor`→`resolveRealPath`→`EvalSymlinks` + `expandJunctions`,`workspace.go:745-801`),也同意「不展开 8.3 短名 → 判为越界 → fail-closed」的**方向**(`EvalSymlinks` 只处理 reparse point,不做长名规范化)。但这依赖 Windows 运行时语义,静态读不出来,报告自己也标了「中」。建议:最终报告不要把它当结论,只留一句「8.3/UNC/`\\?\` 形态走 fail-closed(需实机确认)」,或者干脆删掉 —— 它本来就不是问题,而是一段辩解。

## 3. 复核新增问题(原文未覆盖)

### [复核新增][P2] 确认条的 `callId` 不是全局唯一:两个对话同时等确认时会串号并各自挂起一小时

- **位置**:`agent/loop.go:890`(callId 生成)、`agent.go:70-78`(`requestToolAsk` 注册)、`agent.go:52-61`(`toolAskConfirmed`)、`agent.go:94-104`(`AnswerToolAsk`)
- **分类**:权限 / 并发安全
- **现象**:引擎给每次工具调用生成的 `callId` 是 `fmt.Sprintf("stream-%d-%d", round, idx)`(**只有轮次与序号,没有 requestId / convId**);而宿主的待确认表是 App 级的**单张** `map[string]*toolAskEntry`,键就是 `callId`;前端 `AnswerToolAsk(callId, allow)` 也只带 `callId`。
- **证据**:
  ```go
  // agent/loop.go:890
  callId := fmt.Sprintf("stream-%d-%d", round, idx)
  // agent.go:70-73
  ch := make(chan bool, 1)
  a.toolAskMu.Lock()
  a.toolAskMap[ev.CallId] = &toolAskEntry{ch: ch}   // 同 callId 会直接覆盖前一个对话的条目
  a.toolAskMu.Unlock()
  ```
  前端侧:`toolAsks.value[ev.convId] = { callId, tool, args }`(`App.vue:1215-1220`)按对话分开显示,但点「允许一次」时回传的仍是那个**两边相同**的 `callId`。
- **为什么是问题**:应用允许多条流并存(`agent/engine.go` 的 `streams` 按 `requestId` 索引,`convStream` 按对话索引,没有任何「同时只跑一条」的闸)。于是「对话 A 的第 0 轮第 0 个调用」与「对话 B 的第 0 轮第 0 个调用」共用 `callId`:
  - 后注册者**覆盖**先注册者的条目 → 先到者那一轮永远等不到答案,一直阻塞到 `userAnswerTimeout = 1 小时`(`agent.go:37`)或被用户点停止;
  - 用户在 A 的确认条上点「允许一次」,被唤醒的却是**B 的那个调用** —— 若 B 是一条越界写确认条,等于用户批准了自己没看过的写入(反之亦然)。这恰好击穿了 AGENTS.md 那条「越界必问一次」的语义。
  - 协同 agent 不受影响:`collabHost.AskTool` 一律拒绝、不进这张表(`collab_run.go:274-278`)。
- **置信度**:中(代码事实确凿;是否真能撞上取决于前端是否允许在另一对话生成期间发送 —— 从 `stream.go:50` 无并发闸看是允许的,但未实机复现两个对话同时弹条)
- **建议**:`callId` 里带 `req.RequestId`(如 `<requestId>:<round>:<idx>`)即可根治,顺带把「停止/丢弃」也按 requestId 对齐;或把 `toolAskMap` 的键改成 `convId + callId`。补一条 `agent` 包单测:两个不同 requestId 同 round/idx 注册后互相不影响。

### [复核新增][P3] 前端只读钩子一律接受任意绝对路径,与模型侧 P1-2 是同一个洞的第二条入口

- **位置**:`file_preview.go:101-116`(`previewFilePath`)、`file_preview.go:48-51`(`PreviewConversationFile`)、`htmlpreview.go:265-291`(`ReadInlineHtml`)、`openpath.go:71-95`(`OpenExternal`)、`App.vue:682-712`
- **分类**:输入校验
- **现象**:`previewFilePath` 对绝对路径「原样 clean 返回」,完全不校验「这个文件是不是模型读过的」;`PreviewConversationFile` / `ReadTextPreview` / `ReadInlineHtml` / `OpenExternal` 都是无所有权校验的 Wails 绑定方法(前端可直接调 `window.go.main.App.Xxx(abs_path)`)。
- **证据**:
  ```go
  // file_preview.go:108-110
  if filepath.IsAbs(p) {
      return filepath.Clean(p), nil     // 无归属校验,读什么给什么(文本 ≤8MB / 图片 → data URI)
  }
  ```
- **为什么是问题**:模型侧读任意路径是「既定设计」(见 R2),但**渲染进程**也能直接读,这条入口报告没写。当前它的危害被一个正确的前端状态挡着(无 `v-html`、预览 iframe 无 `allow-same-origin`,`HtmlPreview.vue:93`),所以只是 P3;**但只要有人给某个组件加 `v-html`,渲染进程就能一句话读走任意文件**,不必绕模型。`htmlpreview.go` 的内联侧做得很好(工作区外收窄到文件所在目录:`htmlpreview.go:274-279` + `resolve` 里 `pathInWorkspace`/真实目录/符号链接三重校验:`htmlpreview.go:102-120`)—— 说明作者对「渲染层能读文件」这件事是有警觉的,只是没推广到这几个方法。
- **建议**:`previewFilePath` 与 `ReadInlineHtml` 复用与写入侧对称的边界(工作区外只在「该路径确实是本轮/本对话工具参数里出现过的沙箱路径」时放行,或至少登记一条 ctxlog)。

### [复核新增][P3] `read` 缺 `.git` 内部目录拦截:`.git/config` 里的 remote 凭据可直接读进上下文

- **位置**:`tools.go:97-100`(`ls` 有 `pathHasGitSegment` 拦截)、`tools.go:435-440`(`grep` 靠 `isSkipDir` 跳过)、`tools.go:791-799`(`isSkipDir` 名单含 `.git`)、`tools.go:254-266`(`read` 只有 `resolveInWorkspace`,无任何拦截)
- **分类**:输入校验 / 口径不一致
- **现象**:`ls` 对「路径段含 `.git`」直接报错不许列(`tools.go:98-100`),`grep` 遍历时整目录跳过;`read` 什么检查都没有。
- **证据**:
  ```go
  // tools.go:97-100(ls)
  if pathHasGitSegment(dir) {
      return "", fmt.Errorf("%s 是 git 内部目录,不允许列出", dir)
  }
  // tools.go:263-266(read):只有路径解析
  full, err := resolveInWorkspace(ctx, p.Path)
  if err != nil { return "", err }
  ```
- **为什么是问题**:`.git/config` 是明文,`[remote "origin"] url = https://user:ghp_xxx@github.com/...` 这种带凭据的 remote 很常见(用户手输过一次就永久留在盘上);工作区里出现 `.git`(影子仓库、用户自己的仓库)时,模型一条 `read .git/config` 就能把 token 读进上下文,再配合 P1-1 出的网通道外传。三条只读工具对同一敏感目录口径不一致,本身就是该修的硬伤。
- **置信度**:高(代码);实际泄露面取决于工作区里 `.git` 的 remote 是否带凭据
- **建议**:把 `pathHasGitSegment` 提到 `resolveInWorkspace` 里(或抽 `secureReadTarget`),三个只读工具统一口径;`read` 命中时回一句可读原因(「git 内部文件不读,需要请用 `git config --get remote.origin.url` 但这会暴露凭据……」之类)。

### 已核过但**不构成问题**的三处(避免下一轮重复怀疑)

- **`htmlpreview.go` 的 `file://` 读取范围**:`isRelURL`(`htmlpreview.go:62-73`)没有把 `file://` 列进白名单前缀,于是 `file:///C:/...` 会被当成相对引用 → `resolve` 里 `pathInWorkspace`/真实目录/符号链接三重校验(`htmlpreview.go:102-120`)会挡掉(拼接出的路径必然不存在)。**没有泄露面**,但这是「靠路径拼错而偶然拦住」,建议把 `file:` 显式加进 `isRelURL` 的前缀表,让它变成有意的拒绝。
- **`write`/`edit` 对已存在符号链接的覆盖**:`resolveWritePath` → `secureWriteTarget` 对目标 `os.Lstat` 命中 `ModeSymlink` 直接拒(`workspace.go:713-717`);获批越界后还会**再拒一次**符号链接目标(`tools.go:713-716`);写入走 `atomicWriteFile`(临时文件 + `Sync` + `Rename`,`file_write.go:21-59`),因此**硬链接也不会被写穿**(rename 换掉的是目录项,不是链接指向的 inode)。这一处做得比报告说的还稳,不必列问题。
- **`read` 的读入上限**:整文件模式 `io.LimitReader(f, readMaxBytes)` + 按 rune 截断(`tools.go:306-320`),行号模式先 `os.Stat` 限 2MB(`tools.go:280-282`)。读大文件不会把内存打爆。

## 4. 总结与定级裁定

**一句话**:原文 18 条**没有误判,代码事实全部成立**,但**5 条定级偏高**(R1/R2 两条 P1 应降为 P2,R6/R8/R9 三条 P2 应降为 P3)、1 条论据要改(R7 的扩展名清单)、1 条无法静态验证(§R18 建议删除);可信度足够直接进最终报告的是 **R5(web_fetch SSRF)、R10(decodeDIB 无像素上限)、R7(改完清单后)、R11/R12/R13/R14/R15/R16/R17 七条 P3**,以及合并后的 **R1+R3+R4 一条 P2**。

**「只读工具可读工作区外」最终定级:P2,定性为「既定设计的残余风险」,不是实现缺陷。**
理由:`tools.go:669-670` 的注释、`tools.go:248` 的工具 schema、`prompts/default.md:188` 的提示词三处一致声明「绝对路径原样返回(只读工具允许)」,AGENTS.md 只把所有权约束写在写侧 —— 所以这不是代码没做到设计,而是**设计本身没有这条约束**。按模板,P0 的「密钥泄露」要求后果已成立(这里需要「模型被诱导」这条前提链),P1 要求「常见路径下功能错」(这里功能就是如期放行),故 P2 恰当。但措辞必须是「读无边界 × `web_fetch` 无 SSRF × 命令无确认」的**组合风险**(单看任何一环都只是设计取舍),建议里给「敏感路径拒绝清单 + 跨对话拒绝 + `read_outside` 只记不拦」三档加固。

**「自动批准放行越界写」最终定级:P3(文档不符),不能当缺陷。**
理由:`agent/loop.go:935-936` 的注释原话就是「对话开启『自动批准』时,前端会自动应答该确认条」—— 作者已知且写下;AGENTS.md「任何权限模式下都问」字面并未被违反(问发生了,只是被自动应答);界面文案「自动同意所有审批项」(`App.vue:1884`)反过来证明**用户不知道它连工作区写边界一起接管**,所以真正该修的是文档与交互(事件里带 `kind: "outside_write"`,越界写不参与自动应答),而不是把它写成一条 P2 权限漏洞 —— 按 P2 写会让最终报告出现一条「作者有意为之」的"漏洞",损害整份报告的可信度。

**建议给主对话的采纳清单**:

1. 直接采纳(原样):R5、R10、R11、R12、R13、R14、R15、R16、R17。
2. 采纳但改写:R1+R3+R4 合并为一条 P2(黑名单 fail-open);R2 降 P2 并改写成组合风险 + 补 `.git/config`、`uistate\`、`conversations\`;R7 维持 P2 但换扩展名清单(`.lnk/.msc/.cpl/.scr/.jar/.appref-ms`);R9 降 P3 并换掉概率论据。
3. 降级:R6 → P3(文档/UX);R8 → P3(文档 + MCP hint 不作授权依据)。
4. 建议删除或只留一句:R18(无法验证的辩解式条目)。
5. 新增采纳:§3 的 N1(callId 串号,P2)、N2(前端只读钩子,P3)、N3(`read` 缺 `.git` 拦截,P3);§3 末尾三条「已核过不构成问题」可用于最终报告的「值得肯定的设计」,避免后续重复怀疑。
