# promptlab · 提示词行为实验室

提示词与技能(Skill)是概率性软约束。常规测试全部用 `httptest` 模拟模型,只能验证
「链路通」(技能落地了、索引注入了、`use_skill` 返回正文了),**验证不了行为**
(模型到底照不照做)。本目录记录用真实模型测出来的结论与调优记录。

测试代码见仓库根的 `promptlab_test.go`、`promptlab_metrics_test.go`(靠 build tag 隔离,
不参与常规构建与测试)。

## 怎么跑

```powershell
$env:LAB_KEY     = "sk-..."            # 必填
$env:LAB_BASE    = "http://localhost:9004/v1"
$env:LAB_MODEL   = "deepseek-flash"
$env:LAB_N       = "6"                 # 每组采样次数(单次结果无意义)
$env:LAB_SKILL_FILE = "docs\promptlab\explore-v3.md"   # 可选:用外部文件覆盖技能正文,调优免重编译

go test -tags promptlab -run TestLabSingleStep -v -timeout 900s   # 会不会加载技能
go test -tags promptlab -run TestLabExplore   -v -timeout 1800s   # 全流程 A/B
go test -tags promptlab -run TestLabAblation  -v -timeout 1800s   # 消融:强制注入正文
go test -tags promptlab -run TestLabExploreInline -v -timeout 1800s  # 常驻 vs 按需加载(三臂)
```

## 两种失败模式,必须分开测

| 失败模式 | 症状 | 改哪里 | 怎么测 |
|---|---|---|---|
| ① 从没被加载 | 看到索引但没调 `use_skill` | `description`(索引只用一行,正文再好也没用) | `TestLabSingleStep`:只发 system prompt + 问题,看首个动作 |
| ② 加载了但没遵守 | 调了 `use_skill`,照样整读文件/复述代码 | 正文措辞 | `TestLabAblation`:把正文直接塞进 system prompt 再看行为 |

只测第二层不测第一层,会出现「明明是 description 不吸引人,却反复改正文」的瞎改。

## 夹具与指标

夹具是人造代码库(`buildLabFixture`):`ValidateToken` 在 3 个文件共 **6 处**被调用,
另有红鲱鱼 `ValidateTokenLegacy`;主要文件均 > 200 行。答案唯一可核对。

指标全部机器可判定:首个工具名、**整读大文件次数**(`read` 未传区间且文件 > 200 行)、
`read` 结果字节数、答案字数、`文件:行号` 引用数、**真实调用点召回率**、
**逐字复述源码最长连行**、`prompt tokens`、工具轮数。用中位数抵抗单次抖动。

## 实测结论(2026,deepseek-flash,temperature 0,n=6)

任务:「ValidateToken 在哪些地方被调用?列出文件:行号和 token 来源,不要改文件」。

| 组 | 工具调用 | 轮数 | read 字节 | 答案字数 | 引用数 | 召回 | prompt tokens | 耗时 |
|---|---|---|---|---|---|---|---|---|
| A 基线(禁用 explore) | 12 | 2 | 9226 | ~1342 | 8 | 100% | ~8970 | ~12s |
| B explore **v1**(原版,约 1800 字) | 18 | 3 | 7472 | 1067 | 13 | 100% | **13317** | 13.9s |
| B explore **v2**(约 700 字) | 16 | 3 | 6691 | 900 | 9 | 100% | **11172** | 12.7s |
| B explore **v3**(约 270 字,已退役) | 18 | 3 | 7049 | 887 | 9 | 100% | **10666** | 13.8s |
| **C v3 正文强制注入(等价常驻)** | 14 | 2 | 7049 | 991 | 14 | 100% | **8289** | 10.5s |

单步触发率(`TestLabSingleStep`):有 explore 时 5/6 = **83%** 会主动 `use_skill`;禁用后 0%。

### 三个关键结论

1. **`use_skill` 的加载本身要多一次完整往返。** 这是按需加载技能的隐性成本:
   模型先调 `use_skill`(一次全上下文重发,约 4k token),下一轮才真正开始干活。
   三个版本的技能(B 组)轮数都比基线多 1,`prompt tokens` 也全都高于基线。

2. **技能正文的成本 = 正文长度 × 轮数**,不是「长度 × 1」。
   v1 的 1800 字正文在 3 轮里累计 ≈ 5400 token,而它省下的 `read` 字节只值约 500 token
   ——**净亏损**。这就是 v1 → v3 的正文从 1800 字砍到约 130 字的原因。

3. **正文内容本身是有效的,坏在加载方式。** 消融 C 组把 v3 正文直接注入 system prompt
   (消除多一次往返),结果全面优于基线:prompt tokens −8%、read 字节 −24%、
   答案字数 −26%、引用数 +75%、耗时 −19%,召回不变。
   → **探索纪律常驻 system prompt 比按需 `use_skill` 加载更划算**(130 字 × 2 轮 ≈ 260 token,
   远小于一次往返的约 4k)。是否常驻属于产品取舍,见待决事项。

### 顺带确认

- 基线本身已达标(整读 0 次、召回 100%):`read`/`grep`/`ls`/`glob` 的工具描述里
  「先定位后精读」的引导(dev/grep-first-guide)已经把主要收益吃掉了。
- 因此 explore 技能的边际价值只在**大型探索任务**上才可能为正:只有「整读要花掉
  远超 4k token」的场景,才能抵消一次额外往返。

## 待决事项 → 已决策(2026)

**决定:探索纪律改为常驻 system prompt,并退役 `explore` 技能。**

`TestLabExploreInline` 三臂对照(deepseek-flash、temperature 0、n=6;三臂在同一进程内切换
`exploreDisciplineInline`,除该开关外条件完全一致):

| 组 | 工具轮数 | prompt tokens | read 字节 | 答案字数 | 引用数 | 召回 | 耗时 |
|---|---|---|---|---|---|---|---|
| A 常驻前基线(不常驻 + 禁技能) | 2 | **8968** | 9226 | 1418 | 8 | 100% | 14.8s |
| B **纪律常驻** + 禁技能 | 2 | **8400** | 7203 | 1034 | **13** | 100% | **13.1s** |
| C 纪律常驻 + 技能仍启用 | 2 | **8610** | 7203 | 811 | 8 | 100% | — |

B 相对 A:`prompt tokens −568(−6.3%)`、`read 字节 −2023(−22%)`、`答案字数 −384(−27%)`、
`引用数 8 → 13(+62%)`、`耗时 −1.7s(−11%)`、召回率不变。首动作合规率(grep/glob/ls 打头)
A 与 B 都是 **100%**,C 只有 **50%**(另一半会话把首个动作花在 `use_skill` 上)。

由此得到两条新结论:

- **常驻严格优于按需加载**:省掉 `use_skill` 的一次完整往返,同时答案更短、引用更密。
- **常驻之后必须退役技能**:同一纪律既常驻又保留技能 = 重复计费(C 组 tokens 比 B 高 2.5%,
  且出现「先 use_skill 再干活」的无效首步)。故 `explore` 已移入 `retiredBuiltinSkills`,
  落地过的旧文件在内容与历史内置版本一致(用户未编辑)时自动清理。

仍待注意:换模型(尤其推理模型)必须重测,本结论绑定 `deepseek-flash`。

## 版本记录

- `explore-v2.md`:中间版本(四步法简化 + 压缩纪律),已废弃,仅作对比留存。
- `explore-v3.md`:技能形态的最后一版,现**已退役**;其两条纪律已移入 `memory.go` 的
  `exploreDisciplineText`,作为常驻 system prompt(见上方「已决策」)。
