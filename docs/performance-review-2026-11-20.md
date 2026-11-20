# Felix 前端性能审查报告（含交叉验证）

- 审查对象：`frontend/`（Vue 3.5 + Vite 8 + Wails v2，exe 版本 `26.11.20-beta.11.29`）
- 审查时间：2026-11-20
- 审查机器：16 核 / 120Hz 屏 / Edge 与 WebView2 `157.0.4341.60`
- 报告原则：**每条结论都必须能指向三类证据之一**——① 代码定位（`文件:行号`）② 真实运行日志（`%AppData%\Felix\logs\perf-*.jsonl`，2 天、929 条事件）③ 本次现做的实测（构建产物、组件级探针、真实对话数据回放）。三者不一致时以实测为准，并单独列出「被推翻的假设」。

---

## 一、结论摘要

| 级别 | 问题 | 证据 | 影响 |
| --- | --- | --- | --- |
| P1 | **150~557ms 的长任务真实存在，但来源未定位**；埋点没记 attribution，无法归因 | 真实日志 `ui.longtask` 28 条（p50 211ms）；探针里同类场景最高只有 52ms | 流式/滚动期间可感知的顿一下 |
| P2 | **掉帧埋点数据 72% 不可直接解读**：基线被 121fps 抬到阈值 73，53/73fps 也算「掉帧」 | 日志 `baseline` 恒为 121~122、`threshold=73`；fps 分布 p50=60 | 会让人把「稳态 60」误判成「长期卡顿」，进而改错地方 |
| P3 | 冷启动串行：`await initUIStore()`（一次后端 RPC）完成后才 `mount` | `frontend/src/main.ts:16` | 首屏被一次往返推迟（本地 RPC 通常几 ms，但慢盘/锁竞争时会放大） |
| P4 | 未虚拟化区间偏大：**12 条消息以内全量挂载 87.5ms / 1725 DOM**，第 13 条起才虚拟化 | 探针实测（12 条 87.5ms vs 13 条 14.4ms）；阈值见 `MessageList.vue:84` | 中小对话（最常见的规模）首屏白屏时间的主要构成 |
| P5 | 单条超长正文（实测 179205 字符）单次渲染 41.8ms | 真实对话 `id-1794730748076-4` 回放 | 打开大对话、流式收尾时的一次性卡顿 |
| P6 | `wrc-chat-index-v1` 只有 **4.4KB**，保存却 p50 **120ms** / max **1028ms** | 文件体积 + 日志 `uistate` | 不阻塞主线程（见 §4.9），但会在后端与其它 RPC 抢锁 |
| P7 | CSS 122.6KB（gzip 20.7KB）全量下发，未见按需裁剪 | 构建产物 | 首屏解析成本，收益有限但改动成本也低 |
| P8 | `App.vue` 103KB / 2352 行、`SettingsModal.vue` 92.8KB 单文件 | 静态 | 可维护性问题，**不是**运行时性能问题（见 §4.2） |

真正需要动手的只有 P1/P2/P4/P5 四项；P3/P6/P7 是低成本优化；P8 属于代码组织。

---

## 二、验证方法（如何保证报告不是「读代码猜的」）

### 2.1 三类证据的采集方式

| 手段 | 具体做法 | 覆盖的问题 |
| --- | --- | --- |
| 构建产物实测 | `npm run build`（vite 8.2.1，1.04s）+ 自写 `analyze.mjs`：用 Vite build API 的 `generateBundle` 取每个模块 `renderedLength`，按目录/按文件汇总 | 首包体积、分包是否生效、体积归属 |
| 真实日志统计 | 解析 2 份 `perf-*.jsonl`（929 条事件），按 kind 聚合极值/分位/时段/对话分布 | 掉帧、长任务、事件循环延迟、RPC 耗时 |
| 组件级探针 | `probe.html` + `src/probe.ts` 挂**真实组件** `MessageList`/`MessageItem`，playwright(`channel=msedge`) 在**真实 120Hz 屏**上跑，同时 import `tailwind.css` 与 `theme.css` | markdown 解析、挂载耗时、DOM 规模、虚拟滚动、滚动帧率、流式 patch |
| 真实数据回放 | 把本机最大对话（26.2MB / 150 条 / 正文 329 万字符 / 单条最大 17.9 万字符）导出后喂给同一条探针链路 | 「打开大对话」到底贵在哪 |
| 隔离实例 | 复制 `%AppData%\Felix`（排除 git/toolcache/attachments/workspace/logs）到 `%TEMP%`，用独立 AppData 启动 exe，验证完 `taskkill` 并删除 | 确认新版 exe 可独立运行、数据目录不串 |

### 2.2 一个方法学上的失败（写出来避免下次重复踩）

想给运行中的 WebView2 挂 CDP 抓 `Performance` profile，用了两条路，都失败了：

1. 用户正在使用的实例：**没有开调试端口**（`127.0.0.1:9222` 不通），也不能为了测量去重启用户的实例；
2. 隔离实例：设 `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=9223` 启动，实测**不生效**——子进程命令行里没有该参数（`msedgewebview2.exe --embedded-browser-webview=1 ... --user-data-dir=...\felix-perf\felix.exe\EBWebView`，无 port），`netstat` 也没有 9223 监听。

因此「真实 WebView2 里 150~557ms 的长任务到底是谁」只能列为**未验证项**（§6），并给出埋点侧的补救方案。

---

## 三、实测数据

### 3.1 构建产物（`npm run build`，2026-11-20）

| 文件 | 原始 | gzip | 是否首屏 |
| --- | --- | --- | --- |
| `index-*.js` | 296.32 KB | **100.21 KB** | 是 |
| `index-*.css` | 122.64 KB | **20.72 KB** | 是 |
| `SettingsModal-*.js` | 68.92 KB | 21.72 KB | 否（懒加载） |
| `SettingsModal-*.css` | 3.80 KB | 1.06 KB | 否 |
| `EditMessageModal-*.js` | 1.79 KB | 1.04 KB | 否 |
| `logo-*.png` | 62.48 KB | — | 是 |

共 130 个模块，运行期依赖只有 `vue`（无 UI 框架、无 markdown 库、无语法高亮库）——这是首包能压到 100KB(gzip) 的根本原因。

模块归属（rendered 字节，总计 725.8KB，未压缩）：

- `node_modules` 170.8KB（24.1%）：`@vue/runtime-core` 109.4KB、`@vue/reactivity` 36.0KB、`@vue/runtime-dom` 18.5KB、`@vue/shared` 6.8KB
- `src/components` 384.2KB（54.2%）：`App.vue` script 66.3KB、`Composer.vue` 33.2KB、`MessageItem.vue` 28.9KB、`RoundBlock.vue` 19.6KB、`FormPanel.vue` 18.6KB、`ChatPane.vue` 13.7KB、`MessageList.vue` 13.2KB
- `src/utils` 38.2KB（5.4%）、`src/composables` 36.9KB（5.2%）、其它 78.7KB（11.1%）

### 3.2 真实日志（2 天 / 929 条）

| kind | 条数 | 关键分位 | 读法 |
| --- | --- | --- | --- |
| `ui.lowfps` | 726 | fps min 27 / p10 47 / **p50 60** / max 73；baseline 恒 121~122；threshold 73；streak 2~44 | 见 §4.8：**不能直接当卡顿率** |
| `ui.longtask` | 28 | p50 211ms / p90 481 / max 557；`msgs` 全部 ≤14；多为 `streaming=true` | 与消息规模无关的一次性阻塞 |
| `ui.loopLag` | 4 | 290 / 295 / 315 / 353ms；其中 3 条 `streaming=true`，heap 233~335MB | 主线程被饿死，与 longtask 同源 |
| `proc` | 124 | cpuPct p50 3.9 / p90 109.6（16 核，>100 为多核并行）；privateMB p50 102.9 / p90 243.6 / max 400.3；句柄 p90 829 / max 1089 | 后端确有 CPU 尖峰，但多数时刻空闲 |
| `uistate` | 20 | p50 119.7ms / p90 176.7 / max 1028 | 与文件只有 4.4KB 不成比例 |
| `git.commit` | 27 | p50 3816ms / p90 153.6s / max **1950s** | 后端影子仓库，长尾极大 |

掉帧事件的 fps 分布（726 条）：

| fps 区间 | 条数 | 占比 |
| --- | --- | --- |
| ≥72（接近 120Hz 基线） | 22 | 3.0% |
| **55~71（≈60fps 档）** | **523** | **72.0%** |
| 45~54 | 125 | 17.2% |
| <45（明确卡顿） | 56 | 7.7% |

按对话聚集度：`id-1795080701556-21` 一条对话占 534 条（fps p50=59）。

### 3.3 组件级探针（Edge 157，120Hz 屏，headed）

markdown 解析（`markdownToBlocks`，含段落/列表/代码块/表格）：

| 文本量 | p50 | max |
| --- | --- | --- |
| 2 KB | 0.1 ms | 0.1 ms |
| 20 KB | 0.7 ms | 1.7 ms |
| 100 KB | 2.5 ms | 2.9 ms |

`MessageList` 挂载（真实组件，含 `MessageItem`→`RoundBlock`→`FinalAnswer` 全链路）：

| 场景 | 挂载耗时 | DOM 节点 |
| --- | --- | --- |
| 12 条 × 1KB | **87.5 ms** | 1725 |
| 13 条 × 1KB（刚过虚拟阈值） | **14.4 ms** | 315 |
| 40 条 × 4KB | 32.1 ms | 876 |
| 200 条 × 4KB | 22.6 ms | 876 |
| 200 条 × 16KB | 52.6 ms | 3225 |

流式 patch（替换最后一条消息、正文逐步增长，40 帧）：p50 **0.7ms** / p90 1.0ms / max 5.2ms。

滚动 200 条 × 3KB：**116.9 fps**，p90 帧间隔 9.3ms，>33ms 的帧 0 个。

整页盖一层 `backdrop-filter: blur(26px) saturate(180%)`（主题里的玻璃效果，`theme.css:372`）再滚：**114.6 fps**（-2%）。

### 3.4 真实最大对话回放（`id-1794730748076-4`）

| 指标 | 实测 |
| --- | --- |
| 原始文件 | 26.19 MB（导出精简后 17.25MB） |
| `JSON.parse` | **46.5 ms** |
| 消息数 / 正文字符总量 | 150 / 3,291,190 |
| 整对话挂载（虚拟滚动生效） | **71.2 ms**，471 DOM |
| 最长单条（179,205 字符）单独挂载 | **41.8 ms**，182 DOM |
| 该条再 patch 一次（追加 200 字符） | 3.0 ms |

---

## 四、交叉验证：静态印象 vs 实测结论

这一节是报告的核心。下列每一条都是「读代码时看起来像性能问题、但实测不成立或需要修正」的项。

### 4.1 「长对话没有虚拟滚动，一定卡」→ 不成立

`MessageList.vue:84` 阈值 `THRESHOLD = 12`，尾部锚定 + 估算高度（`estimateH`）+ `OVERSCAN = 900`。实测 200 条 × 4KB 只挂 **876** 个节点（12 条全量挂载是 1725 个），挂载 22.6ms，滚动 116.9fps。**虚拟滚动是真的在工作，不是装饰。**

### 4.2 「SettingsModal 92.8KB 会拖累首包」→ 不成立

`App.vue:65` 用 `defineAsyncComponent` 懒加载，构建产物里确实是独立 chunk（`SettingsModal-*.js` 68.92KB），首包 `index-*.js` 296.32KB 不含它。同理 `App.vue` 的 103KB/2352 行属于**代码组织问题**：它的 script 渲染后 66.3KB，本来就要随首包加载，拆文件不会让首屏变快（可能因为多一次请求略微变慢）。

### 4.3 「markdown 每帧全量重解析」→ 不成立

`markdown.ts:235` 的 `markdownToBlocksIncremental` 用「前缀相同就只解析新增尾部」的策略，`FinalAnswer.vue:23` 每条消息持有自己的 `mdCache`。实测 100KB 文本全量解析 2.5ms，流式 patch p50 0.7ms。**markdown 不是瓶颈，优化它收益接近于零。**

### 4.4 「流式每个 token 触发整棵消息树重排」→ 不成立

`useStreamPlayer.ts` 用 rAF 驱动、按「句子批」播放（`batchIntervalMs` + `CATCHUP_BUDGET_MS`），并有 rAF 版的渲染节流。实测 40 帧增量 patch p50 0.7ms、max 5.2ms，远不足以产生 150ms 长任务。

### 4.5 「玻璃/backdrop-filter 是掉帧元凶」→ 不成立（至少不是主因）

全屏 `blur(26px) saturate(180%)` 覆盖下滚动只从 116.9 掉到 114.6fps。Chromium 把固定层 blur 放在独立合成层上，代价远小于直觉。

### 4.6 「26MB 的对话打开会卡死」→ 一半成立

JSON 解析 46.5ms、整对话挂载 71.2ms，**都在可接受范围**；真正贵的是**单条超长正文**（179KB 一条 → 41.8ms），说明瓶颈从「条数」转移到了「单条内容形状」。这也解释了日志里 `msgs` 全 ≤14 却有 557ms 长任务：**问题从来不在消息条数。**

### 4.7 「`uistate` 保存 120ms 说明卡」→ 需要修正

`uiStore.ts` 的 `SAVE_DELAY = 400`（debounce）+ `void Promise.resolve(a.UIStateSave(...))`（fire-and-forget），**主线程不等待，也不阻塞交互**。120ms 是后端写盘 RPC 的耗时，且文件只有 4.4KB —— 与体积不成比例，值得单独看后端（§6），但不是前端掉帧原因。

### 4.8 「726 条 lowfps = 长期卡顿」→ 数据本身不可直接采信

`perfProbe.ts:155` 的判定是 `threshold = max(45, median(最近 30 窗口) × 0.6)`。设计意图正确（上方注释明确写了「不能取历史最高，否则 121 会把阈值抬到 73，WebView2 稳态 60~73 全被记成掉帧」），但**日志里 baseline 依然是 121~122、threshold 依然是 73**——说明本机稳态样本里确实存在大量 ≥100fps 的窗口，于是「60fps 的窗口」照旧被判为掉帧。

而本次探针在**同一块屏**上实测独立页面能跑 116.9fps。两条证据合起来指向一个结论：**这台机器上「60fps 档」是真实存在的状态（121 → 60 整档减半，典型 vsync 半帧），但它既不是硬件上限，也不是本次能复现的组件级开销**（全量/虚拟/滚动/blur 场景都能跑满 115+）。

因此：

- **能确认的**：有 56 条 <45fps、125 条 45~54fps，这 181 条（25%）是明确卡顿，必须查；
- **不能确认的**：那 523 条 60fps 事件，无法区分「真的掉到 60」与「rAF 被锁 60」（例如 WebView2 窗口在特定合成路径下的 vsync 对齐），把它们当卡顿率会误导优化方向。

### 4.9 「常驻埋点自己就是开销」→ 不成立

`perfProbe.ts` 常驻的只有：1 个逐帧自增的 rAF 回调、1 个 1s 的 fps 窗口定时器、1 个 500ms 的 loopLag 定时器、1 个 3s 的上报定时器，且事件有 1.5s 同类冷却 + 200 条队列上限。加上 `useStreamPlayer` 的 1s tokRate 定时器、`MessageItem` 每秒耗时计时器（**只在 `streaming` 时启动**，`MessageItem.vue:127-144`），总量在个位数定时器级别，不构成掉帧源。

### 4.10 「git.commit 最长 32 分钟，前端肯定卡死」→ 需要区分

`git.commit` 是后端影子仓库的耗时（p50 3.8s、p90 153s、max 1950s），前端没有把它放在主线程，但它会占住后端 RPC 通道；这一条属于**后端性能**，本报告只登记不下结论（§6 未验证项）。

---

## 五、可以做的改动（按性价比排序）

> **2026-11-20 第二轮：第 1、2、3、4 项已全部落地并实测验证，见 §7。**
> 第 5、6、7 项仍是建议（理由见 §7.5）。

1. **给长任务补 attribution（P1，改动最小、收益最大）**
   `PerformanceObserver` 的 `longtask` 支持 `attribution`，能给出 `containerType`（`iframe`/`window`/`self`）、`containerSrc`、`name`；同时把事件发生时的 `document.querySelectorAll('*').length`、`document.styleSheets` 规则数、`activeAnimations` 数量一起记下来。现在 28 条长任务只有时长，等于没有信息。
2. **让 lowfps 事件自带「可判定特征」（P2）**
   每个窗口额外记：`maxFrameMs`（最长单帧）、`framesCount`、`steadyP50`。若 `maxFrameMs < 20ms` 且 fps≈60，说明是**均匀的 60fps 锁**（vsync 对齐），不是锯齿状掉帧——只有后者才值得修。这一改动能让 726 条噪声变成可分类信号。
3. **把虚拟滚动阈值从 12 降到 6~8（P4）**
   实测 12 条全量挂载 87.5ms / 1725 DOM，13 条起 14.4ms / 315 DOM，断崖式差别就在第 12/13 条之间。常见对话规模恰好落在「未虚拟化」区间，这是最便宜的一笔收益。
4. **给单条超长正文加折叠/分页（P5）**
   179KB 单条实测 41.8ms 渲染，且它是最常见长任务成因（`msgs` 小、正文长）。在 `FinalAnswer` 层按块数或字符数折叠（默认展示前 N 块 + 「展开剩余」），既省首屏，也省流式收尾。
5. **`initUIStore` 与 mount 解耦（P3）**
   现为 `main.ts` 串行 await；可先 `mount` 再异步补齐（`getItem` 已有内存镜像 + localStorage 回退，只要保证「首次读到默认值后在数据到达时能刷新一次」即可），或把 `UIStateLoad` 与 `GetConfig` 合并成一次 RPC 省一次往返。
6. **`wrc-chat-index-v1` 的写盘与体积脱钩（P6）**
   4.4KB 写一次 120ms、最慢 1028ms，说明瓶颈在 fsync/加锁而非数据量；建议后端按 key 分文件写 + 合并写（或改为 append-only journal）。
7. **CSS 按需裁剪（P7）**
   122.6KB 全量 tailwind 输出。若确实存在大量未使用选择器，`@source` 精确限定可以再降一截；gzip 后 20.7KB，收益有限，属于低优先级。

---

## 六、未验证项（诚实边界）

| 项 | 为什么没验证 | 建议取证方式 |
| --- | --- | --- |
| 150~557ms 长任务的具体归属 | WebView2 无法挂 CDP（§2.2），探针在独立 Edge 里无法复现同样量级 | 按 §5.1 加 attribution 后复现；或在 DevTools（Wails 窗口 F12）里录 Performance 火焰图 |
| 真实 WebView2 的稳态帧率（vs Edge） | 同上，无法在进程内测量 | 加「非侵入式」指标：`longtask` attribution + `performance.now()` 首帧、以及把 `document.visibilityState`、窗口是否前台写进事件 |
| 523 条 60fps 事件是「锁 60」还是「掉到 60」 | 缺每秒 `maxFrameMs` 与 vsync 信息 | §5.2 的记录字段 |

> 上表前两项与第四项的**观测手段**已补齐（§7.1、§7.2）：新日志会带上 `nearMark`
> 与 `maxFrameMs / frameP50 / locked`。历史 929 条事件里没有这些字段，无法回溯，
> 因此「150~557ms 具体在做哪一步」「523 条 60fps 是锁帧还是掉帧」仍未回答 ——
> 要等下一次真实卡顿发生。这是刻意的：宁可留空白，也不拿推断填表。
| `git.commit` 的 32 分钟长尾是否影响用户等待 | 该耗时在后端，前端异步接收 | 看 `perf-*.jsonl` 里 `git.commit` 的 `msAdd/msCommit/msDiff` 分段（已有字段）与实际是否阻塞下一条消息发送 |
| 拖拽窗口 / 输入法组字时的帧率 | 需要人工操作真实实例并计时 | 用 `Ctrl+Alt+P` 手动快照（会触发 goroutine dump）+ 眼观复现 |

---

## 七、修复与验证记录（2026-11-20 第二轮）

对应 §5 的四项。每项独立分支开发 + `--no-ff` 合并，分支保留可单独 `git diff` 对比与回退：
`dev/perf-probe-attribution` / `dev/virtual-threshold` / `dev/long-text-fold`。

验证环境：Chromium 1234（playwright 自带，**headed**，120Hz 屏），组件级探针页临时挂
真实组件后删除；所有数字都是本机当场测得的，不是估算。

### 7.1 长任务归因（P1）

`PerformanceObserver` 的 `attribution` 在主文档里几乎总是 `window` 一个类型名，几乎没有
定位价值（实测 `attrType: "window"`、`containerSrc` 为空）。真正能归因的是**时间对齐**：

- 新增 `perfMark(name)`，在四处「可能引发大批 DOM 更新」的入口打点：
  `send`（发送）、`open-conv`（切对话）、`stream-patch`（播放器每帧合批渲染）、
  `play-complete`（流式收尾全显）
- 长任务 / 事件循环延迟结束时，取「任务开始前最近的 mark」作为 `nearMark` + `markAgoMs`
- 同时记录当时的界面规模：`domNodes`、`animCount`、`styleRules`

实测（人为制造一次 320ms 长任务）：

```json
{"kind":"longtask","longMs":320,"nearMark":"test-heavy","markAgoMs":0,
 "domNodes":8,"styleRules":1,"animCount":0,"attrType":"window",
 "conv":"probe","msgs":3,"streaming":true}
```

**一个必须记住的坑**：DevTools / CDP 注入的任务**不计入 longtask**。用
`page.evaluate` 直接忙等 320ms 收不到任何事件，必须让它落在页面自己的 `setTimeout`
任务里 —— 这解释了「探针里复现不出 150ms+ 长任务」的另一半原因（另一半见 §2.2）。

### 7.2 掉帧的可判定特征（P2）

每个 1 秒窗口额外记 `maxFrameMs`（最长单帧）、`frameP50`（帧间隔中位数）、`frames`、
`gapCount`/`stallMs`（超 50ms 停顿的次数与总时长），并把「最长单帧 < 20ms 且 fps ≥ 55」
标成 `locked`。实测锯齿掉帧：

```json
{"kind":"lowfps","fps":37,"baseline":120,"threshold":72,"maxFrameMs":58,
 "frameP50":8,"frames":37,"gapCount":12,"stallMs":642,"locked":false}
```

`frameP50 = 8ms` 说明大半的帧其实是满帧，卡顿集中在 12 次 50ms 以上的停顿里 ——
这正是**值得修的形态**；反过来 `maxFrameMs ≈ 17` 且 `locked: true` 就是均匀锁 60fps，
不需要动。`gapStats` / `isLockedFps` 都导出为纯函数，5 条断言（均匀 16ms、锯齿 200ms、
locked 的三种边界）在探针页全部通过。

### 7.3 虚拟滚动阈值 12 → 8（P4）

真实组件探针（MessageList + 3000 字正文夹具，900×900 视口）：

| 消息数 | 改前（阈值 12） | 改后（阈值 8） |
|---|---|---|
| 8 | 全量（阈值 12 下必然不虚拟） | 8 气泡 / 440 DOM / 29ms |
| 9 | 全量（同上） | 6 气泡 / 335 DOM / 9ms |
| 10 | 10 气泡 / 546 DOM / 32ms | 5 气泡 / 311 DOM / 9ms |
| 12 | 12 气泡 / 652 DOM / 20ms | 5 气泡 / 311 DOM / 8ms |
| 20 | 5 气泡 / 311 DOM / 12ms | 5 气泡 / 311 DOM / 8ms |

行为回归（9 / 10 / 14 / 30 条各跑一遍）：滚到顶回填首条气泡 ✓、滚回底显示末条 ✓、
到底判定 ✓、末条正文完整渲染 ✓。

**代价（必须写清）**：9~12 条的对话现在会经过「估算高度 → 实测高度」的过渡，滚动条长度
有约 3% 的抖动（实测 4196px → 4309px）。阈值 12 时这些对话是全量渲染，没有这个现象。
取 8 而不取更小值（如 4）就是这个原因：气泡太少时估算抖动的相对影响更大。

### 7.4 超长正文按块折叠（P5）

单条正文超过 2 万字（或 120 块）时，默认只挂载覆盖首屏的一批块（至少 8 块 / 4000 字），
尾部给一条折叠条「展开其余 N 块」。**内容一字不删**，展开后与折叠前完全一致。

实测（18.4 万字 / 1854 块的单条正文）：

| 状态 | DOM 节点 | 挂载耗时 | 内容完整性 |
|---|---|---|---|
| 改前（全量） | 13530 | **136ms** | ✓ |
| 折叠（默认） | 324 | **19ms** | 尾部未挂载（折叠条标注「已折叠 179662 字未挂载」） |
| 展开 | 13533 | — | ✓ 结尾标记可见 |
| 再收起 | 324 | — | 与折叠态一致 |

边界：8268 字（87 块）不折叠；20512 字（212 块）折叠；`streaming=true` 时不折叠
（边生成边看，不能把正在输出的内容藏起来）。

取舍两条，都写在代码注释里：

1. **流式收尾那一刻会从全量切换到折叠** —— 用户正在读的位置可能被收起（有明确提示与
   一键展开）。若嫌突兀，把 `FOLD_CHARS` 调大即可，四个阈值都是 `FinalAnswer.vue` 顶部的常量。
2. **展开仍是一次 136ms 的同步渲染** —— 折叠只是把成本推迟到用户真的要读的时候，不是消除。
   要彻底消掉得做二级虚拟化（按块窗口化），复杂度与外溢风险远大于收益。

### 7.5 本轮未做（以及为什么）

| 项 | 为什么不在这轮做 |
|---|---|
| §5.5 `initUIStore` 与 mount 解耦 | 属启动时序重构，影响首帧一致性；与本次「掉帧/长任务」的证据无关，独立做更好回退 |
| §5.6 `uistate` 按 key 分文件 | 已不在前端 await 路径上（400ms debounce + 不等待），且上一轮去掉 fsync 后单次 3.88ms → 1.06ms，收益低于重构风险 |
| §5.7 CSS 按需裁剪 | gzip 后 20.7KB，收益有限 |
| 长任务归属、523 条 60fps 判定 | **观测已补齐（§7.1、§7.2），结论要等真实日志回流**。历史事件没有这些字段，回溯不了 |

### 7.6 真实产物端到端验证（不只是探针）

探针能证明字段逻辑对，还要证明**打出来的 exe 里这段逻辑在跑**。用隔离数据目录启动
`wails build -o felix_new.exe` 的产物（复制 `%AppData%\Felix` 到 `%TEMP%`，排除
toolcache/attachments/git/workspace/mcp-edge-profile/logs；`set AppData=<tmp>` 启动，
全程不触碰正在使用的实例），真实日志里出现的第一条长任务：

```json
{"kind":"ui.longtask","longMs":227,"attrType":"window","domNodes":282,
 "styleRules":258,"animCount":0,"msgs":0,"streaming":false,"heapMB":192.4}
```

`attrType` / `domNodes` / `styleRules` / `animCount` 四项新字段在真实产物里全部落盘 ✓。
**但 `nearMark` 为空** —— 因为这条 227ms 任务发生在启动首屏，那时还没有任何打点被调用。
据此补了一个 `perfMark('boot')`（`App.vue` onMounted 起点），启动阶段的长任务从此至少能
归到「启动渲染」，不再是条无主记录。

**一个反直觉但重要的结果**：这次验证里，反复切换 26MB / 150 条消息的对话（`ui.snapshot`
记到 `msgs:150`，确认真的打开了）、在消息区拖动滚动，日志里**都没有再出现 150ms 以上的
长任务**——只有启动那条 227ms。

一处必须自我否定的证据：我还造了一个 300 条消息（34MB）的压测对话想触发长任务，但那几次
点击**没有确认生效**（目标窗口当时不在前台，点击落空，界面仍停在「新对话」），所以「34MB
对话切换不产生长任务」这句话**不成立**——不是测出来的，是没测到。已从结论里剔除。

即便如此也不能宣称「已根治」：26MB 对话的切换确实测到了、确实没超 150ms，但我的操作没有
覆盖流式收尾与工具卡片批量到达，那才是历史日志里 `streaming=true` 的主体。真正的判定要等
下一次真实卡顿的回流日志。

手动快照通道也一并验过：`Ctrl+Alt+P` → `ui.snapshot`（带 `conv` / `msgs=150`）+ `dump`
（goroutine 按函数聚合）正常落盘。

验证结束后已关闭实例并删除临时数据目录。

## 八、复核命令（任何人可在本机重跑）

```powershell
# 1. 构件体积与分包
cd frontend; npm run build

# 2. 模块体积归属（临时脚本，审完即删）
node analyze.mjs

# 3. 组件级探针（真实组件 + 真实浏览器）
npx vite --host 127.0.0.1 --port 5199 --strictPort
python runprobe.py --headed      # playwright(channel="msedge")

# 4. 真实日志统计
python perfagg.py; python perfagg2.py; python perfagg3.py

# 5. 真实对话回放（导出最大对话 → public/probe-conv.json）
python prep_conv.py
```

本次审查产生的临时文件（`probe.html`、`src/probe.ts`、`analyze.mjs`、`public/probe-conv.json`、`dist-analyze-sizes.json`）已全部删除，`dist/` 已重新构建，仓库无遗留改动。
