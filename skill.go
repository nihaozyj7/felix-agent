package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"bee/agent"
)

/* ================= Skill:用户提供的可复用能力 =================
 *
 * skill 是用户放在 skill 目录下的 Markdown 目录,每个目录含 SKILL.md:
 *
 *   <skillDir>/<name>/SKILL.md
 *   ---
 *   name: web-research
 *   description: 联网调研某个主题,返回带来源的结论
 *   ---
 *   (正文:给模型的完整操作指引)
 *
 * 扫描到的 skill 以"名称 + 描述"索引注入 system prompt(稳定前缀,利于缓存),
 * agent 通过 use_skill 工具按需加载正文到当前回合。
 * 应用只内置加载机制,不内置任何 skill;用户通过设置界面的"技能"页签管理目录。
 */

type Skill struct {
	Name        string `json:"name"`        // frontmatter name(回退为目录名)
	Description string `json:"description"` // frontmatter description
	Path        string `json:"path"`        // SKILL.md 绝对路径
	Dir         string `json:"dir"`         // skill 目录名
	Source      string `json:"source"`      // "default"(AppData) | "user"(用户目录) | "workspace"(工作区)
}

// defaultSkillDir 默认 skill 目录 %AppData%\bee\skills
func defaultSkillDir() string {
	base, err := appDataDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "skills")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

/* ---------------- 内置技能(builtin skills) ---------------- */

// builtinSkills 内置技能表:目录名 → SKILL.md 完整内容(frontmatter + 正文)。
// 仅首次落地:目标 SKILL.md 已存在时不覆盖,尊重用户后续编辑;用户删除该目录后,
// 下次启动恢复默认内容。
//
// coding:编程工作流指导,靠 use_skill 按需加载,不常驻 system prompt。
// explore:代码库探索与信息压缩协议——用最少上下文拿到结论,把细节留在工具调用里。
// description 写强触发词,模型在对应任务时会主动 use_skill 加载正文。
var builtinSkills = map[string]string{
	"coding": `---
name: coding
description: 编程工作流指导。当需要编写、修改、调试代码,或进行构建/测试等软件开发任务时,务必先用 use_skill 加载本技能。
---
# 编程工作流指导

编写/修改代码时遵循以下流程,可显著减少返工与错误。

---

## 0. 架构先行（新功能/大改动必须）

在动手写代码之前，先完成架构设计，避免方向性错误导致大规模返工。

### 0.1 理解需求与边界
- 明确功能目标、用户场景、非功能需求（性能/安全/可扩展性）。
- 识别与现有系统的边界：是新模块、扩展现有模块，还是重构？
- 用 grep/read 了解相关模块的现有接口与数据流向。

### 0.2 选择架构模式
根据场景选择合适的架构风格：

| 场景 | 推荐模式 |
|------|----------|
| 独立业务功能 | 分层架构（Controller → Service → Repository） |
| 复杂业务流程 | 领域驱动设计（DDD） |
| 事件驱动/异步处理 | 发布-订阅 / 消息队列 |
| 前端页面/组件 | 组件化 + 状态管理（如 Redux/Zustand） |
| 数据批处理 | 管道-过滤器模式 |

### 0.3 定义核心接口与数据模型
- 先定义接口，再写实现：写出关键 API 签名、struct/interface 定义、数据库 Schema。
- 明确模块间的依赖方向（依赖倒置，上层依赖抽象而非具体实现）。
- 画出数据流向：输入 → 处理 → 输出/存储，标注每个环节由哪个模块负责。

### 0.4 技术选型与约束
- 确认使用的框架、库版本与项目现有技术栈一致。
- 如有新增依赖，在 plan.md 中注明理由，避免随意引入。
- 明确约束条件：如必须兼容现有数据库表结构、必须符合现有 API 规范等。

### 0.5 架构决策记录（写入 AGENTS.md）

架构决策不是一次性动作，而是项目的长期知识资产。

完成架构设计后，将以下内容追加到项目根目录的 AGENTS.md 中（如文件不存在则新建）：

## 架构决策记录

### [YYYY-MM-DD] <功能/模块名称>

**决策背景**：为什么要做这个功能？解决了什么问题？

**架构方案**：
- 模式：<选用的架构模式>
- 核心模块与职责：
  - <模块A>：负责 <职责>
  - <模块B>：负责 <职责>
- 关键接口：
  - <接口/API 签名>
- 数据流：
  - <输入> → <模块A> → <模块B> → <输出>

**技术选型**：
- 使用 <框架/库>：<选择理由>
- 新增依赖：<列表及理由>

**约束与权衡**：
- <约束条件1>
- <权衡：牺牲了什么换来了什么>

**相关文件**：
- internal/xxx/xxx.go
- pkg/xxx/xxx.go

为什么要写入 AGENTS.md？
- 后续轮次/新人加入时，可以直接了解项目架构全貌，不用重新探索。
- 架构决策有据可查，避免反复讨论同样的问题。
- 与 plan.md（一次性任务计划）不同，AGENTS.md 是长期保留的。

### 0.6 架构评审（自我检查清单）
在进入编码前，用以下清单自检：
- [ ] 模块职责是否单一、边界清晰？
- [ ] 接口设计是否面向扩展、利于测试？
- [ ] 数据流是否无环、可追踪？
- [ ] 是否引入不必要的复杂度？
- [ ] 是否与现有架构风格保持一致？

编码阶段的蓝图：plan.md 中的"架构设计"章节可以引用 AGENTS.md 中的决策记录，不必重复书写。

---

## 1. 先探索,后动手
- 用 ls/glob/grep/read 摸清项目结构、相关文件与现有约定（命名、风格、依赖），不要凭空假设。
- 优先阅读 AGENTS.md：了解已有架构决策、技术选型、设计约束，避免与现有架构冲突。
- 重点关注：配置文件（go.mod/package.json/requirements.txt）、现有接口定义、测试文件结构。

---

## 2. 小步修改与版本管理
- 优先用 edit 做精确的局部替换；仅在新建文件时用 write。
- 不要为了改几行而整文件重写（容易引入无关改动、丢失原有内容）。
- edit 的 old 必须与原文精确匹配（含换行用 \n），否则会报错；不确定就先 read 确认。
- 使用 Git 管理每一步：
  - 在 dev 分支上开发：git checkout dev 确保不在主分支直接修改。
  - 每完成一个步骤并验证通过后，立即提交：git add . && git commit -m "step: <步骤描述>"。
  - 方便 git diff 查看改动，git checkout -- <file> 回退错误改动。

---

## 3. 每步验证
- 每改完一处，立即用项目既有命令验证（如 go test ./... 、go vet ./... 、cd frontend && npm run build），不要攒一堆改动最后才一起验证，出错时难以定位。
- 每个步骤应是可独立验证的最小单元，例如：
  - 修改一个函数 → 跑对应的单元测试。
  - 添加一个 API 路由 → 用 curl 验证响应。
  - 修改数据模型 → 验证迁移脚本与查询结果。
- 验证失败时，先尝试定位根因，不要盲目重试。

---

## 4. 任务计划与签收（复杂任务必须）
- 代码/需求复杂时，先把目标拆成可验证的步骤清单，用 write 写入工作区 plan.md。
- plan.md 结构示例：

  # 任务计划：<功能名称>

  ## 架构设计
  > 详见 AGENTS.md 中的决策记录：[YYYY-MM-DD] <功能/模块名称>
  > 此处仅列出与本任务直接相关的接口与文件路径。

  ## 实施步骤
  - [ ] 步骤1：定义接口与数据模型
  - [ ] 步骤2：实现 Repository 层
  - [ ] 步骤3：实现 Service 层业务逻辑
  - [ ] 步骤4：实现 Controller 层与路由注册
  - [ ] 步骤5：编写单元测试与集成测试
  - [ ] 步骤6：更新 API 文档

- 一次只专注一个步骤，完成并验证后再做下一个，不要跳过。
- 每完成一步，立即用 edit 把该行 "- [ ]" 改为 "- [x]"（签收），防止错漏功能。
- 直到清单所有项都签收（全部 "- [x]"）才算完成；全部签收后询问用户是否删除 plan.md，确认后再执行删除。

---

## 5. 出错处理
- 先读报错输出定位根因，再针对性修改；不要盲目重试同样的做法。
- 报错含文件路径与行号时，用 read 定位到具体位置再改。
- 无法定位时，进行日志埋点（如 log.Printf/fmt.Println），辅助定位问题位置。
- 如果某一步验证失败且无法快速修复，可用 git checkout -- <file> 回退到上一步的稳定状态，重新开始该步骤。

---

## 6. 记录进展（写入 MEMORY.md）
- 完成一次编程任务后，用 remember 工具（scope=project）把本次做了什么、改了哪些文件、关键决策写入项目根目录的 MEMORY.md（追加而非覆盖）。
- MEMORY.md 与 AGENTS.md 的分工：
  - AGENTS.md：长期架构决策、设计约束、技术选型（稳定、复用性强）。
  - MEMORY.md：任务执行记录、当前进度、待办事项（动态、短期）。
- 记录格式示例：

  ## [2026-09-06] 用户认证模块
  - 修改文件：internal/auth/service.go, internal/auth/repository.go
  - 关键决策：采用 JWT 无状态认证，Redis 缓存黑名单
  - 未完成：刷新 token 逻辑待实现
  - 相关架构决策：已写入 AGENTS.md

- 方便后续轮次续接上下文、避免重复劳动。
`,
	"explore": `---
name: explore
description: 代码库探索与信息压缩协议。当问题需要先读多个文件才能回答(如「这个功能在哪实现」「这个函数被谁调用」「这个报错可能来自哪里」「这个配置项怎么生效」),或需要摸清陌生项目/模块结构时,务必先用 use_skill 加载本技能。
---
# 代码库探索与信息压缩协议

目标：用最少的上下文拿到足够准确的结论。

原始文件细节属于「过程垃圾」——它们会持续占用之后每一轮的上下文预算,并在上下文被压缩时最先丢失。本协议的核心是一句话:**过程留在工具调用里,结论留在回复和记忆里。**

---

## 1. 四步探索法(不要跳步)

1. **看结构**：ls(必要时 depth 传 1~2)摸清目录与模块划分。不要一上来就 glob 全仓库。
2. **筛候选**：glob 按文件名/扩展名收敛范围(如 **/*auth*.go)。候选超过 20 个说明条件太宽,先形成假设再收紧。
3. **定位符号**：grep 函数名/类型名/关键字,拿到「文件:行号」。优先搜定义处(func X、type X、interface X),再搜调用处。
4. **精读区间**：read 传 start_line/end_line,只读命中处上下 10~20 行。

**禁止**：
- 为了「了解一下」而 read 整个文件。
- 用 read 逐个翻文件,代替 grep 定位。
- 明知只需要一处实现,却把同目录文件全部读一遍。

---

## 2. 信息压缩纪律(本技能的关键)

探索结束后,回复里**只写结论**,不写过程:

- 结论尽量 ≤ 10 行,每条带「文件:行号」引用,让用户和之后的轮次能自己回去核对。
- **不复述**读到的代码原文、类型定义、函数体、配置内容。要看原文的人会点开路径看。
- **不列举**「我读了哪几个文件」——除非文件清单本身就是结论(如「改动点在这 3 个文件」)。
- 发现但与本问题无关的信息直接丢弃;有复用价值的写进记忆(见第 3 节)。

反例(浪费几百 token,且没有任何信息增量):
> 我读取了 auth/service.go,其中第 45 行是 func (s *Service) Login(...),它的实现是先校验密码再签发 JWT,然后...(接着大段转述代码)

正例(简洁且可核查):
> 登录走 JWT 无状态认证:签发在 auth/service.go:45,校验中间件在 middleware/auth.go:23。
> 注意:令牌黑名单依赖 Redis,未见降级逻辑(auth/service.go:88),Redis 故障时会拒绝所有请求。

**判断标准**：这句话删掉之后,用户还能不能自己找到并验证?能,就不必写。

---

## 3. 结论沉淀(跨轮次不丢)

上下文会被压缩,滑动窗口会把早期回合整体移出。**重要结论必须写进记忆**:

- 项目结构、模块职责、关键文件位置 → remember(scope 传 project),一句话一条。
- 跨项目通用的偏好或约定 → remember(scope 传 global)。
- 只在本次任务内有用的临时细节 → 不要记,让它随上下文自然消失。

判断标准：如果这条信息下一轮对话还需要,就写进记忆;否则不要污染 MEMORY.md。

---

## 4. 什么时候停下来问

出现以下情况,用 ask_user 收敛,而不是继续猜测式探索:

- 搜索 3 轮仍无命中:命名可能与预期完全不同,问用户「这个功能大概叫什么/在哪个模块」。
- 候选文件 5 个以上且都只是「可能相关」:问用户缩小范围,比全读便宜得多。
- 关键前提存在歧义(如两个同名实现、两个相似入口):问清楚再下结论,避免基于错误前提给出长篇分析。

---

## 5. 交付前自检

- [ ] 每条结论都能指到具体「文件:行号」?
- [ ] 回复里有没有转述大段代码?删掉。
- [ ] 有没有读了却没用上的文件?下次先用 grep 收敛。
- [ ] 关键结论是否已写进 MEMORY.md?
- [ ] 是否区分了「确证」与「推测」?推测要明确标注。
`,
}

// ensureBuiltinSkills 确保内置技能已落地到默认 skill 目录(仅文件不存在时创建)。
// 在 startup 时调用;失败只记日志,不阻断启动。
func ensureBuiltinSkills() {
	ensureBuiltinSkillsIn(defaultSkillDir())
}

// ensureBuiltinSkillsIn 把内置技能写入指定 skill 根目录(root 为空则跳过);
// 拆分出带参版本便于测试用临时目录验证。
func ensureBuiltinSkillsIn(root string) {
	if root == "" {
		return
	}
	for name, content := range builtinSkills {
		path := filepath.Join(root, name, "SKILL.md")
		if _, err := os.Stat(path); err == nil {
			continue // 已存在(可能被用户编辑过),不覆盖
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			log.Printf("创建内置技能目录失败 %s: %v", filepath.Dir(path), err)
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			log.Printf("写入内置技能失败 %s: %v", path, err)
		}
	}
}

// skillRoots 返回全部 skill 扫描目录,按优先级从低到高排列:
// 默认目录(AppData,永远扫描) → 用户添加的目录 → 工作区 skills 目录。
// scanSkills 按此顺序扫描,同名 skill 后者覆盖前者(工作区 > 用户 > 默认)。
func skillRoots(cfg Settings, ws string) []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	add(defaultSkillDir()) // 默认目录永远扫描,优先级最低
	for _, d := range cfg.SkillDirs {
		add(d)
	}
	if ws != "" {
		add(filepath.Join(ws, "skills"))
	}
	return dirs
}

// skillSourceOf 判断扫描目录的来源
func skillSourceOf(root, ws string) string {
	if root == defaultSkillDir() {
		return "default"
	}
	if ws != "" && root == filepath.Join(ws, "skills") {
		return "workspace"
	}
	return "user"
}

// scanSkills 扫描全部 skill 目录,返回解析出的 skill 列表。
// 同名 skill 按优先级覆盖:工作区 > 用户目录 > 默认目录(后扫的覆盖先扫的);
// cfg.DisabledSkills 中的技能名被过滤(设置界面可停用,不再注入索引/可加载)。
func scanSkills(cfg Settings, ws string) []Skill {
	disabled := map[string]bool{}
	for _, n := range cfg.DisabledSkills {
		disabled[strings.TrimSpace(n)] = true
	}
	byName := map[string]Skill{}
	for _, root := range skillRoots(cfg, ws) {
		src := skillSourceOf(root, ws)
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			path := filepath.Join(root, e.Name(), "SKILL.md")
			if _, err := os.Stat(path); err != nil {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			name, desc := parseSkillFrontmatter(string(data), e.Name())
			if name == "" {
				continue
			}
			// 同名覆盖:后面(高优先级)覆盖前面
			byName[name] = Skill{Name: name, Description: desc, Path: path, Dir: e.Name(), Source: src}
		}
	}
	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		if disabled[s.Name] {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// parseSkillFrontmatter 解析 SKILL.md 开头 --- frontmatter ---(yaml 简化解析:name/description)
func parseSkillFrontmatter(content, fallback string) (name, desc string) {
	name = strings.TrimSpace(fallback)
	body := content
	if strings.HasPrefix(strings.TrimSpace(content), "---") {
		rest := strings.TrimSpace(content)[3:]
		if i := strings.Index(rest, "---"); i >= 0 {
			fm := rest[:i]
			body = rest[i+3:]
			for _, line := range strings.Split(fm, "\n") {
				line = strings.TrimSpace(line)
				key, val, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				val = strings.Trim(strings.TrimSpace(val), `"'`)
				switch strings.TrimSpace(key) {
				case "name":
					if val != "" {
						name = val
					}
				case "description":
					desc = val
				}
			}
		}
	}
	_ = body
	if desc == "" {
		// 回退:取正文第一行
		for _, ln := range strings.Split(body, "\n") {
			ln = strings.TrimSpace(ln)
			if ln != "" && !strings.HasPrefix(ln, "#") {
				desc = truncate(ln, 100)
				break
			}
		}
	}
	return strings.TrimSpace(name), strings.TrimSpace(desc)
}

// maxSkillIndexRunes skill 索引注入 system prompt 的长度上限(rune):
// 参考 reasonix 的 IndexMaxChars=4000,防止 skill 过多时前缀膨胀伤害缓存预算
const maxSkillIndexRunes = 4000

// skillIndexText 生成注入 system prompt 的 skill 索引段(一行式:名 + 描述,
// 正文永不进前缀,按需 use_skill 加载)。总长度超过 maxSkillIndexRunes 时截断。
func skillIndexText(cfg Settings, ws string) string {
	skills := scanSkills(cfg, ws)
	if len(skills) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 可用技能(Skill)\n以下技能已就绪,需要时用 use_skill 工具加载正文:\n")
	for _, s := range skills {
		line := "- " + s.Name
		if s.Description != "" {
			line += ": " + s.Description
		}
		if sb.Len()+len([]rune(line))+1 > maxSkillIndexRunes {
			sb.WriteString("- …(更多技能未列出,可直接 use_skill 尝试名称)\n")
			return sb.String()
		}
		sb.WriteString(line)
		sb.WriteString("\n")
	}
	return sb.String()
}

// loadSkillBody 读取 skill 正文(去掉 frontmatter)
func loadSkillBody(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	content := string(data)
	if strings.HasPrefix(strings.TrimSpace(content), "---") {
		rest := strings.TrimSpace(content)[3:]
		if i := strings.Index(rest, "---"); i >= 0 {
			return strings.TrimSpace(rest[i+3:])
		}
	}
	return content
}

/* ---------------- use_skill 工具 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "use_skill",
		Description: "加载一个技能(Skill)的完整正文到当前回合。先看 system prompt 中的技能索引决定用哪个。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"skill": { "type": "string", "description": "技能名(与 system prompt 索引中的名称一致)" }
			},
			"required": ["skill"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Skill string `json:"skill"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			name := strings.TrimSpace(p.Skill)
			host := agent.HostFrom(ctx)
			body, err := host.LoadSkill(ctx, name, ctxWorkspace(ctx))
			if err != nil {
				return "", err
			}
			return "技能 " + name + " 的完整指引:\n\n" + body, nil
		},
	})
}

/* ---------------- 前端接口 ---------------- */

// DefaultSkillDir 返回默认技能目录(%AppData%\bee\skills,始终参与扫描)
func (a *App) DefaultSkillDir() string {
	return defaultSkillDir()
}

// ListSkills 返回当前已扫描到的全部技能(设置界面用;无工作区上下文,只扫默认+用户目录)
func (a *App) ListSkills() []Skill {
	return scanSkills(a.loadSettings(), "")
}

// AddSkillDir 添加一个技能目录
func (a *App) AddSkillDir(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("目录不能为空")
	}
	cfg := a.loadSettings()
	for _, d := range cfg.SkillDirs {
		if d == dir {
			return nil // 已存在,幂等
		}
	}
	cfg.SkillDirs = append(cfg.SkillDirs, dir)
	return a.SaveConfig(cfg)
}

// RemoveSkillDir 移除一个技能目录
func (a *App) RemoveSkillDir(dir string) error {
	cfg := a.loadSettings()
	var kept []string
	for _, d := range cfg.SkillDirs {
		if d != dir {
			kept = append(kept, d)
		}
	}
	cfg.SkillDirs = kept
	return a.SaveConfig(cfg)
}
