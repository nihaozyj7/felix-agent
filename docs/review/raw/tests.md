# 代码审查报告 — 测试健康度、静态检查与构建配置

> 审查范围:`.golangci.yml`、`go.mod`/`go.sum`、`wails.json`、`frontend/{package.json,package-lock.json,tsconfig.json,tsconfig.node.json,vite.config.ts}`、根包与全部子包的 `*_test.go`(194 个测试文件)、`testmain_test.go`、`selftest.go`、`scripts/e2e-*.mjs`(18 个)、`build/windows/info.json`、CI 配置(不存在)
> 审查者:协同 agent(tests 维度)
> 审查时间:2026-12-12

## 0. 范围与方法

**实际跑过的命令(全部只读,唯一写入的是本报告)**

| 命令 | 结果 |
| --- | --- |
| `go vet ./...` | 无任何输出,退出码 0(全绿) |
| `golangci-lint run ./...`(v2.15.0,go1.27.0) | **退出码 1**,共 11 条命中:ineffassign 1 / staticcheck 4 / unconvert 3 / unused 3;errcheck、bodyclose、govet、misspell **零命中** |
| `gofmt -l .` | 332 个文件被列出 —— 全部是 CRLF 假阳性(见 P2-5) |
| `gofmt -l <LF 归一化的全量副本>` | **42 / 336 个 `.go` 文件真的不符 gofmt** |
| `go test ./... -coverpkg=./... -coverprofile=cover.out` | **根包 FAIL**(3 条 → 复测确认为 2 条确定性 + 1 条负载相关);子包 7 个全 ok;`cover.out` **未落盘** |
| `go test -c -cover -coverpkg=./... .` + 直接跑测试二进制 `-test.coverprofile=…` | 成功取得 profile(6211 个块),根包聚合覆盖率 **81.2%**,778 个函数 |
| `go test ./ctxlog ./perfmon -coverpkg=./... -coverprofile=<abs>` | 两包均 ok、**退出码 0,但 profile 文件不存在**(见 P2-4) |
| `go mod tidy -diff` | 只有 `go.sum` 有差异(纯行尾),`go.mod` 无差异 |
| `cd frontend; npm run build` | 通过:`✓ built in 1.72s`(vue-tsc 类型检查无误) |
| 未跑 | `wails build`/`wails dev`/`npm install`(按要求禁止);18 个 e2e 脚本未执行(每个要 30~90s 且有交互假设),改为逐脚本精读 |

**读完的文件**:`_TEMPLATE.md`、`.golangci.yml`、`go.mod`、`wails.json`、`frontend/package.json`、`frontend/tsconfig.json`、`frontend/tsconfig.node.json`、`frontend/vite.config.ts`、`testmain_test.go`、`selftest.go`、`command_pipe_windows_test.go`(80-186)、`agent_verify_test.go`(300-395)、`feature_cascade_test.go`(1-60)、`mcp_backoff_test.go`、`image_magic_test.go`、`agent/overflow_test.go`、`active_model_switch_test.go`(1-60)、`proc_windows.go`(1-256、336-450)、`command.go`(440-547)、`compact/tools.go`(470-520)、`file_write.go`;e2e 脚本精读 5 个(`e2e-picker-default`、`e2e-startmode-persist`、`e2e-workspace-resync`、`e2e-overlay-dismiss`、`e2e-statusbar-align`),其余 13 个做结构化统计 + 关键行 grep。

**方法**:命令实测 / 覆盖率 profile 逐块聚合(按文件、按函数)/ 用例体抽样阅读 / 与 AGENTS.md 的 Commands、文档维护、Architecture 约束逐条对照。

## 1. 结论摘要

测试**内容**的健康度不错:757 个顶层用例、3298 处断言(平均 4.4 处/用例),没有空断言与被注释掉的断言,17 处 `t.Skip` 全部带原因,根包聚合覆盖率 81.2%,核心路径(压缩 80~95%、协同 78~92%、权限策略 93.5%、git 82.8%)都在合理区间,还专门写了 `testmain_test.go` 在进程级把 `%AppData%` 指向临时目录(它记录的那次「跑完 go test 就要重配密钥」事故已被结构性堵住)。

但**测试与静态检查作为「门禁」是事实上失效的**:仓库没有任何 CI;文档里列的三条命令当前没有一条是绿的 —— `golangci-lint run ./...` 退出码 1(11 条),根包 `go test` 固定红 2 条(其中一条很可能是真缺陷,不是用例环境问题),`gofmt` 在 CRLF 掩盖下有 42 个文件真不符;而文档那条覆盖率命令在本机 Go 1.27 上**静默不产出 cover.out**。最要紧的三件事:①查清两条残留进程用例为什么固定红(`Residue` 在真实链路上没报出客观存在的残留);②把 lint 11 条清掉并接一道自动门禁(哪怕只是个 pre-push 脚本);③规范化行尾(`.gitattributes`)后把 gofmt 真正纳入检查,否则格式会继续腐化。

## 2. 问题清单

### [P1] 两条「命令残留进程」用例确定性失败,而残留客观存在 —— 疑为产品缺陷而非用例环境问题

- **位置**:`command_pipe_windows_test.go:141`(TestRunCommandReportsResidueProcesses)、`command_pipe_windows_test.go:158`(TestBackgroundTaskReportsResidueProcesses);被验实现 `command.go:527`、`proc_windows.go:392`
- **分类**:功能在常见路径下错 / 测试缺口
- **现象**:两条用例用 `node probe.mjs` 拉起 headless Edge 后让 node 正常退出,断言结果里出现「仍有 … msedge.exe」。实测结果里既没有「仍有」也没有进程名;后台任务那条读到的输出是 `状态: 已退出(退出码 0) … (暂无新输出)`,即 `Residue()` 返回空串。
- **证据**:
  ```
  $ go test . -run 'TestRunCommandTimeout|TestRunCommandReportsResidueProcesses|TestBackgroundTaskReportsResidueProcesses' -v
  --- PASS: TestRunCommandTimeout (1.34s)          # 空载下通过(见 P2-3)
  --- FAIL: TestRunCommandReportsResidueProcesses (5.50s)
      command_pipe_windows_test.go:153: 期望结果里列出仍在运行的子进程,实际 "(无输出)"
  --- FAIL: TestBackgroundTaskReportsResidueProcesses (10.45s)
      command_pipe_windows_test.go:182: 任务输出里应列出残留进程,实际 "任务 bg-1797… 状态: 已退出(退出码 0)\n命令: node probe.mjs\n--- 输出(offset 0-0) ---\n(暂无新输出)"
  ```
  但残留是真实存在的 —— 我用**同样的探针脚本**手工复现(node 退出瞬间立刻统计带 `--user-data-dir=…felix_residue_probe` 的 msedge):
  ```
  node 退出码=0
  --- node 退出瞬间的 msedge 残留: 16 个进程(主进程 pid=19816,13 个子进程)
  --- 2 秒后: 同样 15 个仍存活
  # 换成与工具相同的 shell 包裹(pwsh -NoProfile -Command "node probe.mjs")后仍是 16 个
  ```
  ```go
  // command.go:521-527 附近
  out := output.text()
  if out == "" {
      out = "(无输出)"
  }
  residue := tree.Residue(5)   // ← 此处返回空串
  ```
- **为什么是问题**:`Residue` 的注释写得很清楚,它的存在是为了防「一晚上累积 9 个 swiftshader Edge 把整机拖死」。若该能力在「shell → node → 浏览器」这条最典型的链路上失效,那么卡死事故会复发,而且**没人会知道**——这正是它要解决的问题本身。另外这两条固定红的用例让 `go test ./...` 永远不可信(团队成员会习惯性忽略 FAIL),也是 P1-2 门禁失效的直接原因。
- **置信度**:中(residue 客观存在已实测确认;未定位是 `t.seen` 采样漏、还是 Job `ActiveProcesses` 与创建时间复核哪一环失准——需要临时插桩才能定论,而本次审查只读)
- **建议**:①先定位:`proc_windows.go:392` 的 `Residue` 里临时打印 `len(t.seen)`、`job`、`acc.ActiveProcesses`、`liveProcessCreation` 命中数,跑 `go test . -run TestRunCommandReportsResidueProcesses -v`,看是「没采到后代」还是「采到了但存活复核失败」。②定位到后同时补一条不依赖 Edge 的用例(node 起一个 `node -e "setTimeout(()=>{},30000)"` 的孙进程即可),把 Edge 从断言链路上摘掉(见 P2-6)。③在缺陷修好前,把这两条用例改成「先探测前置条件,缺失就 `t.Skipf` 并打印原因」,而不是让整包红着。

### [P1] 三道门禁当前全红,且没有任何自动化关卡

- **位置**:仓库根(`.github/`、`.gitlab-ci.yml`、`azure-pipelines.yml`、`Jenkinsfile` 均不存在)、`.golangci.yml`、`AGENTS.md:15-21`
- **分类**:可维护性 / 测试缺口
- **现象**:仓库里唯一的「门禁类」文件是 `.golangci.yml`,没有任何 CI 配置;`AGENTS.md` 的 Commands 列出的静态检查与测试命令,当前三条实测结果分别是:lint 退出码 1(11 条)、`go test ./...` 退出码 1(2 条固定失败)、gofmt 42 个文件不符。也就是「检查项存在,但没人跑、跑了也不绿」。
- **证据**:
  ```
  $ ls -a | grep -E '^\.(github|gitlab)'      → 无
  $ golangci-lint run ./... ; echo $?          → 11 issues: … / 1
  $ go test ./...                              → FAIL felix 85.271s(2 条用例红)
  $ gofmt -l <LF 归一化副本> | wc -l            → 42
  ```
  ```yaml
  # .golangci.yml:5-8
  # 选型原则:只开「发现真实缺陷」的检查器,不引入风格类规则(命名/行长/注释格式),
  # 以免与现有代码风格冲突产生海量噪音、把门禁变成摆设。
  ```
  （配置本身写得很有分寸,但它描述的「门禁」并不存在任何执行点。）
- **为什么是问题**:测试与静态检查的唯一价值是「在合并前拦住回归」。没有执行点时,lint 的 11 条会一直挂着(谁改谁踩)、`unused` 新增的死代码无人清理、gofmt 已知不符的 42 个文件会成为「大家都这么写」的先例(P2-5 已在腐化中:见 `settings.go` 的字段对齐错位)。对单人项目而言,最低成本的执行点是 git hook(pre-commit/pre-push)而不是 CI。
- **置信度**:高
- **建议**:①在 `scripts/` 加一个 `check.ps1`(或 `make check`):`go vet ./... && gofmt -l <git diff 范围内的文件> && golangci-lint run ./... && go test ./...`,并在 AGENTS.md 的 Commands 里作为唯一入口。②接 `.git/hooks/pre-push`(或 `core.hooksPath=.githooks`)跑它;先清掉 lint 11 条与两条红用例,再打开闸门,否则第一天就会被 `--no-verify` 绕过。③gofmt 用「只检查本次改动文件」的口径,配合 P2-5 的 `.gitattributes`,可以避免 CRLF 假阳性。

### [P2] `TestRunCommandTimeout` 用 8 秒墙钟当阈值,机器有负载时必 flaky

- **位置**:`agent_verify_test.go:347`
- **分类**:测试缺口(flaky)
- **现象**:用例断言「超时 kill 应在 8s 内返回」,而命令本身是 `Start-Sleep 10`、`timeout=1`。同一台机器两次运行结果相反。
- **证据**:
  ```go
  // agent_verify_test.go:341-349
  start := time.Now()
  _, err := runCommand(ctx, args)
  if err == nil || !strings.Contains(err.Error(), "超时") { … }
  // 超时 kill 应在几秒内返回,而不是等命令自然结束(10s)
  if elapsed := time.Since(start); elapsed > 8*time.Second {
      t.Fatalf("timeout kill too slow: %v", elapsed)
  }
  ```
  ```
  # 与 golangci-lint 并行跑(机器有负载):
  agent_verify_test.go:348: timeout kill too slow: 8.3650322s
  # 空载单独跑:
  --- PASS: TestRunCommandTimeout (1.34s)
  ```
- **为什么是问题**:全量 `go test ./...` 很容易与其他任务并行(开发者机器上几乎必然),8s 阈值卡在「1s 超时 + kill 开销」的 8 倍余量上,负载一来就破。flake 的代价不是这一次失败,而是「这条命令的结果不可信」——与 P1-2 叠加后,门禁彻底无效。
- **置信度**:高(两次相反结果已实测)
- **建议**:把墙钟断言换成「因果关系」断言:kill 之后用 `liveProcessCreation(childPid)` 或 `taskkill` 返回值验证子进程确实已死,再加一个宽松上界(如 `elapsed < 6*time.Second` 且仅在 `!testing.Short()` 下生效)。或者干脆去掉时间断言,只断言「返回的是超时错误而不是等命令自然结束」(返回错误里已包含 `out`,可用「out 里没有 sleep 之后的输出」间接判定)。

### [P2] 文档里的覆盖率命令在本机 Go 1.27 上静默不产出 profile

- **位置**:`AGENTS.md:20`
- **分类**:文档不符 / 可维护性
- **现象**:`go test ./... -coverpkg=./... -coverprofile=cover.out` 跑完(甚至退出码 0),`cover.out` 不存在。逐步收窄后确定:`-coverpkg` + **多包** + 单个 `-coverprofile` 文件这个组合不落盘;单包可用;去掉 `-coverpkg` 的多包合并可用。
- **证据**:
  ```
  $ go test ./ctxlog ./perfmon -coverpkg=./... -coverprofile=<abs>\m4.out
  ok  felix/ctxlog   0.207s  coverage: 85.1% of statements
  ok  felix/perfmon  0.665s  coverage: 86.2% of statements
  EXIT=0 file= False                       ← 退出码 0,文件不存在

  $ go test ./ctxlog ./perfmon -coverprofile=<abs>\m2.out         # 不带 -coverpkg
  EXIT=0 file= True                        ← 6037 行,正常合并

  $ go test . -run TestDecodeOutput -coverprofile=<abs>\root-abs.out   # 单包 + 绝对路径
  file= True
  ```
  另外确认了 `-coverprofile` 只在全部用例通过时落盘(官方语义),而根包当前是红的 —— 两个原因叠加,文档命令在这台机器上**永远拿不到产物**。
- **为什么是问题**:覆盖率是「该给哪里补测试」的唯一数据来源。命令静默失败(退出码 0、没有警告)比报错更糟:按文档跑的人会以为「覆盖率没变化」,实际是根本没采到。AGENTS.md 甚至强调「必须带 `-coverpkg`」,而正是这个 flag 让多包场景失效。
- **置信度**:高(四条对照实验,退出码与文件存在性均已记录);不确定的是「是否 Go 1.27 的行为变化」,值得在旧版本上复核一次(见复核请求 2)
- **建议**:把命令改成能跑的形态并写进 AGENTS.md,二选一:①单包 + 绝对路径(`go test . -coverpkg=./... -coverprofile=cover.out`,根包即全项目口径,与现有文档的「根包那行就是全项目覆盖率」一致);②需要多包时用 `go test -c -cover -coverpkg=./... -o <dir>\ .` 再跑二进制带 `-test.coverprofile`(本次就是这么拿到 81.2% 的)。同时把「只在全绿时落盘」这句话补进文档。

### [P2] CRLF 掩盖下 42 个 `.go` 文件真的不符 gofmt,而格式检查没有任何执行点(且 `.golangci.yml` 引用了一条并不存在的命令)

- **位置**:`.golangci.yml:8-11`、`AGENTS.md:15-21`;示例文件 `settings.go:52-80`、`agent/host.go`(末尾空行)、`plan.go:61-66`(注释缩进)
- **分类**:可维护性 / 文档不符
- **现象**:`gofmt -l .` 一生气列出 332 个文件(全部因 CRLF),但把全量 `.go` 归一化成 LF 后再跑,仍有 **42/336** 个文件不符 —— 包括 `settings.go`、`collab.go`、`command_policy.go`、`plan.go`、`formanswers.go`、`skill_builtin_legacy.go`、`agent/stream.go`、`agent/types.go` 等核心文件。
- **证据**:
  ```
  # 归一化副本上
  unformatted_count=42
  \agent\host.go  \agent\overflow.go  \agent\stream.go  \agent\types.go  \clipboard_bitmap.go
  \clipboard_windows.go  \collab.go  \collab_wait.go  \command_policy.go  \ctxlog\ctxlog.go
  \formanswers.go  \git_candidates.go  \host_adapter.go  \plan.go  \settings.go  \uistate_test.go
  \webdoc\html.go  \window_state.go  …(共 42 个,完整名单见附录 A)
  ```
  ```go
  // settings.go:52-58 —— 手改后没跑 gofmt 的痕迹:对齐列错位
  	CompactModel string `json:"compactModel"`
  	Theme             string `json:"theme"`         // "dark" | "light"
  	FontFamily        string `json:"fontFamily"`    // 字体(系统已安装字体名,空 = 跟随系统)
  	CodeCollapsed     bool   `json:"codeCollapsed"` // 代码块默认折叠
  ```
  ```yaml
  # .golangci.yml:8-11
  # 不启用 formatters(gofmt/goimports):本仓库文件统一 CRLF(core.autocrlf=true),
  # 而 gofmt 的输出是 LF,实测会对内容完全正确的文件报「未格式化」,
  # 门禁将永远无法通过。格式检查仍按 AGENTS.md 的命令手工跑。
  ```
  但 `AGENTS.md` 里**没有** gofmt 命令(`Select-String -Path AGENTS.md -Pattern 'gofmt'` → 0 命中),这段注释指向一个不存在的手工步骤。
- **为什么是问题**:CRLF 是可以一次性解决的技术债 —— 加 `.gitattributes`(`* text=auto` + `*.go text eol=lf` + `*.sum text eol=lf`),既消掉 gofmt 假阳性,也顺手消掉 P3-3 的 `go mod tidy -diff` 噪音(现在 178 行 go.sum 全是 CRLF)。现状的代价是「格式纪律靠自觉」,而 42 个文件的既有偏离(尤其结构体对齐、注释缩进)会让下一个人合理推断「这个仓库不跑 gofmt」。
- **置信度**:高(归一化后逐一复核;单看 `gofmt -l .` 会得出完全相反的结论「332 个文件都没格式化」)
- **建议**:①加 `.gitattributes`:`* text=auto`、`*.go text eol=lf`、`*.sum text eol=lf`(需一次性的 `git add --renormalize .`,属于独立提交);②`.golangci.yml` 打开 `formatters: gofmt`,或让 P1-2 的 `check.ps1` 跑 `gofmt -l`;③先一次性 `gofmt -w` 那 42 个文件(独立提交,内容零变化,便于 diff 复核)。

### [P2] 若干测试依赖本机已安装的第三方程序与硬编码绝对路径,前置条件缺失时是 fail 而不是 skip

- **位置**:`command_pipe_windows_test.go:113-126`(Edge 绝对路径)、`agent/parallel_test.go` 等 node 依赖、`webdoc/browser*.go` 的浏览器探测
- **分类**:测试缺口(可移植性 / flaky)
- **现象**:`writeEdgeProbe` 把 `'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'` 写死进探针脚本,并依赖 PATH 里的 `node`;探针 spawn 失败时用例报的是「期望结果里列出仍在运行的子进程」,完全看不出真实原因。`webdoc` 系列做对了(探测不到浏览器就 `t.Skipf("本机无可用浏览器,跳过: %v")`),`command_pipe_windows_test.go` 没做。
- **证据**:
  ```go
  // command_pipe_windows_test.go:117-121
  probe := `import { spawn } from 'node:child_process';
  const edge = 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';
  spawn(edge, ['--headless=new', '--disable-gpu', '--no-first-run', '--user-data-dir=' + '` + logical + `', 'about:blank'], { stdio: 'ignore' });
  setTimeout(() => process.exit(0), 4000);
  `
  // 对照:webdoc/browser_test.go:40
  t.Skipf("本机无可用浏览器,跳过: %v", err)
  ```
- **为什么是问题**:换一台没有 Edge(或只有 Edge Beta/Chrome)、或 PATH 里没有 node 的机器,`go test ./...` 就多两条红,而它们的原因与代码质量无关。这类「环境缺失 → 红」的组合会让门禁在别人机器上不可复现。另外探针固定写在 `os.TempDir()/felix_residue_probe`(不是 `t.TempDir()`),并行跑/多份检出会互相踩。
- **置信度**:高(代码即证据;本机虽然装了 Edge 仍红,那是 P1-1 的原因,与本条独立)
- **建议**:①启动探针前先 `os.Stat(edgePath)` + `exec.LookPath("node")`,缺失时 `t.Skipf` 说明缺什么;②Edge 路径改为按候选列表探测(`Program Files (x86)` / `Program Files` / `chrome.exe`);③profile 目录改成 `t.TempDir()` 下,marker 用随机后缀,避免并发互踩;④更好的做法是用 `node -e "setTimeout(()=>{},30000)"` 这种**自带**的孙进程做探针,把第三方浏览器完全摘出去(仍能验「后代进程」核心逻辑)。

### [P2] 前端 23.5k 行、零单测、无 `test` 脚本、未安装任何测试框架:UI 回归只能靠「构建 exe 再注入 JS」

- **位置**:`frontend/package.json`(scripts 只有 dev/build/preview)、`frontend/src/`(23 546 行 `.ts`+`.vue`)、`scripts/e2e-*.mjs`
- **分类**:测试缺口
- **现象**:前端有 40+ 个 composable/组件、一个 ~7000 行的 `App.vue` 主状态机(`sendPrompt` 流式核心),但没有任何单元测试:没有 `vitest`/`jest` 依赖、`package.json` 里没有 `test` 脚本、`src` 下没有 `*.test.ts`/`*.spec.ts`。所有 UI 行为只能靠 18 个 e2e 脚本验证,而每个脚本都要先 `wails build -o felix-verify.exe`、再起真窗口注入 JS 跑 30~90s。
- **证据**:
  ```
  $ Get-ChildItem -Recurse frontend\src -Include *.test.ts,*.spec.ts   → (空)
  $ Test-Path frontend\node_modules\vitest                              → False
  $ package.json scripts: { dev, build: "vue-tsc -b && vite build", preview }   ← 无 test
  $ (Get-ChildItem -Recurse frontend\src -Include *.ts,*.vue | Get-Content | Measure-Object -Line).Lines → 23546
  ```
- **为什么是问题**:纯函数/状态逻辑(消息合并、guidance 排队、`toHistory` 过滤、状态栏数值计算、`useViewportPanel` 的钳制算式、`slashCommands`/`@` 过滤)本来是零成本单测的领域,现在只能靠「构建一个 exe 点一遍」覆盖,单次成本高两个数量级,于是实际回归频率低。历史坑(「上下文弹层的标签只在成立时显示」「选中态加粗让整排标签左右抖」「消息数单独上抬 2px」)全都是这类可单测的算式/分支。
- **置信度**:高
- **建议**:①装 `vitest` + `@vue/test-utils`(依赖已装、无网络成本),加 `"test": "vitest run"`;②优先级最高的三处先补:composables 里的纯函数(`useViewportPanel` 的钳制、`usePlanTasks` 的解析、`utils/slashCommands` 的过滤)、`App.vue` 里能抽成纯函数的消息历史转换、状态栏数值/分组计算(现有 `scripts/e2e-statusbar-align.mjs` 可继续守视觉,但不该是唯一守卫);③e2e 保留给「真的需要真实渲染 + 真实后端」的那几件事(WebView 注入、窗口尺寸、落盘回读)。

### [P2] `e2e-statusbar-align.mjs` 依赖真实用户数据目录里的技能包和硬编码的 playwright 版本号

- **位置**:`scripts/e2e-statusbar-align.mjs:28-38`
- **分类**:测试缺口(可移植性)
- **现象**:这是唯一守卫状态栏像素对齐的脚本(AGENTS.md 明确「垂直对齐不许靠肉眼调」),但它的 playwright 是从 `%APPDATA%\Felix\skills\motion-showreel\scripts\package.json` 解析出来的(`createRequire`),chromium 路径写死 `chromium_headless_shell-1228`,端口写死 5199 + `--strictPort`。
- **证据**:
  ```js
  const skillPkg = path.join(process.env.APPDATA || '', 'Felix', 'skills', 'motion-showreel', 'scripts', 'package.json');
  const require = createRequire(skillPkg);
  const { chromium } = require('playwright');
  const CHROME = path.join(process.env.LOCALAPPDATA || '', 'ms-playwright', 'chromium_headless_shell-1228', 'chrome-headless-shell-win64', 'chrome-headless-shell.exe');
  …
  const PORT = 5199;   // 之后 spawn vite --port 5199 --strictPort
  ```
- **为什么是问题**:该脚本唯一的隔离手段是「探针页(只渲染组件)」,但它**读的是真实用户数据目录**——`Felix\skills` 被用户清掉/改名、或技能升级不再带 playwright,脚本立刻崩;playwright 升级 headless shell 的 build 号,路径也立刻失效。这类脚本在作者机器上是绿的、在别人机器上必挂,而它的失败会被读成「对齐坏了」。
- **置信度**:高(代码即证据;未实跑,因为需要 `npm run dev` 之外的额外依赖安装)
- **建议**:①把 playwright 声明进 `frontend/devDependencies`(或 `scripts/package.json`),用 `npx playwright install chromium` 的默认路径解析而不是写死 build 号(`chromium.executablePath()` 由 playwright 自己给);②端口用 `--port 0` + 从 vite 输出里解析实际端口;③在脚本开头显式检查依赖并给出可操作报错(「缺 playwright:请在 frontend 里 npm i -D playwright」)。

### [P2] `selftest.go` 的 JS 注入钩子无条件编进发布 exe

- **位置**:`selftest.go:23-36`,调用点 `main.go`/`app.go` 的 startup
- **分类**:可维护性(测试基建对产品的侵入)
- **现象**:只要进程环境里有 `FELIX_SELFTEST_JS`,启动 3 秒后就在自己的 WebView2 里 `WindowExecJS` 执行这段任意 JS;而页面里的 `window.go.main.App.*` 拥有「读写任意文件 + 执行命令」的全部能力。没有 build tag、没有 exe 名判断、没有开关。
- **证据**:
  ```go
  func selftestInject(ctx context.Context) {
      js := strings.TrimSpace(os.Getenv("FELIX_SELFTEST_JS"))
      if js == "" {
          return
      }
      go func() {
          time.Sleep(3 * time.Second)
          wailsruntime.WindowExecJS(ctx, js)
      }()
  }
  ```
- **为什么是问题**:能设置进程环境变量的人本来就能直接起别的进程,所以**不构成提权**;但它是发布二进制里的一条「任意代码执行通道」,杀软/EDR 的启发式、以及「把 felix.exe 交给用户前需要解释这段代码」的成本都是实实在在的。18 个 e2e 脚本全依赖它,所以不能简单删掉。
- **置信度**:高(事实清楚);风险评估偏「应记录」而非「紧急」
- **建议**:二选一:①`//go:build selftest` 双文件(默认空实现),e2e 用 `wails build -tags selftest -o felix-verify.exe`;②零构建成本的折中:只在 `filepath.Base(os.Args[0])` 等于 `felix-verify.exe`/`felix-verify` 时才注入,发布名是 `felix.exe` 天然不触发。同时在 AGENTS.md 里写明这条约束(现在只写在 `selftest.go` 的注释里)。

### [P3] golangci-lint 的 11 条命中逐条处置建议

- **位置**:见下表
- **分类**:死代码 / 可维护性
- **现象**:退出码 1,分四类。全部列在下面(数量不多,可以一次清完):
  ```
  compact/tools.go:505:4     ineffectual assignment to next            (ineffassign)  ← 真死赋值
  collab.go:972:25           func (*collabManager).liveAgentIds unused (unused)      ← 死代码
  compact/estimate.go:51:6   func hasToolCalls is unused                (unused)      ← 死代码
  acp_bridge_test.go:34:2    field mu is unused                         (unused)      ← 测试里的死字段
  acp/rpc.go:166:10          SA6001: m[string(key)] would be more efficient (staticcheck)
  skill_nested_test.go:94:28 SA1012: do not pass a nil Context          (staticcheck)
  compact_oneshot.go:24:5    ST1012: error var compactTooLarge should be errFoo
  compact_run.go:28:5        ST1012: error var compactNothingToDo should be errFoo
  acp/protocol_test.go:410:63 / :447:65 / acp_bridge_test.go:133:66  unnecessary conversion (unconvert)
  ```
  ```go
  // compact/tools.go:505-510 —— next 先赋 text,两个分支都立刻覆盖它
  next := text
  if p.ReplaceAll {
      next = strings.ReplaceAll(text, p.Old, p.New)
  } else {
      next = strings.Replace(text, p.Old, p.New, 1)
  }
  ```
- **为什么是问题**:`unused` 的三条是真实的死代码(其中 `liveAgentIds` 在协同模块里,注释与代码已经漂移);ST1012 的两条会让 `errors.Is` 的调用者以为这是需要导出的哨兵错误;SA1012 传 `nil` Context 在 `LoadSkill` 内部一旦加入 ctx 检查就会 panic。它们都是「改一行就好」的量级,挂着只会持续消耗读者注意力。
- **置信度**:高
- **建议**:死赋值改 `var next string` 后二选一赋值;`liveAgentIds`/`hasToolCalls` 删除或补调用点;ST1012 重命名为 `errCompactTooLarge`/`errCompactNothingToDo`;SA1012 换 `context.Background()`;unconvert 直接删 `json.RawMessage(...)` 转换。清完这些后把 `default: standard` 保持不动即可(不需要放宽配置)。

### [P3] errcheck 的排他范围偏宽(全局豁免 `Close`,测试文件整文件豁免)

- **位置**:`.golangci.yml:39-46`、`:60-65`
- **分类**:静态检查配置
- **现象**:`exclude-functions` 把 `(io.Closer).Close`、`(*os.File).Close`、`CloseHandle`、`LocalFree`、`LazyProc.Call` 全部豁免;`path: _test\.go` 又整类豁免了 `errcheck` + `misspell`。
- **证据**:
  ```yaml
  exclude-functions:
    - (io.Closer).Close
    - (*os.File).Close
    …
  rules:
    - path: _test\.go
      linters: [misspell, errcheck]
  ```
- **为什么是问题**:本项目恰好有「写文件必须检查 Close/Sync」的强需求(`file_write.go` 的原子写特意逐处检查了 `tmp.Sync()` 与 `tmp.Close()`),而 `(*os.File).Close` 的全局豁免意味着**未来**新增的写路径漏检 Close 不会被 lint 拦住。测试豁免 errcheck 相对可接受(清理失败不影响断言),misspell 豁免则会让测试里的英文拼写永久失守。
- **置信度**:高
- **建议**:把 `(*os.File).Close` 从 `exclude-functions` 移出(项目已经统一用 `_ = f.Close()` 的写法,只需在这类有意忽略处保持 `_ =`,errcheck 默认不报带 `_ =` 的调用),保留 `CloseHandle`/`LocalFree`/`LazyProc.Call`(Win32 无错误可救);测试里的 `misspell` 豁免建议只作用于 `testdata/`。

### [P3] `go mod tidy -diff` 永远报差异(纯 go.sum 行尾),无法进门禁

- **位置**:`go.sum`(178 行 CRLF / 179 行)、仓库根缺少 `.gitattributes`
- **分类**:可维护性
- **现象**:`go mod tidy -diff` 只对一个文件报差异 —— `go.sum`,且是整文件替换(行尾不同);`go.mod` 无差异,说明依赖本身是 tidied 的。
- **证据**:
  ```
  $ go mod tidy -diff | Select-String '^diff '
  diff current/go.sum tidy/go.sum          ← 只有 go.sum,没有 go.mod
  # go.sum 字节:… 3d 0d 0a 64 61 72 69 …   (178 处 0d 0a)
  # go.mod 字节:… 2e 30 0a 09 67 69 74 …    (LF)
  ```
- **为什么是问题**:`go mod tidy -diff` 是判断「依赖声明是否漂移」的唯一零成本手段,现在它的输出恒非空,等于不可用。同一根因还影响 gofmt(P2-5)。
- **置信度**:高
- **建议**:`.gitattributes` 里给 `go.sum`/`go.mod` 强制 `eol=lf`,然后 `git add --renormalize .` 一次;之后 `go mod tidy -diff` 为空即可作为门禁项。

### [P3] `testmain_test.go` 隔离失败时静默降级

- **位置**:`testmain_test.go:24-29`
- **分类**:测试缺口
- **现象**:`os.MkdirTemp` 失败时直接 `os.Exit(m.Run())` —— 整批用例在**没有隔离**的情况下去写真实 `%AppData%\Felix`,而这正是该文件注释里记录的那次事故(「跑完 go test 要重配密钥」)的形状。
- **证据**:
  ```go
  dir, err := os.MkdirTemp("", "felix-test-config-")
  if err != nil {
      os.Exit(m.Run())     // ← 静默继续,不做隔离
  }
  ```
- **为什么是问题**:概率低(临时目录建不出来说明系统已经不对劲),但后果是「静默改写用户真实配置」,与该文件存在的目的完全相反;且这类失败一旦发生完全无声。
- **置信度**:高
- **建议**:失败时打印到 stderr 并返回非零(或退化为 `t.Setenv` 之外的显式失败),宁可整批测试不跑,也不要在无隔离状态下跑写路径。

### [P3] 零覆盖与低覆盖的集中区(知情项,不是缺陷)

- **位置**:`window_state.go`(15.6%,128 语句)、`clipboard_windows.go`(2.5%,79)、`fonts_windows.go`(0%,23)、`selftest.go`(0%,6)、`cmd/ctxreport`(0.0%)、`openpath.go`(54.8%)、`openers.go`(61.6%)、`workspace.go`(66.2%)、`app.go`(62.4%)
- **分类**:测试缺口
- **现象**:零覆盖/低覆盖全部集中在 Win32 与 UI 装配层;核心业务逻辑文件的覆盖是健康的(见第 5 节)。函数级的 0% 里有两类需要区分:`main`、`GetConfig`、`CollabSendUser/CollabRetryAgent/CollabStopAgent` 这类**薄封装**;以及 `window_state.go` 的 `restoreWindowState`、`enumMonitorWorkAreas`、`getWindowRect`(窗口几何恢复)这种**逻辑不薄但完全没测**的部分。
- **证据**:
  ```
  total:                        (statements)   81.2%
  0.00  felix/window_state.go:244  restoreWindowState
  0.00  felix/window_state.go:196  enumMonitorWorkAreas
  0.00  felix/window_state.go:100  getWindowRect
  0.00  felix/settings.go:429      GetConfig
  0.00  felix/collab_run.go:313    Compact
  0.00  felix/workspace.go:576     SelectDirectory / :560 OpenDirInExplorer / :592 OpenWorkspaceFolder / :444 SaveBatchFolder
  0.00  felix/selftest.go / felix/main.go / felix/closeguard.go:64 ConfirmQuit
  ```
- **为什么是问题**:`window_state.go` 的「上次关闭时的窗口位置/尺寸恢复」是用户每天都会经过的路径,出错形态(记忆到已拔掉的显示器上导致窗口全在屏幕外)无法靠 e2e 快速发现——需要把「按显示器工作区钳制」的算式抽成纯函数才好测。
- **置信度**:高(数据来自本次 profile)
- **建议**:把 `window_state.go` 里与 Win32 无关的钳制/归一化算式抽成纯函数并补表驱动用例;其余接受现状,但在 AGENTS.md 里记一句「窗口几何恢复逻辑无自动化测试,改动需手工验」。

### [P3] 两个 e2e 脚本未进 AGENTS.md;`package.json` 版本与 `wails.json` 不同步

- **位置**:`scripts/e2e-compact-history.mjs`、`scripts/e2e-new-conv-workspace.mjs`、`frontend/package.json:3`
- **分类**:文档不符
- **现象**:`scripts/` 下 18 个 `e2e-*.mjs`,`AGENTS.md` 的 Commands 列了 15 个,`e2e-overlay-dismiss` 写在 Conventions 段,剩下 `e2e-compact-history.mjs` 与 `e2e-new-conv-workspace.mjs` **没有任何文档提及**;`frontend/package.json` 的 `version` 是 `0.1.0`,而 `wails.json` 的 `productVersion` 是 `26.12.12-Beta.04.29`。
- **证据**:
  ```
  $ Select-String -Path AGENTS.md -Pattern 'e2e-compact-history|e2e-new-conv-workspace'   → 0 命中
  18 个脚本:e2e-{collab-panel,collab-wait,compact-card,compact-history,compact-panel,compact-progress,
            context-tabs-head,new-conv-workspace,overlay-dismiss,picker-default,plan-panel,
            sidebar-elapsed,sidebar-group-sort-fold,sidebar-header-align,startmode-persist,
            statusbar-align,tool-file-preview,workspace-resync}.mjs
  ```
- **为什么是问题**:AGENTS.md 是每轮进 system prompt 的唯一索引,「有 18 个但只列 15 个」会让模型和人都以为那两个脚本不存在,进而重复写。版本号不同步目前无害(前端包不发布),但它是「版本号唯一来源是 wails.json」这条记忆的反例,容易在改版本时漏一处。
- **置信度**:高
- **建议**:把两个脚本补进 Commands(各一句说明);前端 `version` 改成占位(`0.0.0`)或与 wails.json 同步的说明。

### [P3] e2e 脚本的两处小瑕:失败现场无开关、`server.close()` 不在 finally

- **位置**:`scripts/e2e-picker-default.mjs:139-160`(其余脚本同构)
- **分类**:测试缺口(清理)
- **现象**:所有脚本在失败时都保留临时数据目录(设计如此,便于排查),但没有「强制清理」的环境变量开关,连续失败会持续堆积 `%TEMP%\felix-*`;`e2e-picker-default.mjs` 的 `server.close()` 写在 `try` 体内(不是 `finally`),注入脚本抛错时 HTTP 服务句柄不会被主动关闭。
- **证据**:
  ```js
  // e2e-picker-default.mjs
    server.close();                 // ← 在 try 里,抛错就跳过
  } finally {
    if (exe) { … spawn('taskkill', …) }
    if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
  }
  ```
- **为什么是问题**:均为「不致命但会累积」的整洁性问题;`taskkill` 与 `rm` 都在 `finally` 里且只作用于自己 spawn 的 pid / 自己的临时目录,这一点是对的(不碰用户数据,见第 3 节)。
- **置信度**:高
- **建议**:`server.close()` 移进 `finally`;加 `FELIX_E2E_KEEP=0` 之类的开关让 CI/批量重跑时强制清理。

### [P3] 包级可变状态:`collabOwners` 无 reset,靠用例各自命名隔离

- **位置**:`collab.go:218`、`collab_test.go:11`
- **分类**:测试缺口(全局状态)
- **现象**:`collabOwners` 是包级 `sync.Map`,只增不减;测试靠「每个用例用独立的临时主对话 id」互不干扰(测试文件头已注释说明),没有 teardown 清空。
- **证据**:
  ```go
  // collab_test.go:11
  * 每个用例用独立的临时主对话 id,互不干扰(collabOwners 是包级映射)。 */
  var collabOwners sync.Map
  ```
  其余可变的包级状态都做对了:`agentStreamIdleTime`(`stream_idle_test.go:16-18` save/defer restore)、`clipboardFilePathReader`/`clipboardImageReader`(`clipboard_test.go:16-22` 同样 save/restore)。
- **为什么是问题**:当前策略有效且成本最低,但一旦有测试需要断言「协同列表为空/总数」,就会读到前面用例留下的条目。属于「知道就好的隐性契约」。
- **置信度**:高
- **建议**:在 `collab_test.go` 加一个 `resetCollabOwners(t)` helper(`collabOwners.Range` + `Delete`)给未来用例选用;或在 AGENTS.md 记一句该契约。

## 3. 值得肯定的设计

1. **`testmain_test.go` 的进程级隔离**:把 `APPDATA`/`XDG_CONFIG_HOME` 指向一个临时目录,把「新增用例忘记 `isolateAppData` 就改写用户真实配置」这类漏网之鱼兜在进程级;注释里完整记录了历史事故(整份 `settings.json` 被写成空壳 → 「每次跑完 go test 都要重配密钥」)。这是本次审查里最有价值的一处基建,不要拆。
2. **e2e 脚本的统一手法很扎实**:`mkdtemp` + `APPDATA` 重定向 + 假 OpenAI 服务(`http://127.0.0.1:1/v1`)+ `listen(0)` 取临时端口 + deadline 轮询而不是死等 + `taskkill /T /F` 只打自己 spawn 的 pid + 失败保留现场。18 个脚本全部符合(唯一的例外是 `e2e-statusbar-align`,见 P2-8),而且断言不是摆设:`e2e-collab-panel` 有 28 条 `failures.push`、`e2e-compact-progress` 27 条、`e2e-context-tabs-head` 21 条,并且每个脚本开头都用注释写清「为什么需要它(历史 bug)」和「判定口径」。
3. **断言密度与诚实度**:757 个顶层用例、3298 处 `t.Fatal*`/`t.Error*`(4.4 处/用例),抽样的低密度文件(`agent/overflow_test.go`、`image_magic_test.go`、`mcp_backoff_test.go`)实际都是「表驱动 + `t.Run` 子用例」,真实断言数远高于统计。未发现空断言、被注释掉的断言或「只断言 no error」的伪测试;17 处 `t.Skip` 全部带原因(Win32-only、无浏览器、无法建 symlink 等)。
4. **核心路径的覆盖率不虚**:根包聚合 81.2%,压缩子系统 73~95%(`compact_run.go` 89.0、`compact_oneshot.go` 94.9、`compact_chapter.go` 92.6、`compaction_merge.go` 95.0)、协同 78~91.6%、命令权限策略 93.5%、git 82.8/83.9/93.9、`settings.go` 88.8、`proc_windows.go` 87.8。零覆盖集中在 Win32/UI 装配层,分布合理(见 P3-9)。
5. **测试里也守住了产品约束**:`active_model_switch_test.go` 用 `httptest` 逐轮重读请求体验证「循环中途切模型」、`ext` 面用假 SSE 传工具调用;`agent/overflow_test.go` 专门区分「超窗」与「超时/取消/鉴权」的措辞;`file_write.go` 的原子写逐处检查 `Sync`/`Close` 并有对应测试方向。这些用例是「改坏了会真的响」的那一类。

## 4. 复核请求(给二次校验者)

1. **P1-1 是产品缺陷还是用例问题**——结论最需要独立判断。最快路径:在 `proc_windows.go:392` 的 `Residue` 里临时打印 `len(t.seen)`、`job`、`acc.ActiveProcesses`、存活复核命中数,跑 `go test . -run TestRunCommandReportsResidueProcesses -v`。若 `seen` 为空 → watch 采样问题;若 `seen` 非空但 `alive` 为空 → `liveProcessCreation`/创建时间比对问题。另可用我的手工复现脚本(`node probe.mjs` 起 Edge,node 退出瞬间 `Get-CimInstance` 数带 marker 的 msedge)确认残留客观存在(本机 16 个)。
2. **P2-4 是否 Go 版本行为变化**——请用一个较旧的工具链(或另一台机器)跑 `go test ./ctxlog ./perfmon -coverpkg=./... -coverprofile=/tmp/x.out; ls /tmp/x.out`。若旧版能落盘,则结论应降级为「AGENTS.md 需要标注 Go 版本」而不是「文档命令失效」。
3. **P2-5 的 42 个文件**——我的判读方法是「把全量 `.go` 复制到临时目录、CRLF 归一化成 LF 后跑 `gofmt -l`」。请独立复核其中 3 个(`settings.go` 字段对齐、`agent/host.go` 末尾空行、`plan.go:61` 注释缩进):直接看 `gofmt -d <该文件>` 的 diff 是否只有行尾差异(不是)即可。
4. **P1-2 的「门禁不存在」**——请确认仓库确实没有任何 CI/钩子(`.github`、`.git/hooks` 是否有自定义脚本、`core.hooksPath`)。若作者本机有 pre-commit,结论需要调整为「门禁只在单机存在」。
5. **覆盖率数字的口径**——我的 81.2% 是在 `-skip ResidueProcesses`(跳过 P1-1 的两条红用例)下、用编译好的测试二进制拿到的。请判断这与 AGENTS.md 记录的「约 79%」差异是否只来自用例增补,而不是我的跳过。
6. **e2e-statusbar-align 的可移植性**(P2-8)——若该项目只在作者本机跑 e2e,本条可降为 P3;请确认 e2e 脚本是否有「交付给他人运行」的预期。

## 5. 统计

| 严重度 | 条数 |
| --- | --- |
| P0 | 0 |
| P1 | 2 |
| P2 | 7 |
| P3 | 10 |

附录 A:42 个不符 gofmt 的文件(LF 归一化后)
```
acp_mcp_test.go, agent/context_estimate_test.go, agent/host.go, agent/overflow.go, agent/stream.go,
agent/thinking_caps_test.go, agent/types.go, body_valid_test.go, builtinmcp/deepseek_test.go,
clipboard_bitmap.go, clipboard_windows.go, collab.go, collab_wait.go, command_policy.go,
command_policy_test.go, compact/agent_test.go, compact_oneshot_test.go, compact_segments_test.go,
ctxlog/ctxlog.go, ctxlog_context.go, dpapi_test.go, file_write_test.go, formanswers.go,
git_candidates.go, host_adapter.go, htmlpreview_perf_test.go, htmlpreview_test.go, mcp_builtin_test.go,
mcp_name_test.go, plan.go, promptlab_metrics_test.go, promptlab_test.go, promptstore_test.go,
settings.go, skill_builtin_legacy.go, skill_priority_test.go, tools_eol_test.go, tools_extra_test.go,
uistate_test.go, webdoc/html.go, window_state.go, workspace_verify_test.go
```

附录 B:本次取得的覆盖率数据(根包聚合,skip 两条红用例)
```
total:                                  81.2%
felix/acp 81.6%  felix/agent 44.4%*  felix/builtinmcp 87.9%  felix/compact 80.7%
felix/ctxlog 85.1%  felix/perfmon 86.2%  felix/webdoc 83.7%  felix/cmd/ctxreport 0.0%
* agent 包的 44.4% 是它自己测试的口径;引擎大部分路径由根包 app 级用例驱动(与 AGENTS.md 说明一致)。
核心文件:collab.go 91.6 / collab_tools.go 78.0 / collab_run.go 80.9 / collab_wait.go 89.4 /
command_policy.go 93.5 / command.go 81.0 / git.go 82.8 / settings.go 88.8 / stream.go 83.1 /
compact_run.go 89.0 / compact_segments.go 80.5 / compact_digest.go 73.2 / proc_windows.go 87.8 /
tools.go 85.4 / tools_extra.go 91.9 / background.go 80.5 / window_state.go 15.6 / selftest.go 0.0
```
