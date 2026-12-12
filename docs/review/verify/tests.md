# 复核报告 —〈测试健康度 / 静态检查 / 构建配置〉(二次校验)

> 被复核报告:`docs/review/raw/tests.md`
> 复核者:独立复核员(协同 agent)
> 复核时间:2026-12-12(机器时间 06:00–06:35)
> 复核口径:先用 AGENTS.md 的 Commands 段对齐「门禁应该是什么」,再自己重跑报告引用的每条命令;P1 全部查到底,P2 抽 6 条;另做一轮反向检查。
> 硬约束遵守情况:除本文件外**未修改任何源码或他人报告**。P1-1 的插桩在 `%TEMP%` 下的仓库副本里做(仓库本身只读),临时产物已全部删除(见附录 D)。

## 0. 先对齐:AGENTS.md 说的「门禁」到底是什么

`AGENTS.md` 的 Commands 段列了 5 条可当门禁的命令:`wails build`、`go vet ./...`、`golangci-lint run ./...`、`go test ./...`(及带覆盖率的变体)、`cd frontend; npm run build`。**gofmt 不在其中**(我按报告的说法查了:`Select-String AGENTS.md -Pattern gofmt` → 0 命中,报告这点是对的)。

这一点决定了「三道命令全红」这个总判断能不能成立 —— 见第 4 节。

## 1. 复核结论表

| 原文编号 | 标题 | 判定 | 我的证据(命令输出 / 行号) | 严重度建议 |
| --- | --- | --- | --- | --- |
| P1-1 | 两条残留进程用例确定性失败,疑产品缺陷 | **成立**(定性正确,根因比原文更确定) | 复现 2/2 失败(空载、带负载、`-race` 下均失败);插桩证实 `seen` 只记到 node+conhost、`job≠0` 但 `active=0`;手工探针证实 Edge launcher 存活 <600ms、真浏览器永久孤儿化且残留 15~16 个进程存活 | **保持 P1** |
| P1-2 | 三道门禁全红 + 无任何自动化关卡 | **部分成立:夸大(「三道全红」不成立)** | `go vet ./...` → 退出码 0、无输出(**绿**);lint 红(11 条,复现);`go test ./...` 红(恰好 2 条,复现);gofmt 不在三道命令里。无执行点部分完全成立:无 CI 文件、`.git/hooks` 只有 `*.sample`、`core.hooksPath` 未设 | 拆成 **P2(无执行点)+ P3(清 lint/gofmt 存量)**,去掉「三道全红」 |
| P2-1 | `TestRunCommandTimeout` 8s 墙钟阈值「机器有负载时必 flaky」 | **部分成立(设计脆弱成立,「必」夸大,未复现)** | 6 次运行(含与 `golangci-lint run ./...` 并发)全部 1.34~1.35s,余量 6 倍;没能复现报告记录的 8.365s | **降 P3** |
| P2-2 | 文档里的覆盖率命令在 Go 1.27 上静默不产出 profile | **现象成立,归因错误(误判)** | 真实原因不是 Go 版本、也不是「多包」:是 **PowerShell 把 `-coverpkg=./...` 拆成 `-coverpkg=` 与 `./...` 两个 argv**(实测 argv 打印);cmd.exe 下同一条命令正常落盘;加引号即正常。详见 2.2 | **P2,但结论与修法都要改写** |
| P2-3 | CRLF 掩盖下 42 个 `.go` 真不符 gofmt,且无执行点、配置引用了不存在的命令 | **完全成立** | `gofmt -l .` → 332;LF 归一化副本 → 42/336,名单与附录 A 逐条一致;`gofmt -d` 三例均为真实格式差(结构体对齐/末尾空行/注释缩进),非行尾;`.gitattributes` 不存在、`core.autocrlf=true`、AGENTS.md 无 gofmt | **P2 保持** |
| P2-4 | 若干测试依赖本机第三方程序与硬编码绝对路径,缺失时 fail 而非 skip | **主体成立,一处位置引用错误** | `command_pipe_windows_test.go:118` 写死 Edge 路径、`:147/:165` 跑 `node probe.mjs`、`:115` profile 落 `os.TempDir()`;但「`agent/parallel_test.go` 等 node 依赖」不成立(`agent/*_test.go` 里 grep `node` → 0 命中) | P2(可降 P3) |
| P2-5 | 前端 23.5k 行、零单测、无 test 脚本 | **成立**(并比原文更严重:连 lint 也没有) | `frontend/src` 下 `*.test.ts/*.spec.ts` = 0;`node_modules/vitest` 不存在;`package.json` scripts 只有 dev/build/preview,devDependencies 无 vitest/eslint/jest(prettier 也没有) | **P2 保持** |
| P2-6 | `e2e-statusbar-align.mjs` 依赖真实用户目录里的技能包 + 写死 playwright build/端口 | **成立** | 脚本 30-35 行从 `%APPDATA%\Felix\skills\motion-showreel\scripts\package.json` 取 playwright,36-39 行写死 `chromium_headless_shell-1228`,28/47 行写死 5199 + `--strictPort` | P3(单人项目;可移植性是真的) |
| P2-7 | `selftest.go` 的 JS 注入无条件编进发布 exe | **成立** | `selftest.go:26` 无 build tag;`app.go:132 selftestInject(a.ctx)` 在 startup 无条件调用 | P3(不构成提权,应记录) |
| P3-1 | lint 11 条逐条处置 | **成立**(11 条逐条复现,分类建议合理) | 见**附录 C** 的 triage 表:真死代码/无用赋值 4 条、潜在隐患 1 条、噪音 6 条 | P3 |
| P3-2 | errcheck 排他范围偏宽 | 成立 | `.golangci.yml:39-46` 豁免 `(io.Closer).Close`/`(*os.File).Close` 等;`:60-65` 对 `_test.go` 豁免 errcheck+misspell | P3 |
| P3-3 | `go mod tidy -diff` 恒报差异(纯 go.sum 行尾) | 成立 | `go.mod` crlf=0、`go.sum` crlf=178;`-diff` 只有 `go.sum`。**与 P2-3 同根因,建议合并成一条** | P3 |
| P3-4 | `testmain_test.go` 隔离失败时静默降级 | 成立 | `testmain_test.go:24-29`:`MkdirTemp` 失败直接 `os.Exit(m.Run())` | P3 |
| P3-5 | 零覆盖/低覆盖集中区 | **无法完全复核(总数对不上)**,方向成立 | `window_state.go 15.6 / selftest.go 0.0 / clipboard_windows.go 2.5 / fonts_windows.go 0.0 / app.go 62.4` 与我的 profile 逐项一致;但**总覆盖率我测到 75.5%,不是 81.2%**(见 2.7) | P3 |
| P3-6 | 两个 e2e 脚本未进 AGENTS.md;版本不同步 | 成立 | 18 个 `e2e-*.mjs`,AGENTS.md 只提及 16 个(缺 `e2e-compact-history`/`e2e-new-conv-workspace`);`wails.json` = `26.12.12-Beta.04.29`,`package.json` = `0.1.0` | P3 |
| P3-7 | e2e 小瑕:`server.close()` 不在 finally、无强制清理开关 | 成立 | `e2e-picker-default.mjs:150` 在 `try` 内,`finally` 从 151 行开始 | P3 |
| P3-8 | 包级可变状态 `collabOwners` 无 reset | 成立(但风险比原文估计更低) | `collab.go:218`;全套 758 个用例里 **`t.Parallel()` 出现 0 次**,不存在并行读写该 map 的用例 | P3 |

**统计对照**:报告第 5 节写「P0 0 / P1 2 / P2 7 / P3 10」,实际小节是 **P1×2 + P2×7 + P3×8 = 17 条**(`### [P` 计数为 17,P3 只有 8 个)。另外报告正文里的交叉引用编号(`P2-4`/`P2-5`/`P2-8`)与章节顺序**错位 2 位**(它把「覆盖率」叫 P2-4、把「gofmt」叫 P2-5、把「statusbar-align」叫 P2-8),复核请求因此很难对上号 —— 见 3.6。

## 2. 逐条详情(只展开「夸大 / 误判 / 无法验证」的)

### 2.1 P1-1:定性正确,但根因不是原文猜的那两种之一(查到底)

**结论:(a) 产品缺陷为主,用例只有次要瑕疵;定级 P1 成立。**

复现(仓库本体,未插桩):

```
$ go test . -run 'TestRunCommandReportsResidueProcesses|TestBackgroundTaskReportsResidueProcesses' -v
--- FAIL: TestRunCommandReportsResidueProcesses (6.03s)
    command_pipe_windows_test.go:153: 期望结果里列出仍在运行的子进程,实际 "(无输出)"
--- FAIL: TestBackgroundTaskReportsResidueProcesses (11.18s)
    command_pipe_windows_test.go:182: 任务输出里应列出残留进程,实际 "任务 bg-… 状态: 已退出(退出码 0)…(暂无新输出)"
FAIL	felix	17.324s
```

三次不同条件下都是 2/2 失败:空载、与 `golangci-lint` 并发、以及 `-race` 下。所以**不是负载相关 flake**,是确定性失败。

我把仓库副本拷到 `%TEMP%` 加插桩(仅副本),在 `proc_windows.go` 的 `recordDescendants`(207)与 `Residue`(392)打印候选集:

```
[REC] root=10040 desc=0 early-return
[REC] root=10040 desc=2 found=map[23772:134415001610377872 23948:134415001615197554]
[REC] root=10040 desc=2 found=map[…]            ← 7 次采样,始终只有 2 个后代
[RES] root=10040 job=724 seen=map[23772:… 23948:…]
[RES] active=0 alive=[]
```

再打名字,真相就出来了:

```
[REC] root=21184 desc=2 … 8876(node.exe,ppid=21184) 11636(conhost.exe,ppid=21184)
      [edge 22852 ppid=18384][edge 11184 ppid=18016][edge 2040 ppid=11184] …   ← 21~23 个 msedge 全都不是我的后代
```

**根因链(逐步实测)**:

1. 命令工具的 shell 是 `pwsh -File <临时.ps1>`,后代采样 `watch()` 每 **600ms**(`processTreeScanInterval`)做一次 toolhelp 全表遍历,靠 `ppid` 链求后代。
2. `node` 是 shell 的直接子进程(采到了)。`node` spawn 的 `msedge.exe` 是一个**毫秒级存活的 launcher**:我用 600ms 外部采样看到 `node(8724) → launcher(12756) → 真浏览器(23788<-12756)`,**下一次 600ms 采样时 12756 已经不在进程表里**,而 23788 的 ppid 永远指向那个死 pid。
3. 于是任何「从 shell 顺着 ppid 往下走」的方法都**永久走不到真浏览器**:`seen` 里只有 node+conhost,`Residue()` 自然返回空串。
4. `active=0` 说明第二条判据(Job 的 `ActiveProcesses`)也失效 —— 与 `proc_windows.go:187-191` 注释自述一致,但注释把它归因为「Store 版 pwsh 拉起的 native 子进程不落在 Job 里」;**我的推测是 `AssignProcessToJobObject` 打在了 app-execution-alias 上,真正的 pwsh 在 assignment 之前就已创建**(依据:`createJobFor` 函数级覆盖率只有 58.8%,说明它的失败/后续分支有相当部分没被走过,与「job 句柄非 0 但成员恒 0」同时成立)。这一点我没有进一步验证,但它不影响 P1-1 的定性 —— 无论 job 为何空,`seen` 里没有浏览器就已经注定 `Residue()` 报不出来。
5. 残留是**客观存在**的:同一探针手工跑,node 退出后带 marker 的 msedge 稳定 15~16 个、2 秒后仍有 15 个。

**所以不是 (b)**:用例的假设「命令跑完后有残留、且应当被报出来」完全成立,产品也确实没报出来。用例的瑕疵是次要的(细节见结论表 P2-4 行):Edge 绝对路径写死、依赖 PATH 里的 node、profile 用 `os.TempDir()` 而非 `t.TempDir()`、没有前置探测 —— 这些在本机都不成立(node 与 Edge 都在),所以不是本次失败的原因。

**如果要继续确认,下一步插桩的确切位置与打印内容**(我已经跑过一遍,结论是「不需要再猜」):

- `proc_windows.go:207 recordDescendants()`:打印 `t.pid`、`len(desc)`、每个后代的 `pid(名,ppid)`、`len(found)`。判据:**desc 里有没有 msedge** —— 有 → 存活复核/超时问题;没有 → 链断裂(本次就是这种)。
- `proc_windows.go:392 Residue()`:打印 `t.pid`、`job`、`len(t.seen)`、`active`、`alive`。判据:`seen` 非空但 `alive` 空 → 创建时间比对;`seen` 里根本没有目标 → 采样窗口问题(本次)。
- 建议顺手打印 `processParents()` 里目标进程的 `ppid`,并核对「ppid 指向的 pid 是否还在表里」——**一眼就能看出孤儿化**。

**修法建议(比原文更进一步)**:

1. **根子上的修**:用 `CREATE_SUSPENDED` 起 shell → `AssignProcessToJobObject` → `ResumeThread`,保证整棵树从一开始就在 Job 里(顺带让 `active` 不再恒 0,`Kill` 也不再依赖 `seen` 的运气)。
2. **兜底**:`Residue()` 增加「创建时间窗口」判据 —— 枚举全部进程,把 `创建时间 ≥ 根进程创建时间` 的进程也纳入候选(父链无关,天然能抓到被孤儿化的浏览器),再按创建时间复核存活;为避免把用户新开的程序误报,只在「同名映像在命令期间出现过」或「命令期间新建且无存活父进程」时计入。
3. **采样不是主要矛盾**:把 600ms 调到 100ms 仍然会漏 launcher(它是毫秒级),而且每 100ms 一次全表遍历代价明显。不要把它当主修法。
4. 用例侧:保留红色断言(它是唯一的护栏),**不要照原文建议改成 `t.Skipf`** —— 那会把「能力失效」变成「静默跳过」,而这次失败正是需要被看见的。可以把 Edge 换成自带的探针(`Start-Process pwsh -ArgumentList '-NoProfile','-Command','Start-Sleep 60'`,再按 marker 清),去掉对第三方浏览器的依赖。

### 2.2 P2-2:现象真、归因错 —— 是 PowerShell 传参,不是 Go 1.27 也不是「多包」

这是本次复核里最需要纠正的一条:报告花了四条对照实验得出「`-coverpkg` + 多包 + 单 profile 不兼容」,并据此建议改 AGENTS.md 的命令或改用 `go test -c`。**归因不成立。**

最小复现矩阵(同一台机器、同一份 Go 1.27.0):

| 写法 | 结果 |
| --- | --- |
| `go test ./ctxlog -coverpkg=./... -coverprofile=<abs>` | 退出 0,**文件不存在**,输出里没有 `in ./...` 后缀 |
| `go test ./ctxlog "-coverpkg=./..." "-coverprofile=<abs>"` | 退出 0,**文件存在**,输出为 `coverage: 85.1% of statements in ./...` |
| `cmd /c "go test ./ctxlog ./perfmon -coverpkg=./... -coverprofile=<abs>"` | 退出 0,**文件存在**(`in ./...`) |
| `go test <单包> -coverpkg=felix/ctxlog -coverprofile=…` | 文件存在 |

直接看 pwsh 交给子进程的 argv(用 4 行 Go 探针打印 `os.Args`):

```
$ go run args-probe.go -x=ab -y=a.b -z=./a -coverpkg=./...
argv[1]="-x=ab"
argv[2]="-y=a"        argv[3]=".b"
argv[4]="-z="         argv[5]="./a"
argv[6]="-coverpkg="  argv[7]="./..."
```

**结论**:PowerShell(pwsh 7.7.1 与 Windows PowerShell 5.1 都一样)会把不带引号的 `-flag=值` 在「`=` 之后那个 `.` 处」拆成两个 argv。于是 Go 收到的是 `-coverpkg=`(空 pattern)→ 没有 coverpkg → 自然没有 profile,退出码却是 0。**只要加引号就正常,与 Go 版本、包数量都无关。**

顺带两点(都可作为独立结论):

- **同一个坑也吃 `-coverprofile`**:`-coverprofile=cover.out` 会被拆成 `-coverprofile=cover` + `.out`。也就是说 AGENTS.md 现在那条命令**两个 flag 都是坏的**,照抄进 PowerShell 一定拿不到 `cover.out`。修法不是改 Go 命令,而是文档里写成 `go test ./... "-coverpkg=./..." "-coverprofile=cover.out"`,或注明「这条命令请在 cmd 里跑 / 在 PowerShell 里给 flag 加引号」。
- **`-coverprofile` 在用例失败时照样落盘**(实测:`go test . -run TestRunCommandReportsResidueProcesses -coverprofile=…` → `FAIL` + `file=True`,输出 `coverage: 3.9% of statements`)。报告「另外确认了 `-coverprofile` 只在全部用例通过时落盘(官方语义)」这句**不成立**;项目记忆里也有同一条错误结论(我已在记忆里订正)。这直接影响判断:根包现在虽然是红的,**照样能拿到覆盖率**,不需要报告那套 `go test -c` 的绕行方案(绕行方案本身没错,只是不必要)。

### 2.3 P2-1:「必 flaky」是夸大

我没能复现。6 次运行(3 次与 `golangci-lint run ./...` 并发、3 次空载):

```
run1: exit=0 pass=[--- PASS: TestRunCommandTimeout (1.35s)]
run2: exit=0 pass=[--- PASS: TestRunCommandTimeout (1.34s)]
run3: exit=0 pass=[--- PASS: TestRunCommandTimeout (1.34s)]
```

1.34s vs 8s 阈值 = 6 倍余量。所以「机器有负载时必 flaky」这个措辞不成立(它暗示「几乎必然」)。但**断言方式确实脆弱**这一点我同意:墙钟上界 + 嵌套两层 shell 冷启动(pwsh 起 powershell 5.1 起 Start-Sleep),在真正饥饿的机器上确实可能破 8s。建议按原文的「因果断言」改,但降级为 P3,理由:它现在绿,而且破了也只是慢,不是错。

### 2.4 P1-2:为什么「三道命令全红」不成立

我自己跑的三条:

```
$ go vet ./...            → 无输出,VET_EXIT=0          (绿)
$ golangci-lint run ./... → 11 issues, EXIT=1           (红)
$ go test ./...           → FAIL felix 89.635s, EXIT=1  (红;子包除 cmd/ctxreport 无测试文件外全 ok)
      --- FAIL: TestRunCommandReportsResidueProcesses (5.98s)
      --- FAIL: TestRunCommandBackground…(TestBackgroundTaskReportsResidueProcesses) (10.96s)
```

即 **2/3 红,不是 3/3**。而且 gofmt(那 42 个文件)压根不在 AGENTS.md 的命令清单里 —— 把它算进「三道命令」是口径混用。报告自己在第 0 节的表格里写得很清楚(`go vet` 全绿),但摘要与 P1-2 标题写成「没有一条是绿的」,属于**自相矛盾式夸大**。

「没有任何自动化关卡」这部分**完全成立**,我独立确认:无 `.github/`、无 `.gitlab-ci.yml`/`azure-pipelines.yml`/`Jenkinsfile`、`.git/hooks` 里没有任何非 `*.sample` 文件、`git config core.hooksPath` 为空。所以准确表述应是:**门禁清单存在、执行点不存在,lint 与测试当前是红的,vet 是绿的。**

### 2.5 P2-5(前端零单测):成立,而且比原文严重一点

- `frontend/src` 下 `*.test.ts`/`*.spec.ts` = **0**;
- `frontend/node_modules/vitest` 不存在;`package.json` 的 `devDependencies` 里没有 vitest/jest/**也没有 eslint/prettier**;
- scripts 只有 `dev`/`build`/`preview`。

补充原文没说的一条:**前端连 lint 都没有**,`npm run build` 里的 `vue-tsc -b` 只做类型检查(不做规则、不看未使用变量/any 滥用)。所以前端实际是「零单测 + 零 lint + 高成本 e2e」三重缺口,建议在 P2-5 的建议里并列补上 `eslint`(哪怕只开 `@typescript-eslint/recommended`)。

### 2.6 P2-7(selftest.go):成立,建议降 P3

`selftest.go:26` 没有 build tag,`app.go:132` 无条件调用 —— 事实完全成立。风险面也如原文所说「不构成提权」。我建议降 P3 的理由:①能设进程环境变量的人已经能在同一账户下起任意进程;②这条通道只在本进程自己的 WebView 里执行,没有监听端口;③它是 18 个 e2e 脚本的唯一生命线。降级后仍建议采用原文的第二个方案(`filepath.Base(os.Args[0])` 等于 `felix-verify.exe` 才注入)—— 零构建成本,且发布名 `felix.exe` 天然不触发。

### 2.7 P3-5(覆盖率):数字对不上(无法验证的一部分)

我按同口径实测(`go test . "-coverpkg=./..." "-coverprofile=…"`,根包 = 全项目口径):

| 口径 | 我的结果 | 报告 |
| --- | --- | --- |
| 含 2 条失败用例 | **75.6%**(13550 语句 / 120 文件) | — |
| `-skip ResidueProcesses` | **75.5%** | 81.2% |
| `window_state.go` / `selftest.go` / `clipboard_windows.go` / `fonts_windows.go` / `app.go` / `collab.go` / `compact_run.go` / `settings.go` | 15.6 / 0.0 / 2.5 / 0.0 / 62.4 / 91.6 / 89.0 / 88.8 | 逐项一致 |
| `felix/proc_windows.go`(报告 87.8) | 我按基名聚合时被 `perfmon/`、`webdoc/` 同名文件污染,函数级看 `proc_windows.go` 各函数 80~100%,与 87.8 相容 | 87.8 |

也就是说:**逐文件大体能对上(说明报告那份 profile 是真的),但总数 81.2% 我复现不出来**;而且「跳掉 2 条失败用例」只会让覆盖率微降,不可能把 75.5 抬到 81.2 —— 所以报告 2.4 节「81.2% 是 skip 之后拿到的」这个因果不成立,差值是别的来源(不同时间点的用例集/未记录的口径差异)。**建议:不要把 81.2% 或 AGENTS.md 的「约 79%」当基线写进文档/记忆,只保留命令与「趋势」;要引用数字就当场重测。**

### 2.8 关于 P2-6(e2e-statusbar-align)与 P3-8(collabOwners)的降级理由

两条事实都成立(行号我逐一核过)。降 P3 的理由是「当前使用场景」而非「事实错误」:项目是单人自用,而且该脚本只守视觉对齐;`collabOwners` 那条更明显 —— 全仓库 `t.Parallel()` 出现 **0 次**,不存在并行用例读写同一 map 的情形。两条都值得留档,不值得排在门禁问题之前。

## 3. 复核新增问题

### [P2] PowerShell 会把不带引号的 `-flag=值` 拆成两个参数,AGENTS.md 里所有带点号取值的命令照抄即静默失效

- **位置**:`AGENTS.md:20`(覆盖率命令)、`:15`(`go test ./...` 系列);被坑的 flag:`-coverpkg=./...`、`-coverprofile=cover.out`
- **分类**:文档不符 / 测试缺口
- **现象**:pwsh 7.7.1 与 Windows PowerShell 5.1 都会把 `-coverpkg=./...` 拆成 `-coverpkg=` 与 `./...`(`-coverprofile=cover.out` 同理拆成 `-coverprofile=cover` + `.out`)。Go 收到空 pattern 后不报错,退出码 0,不写 profile。
- **证据**:
  ```
  $ go run args-probe.go -x=ab -y=a.b -z=./a -coverpkg=./...
  argv[1]="-x=ab"
  argv[2]="-y=a"   argv[3]=".b"        ← 在 "=" 后那个点处被切开
  argv[4]="-z="    argv[5]="./a"
  argv[6]="-coverpkg="  argv[7]="./..."

  $ go test ./ctxlog "-coverpkg=./..." "-coverprofile=$o\ok.out"   → file=True
  $ go test ./ctxlog -coverpkg=./... -coverprofile="$o\bad.out"     → file=False(退出码 0)
  $ cmd /c "go test ./ctxlog ./perfmon -coverpkg=./... -coverprofile=$o\c.out" → file=True
  ```
- **为什么是问题**:命令看起来跑成功了(`ok … coverage: 85.1%`),但**产物不存在**,甚至没有警告。任何人在 PowerShell 里照抄 AGENTS.md 都会得到「覆盖率没变化」的错觉;这也是被复核报告 P2-2 误解成「Go 1.27 不兼容」的直接原因。凡是 `-flag=<带点号的值>` 的命令都有同样风险(`-test.run`、`-o out.exe` 之类)。
- **置信度**:高(矩阵 + argv 直接证据 + cmd.exe 对照)
- **建议**:AGENTS.md 里给这类 flag 一律加引号:`go test ./... "-coverpkg=./..." "-coverprofile=cover.out"`;或干脆写成 `cmd /c` 形式并注明「PowerShell 下请加引号」。同时在 MEMORY 里订正那条「Go 1.27 `-coverpkg` 不落盘」的错误结论(我已改)。

### [P3] `-coverprofile` 在用例失败时照样落盘 —— 「跑红了就没覆盖率」是错的

- **位置**:AGENTS.md 覆盖率段落;被复核报告 2.4 节
- **分类**:文档不符
- **现象**:`go test . "-run=TestRunCommandReportsResidueProcesses" "-coverprofile=<abs>"` 用例 FAIL,profile **仍然写出来了**(`coverage: 3.9% of statements`)。
- **证据**:
  ```
  coverage: 3.9% of statements
  FAIL	felix	7.321s
  exitAfterFail=1 file=True
  ```
- **为什么是问题**:这条误解会让人在「根包红着」时放弃采覆盖率(报告就是这样绕去 `go test -c`),也会让人以为「profile 存在 ⇒ 用例全绿」。反过来更危险:**不能拿 profile 的存在当门禁信号**。
- **置信度**:高
- **建议**:在 AGENTS.md/MEMORY 里把口径改成「profile 与用例成败无关,失败也会写(内容是已执行部分)」。

### [P3] 门禁完全没有 `-race`,而实测 `-race` 是现成绿的

- **位置**:`AGENTS.md:15-21`(Commands 段无任何 `-race`);并发重的模块:`proc_windows.go`(processTree)、`agent/engine.go`、`collab*.go`、`background.go`
- **分类**:测试缺口
- **现象**:文档里 5 条门禁命令没有一条带 `-race`;`.golangci.yml` 也不做竞态检查(它不是竞态检测器)。
- **证据**:
  ```
  $ go test -race ./agent ./compact ./acp ./builtinmcp ./perfmon ./ctxlog   → 全部 ok,EXIT=0
  $ go test -race . -run 'TestRunCommand|TestProcessTree|TestSafeGo|TestBackgroundTask'
        → 只有已知的 2 条残留用例失败(与 -race 无关),未报任何 DATA RACE
  $ go test -race . -run 'Bridge|Skill' / '-run TestACP|TestAcp'            → ok
  ```
- **为什么是问题**:这是个「加了马上有用、现在还不红」的检查项 —— 恰恰是最该加的。processTree 用 `mu` 保护 `job`/`seen` 且与 watch goroutine 并发;协同 agent 与引擎共享 `agent.Engine`;这些路径没有竞态检测就是盲区。(顺带:`acp_bridge_test.go:34` 那个 unused 的 `mu` 字段说明作者本来想加锁,现在它是个死字段 —— 好在 `-race` 没报,说明当前用例没并发调 `readFrame`。)
- **置信度**:高(实跑绿)
- **建议**:在 Commands 里补一条 `go test -race ./...`(或 `-race -short`),并在 P1-2 提到的 `check.ps1` 里作为 pre-push 项。成本我已经量化:子包合计约 42s。

### [P3] `App.LoadSkill(ctx, …)` 的 ctx 参数是死的 —— SA1012 的正确修法是删参数,不是改测试

- **位置**:`host_adapter.go:285`、`skill_nested_test.go:94`
- **分类**:死代码 / 接口设计
- **现象**:`LoadSkill(ctx context.Context, name, ws string)` 的实现体(286-301 行)从头到尾没用 `ctx`;唯一调用方 `skill.go:450` 传的是真 ctx。测试因此可以传 `nil` 而不炸,staticcheck 报 SA1012。
- **证据**:
  ```go
  // host_adapter.go:285-301 —— 全程没有使用 ctx
  func (a *App) LoadSkill(ctx context.Context, name, ws string) (string, error) {
      cfg := a.loadSettings()
      …
      for _, s := range scanSkills(cfg, ws) { … }
  ```
- **为什么是问题**:一个「接受 ctx 却不遵守」的公开方法会让调用方误以为可取消/有超时;测试传 `nil` 能过,是因为内部恰好没用 —— 一旦有人给 `LoadSkill` 加上 `ctxWorkspace(ctx)` 这类用法(很可能,因为它需要 ws),`ctx.Value` 会立即在 nil interface 上 panic,而**现在的测试正好会以「nil ctx」的姿势撞上去**。
- **置信度**:高
- **建议**:删掉未使用的 `ctx` 参数(调用点两处),或让实现真的用上 ctx 并在测试里传 `context.Background()`。前者更诚实。

### [P3] 有「保证类」用例会被 `t.Skip` 静默关掉,门禁绿 ≠ 保证在

- **位置**:`command_pipe_windows_test.go:96`、`webdoc/browser_test.go:40,64`、`webdoc/browser_cleanup_test.go:107,127`、`webdoc/browser_single_test.go:15`、`owner_test.go:47`
- **分类**:测试缺口
- **现象**:18 处 `t.Skip`(报告统计 17,我数 18;全部带原因,这点报告的评价是对的),但其中至少三类的跳过会让**能力保证**变成「本机未验证」:`TestProcessTreeKillsDetachedGrandchild`(孙进程没占住管道就 `t.Skip("环境差异")`)、webdoc 的 5 处「本机无可用浏览器」、`pid 999999 在本机意外存活`。
- **证据**:
  ```
  $ grep 't\.Skip' → 18 处;其中:
  command_pipe_windows_test.go:96  t.Skip("孙进程未持有管道(环境差异),本轮无法验证")
  browser_test.go:40               t.Skipf("本机无可用浏览器,跳过: %v", err)
  owner_test.go:47                 t.Skip("pid 999999 在本机意外存活,跳过")
  ```
- **为什么是问题**:`go test ./...` 全绿时看不出这些保证已经不再被验证。与 P1-1 叠加:残留能力唯一的两条守卫是「有时会 skip 的（1 条）+ 永远红的（2 条）」,所以「绿了」和「能力在」之间没有映射关系。
- **置信度**:高
- **建议**:对「保证类」用例,skip 时打印 `t.Log` 之外再在末尾统一汇总一句(或 `t.Skipf` 里带上 `GOOS/依赖探测结果`),并在 CI/hook 日志里显式统计跳过数;更彻底的做法是给这几条准备不依赖环境替代物(见 2.1 建议 4)。

### [P3] 被复核报告自身的可追溯性问题(统计口径与编号)

- **位置**:`docs/review/raw/tests.md` 第 5 节统计表、正文交叉引用
- **分类**:文档不符
- **现象**:①统计表写 `P3 = 10`,实际 `### [P3]` 只有 8 个(全文 17 条,不是 19 条);②正文交叉引用编号与章节顺序**整体错位 2 位**(「覆盖率」小节排第 2 却被称为 `P2-4`、「gofmt」排第 3 却被称 `P2-5`、`statusbar-align` 排第 6 却被称 `P2-8`),导致第 4 节的 6 条复核请求无法按编号定位。
- **证据**:
  ```
  $ Select-String docs/review/raw/tests.md -Pattern '^### \[P' | Measure-Object   → 17
  小节顺序: P1,P1,P2(超时),P2(覆盖率),P2(gofmt),P2(第三方),P2(前端),P2(statusbar),P2(selftest),P3×8
  正文引用: 「P2-4 是否 Go 版本行为变化」→ 实为第 2 个 P2;「P2-5 的 42 个文件」→ 实为第 3 个 P2
  ```
- **为什么是问题**:复核者按编号去核对会拿到错的小节;统计表失真也会误导后续排期(以为 P3 有 10 条未做)。
- **置信度**:高
- **建议**:修统计表为 2/7/8;交叉引用改成「章节标题 + 行号」而不是自造编号。

## 4. 一句话总结,以及「门禁全红」这个判断是否成立

**一句话**:报告对「最关键的一条」判断准确(P1-1 确实是产品侧缺陷,我用插桩把根因从「怀疑」推进到「确定」),对「门禁全红」和「覆盖率命令失效」这两条则夸大了或归错了因 —— 前者是 2/3 红(go vet 绿),后者是 PowerShell 传参而不是 Go 1.27。

**「门禁全红」这个判断:不成立**(准确说法是):

- ✅ **「没有任何自动化关卡」成立**:无 CI、无 git hooks、`core.hooksPath` 未设 —— 这部分我也独立确认了。
- ❌ **「三道命令全红」不成立**:`go vet ./...` 退出码 0、无输出(绿);红的是 `golangci-lint run ./...`(11 条)与 `go test ./...`(恰好 2 条,都是 P1-1 那两条)。
- ⚠️ gofmt 的 42/336(CRLF 归一化后)确实是真的、也确实是文档外的盲区,但它不在 AGENTS.md 的三道命令里,不宜计入「三道全红」;`.golangci.yml` 说「格式检查按 AGENTS.md 的手工命令跑」而 AGENTS.md 里根本没有 gofmt —— 这条报告说得很对,应当保留。

**修复优先级(我的建议排序)**:

1. **P1-1 残留进程检测**(产品):先按 2.1 的插桩确认已经在做的两处(其实已确诊),然后 `CREATE_SUSPENDED + AssignProcessToJobObject + ResumeThread` 让 Job 真正覆盖全树,再加「创建时间窗口」兜底;用例保留红色断言。**在这之前不要给这两条用例加 `t.Skip`。**
2. **接上执行点**(P1-2 的有效内核):`scripts/check.ps1`(vet + lint + gofmt(仅改动文件) + `go test -race ./...`)接 `pre-push`。注意顺序:先清存量(下面 3、4)再开闸,否则第一天就被 `--no-verify` 绕过。
3. **清 lint 11 条**(半天内可完):真死代码 4 条(`ineffassign` 1 + `unused` 3)、潜在隐患 1 条(SA1012,按 3.4 删参数)、噪音 6 条(`unconvert`×3、`SA6001`、`ST1012`×2)。**注意:这 11 条里没有一条会造成用户可见错误**,所以排在 P1-1 之后。
4. **格式与行尾一次性收口**:`.gitattributes`(`*.go text eol=lf`、`go.sum text eol=lf`)+ `git add --renormalize .` + `gofmt -w` 那 42 个文件(独立提交,内容零变化便于 diff);之后 `go mod tidy -diff` 也自然变空,P2-3/P3-3 合并解决。
5. **改对文档命令**:覆盖率命令给 flag 加引号(`"-coverpkg=./..."`)或注明 cmd 口径;**并订正「跑红就没有 profile」和「Go 1.27 `-coverpkg` 不落盘」两条错误结论**。
6. **前端质量门**(P2-5):`vitest` + 先补 3 处纯函数测试,同时补 `eslint`;e2e 保留给真渲染场景。
7. 其余 P3:selftest 名称开关、e2e-statusbar-align 依赖解耦、两个 e2e 脚本补进 AGENTS.md、`testmain` 失败时硬失败、`collabOwners` reset helper。

---

## 附录 A:本次复核实际跑过的命令(可复现)

```powershell
go vet ./...                                                    # EXIT=0,无输出
golangci-lint run ./...                                         # 11 issues,EXIT=1(两次运行结果一致)
gofmt -l .                                                      # 332(全 CRLF 假阳性)
gofmt -l <LF 归一化副本>                                          # 42 / 336
gofmt -d <LF 副本>/settings.go|agent/host.go|plan.go             # 真实格式差(对齐/末尾空行/注释缩进)
go test ./...                                                   # EXIT=1,恰好 2 条失败(均残留用例)
go test . -run 'TestRunCommandReportsResidueProcesses' -v        # 确定性失败 ×3 种负载条件
go test . -run 'TestRunCommandTimeout' -count=1(×6,含与 lint 并发) # 全 PASS 1.34~1.35s
go test -race ./agent ./compact ./acp ./builtinmcp ./perfmon ./ctxlog   # 全 ok
go test -race . -run 'TestRunCommand|TestProcessTree|TestSafeGo|TestBackgroundTask'  # 仅 2 条已知失败,无 DATA RACE
go test . "-coverpkg=./..." "-coverprofile=<abs>" -count=1        # total 75.6%,profile 落盘
go test . "-coverpkg=./..." "-coverprofile=<abs>" -skip ResidueProcesses  # total 75.5%
go mod tidy -diff                                               # 仅 go.sum 差异(178 处 CRLF)
git config --get core.hooksPath / ls .git/hooks / ls .github    # 空 / 只有 *.sample / 不存在
```

## 附录 B:P1-1 的插桩(在 `%TEMP%` 副本里做,仓库未改)

```go
// 只加在副本的 proc_windows.go,已随副本删除
func residueDebug(format string, a ...any) { /* 追加写 %TEMP%\felix-residue-debug.log */ }

// recordDescendants():打印 root / len(desc) / 每个后代的 pid(名,ppid) / len(found)
// Residue():        打印 root / job / len(seen) / active / alive
```

关键输出(见 2.1):

```
[REC] root=21184 desc=2 … 8876(node.exe,ppid=21184) 11636(conhost.exe,ppid=21184)
      [edge 22852 ppid=18384][edge 11184 ppid=18016][edge 2040 ppid=11184] …
[RES] root=10040 job=724 seen=map[23772:… 23948:…]   active=0  alive=[]
```

## 附录 C:lint 11 条的 triage(哪些是真缺陷)

| # | 命中 | Linter | 判定 |
| --- | --- | --- | --- |
| 1 | `compact/tools.go:505` ineffectual assignment to `next` | ineffassign | **真**(死赋值:两个分支都立刻覆盖它)→ 改 `var next string` |
| 2 | `collab.go:972` `(*collabManager).liveAgentIds` unused | unused | **真**(死代码,注释已与实现漂移) |
| 3 | `compact/estimate.go:51` `hasToolCalls` unused | unused | **真**(死代码) |
| 4 | `acp_bridge_test.go:34` field `mu` unused | unused | **真但无害**(死字段;`-race` 未报竞态,说明当前用例没并发调 `readFrame`) |
| 5 | `skill_nested_test.go:94` do not pass a nil Context | staticcheck SA1012 | **真隐患**(根因是 `LoadSkill` 的 ctx 参数是死的 → 修实现,见 3.4) |
| 6 | `acp/rpc.go:166` `m[string(key)]` would be more efficient | staticcheck SA6001 | 噪音(单次分发省一次小分配) |
| 7 | `compact_oneshot.go:24` ST1012 命名 | staticcheck | 噪音(未导出的 var,原文「会让 `errors.Is` 调用者误认」的理由不成立) |
| 8 | `compact_run.go:28` ST1012 命名 | staticcheck | 噪音(同上) |
| 9-11 | `acp/protocol_test.go:410:63`、`acp_bridge_test.go:133:66`、`acp_bridge_test.go:135:66` unnecessary conversion | unconvert | 噪音。**行号小勘误**:报告写的是 `acp/protocol_test.go:410:63 / :447:65 / acp_bridge_test.go:133:66`,我两次运行都命中 `acp_bridge_test.go:135:66` 而非 `protocol_test.go:447:65` |

即:**真缺陷 5 条(4 死代码 + 1 潜在隐患)、噪音 6 条、用户可见 bug 0 条**。这也解释了为什么「lint 是找 bug 的渠道」这条思路在本次没抓到 P1 级问题 —— 本项目真正的缺陷(残留进程、覆盖率命令)在静态检查的视野之外。

## 附录 D:临时产物清理

- `%TEMP%\felix-verify-residue`(带插桩的仓库副本)、`%TEMP%\felix-gofmt-lf`(LF 副本)、`%TEMP%\felix-cover`(覆盖率 profile)、`%TEMP%\residue-manual-*`、`%TEMP%\args-probe.go`、`%TEMP%\felix-residue-debug.log`、`%TEMP%\felix_residue_probe`(Edge 探针 profile)—— 全部删除。
- 探针残留的 msedge 进程已按 marker(`--user-data-dir=*felix_residue_probe*`)清理。
- 仓库 `git status`:除 `docs/review/`(评审产物)外干净;源码未改。
