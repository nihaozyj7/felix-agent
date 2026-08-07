package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

// defaultSkillDir 默认 skill 目录 %AppData%\nyaachat\skills
func defaultSkillDir() string {
	base, err := appDataDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "skills")
	_ = os.MkdirAll(dir, 0o755)
	return dir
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
			cfg := loadSettingsForCtx(ctx)
			ws := ctxWorkspace(ctx)
			for _, s := range scanSkills(cfg, ws) {
				if s.Name == name {
					body := loadSkillBody(s.Path)
					if body == "" {
						return "", fmt.Errorf("技能 %s 正文为空", name)
					}
					return "技能 " + name + " 的完整指引:\n\n" + body, nil
				}
			}
			return "", fmt.Errorf("未找到技能 %q,可用的技能见 system prompt 索引", name)
		},
	})
}

// loadSettingsForCtx 供工具层在无 App 时读取设置(use_skill 需要技能目录配置)
func loadSettingsForCtx(ctx context.Context) Settings {
	if a, ok := ctx.Value(agentCtxKey("app")).(*App); ok && a != nil {
		return a.loadSettings()
	}
	return defaultSettings()
}

/* ---------------- 前端接口 ---------------- */

// DefaultSkillDir 返回默认技能目录(%AppData%\nyaachat\skills,始终参与扫描)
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
