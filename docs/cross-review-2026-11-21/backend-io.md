# 后端 IO、并发与安全 审查发现

## B1 yolo 模式下命令风险分类可被 cmd 间接调用绕过,高危命令静默执行

- 位置: command_policy.go:517-520(配合 :380-384、:549-556)、agent/loop.go:886
- 类别: bug
- 严重度: P1;置信度: high
- 证据:
  ```go
  // command_policy.go:513-520 —— 只把每段第一个 token 当命令名判断
  		cmdName, args := tokenizeSegment(seg)
  		if cmdName == "" {
  			continue
  		}
  		name := normalizeCmdName(cmdName)
  		if isHighRiskCommand(name) {
  			return CommandRiskHigh
  ```
  ```go
  // command_policy.go:380-384 —— 包装器表里没有 call / start / %ComSpec%
  var shellWrappers = map[string]bool{
  	"cmd": true, "powershell": true, "pwsh": true,
  	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true,
  	"ssh": true, "wsl": true, "docker": true, "kubectl": true,
  }
  ```
  ```go
  // command_policy.go:550-556 —— 分类只看 command 字段,完全不看 workdir
  	var p struct {
  		Command string `json:"command"`
  	}
  	if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Command) == "" {
  		return CommandRiskHigh
  	}
  	return classifyCommand(p.Command, ws)
  ```
  关键逻辑推演(yolo 模式下 `runCommandYoloSkipConfirm` 只放行 `CommandRiskLow`):`call del /q *` 被切成一段 → cmdName=`call`,`isHighRiskCommand("call")`=false,`shellWrappers["call"]` 不存在 → 不递归 → `sensitiveRules` 无 call 规则 → `pathEscapesWorkspace` 对 `del`/`/q`/`*` 全部返回 false → 判为 Low。`%ComSpec% /c del /q *`(cmdName=`%comspec%`)、`(del /q *)`(cmdName=`(del`)同理。而 workdir 可在工作区外(command.go:269-270 注释明确允许绝对路径),`cmd.Dir` 会设在那个目录,于是 `call del /q *` + `workdir=C:\Users\<user>\Desktop\某目录` 在 yolo 模式下无需任何确认即清空该目录。注意 `%VAR%` 出现在**路径参数**里已被当作高危(command_policy.go:312-313),但出现在**命令名**位置没有被处理,口径不一致。
- 触发条件: 设置 permissionMode=yolo(自动批准)+ 模型输出带 cmd 间接调用的命令(`call`/`start`/`%ComSpec%`/括号块),特别是同时传工作区外 workdir。
- 影响: yolo 模式的唯一安全网(静态分类)被绕过,`del`/`rmdir`/`format`/`diskpart` 等表中的高危命令可无确认执行,可删除/破坏工作区外任意文件。auto 模式仍会弹确认(用户能看到命令),因此是 yolo 专属风险,但 loop.go:884 注释明确承诺「yolo 模式下仅高危命令仍需确认」,该承诺在这条路径上不成立。
- 建议: `call` 视为包装器(script=其余全部参数);`start` 先跳过 `/b` 等开关再递归;段首 `(`/`)` 当作分隔符剥离;命令名含 `%VAR%` 直接判高危(无法静态解析);把 workdir 纳入分类(workdir 在工作区外即判高危或强制一次确认),而不是只在确认条里展示。
- 验证方法: 对 `classifyCommand("call del /q *", ws)`、`classifyCommand("%ComSpec% /c del /q *", ws)` 写表驱动单测断言 High;再在 yolo 模式下让模型执行 `call del /q *` + 工作区外 workdir,观察是否出现确认条(应为不出现 = 已复现)。

## B2 write/edit 轮的「脏文件快捷路径」绕过全部忽略规则,忽略文件被永久纳入版本历史

- 位置: git.go:466-472、git.go:487-488(忽略规则只存在于 git_candidates.go:95 的遍历分支)
- 类别: bug
- 严重度: P2;置信度: high
- 证据:
  ```go
  // git.go:466-472
  	dirty, unknownChange := takeDirty(convId)
  	var changed, removed []string
  	if len(dirty) > 0 && !unknownChange {
  		changed = dirty
  	} else {
  		changed, removed = commitCandidates(ws, since, tracked)
  	}
  ```
  ```go
  // git.go:487-488 —— 直接 Add 脏路径,不做任何忽略判断
  	for _, p := range changed {
  		if _, err := wt.Add(p); err != nil {
  ```
  ```go
  // git_candidates.go:95 —— 忽略规则只在「遍历兜底」这一支构造
  	ignore := newWorkspaceIgnore(ws, shadowRepoExcludes())
  ```
  `workspace_dirty.go:96-97` 的 `case "write", "edit":` 把 write/edit 写过的每个相对路径记进 `dirty`,提交时直接当候选。而 go-git v5.19.2 的 `Worktree.Add(path)` 内部走 `doAdd(path, make([]gitignore.Pattern, 0), false)`(模块缓存 worktree_status.go:289),**不套用 `wt.Excludes`**,只有 `AddWithOptions{All:true}` 才用。因此 `wt.Excludes = shadowRepoExcludes()`(git.go:456)对这条路径完全无效:用户 `.gitignore`/`core.excludesFile` 规则、以及程序自有的记忆文件/粘贴目录排除,在「本轮只有 write/edit、没有 run_command」时全部失效。
- 触发条件: 某一轮只调用 write/edit(无 run_command),且写入路径命中用户忽略规则(如 `dist/`、`*.log`、`.env`、`.vscode/`),或写入 `AGENTS.md`/`MEMORY.md` 本体;单个文件被 write 工具精确写过即命中。
- 影响: 1) 用户明确忽略的产物进入 `%AppData%\Felix\git\<convId>` 的对象库,影子仓库没有 gc/prune(全仓 grep 无 `Prune`/`Gc(` 调用)也没有配额,写入按体积永久累积;2) 一旦该路径被 Add 进索引,它此后就是 tracked,后续 `run_command` 重建产物产生的改动会通过 mtime 候选分支每轮继续提交,历史无界增长且拖慢每轮 commit;3) 「回退到此回复」的 HardReset 会删除/覆盖这些被忽略文件(与 git.go:110-117 保护记忆文件的动机相同,但只保护了记忆文件);4) 直接违反 git.go:139-141 的承诺「完全沿用用户已有的 git 忽略配置」和 git.go:116「提交侧把它们排除在索引之外」。
- 建议: `changed = dirty` 之后仍用 `newWorkspaceIgnore(ws, shadowRepoExcludes())` 的 matcher 过滤一遍(与遍历分支同一口径),记忆文件/粘贴目录路径强制剔除;或 dirty 与遍历候选取交集(代价是退回一次遍历,可只在 dirty 命中的路径上做 Lstat+matcher 判定)。
- 验证方法: 工作区 `.gitignore` 写 `dist/`,用 write 工具写 `dist/a.txt`(不要跑 run_command),再调 CommitWorkspace,读该提交的 tree 检查是否含 `dist/a.txt`;现有 `git_excludes_test.go` 是进程内直接落盘再提交(dirty 为空,走遍历分支),覆盖不到这条分支。

## B3 后台任务的行缓冲 carry 无上限,无换行输出可把进程内存撑到与输出同阶

- 位置: background.go:102-113
- 类别: backend-perf
- 严重度: P2;置信度: high
- 证据:
  ```go
  // background.go:102-113
  func (w *bgLineWriter) Write(p []byte) (int, error) {
  	w.mu.Lock()
  	defer w.mu.Unlock()
  	w.carry = append(w.carry, p...)
  	for {
  		i := bytes.IndexByte(w.carry, '\n')
  		if i < 0 {
  			break
  		}
  		line := w.carry[:i]
  		w.carry = w.carry[i+1:]
  		_, _ = w.output.Write([]byte(decodeOutput(line) + "\n"))
  	}
  ```
  环形缓冲只约束「解码后文本」:background.go:43 注释「保留最近 bgBufMaxChars 字符」、:56 `drop := len(o.buf) + len(rs) - bgBufMaxChars`。但 `bgLineWriter` 必须凑够一个 `\n` 才肯把内容交给环形缓冲,`carry` 本身没有任何上限;`Flush`(:119-126)只在进程退出时才把残留写出去。
- 触发条件: `run_command background:true` 启动的程序长时间只输出 `\r`/不输出换行——进度条(`pip`/`npm`/`ffmpeg` 的 `\r` 刷新)、`powershell -NoNewline`、打印单行 minified JSON/大 base64 的脚本、被二进制污染的 stdout。输出 500MB 无换行即 carry 涨到 500MB。
- 影响: 1) 内存随输出量线性增长(与「环形缓冲固定 200K 字符」的设计目标相反),无换行的大输出可让整个应用 OOM/被系统杀掉;2) 即便最终有换行,`decodeOutput(line)` 与 `bgOutput.Write` 里的 `[]rune(string(p))`(background.go:55)会对这一整行做 string+rune 两次放大(约 1+4 倍),再把 200K 字符之外的 99.9% 丢弃,纯浪费;3) `Slice`/`ReadOutput` 在这类极端行上也会一次性生成数百 MB 字符串。量化:500MB 无换行输出 → carry 500MB,切行时 string 500MB + rune 切片 2GB(64 位下 rune 4 字节),峰值远超输出体积。
- 建议: `carry` 超过 `bgBufMaxChars`(或独立阈值,如 1MB)时强制按「超长行」处理:截断并写一条「本行过长已截断,共丢弃 N 字节」占位,再清空 carry;`bgOutput.Write` 对超大入参也先按 rune 上限裁剪再拼接。
- 验证方法: 后台任务执行 `powershell -NoNewline -Command "[Console]::Out.Write('x'*500000000)"`,用任务管理器/PerfDump 观察进程内存曲线是否随输出线性上涨(应在 200K 字符处封顶)。

## B4 默认配置下内置 DeepSeek 搜索 MCP 启动时根本不连接,且保活循环永不覆盖它

- 位置: app.go:114-123、mcp.go:326
- 类别: bug
- 严重度: P2;置信度: high
- 证据:
  ```go
  // app.go:114-123
  		cfg := a.loadSettings()
  		enabled := 0
  		for _, sc := range cfg.MCPServers {
  			if sc.Enabled {
  				enabled++
  			}
  		}
  		if enabled > 0 {
  			a.RefreshMCP()
  		}
  ```
  ```go
  // mcp.go:326 —— 保活探测只遍历用户配置,不含合并出来的内置 server
  	for _, sc := range cfg.MCPServers {
  ```
  内置 server 只由 `mergeBuiltinServers`(mcp.go:93-109,默认 `DisableBuiltinSearch=false` 时追加 `deepseek`)合并,而 `RefreshMCP` 是唯一会真正连接它的入口(mcp.go:117)。启动路径只在「用户自己启用了至少一个 MCP server」时才调 `RefreshMCP`;`ensureConnections` 又在 mcp.go:311 读原始 `cfg.MCPServers`,同样不含内置项。
- 触发条件: 默认配置(或用户删光 `mcpServers`)、配置了 `searchApiKey` 且未 `disableBuiltinSearch`,然后重启应用;不打开设置页。
- 影响: 重启后 `mcp__deepseek__search` 不在工具 schema 里(mcp.go:540 `mcpToolSchemas` 只遍历已连接 conns),内置网页搜索整轮不可用,模型也不会被告知该能力;只有打开设置页(`frontend/src/composables/useSettingsScan.ts:69` 的 `onRefreshMCP()` 在 autoScan 时调用)或手动刷新才连上。另外一个独立缺口:即使连上,60s 保活(mcp.go:260-271)对内置 server 永不做 Ping/重连,进程内 server 异常后不会自愈,直到用户再次进设置页。
- 建议: 启动时无条件 `a.RefreshMCP()`(`mergeBuiltinServers` 本身就是幂等合并,连不上也只是记一条 error 状态);`ensureConnections` 改用 `mergeBuiltinServers(cfg)`。
- 验证方法: 清空设置里的 mcpServers、保留搜索密钥,重启应用后在未打开设置页的情况下调用 `MCPStatusList()`,deepseek 会显示「未连接」;再打开设置页一次,状态变为 connected 且工具出现。

## B5 对话快照与 settings.json 都是非原子整文件覆写,解析失败又被静默忽略

- 位置: git.go:429、settings.go:509(读取侧 git.go:388-390、settings.go:302-309)
- 类别: bug
- 严重度: P2;置信度: high
- 证据:
  ```go
  // git.go:429 —— 对话快照(12.4MB 量级)直接 O_TRUNC 覆写
  	if err := os.WriteFile(snapPath, data, 0o644); err != nil {
  ```
  ```go
  // settings.go:506-509 —— 先写 .bak,再整文件覆写 settings.json
  	if old, rerr := os.ReadFile(path); rerr == nil && len(old) > 0 {
  		_ = os.WriteFile(filepath.Join(dir, settingsBackupFile), old, 0o644)
  	}
  	return os.WriteFile(path, data, 0o644)
  ```
  ```go
  // settings.go:306-308 —— 解析失败被吞,直接沿用默认值返回
  		if data, err := os.ReadFile(filepath.Join(dir, settingsFile)); err == nil {
  			_ = json.Unmarshal(data, &cfg)
  		}
  ```
  `LoadConversation`(git.go:388-390)同样 `_ = json.Unmarshal(data, &snap)`,失败即返回空快照。对比:项目已有 `atomicWriteFile`(file_write.go:21,tmp+Sync+Chmod+Rename)并且所有工具写文件都用它,唯独程序自身的数据文件没有用。
- 触发条件: 写盘瞬间进程被强杀/断电/系统崩溃;或磁盘满、杀软/同步盘锁文件导致写一半失败;settings.json 与快照都在 `%AppData%` 下,OneDrive 同步目录重定向时更易被占用。
- 影响: settings.json 被截断后,下次启动 `loadSettings` 解析失败 → 返回默认设置:API 地址、模型列表、密钥、权限模式全部「丢失」(界面表现为回到初始状态),`.bak` 存在但代码不会自动回滚,用户只能手工改回;对话快照截断 → `LoadConversation` 返回空快照 → 历史栏里这条对话打开是空的,且没有 .bak 可救。历史性能报告实测过单条对话快照 12.4MB、uistate 曾出现 1028ms 写盘停顿,说明写窗口不是微秒级。
- 建议: 两处都改用现成的 `atomicWriteFile`(或等价 tmp+fsync+rename);`loadSettings`/`LoadConversation` 在解析失败时回退 `.bak`/上一份有效文件并记一条日志,绝不静默返回默认值。
- 验证方法: 在临时目录构造「写了一半的 settings.json/快照」(截断成前 N 字节),调用 loadSettings/LoadConversation,当前实现会静默返回默认/空对象且无日志;静态确认写路径没有 tmp+rename 即可。

## B6 对话快照存在两处并发整文件写,SaveConversation 未取对话写锁

- 位置: git.go:362-379(SaveConversation)、git.go:410-411 与 :429(CommitWorkspace)
- 类别: bug
- 严重度: P2;置信度: medium
- 证据:
  ```go
  // git.go:370-377 —— SaveConversation 全程没有 lockConvWrite
  	snap := ConvSnapshot{ConvId: convId, Title: title, Summary: summary, Time: time.Now().Format("2006-01-02 15:04"), Messages: messages}
  	data, err := json.MarshalIndent(snap, "", "  ")
  	if err != nil {
  		return CommitResult{Ok: false, Message: "快照序列化失败"}
  	}
  	if err := os.WriteFile(snapPath, data, 0o644); err != nil {
  ```
  ```go
  // git.go:410-411 —— 只有提交/回退串行
  	unlock := lockConvWrite(convId)
  	defer unlock()
  ```
  两个 RPC 写的是同一个 `convSnapshotPath(convId)`(前端 `useChatStore` 400ms 防抖调 SaveConversation,`App.vue:917-920` 在回复结束后 +120ms 调 CommitWorkspace)。CommitWorkspace 的写发生在拿锁之后,但 SaveConversation 完全不参与这把锁,所以二者可以同时对一个文件做 O_TRUNC+Write。
- 触发条件: 回复结束瞬间前端防抖续存与后端提交同时落盘(大对话快照写盘数十~数百毫秒,窗口可重叠);或用户在提交进行中切换/编辑对话触发续存。
- 影响: 两次独立句柄的 truncate+write 重叠时,较短的那次写完后会残留另一次写入的尾部字节,生成非法 JSON;下次 `LoadConversation` 解析失败被忽略 → 该对话打开为空(比 B5 更隐蔽:不是崩溃瞬间,而是正常的两次调用撞车)。即使改成原子 rename,B6 仍会造成「旧内容覆盖新内容」的丢更新,因此与 B5 是不同根因(需加锁,而不是只需要原子写)。
- 建议: `SaveConversation` 同样 `lockConvWrite(convId)`;或把快照写收敛到一个串行队列/单一 writer,并配原子替换。
- 验证方法: 对同一 convId 并发调用 SaveConversation 与 CommitWorkspace(Go 侧直接调方法即可,无需 UI),循环上千次后调用 LoadConversation 检查 JSON 是否始终可解析;当前实现有概率得到截断/混合内容。

## B7 HTML 预览内联只有单资源上限,没有总量上限

- 位置: htmlpreview.go:120(fileDataURI)、:182-193(img 内联循环)
- 类别: backend-perf
- 严重度: P2;置信度: medium
- 证据:
  ```go
  // htmlpreview.go:119-121 —— 单文件 10MB 上限
  	info, err := os.Stat(full)
  	if err != nil || info.Size() > inlineImgMax {
  		return "", false
  	}
  ```
  ```go
  // htmlpreview.go:182-193 —— 每个 <img> 都内联,无累计计数
  	html = reImgSrc.ReplaceAllStringFunc(html, func(m string) string {
  		sub := reImgSrc.FindStringSubmatch(m)
  		rel := sub[2]
  		if !isRelURL(rel) {
  			return m
  		}
  		data, ok := fileDataURI(res, rel)
  ```
  `inlineImgMax = 10 << 20`、`inlineTextMax = 1 << 20`(htmlpreview.go:31-34)只约束单个资源;`inlineHtmlAssets` 依次对 script/link/img/CSS url() 做 ReplaceAll,既无资源数量上限也无输出体积上限,`fileDataURI` 返回的 base64 使得体积再放大 4/3。注意 :53-56 注释已有「400 张图 / 0.34MB」的实测记录,说明多资源场景被考虑过,但只优化了路径校验耗时,没有设总量闸。
- 触发条件: 交付卡片/附件点「预览」打开图片较多的本地 HTML(截图报告、相册页、导出文档),图片总量上百 MB。
- 影响: 静态估算:20 张 8MB 图 → 原始 160MB → base64 213MB,`ReplaceAllStringFunc` 每次替换都要重建整个字符串(O(n²) 拷贝),随后整串经 Wails RPC 作为 `srcDoc` 送进 WebView2;结果是 Go 侧数百 MB~GB 级瞬时分配 + 前端渲染进程内存暴涨,表现为点「预览」后界面长时间卡死甚至渲染进程崩溃。当前无任何提示或降级。
- 建议: 累计内联字节计数(如 32MB 上限),超限后停止内联并保留原引用/给出「资源过多,已部分内联」提示;script/css 文本也计入同一预算;用 strings.Builder 一次性拼装替代逐个 ReplaceAll。
- 验证方法: 生成含 10 张 8MB JPG 的本地 html,调 ReadInlineHtml 并统计 `len(Content)` 与耗时(当前无上限,返回体积≈base64 总量);加入计数后应在阈值处截断。

## B8 提交/快照失败在前端被静默吞掉,版本历史失效无任何可见信号

- 位置: frontend/src/App.vue:920-933(后端来源 git.go:493、:430 等)
- 类别: bug
- 严重度: P3;置信度: high
- 证据:
  ```ts
  // frontend/src/App.vue:921-933
            .then((res) => {
              if (res.hash) patchMsg(convId, aiMsgId, { headCommit: res.hash });
              if (res.committed) toastMsg(`已提交版本 ${res.hash.slice(0, 7)}`);
              if (res.message && res.message.includes('自动版本快照') && !scaleWarned.has(convId)) {
                scaleWarned.add(convId);
                toastMsg(res.message);
              }
            })
            .catch(() => undefined);
  ```
  ```go
  // git.go:493 —— 失败只放在 Message 里返回,Ok 仍为 false
  			return CommitResult{Message: "git add 失败:" + err.Error()}
  ```
  后端所有失败分支(「快照写入失败」「git 仓库初始化失败」「git add 失败」「提交失败」「工作区不可用」)都只回 `Message`;前端只处理 `hash`/`committed`/含「自动版本快照」的 message,其余全部丢弃,`.catch` 也直接 `undefined`。
- 触发条件: 影子仓库写入失败(磁盘满、%AppData% 被同步盘占用、git 目录被删/权限异常、索引损坏),或工作区不可用。
- 影响: 版本历史静默停止推进,气泡上却没有任何异常提示,「回退到此回复」按钮仍在(点下去才报错),用户在需要回退时才发现这段对话没有版本记录;`CommitResult.Ok` 的语义(git.go:361 注释声称「失败时前端不记录已保存引用」)在提交路径上也没有被前端消费。
- 建议: 前端对 `res.ok === false` 或非空的非熔断类 `message` 做一次按对话去重的提示(复用 scaleWarned 的模式);后端把「可恢复的暂态失败」和「该对话版本历史不可用」区分成不同字段,避免把所有错误都塞进 Message。
- 验证方法: 让某对话的 git 目录不可写(改成只读或占用文件),正常发一轮消息,观察界面无任何错误提示且气泡仍可点「回退到此回复」;随后点回退会得到「该对话尚无版本历史」,可确认失败被吞。
