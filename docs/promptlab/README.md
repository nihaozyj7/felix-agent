# promptlab · 提示词行为实验室

常规测试(40+ 个)全部用 `httptest` 模拟模型,只能验证**链路通**(技能落地了、索引注入了、
`use_skill` 返回正文了),验证不了**行为对**(模型到底照不照做)。提示词与技能是概率性
软约束,只有打真实模型、多次采样取中位才能看出差别。

本目录记录这套实验的用法、指标定义、两种失败模式,以及据此做过的两次关键取舍
(技能正文的成本模型、探索纪律改为常驻)。

代码在仓库根的 `promptlab_test.go` 与 `promptlab_metrics_test.go`,靠 build tag 隔离,
不参与常规构建与测试。

## 1. 怎么跑

```powershell
go vet -tags promptlab ./...                              # 静态检查
go test -tags promptlab -run TestLab -v -timeout 1800s    # 全部实验
go test -tags promptlab -run TestLabExplore -v -timeout 1800s
go test -tags promptlab -run TestLabAblation -v -timeout 1800s
go test -tags promptlab -run TestLabExploreInline -v -timeout 2400s
go test -tags promptlab -run TestLabSingleStep -v -timeout 900s
```

| 环境变量 | 含义 | 默认 |
|---|---|---|
| `LAB_BASE` | OpenAI 兼容端点 | `http://localhost:9004/v1` |
| `LAB_KEY` | API Key | 空(必填) |
| `LAB_MODEL` | 模型名 | `deepseek-flash` |
| `LAB_N` | 每组采样次数 | 5(单次结果无意义,报告一律按组取中位) |
| `LAB_SKILL_FILE` | 用该文件内容覆盖 explore 技能正文(调优时免重编译) | 空 |
| `LAB_KEEP` | `1` = 保留 fixture 工作区(排查用) | 空 |

实验一律 `temperature 0`,夹具由 `buildLabFixture` 现场生成:一个已知调用点的迷你代码库,
答案可以机器判分(调用点召回率)。

## 2. 指标(为什么不是 pass/fail)

`labMetrics` 一次会话记 18 项,关键几项:

| 指标 | 用途 |
|---|---|
| `FirstTool` | 首个工具是否是定位类(`ls`/`glob`/`grep`)而非 `read`——「先定位后精读」的直接判据 |
| `FullReadCount` | 整读大文件次数(`read` 未传区间且文件 >200 行) |
| `ReadBytes` | `read` 结果字节总和,即上下文污染度 |
| `MaxCodeEchoRun` | 连续逐字复述源码的最大行数,应接近 0 |
| `CitationCount` / `SiteRecall` | 「文件:行号」出现次数 / 命中真实调用点的比例 |
| `PromptTokens` / `CacheHitTokens` | 成本与缓存命中 |
| `AnswerChars` / `Rounds` / `ElapsedSec` | 答案篇幅、轮数、耗时 |

产出永远是**合规率**而不是通过与否,所以每组要 `LAB_N` 次采样、比中位数。

## 3. 两种失败模式(先分清再改措辞)

技能类需求失败只有两种原因,对应两个实验,顺序不能颠倒:

1. **模型没去加载技能** —— 问题在技能的 `description`(索引里那行字没让模型意识到该用它)。
   判据:`TestLabExplore` 的 B 臂里 `UseSkill` 比例偏低、`FirstTool` 仍是 `read`。
2. **加载了但不照做** —— 问题在**正文措辞**。
   判据:`TestLabAblation` 把正文直接塞进 system prompt(模拟「已加载」状态)后仍不合规。
   若强制注入后合规 → 回到失败模式 1;强制注入后仍不合规 → 才是正文问题。

跳过第 1 步直接改正文,是这套实验最容易踩的浪费:改的是对的文档,治的是错的病。

## 4. 实验清单

| 实验 | 对比臂 | 回答的问题 |
|---|---|---|
| `TestLabExplore` | A 禁用 explore / B 启用 | 技能整体有没有收益,收益在哪几项指标上 |
| `TestLabAblation` | A 无技能 / C 强制注入正文 | 失败模式 1 还是 2(见上节) |
| `TestLabExploreInline` | A 不常驻+禁技能 / B 常驻纪律+禁技能 / C 常驻+技能仍启用 | 纪律该常驻还是按需加载;常驻后技能该不该退役 |
| `TestLabSingleStep` | 单步任务 | 最小任务上首动作是否合规(排除多轮累积的干扰) |

三臂在同一进程内切换开关(而不是改代码重编译),保证除被验证的变量外条件完全一致。

## 5. 实测数据与结论

模型 `deepseek-flash`,n=6,temperature 0。

### 5.1 技能正文的成本 = 正文长度 × 轮数

1800 字的技能正文在 3 轮里累计约 **5400 token**(每轮都在上下文里),而它省下的 `read`
字节只值约 **500 token**。任何「长正文」技能在中小任务上都是净亏损——这是后面所有结论的前提。

### 5.2 `use_skill` 的按需加载要多一次完整往返

约 **4k token**。这是按需加载的隐性成本,在中小探索任务上会吃掉全部收益。

### 5.3 常驻 > 按需(`TestLabExploreInline`,B 相对 A)

把探索纪律直接放进 `prompts/default.md` 的 `base` 段(常驻 system prompt)后:

| 指标 | 变化 |
|---|---|
| prompt tokens | **−6.3%** |
| `read` 字节 | **−22%** |
| 答案字数 | −27% |
| 引用数 | **+62%** |
| 耗时 | −11% |
| 调用点召回率 | 保持 100% |

结论:**「短正文 + 常驻」优于「长正文 + 按需加载」**。

### 5.4 常驻后必须退役技能(C 相对 B)

同一纪律既常驻、又保留 `explore` 技能时:`prompt tokens +2.5%`,`首动作合规率 100% → 50%`
—— 一半会话把首个动作花在 `use_skill` 上,属于**重复计费**。

据此把 `explore` 从内置技能移除:纪律并入 `base` 段,技能本体移入 `retiredBuiltinSkills`
(仅当用户从未编辑过该文件时才清理,不粗暴删除用户手里的东西)。

## 6. 调优记录

- 调正文措辞时用 `LAB_SKILL_FILE` 指向改好的草稿文件复跑,不必重编译;
- 改提示词后先跑 `TestLabAblation` 判定是 description 还是正文的问题,再决定改哪儿;
- 任何结论都要 `LAB_N ≥ 5` 并看中位数;单次采样里 100% 与 0% 都出现过;
- 常规测试(`go test ./...`)里与提示词相关的断言只测**行为与不变式**(设置值出现在 prompt 里、
  `MEMORY.md` 在 base 之后、模板分支生效、路径在代码块里),不测措辞——措辞归本实验室。

## 7. 仓库现状

`explore` 已退役,纪律(先定位后精读、只读命中区间、结论带「文件:行号」、不复述源码)
常驻在 `prompts/default.md` 的 `base` 段末尾。相关代码:

- `skill.go` 的 `retiredBuiltinSkills`(退役正文与清理规则)
- `prompts/default.md` 的 `base` 段(现行纪律)
- `skill_builtin_test.go`(退役与落地口径的常规断言)
