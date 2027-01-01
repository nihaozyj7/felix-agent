package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"felix/agent"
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
	Dir         string `json:"dir"`         // skill 目录(相对技能根;子技能形如 coding/new-project)
	Parent      string `json:"parent"`      // 父技能目录名;一级技能为空
	Source      string `json:"source"`      // "default"(AppData) | "user"(用户目录) | "workspace"(工作区)
}

// defaultSkillDir 默认 skill 目录 %AppData%\Felix\skills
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

//go:embed assets/skills
var builtinSkillAssets embed.FS

// builtinSkills 内置技能表:目录名 → SKILL.md 完整内容(frontmatter + 正文)。
// 内容来自 assets/skills/<名称>/SKILL.md,经 //go:embed 随二进制分发;
// 落地规则见 writeBuiltinFile:未编辑过的旧版会被升级,用户编辑过的一律保留;
// 用户删除该目录后,下次启动恢复默认内容。修改默认内容请直接编辑 assets/skills/ 下的文件。
//
// builtinSkillExtras 是同一技能目录下的附属资源(如 coding/ANALYSIS.md):
// 不参与技能索引、也不会被 use_skill 加载,只在正文用 {{SKILL_DIR}} 引用后按需 read。
//
// 注:原 explore(代码库探索纪律)已**退役**——promptlab 实测(见 docs/promptlab/README.md)
// 显示 use_skill 按需加载要多一次完整往返(约 4k token),而同样纪律常驻 system prompt
// 只需正文 token × 轮数;常驻后若仍保留技能,实测 prompt tokens +2.5%、首动作合规率
// 从 100% 掉到 50%(一半会话把首个动作花在 use_skill 上)。故纪律已并入提示词文件
// 的 base 片段(常驻 system prompt),技能本体按文本摘要做退役清理。
var builtinSkills, builtinSkillExtras = loadBuiltinSkills()

// loadBuiltinSkills 从嵌入资源装载全部内置技能;单个文件读取失败只记日志不阻断。
// 目录结构约定为 assets/skills/<技能名>/<文件名>:SKILL.md 是正文,其余是附属资源。
// 扫描机制仍支持一层子技能(assets/skills/<技能名>/<子技能名>/SKILL.md),
// 当前内置技能均为独立一级技能。
// 表里的 key 统一用相对路径。
func loadBuiltinSkills() (map[string]string, map[string]map[string][]byte) {
	skills := map[string]string{}
	extras := map[string]map[string][]byte{}
	err := fs.WalkDir(builtinSkillAssets, "assets/skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, relErr := filepath.Rel("assets/skills", p)
		if relErr != nil {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 2 || len(parts) > 3 {
			return nil // 只认 <技能名>/<文件> 与 <技能名>/<子技能>/<文件>
		}
		data, readErr := builtinSkillAssets.ReadFile(p)
		if readErr != nil {
			log.Printf("读取内置技能资源失败 %s: %v", p, readErr)
			return nil
		}
		name := strings.Join(parts[:len(parts)-1], "/")
		file := parts[len(parts)-1]
		if strings.EqualFold(file, "SKILL.md") {
			skills[name] = string(data)
			return nil
		}
		if extras[name] == nil {
			extras[name] = map[string][]byte{}
		}
		extras[name][file] = data
		return nil
	})
	if err != nil {
		log.Printf("读取内置技能资源失败: %v", err)
	}
	return skills, extras
}

// skillTextHash 技能文本的内容摘要,是「这份文件还是不是应用当初写出的那一版」的唯一判据。
//
// 为什么用摘要而不是存历史正文原文:改一次内置正文就要把被替换的旧正文整份留在代码里,
// 越攒越大、还容易被人顺手改;摘要只有 64 个十六进制字符,历史版本可以无限追加。
// 语义与旧的「和某份历史正文逐字相等」完全等价——同样先按 sameSkillText 归一化
// (统一换行、去首尾空白),再取 sha256。
func skillTextHash(s string) string {
	sum := sha256.Sum256([]byte(sameSkillText(s)))
	return hex.EncodeToString(sum[:])
}

// builtinSkillLegacyHashes 内置技能正文的历史版本摘要:技能名 → 曾由本应用自动写出的正文的
// skillTextHash 列表。
//
// 用途:让「内置正文升级」能到达老用户。writeBuiltinFile 只在磁盘内容的摘要等于某个历史
// 版本(即用户从未编辑)时才覆盖为新版;用户改过的一律保留原样。
//
// 维护约定:每次修改 assets/skills/<名称>/SKILL.md 时,把被替换掉的旧正文的
// skillTextHash 追加到对应切片(旧的在前),否则老用户本机那份会永远停在旧版。
// 取摘要的办法见内置技能相关测试(会打印当前正文摘要)。
var builtinSkillLegacyHashes = map[string][]string{
	"felix-help": {
		"55af0852b28cd9f2c44537fd1d87400eff2b946386b8425540951d63c7e5a3a4",
		"3f3c415b47aa5f37496b744d033dcffd591cfb15c1fdefd6fc9cf483acf559c8",
	},
	// 两个技能各登记 1 份历史摘要:「精简内置技能，按任务影响面探索和验证」(59414f6) 之前那一版。
	// 现在这两份是首次落地以来的第 2 版,之后再改正文就把当前版摘要追加在后面。
	"new-project": {
		"09999dc5cb6867f9d31440552c4e69b9eda190c07d962b687ce91502a5295888",
	},
	"existing-project": {
		"faa681c1280d444be513468f533c1552c9f60bb8330536b8bd7109e10f71a75e",
	},
}

// retiredBuiltinSkillHashes 已退役的内置技能:技能名 → 曾由应用自动写入的历史正文的摘要列表。
//
// 退役不等于「用户手里的文件凭空消失」:清理规则是仅当磁盘内容的摘要命中某个历史版本
// (即用户从未编辑)时才删除该技能目录;用户改动过的一律保留,并可在设置界面手动停用。
//
// 退役记录:
//   - explore 的退役理由见 builtinSkills 上方注释与 docs/promptlab/README.md:
//     纪律已常驻 system prompt,再用 use_skill 加载属于重复计费。
//   - coding 已拆分为 new-project / existing-project 两个独立技能,plan.md 约定迁入
//     plan 工具;历史上写出过的 9 份正文(含用户手改后仍被本应用收录的 V2Edited)全部登记在此,
//     未编辑过的旧 coding 目录(含旧子技能与 ANALYSIS.md)会被整体清理。
//   - video 已退役(用户要求):视频制作交给第三方技能更灵活,不再内置;3 份历史正文的
//     摘要如下。
var retiredBuiltinSkillHashes = map[string][]string{
	"explore": {"827b2f528b1ed75d2b87ac7684544a1e4e82cf5239bdb0fa323d1db257515f88"},
	"coding": {
		"b2445df99a9061513c2d51ea36564267948f7d642cdad535150cf43b2fceb38a", // V1 初版
		"b4cfff00edf9f49ef7987f900ea9dbd423cbb741ba9dcf04bc32044e3dc59942", // V2 需求登记循环
		"09ac83c65c02a13d81eb637aae8a1b0ef62e455945f6283e106c0bc04b978be6", // V3 加最小实现阶梯
		"3dcd1b595c54db94e33f9423c4a6c8f1831917f6c086050b4c7afd85927a9caa", // V4 分项目类型
		"aff3ccc8ed1e06e3e101574300cde1752e764c33a2a900ad4ed74e0055b23c30", // V2Edited 用户手改版
		"f24b059e0f36c5cb02d626265e37f11872e21f911556513398ba55d317f0fdb5", // V5 拆子技能
		"dcdf7e8e4b2d1ca4246e45bd416ce89b769031f550b400ead763a5d03188388b", // V6 验证两档化
		"4b60a7efd781558474412b4c47ff4b9c155f0fddf7f1d143a4ee60f2e7e52efa", // V7 收尾自动删 plan
		"577c30d70cabdaed4328357b4f80e319eb2a766190b9c1e7d75f30accecdc613", // V8 退役前最后一份
	},
	"video": {
		"f6978acda5869340cfcaf0a07eb8889656c53f378893b63edf19a248a0665562",
		"0c7c3979df1b048cd78beb3239c9d13d5c76468e19486c11560c2da7d873841f",
		"6ae09822527f13592b9b566889b6612e1c05b3334ceff78321f126198e47ec65",
	},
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
		dir := filepath.Join(root, filepath.FromSlash(name))
		writeBuiltinFile(filepath.Join(dir, "SKILL.md"), []byte(content), builtinSkillLegacyHashes[name])
		for file, data := range builtinSkillExtras[name] {
			writeBuiltinFile(filepath.Join(dir, file), data, nil)
		}
	}
	retireBuiltinSkillsIn(root)
}

// writeBuiltinFile 落地一个内置文件:
//   - 不存在 → 创建;
//   - 存在且内容与当前内置一致 → 跳过;
//   - 存在且内容摘要等于某个历史内置版本(用户从未编辑)→ 升级为新版;
//   - 其余 → 保留用户内容,不覆盖。
//
// 落盘走 atomicWriteFile:半截 SKILL.md 会被技能索引当成用户改过的正文原样读走。
//
// 第三个分支是「内置正文改了但对老用户不生效」的解法:历史版本摘要记在
// builtinSkillLegacyHashes 里,只要磁盘内容命中某个历史摘要就说明用户没动过,可以升级。
func writeBuiltinFile(path string, data []byte, legacyHashes []string) {
	if cur, err := os.ReadFile(path); err == nil {
		current := skillTextHash(string(cur))
		if current == skillTextHash(string(data)) {
			return // 已是最新
		}
		if !matchesSkillHash(current, legacyHashes) {
			return // 用户编辑过,尊重原样
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("创建内置技能目录失败 %s: %v", filepath.Dir(path), err)
		return
	}
	if err := atomicWriteFile(path, data, 0o644); err != nil {
		log.Printf("写入内置技能失败 %s: %v", path, err)
	}
}

// sameSkillText 归一化用于比较的正文:统一换行并去掉首尾空白,
// 避免末尾换行 / CRLF 差异把「用户未编辑」误判成「用户改过」。
func sameSkillText(s string) string {
	return strings.TrimSpace(normalizeEOL(s))
}

// retireBuiltinSkillsIn 清理已退役的内置技能:仅当磁盘内容的摘要命中某个历史版本
// (用户从未编辑)时删除其目录,避免残留技能继续占用索引、诱导模型多跑一次 use_skill。
// 用户编辑过的内容一律保留。
func retireBuiltinSkillsIn(root string) {
	retireBuiltinSkillsFrom(root, retiredBuiltinSkillHashes)
}

// retireBuiltinSkillsFrom 按给定的「技能名 → 历史摘要」表做退役清理
// (带参以便测试用合成摘要验证机制)。
func retireBuiltinSkillsFrom(root string, legacy map[string][]string) {
	if root == "" {
		return
	}
	for name, hashes := range legacy {
		dir := filepath.Join(root, name)
		path := filepath.Join(dir, "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue // 不存在:无需清理
		}
		if !matchesSkillHash(skillTextHash(string(data)), hashes) {
			continue // 用户编辑过,保留
		}
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("清理已退役技能失败 %s: %v", dir, err)
			continue
		}
		log.Printf("已退役内置技能 %s", name)
	}
}

// matchesSkillHash 判断文本摘要是否命中某个历史版本摘要。
func matchesSkillHash(hash string, legacyHashes []string) bool {
	for _, old := range legacyHashes {
		if hash == old {
			return true
		}
	}
	return false
}

// isSkillHashHex 校验一个摘要是不是 skillTextHash 的规范输出(64 位小写十六进制)。
// 历史摘要表是手写维护的,写成大写/少一位就会静默永不命中,测试用这个先兜一层。
func isSkillHashHex(h string) bool {
	if len(h) != sha256.Size*2 {
		return false
	}
	for _, c := range h {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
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
// 支持一层子技能:除 <root>/<技能名>/SKILL.md 外,还扫 <root>/<技能名>/<子技能名>/SKILL.md,
// 子技能登记 Parent(父目录名),索引里缩进挂在父技能下——父技能是通用纪律、
// 子技能是按情境细分的指引(如 coding → new-project / existing-project)。
// 同名 skill 按优先级覆盖:工作区 > 用户目录 > 默认目录(后扫的覆盖先扫的)。
// 停用的技能(cfg.DisabledSkills)照样返回:停用只表示「不注入 system prompt 索引、
// 不让模型 use_skill 加载」,设置界面仍要能看到它并重新启用。
func scanSkills(cfg Settings, ws string) []Skill {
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
			scanSkillDir(root, e.Name(), "", src, byName)
			subs, err := os.ReadDir(filepath.Join(root, e.Name()))
			if err != nil {
				continue
			}
			for _, sub := range subs {
				if !sub.IsDir() {
					continue
				}
				scanSkillDir(root, e.Name(), sub.Name(), src, byName)
			}
		}
	}
	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return skillSortKey(out[i]) < skillSortKey(out[j]) })
	return out
}

// scanSkillDir 读取并登记一个技能目录(sub 为空表示一级技能,非空表示父目录下的子技能)。
func scanSkillDir(root, parent, sub, src string, byName map[string]Skill) {
	dirName := parent
	fallback := parent
	if sub != "" {
		dirName = parent + "/" + sub
		fallback = sub
	}
	path := filepath.Join(root, filepath.FromSlash(dirName), "SKILL.md")
	if _, err := os.Stat(path); err != nil {
		return // 不是技能目录(如只有子技能的容器目录)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	name, desc := parseSkillFrontmatter(string(data), fallback)
	if name == "" {
		return
	}
	s := Skill{Name: name, Description: desc, Path: path, Dir: dirName, Source: src}
	if sub != "" {
		s.Parent = parent
	}
	byName[name] = s // 同名覆盖:后扫的(高优先级)覆盖先扫的
}

// skillSortKey 排序键:父技能与其子技能相邻且父在前,其余按名称。
func skillSortKey(s Skill) string {
	first := s.Parent
	if first == "" {
		first = s.Name
	}
	return first + "\x00" + s.Name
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

// disabledSkillSet 把设置里的停用技能名列表转成集合(scanSkills 不按它过滤,
// 只有「注入索引」与「use_skill 加载」两处消费它)。
func disabledSkillSet(cfg Settings) map[string]bool {
	set := make(map[string]bool, len(cfg.DisabledSkills))
	for _, n := range cfg.DisabledSkills {
		if n = strings.TrimSpace(n); n != "" {
			set[n] = true
		}
	}
	return set
}

// skillIndexText 生成注入 system prompt 的 skill 索引段(一行式:名 + 描述,
// 正文永不进前缀,按需 use_skill 加载)。停用的技能不进索引;总长度超过
// maxSkillIndexRunes 时截断。
func skillIndexText(cfg Settings, ws string) string {
	disabled := disabledSkillSet(cfg)
	var skills []Skill
	for _, s := range scanSkills(cfg, ws) {
		if !disabled[s.Name] {
			skills = append(skills, s)
		}
	}
	if len(skills) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 可用技能(Skill)\n以下技能已就绪,需要时用 use_skill 工具加载正文:\n")
	for _, s := range skills {
		line := "- " + s.Name
		if s.Parent != "" {
			line = "  - " + s.Name + "(" + s.Parent + " 的子技能)"
		}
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

// loadSkillBody 读取 skill 正文(去掉 frontmatter),并把 {{SKILL_DIR}} 展开成该技能
// 所在目录的绝对路径。这样正文可以引用同目录的附属文件(如 ANALYSIS.md),
// 源文件仍保持路径无关、可随二进制分发到任意机器。
func loadSkillBody(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	content := string(data)
	if strings.HasPrefix(strings.TrimSpace(content), "---") {
		rest := strings.TrimSpace(content)[3:]
		if i := strings.Index(rest, "---"); i >= 0 {
			content = strings.TrimSpace(rest[i+3:])
		}
	}
	return strings.ReplaceAll(content, "{{SKILL_DIR}}", filepath.ToSlash(filepath.Dir(path)))
}

/* ---------------- use_skill 工具 ---------------- */

func init() {
	registerTool(&Tool{
		Name:     "use_skill",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"skill": { "type": "string", "description": "技能名(与 system prompt 索引中的名称一致;子技能直接写其名称,如 new-project)" }
			},
			"required": ["skill"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Skill string `json:"skill"`
			}
			if err := decodeToolArgs(args, &p); err != nil {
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

// DefaultSkillDir 返回默认技能目录(%AppData%\Felix\skills,始终参与扫描)
func (a *App) DefaultSkillDir() string {
	return defaultSkillDir()
}

// ListSkills 返回当前已扫描到的全部技能(设置界面用;无工作区上下文,只扫默认+用户目录)
func (a *App) ListSkills() []Skill {
	return scanSkills(a.loadSettings(), "")
}
