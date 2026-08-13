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
// description 写强触发词,模型在编程任务时会主动 use_skill 加载正文。
var builtinSkills = map[string]string{
	"coding": `---
name: coding
description: 编程工作流指导。当需要编写、修改、调试代码,或进行构建/测试等软件开发任务时,务必先用 use_skill 加载本技能。
---
# 编程工作流指导

编写/修改代码时遵循以下流程,可显著减少返工与错误。

## 1. 先探索,后动手
- 用 ls / glob / grep / read 摸清项目结构、相关文件与现有约定(命名、风格、依赖),不要凭空假设。
- 修改前先用 read 确认目标文件的当前内容与上下文。

## 2. 小步修改
- 优先用 edit_files 做精确的局部替换;仅在新建文件时用 write_files。
- 不要为了改几行而整文件重写(容易引入无关改动、丢失原有内容)。
- edit_files 的 old 必须与原文精确匹配(含换行用 \n),否则会报错;不确定就先 read 确认。

## 3. 每步验证
- 每改完一处,立即用 run_command 编译/测试/静态检查验证,确认无误再继续:
  - Go: go test ./... 、go vet ./... 、go build ./...
  - 前端: cd frontend && npm run build(含类型检查)
  - 其他: 按项目实际的构建/测试命令
- 不要攒一堆改动最后才一起验证,出错时难以定位。

## 4. 任务计划与签收(复杂任务必须)
- 代码/需求复杂时,先把目标拆成可验证的步骤清单,用 write_files 写入工作区 plan.md,每项一行 "- [ ] 步骤描述"。
- 一次只专注一个步骤,完成并验证后再做下一个,不要跳过。
- 每完成一步,立即用 edit_files 把该行 "- [ ]" 改为 "- [x]"(签收),防止错漏功能。
- 直到清单所有项都签收(全部 "- [x]")才算完成;全部签收后用 run_command 删除 plan.md(Windows 用 del plan.md,Linux/macOS 用 rm -f plan.md)。

## 5. 出错处理
- 先读报错输出定位根因,再针对性修改;不要盲目重试同样的做法。
- 报错含文件路径与行号时,用 read 定位到具体位置再改。

## 6. run_command 规范
- purpose(目的)与 impact(后果)必填;timeout 按命令耗时合理设置(编译/测试等长命令给足时间,上限 1800 秒)。
- 高危/破坏性命令(删除、覆盖、全局安装)先向用户说明影响。

## 7. 记录进展(写入记忆)
- 完成一次编程任务后,用 remember 工具(scope=project)把本次做了什么、改了哪些文件、关键决策写入工作区记忆 MEMORY.md,方便后续轮次续接上下文、避免重复劳动。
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
