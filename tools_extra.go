package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

/* ================= 增强工具(参考 reasonix 工具面按轻量定位裁剪) =================
 *
 * 借鉴 reasonix 内置工具中性价比最高的四项,补充现有工具面的短板:
 *   - glob:按模式找文件(支持 ** 递归),补充 list_dir 不递归、摸结构要逐层翻的问题
 *   - multi_edit:一次调用内原子应用多处文本替换,全部成功才写盘,减少模型往返轮数
 *   - delete_range:按起止行锚删除连续段落,锚只需唯一匹配一行,大段内容不必进上下文
 *   - move_file:工作区内移动/重命名文件(源与目标均限工作区,防止破坏外部文件)
 *
 * 安全模型与现有工具一致:写入类目标一律经 secureWriteTarget 校验(工作区所有权)。
 */

// applyReplace 在 content 上应用一次精确文本替换,返回替换后的内容与替换次数。
// 供 replace_in_file 与 multi_edit 共用:
//   - old 为空报错;
//   - 未找到报错(提示确认原文精确匹配);
//   - 多处匹配且未指定 replaceAll 报错(提示传 true 或提供更长 old 唯一定位)。
func applyReplace(content, old, new string, replaceAll bool) (string, int, error) {
	if old == "" {
		return "", 0, fmt.Errorf("old(要替换的原文)不能为空")
	}
	count := strings.Count(content, old)
	if count == 0 {
		return "", 0, fmt.Errorf("未找到要替换的内容(请确认原文精确匹配)")
	}
	if count > 1 && !replaceAll {
		return "", 0, fmt.Errorf("找到 %d 处匹配,请传 replace_all:true 全部替换,或提供更长的 old 片段以唯一定位", count)
	}
	return strings.ReplaceAll(content, old, new), count, nil
}

/* ---------------- glob:按模式找文件 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "glob",
		Description: "按 glob 模式递归查找文件/目录(支持 * ? [] 与 ** 递归通配,如 \"**/*.go\"、\"docs/**\")。路径相对 dir(默认工作区根目录);自动跳过 .git/node_modules 等目录;返回最多 200 条,目录带 / 后缀。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"pattern": { "type": "string", "description": "glob 模式,** 匹配任意层目录,如 \"**/*.go\"" },
				"dir": { "type": "string", "description": "搜索根目录;支持相对路径(相对当前对话工作区,如 \"docs\" 或 \"./docs\")或绝对路径;留空表示工作区根目录" }
			},
			"required": ["pattern"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Pattern string `json:"pattern"`
				Dir     string `json:"dir"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Pattern) == "" {
				return "", fmt.Errorf("pattern 不能为空")
			}
			dir := p.Dir
			if strings.TrimSpace(dir) == "" {
				dir = ctxWorkspace(ctx)
				if dir == "" {
					return "", fmt.Errorf("缺少 dir 且当前对话无工作区")
				}
			} else {
				/* 相对路径(裸文件名 / ./ 前缀)一律锚定当前对话工作区;绝对路径原样 */
				var rerr error
				dir, rerr = resolveInWorkspace(ctx, dir)
				if rerr != nil {
					return "", rerr
				}
			}
			pat := normalizeGlobPattern(p.Pattern)
			const maxHits = 200
			var out []string
			truncated := false
			err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					// 跳过 .git / node_modules 等目录,不进入遍历(与 grep 一致)
					if p != dir && isSkipDir(d.Name()) {
						return filepath.SkipDir
					}
				}
				if len(out) >= maxHits {
					truncated = true
					return filepath.SkipAll
				}
				rel, rerr := filepath.Rel(dir, p)
				if rerr != nil || rel == "." {
					return nil
				}
				rel = filepath.ToSlash(rel)
				if !globMatch(pat, rel) {
					return nil
				}
				if d.IsDir() {
					out = append(out, rel+"/")
				} else {
					out = append(out, rel)
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			if len(out) == 0 {
				return "未找到匹配", nil
			}
			sort.Strings(out)
			s := fmt.Sprintf("共 %d 条匹配:\n%s", len(out), strings.Join(out, "\n"))
			if truncated {
				s += "\n…(已省略更多匹配)"
			}
			return s, nil
		},
	})
}

// normalizeGlobPattern 归一化用户输入的 glob 模式:反斜杠转正斜杠,去首尾斜杠。
func normalizeGlobPattern(p string) string {
	return strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
}

// globMatch 判断相对路径 name 是否匹配 glob 模式 pattern(按 / 分段递归匹配,
// ** 段匹配零个或多个路径段;其余段用 path.Match 支持 * ? [])。
func globMatch(pattern, name string) bool {
	pp := strings.Split(strings.Trim(pattern, "/"), "/")
	np := strings.Split(strings.Trim(name, "/"), "/")
	var rec func(pi, ni int) bool
	rec = func(pi, ni int) bool {
		if pi == len(pp) {
			return ni == len(np)
		}
		if pp[pi] == "**" {
			for k := ni; k <= len(np); k++ {
				if rec(pi+1, k) {
					return true
				}
			}
			return false
		}
		if ni >= len(np) {
			return false
		}
		ok, err := path.Match(pp[pi], np[ni])
		if err != nil {
			return false
		}
		return ok && rec(pi+1, ni+1)
	}
	return rec(0, 0)
}

/* ---------------- multi_edit:原子多编辑 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "multi_edit",
		Description: "对同一文件在一次调用内原子应用多处文本替换(按序执行,全部成功才写盘;任一失败则整个文件保持不变)。每处替换的 old 必须精确匹配原文;一处 old 出现多次时需传 replace_all:true 否则报错;new 留空表示删除该片段。适合一次改多处,省去多次 replace_in_file 往返。仅限工作区内文件。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区)或工作区内绝对路径" },
				"edits": {
					"type": "array",
					"items": {
						"type": "object",
						"properties": {
							"old": { "type": "string", "description": "要被替换的原文(必须精确匹配,含换行用 \\n)" },
							"new": { "type": "string", "description": "替换成的新内容;留空表示删除该片段" },
							"replace_all": { "type": "boolean", "description": "可选:是否替换所有匹配处;默认 false 只允许唯一一处" }
						},
						"required": ["old"]
					},
					"description": "按序应用的替换列表,至少 1 项"
				}
			},
			"required": ["path", "edits"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path  string `json:"path"`
				Edits []struct {
					Old        string `json:"old"`
					New        string `json:"new"`
					ReplaceAll bool   `json:"replace_all"`
				} `json:"edits"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, _, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			if len(p.Edits) == 0 {
				return "", fmt.Errorf("edits 至少需要 1 项")
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", fmt.Errorf("无法访问 %s: %v", p.Path, err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,multi_edit 只支持文件", p.Path)
			}
			if info.Size() > 2<<20 {
				return "", fmt.Errorf("文件过大(超过 2MB),请改用 run_command 或分片处理")
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			// 在内存副本上按序应用全部替换;任一失败即返回,文件保持原样(原子性)
			content := string(data)
			total := 0
			for i, e := range p.Edits {
				replaced, count, aerr := applyReplace(content, e.Old, e.New, e.ReplaceAll)
				if aerr != nil {
					return "", fmt.Errorf("第 %d 项编辑失败(%s): %v", i+1, p.Path, aerr)
				}
				content = replaced
				total += count
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				return "", err
			}
			noteChangedFile(ctx, full)
			return fmt.Sprintf("已应用 %d 项编辑(共替换 %d 处),文件 %s", len(p.Edits), total, p.Path), nil
		},
	})
}

/* ---------------- delete_range:行锚删除 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "delete_range",
		Description: "删除文件中由起始/结束锚点界定的连续行段。锚点为整行精确文本,每个锚必须唯一匹配文件中的一行。默认连同锚行一起删除(inclusive=true);传 inclusive=false 则保留两个锚行、只删中间内容。适合删除大段代码/文本而无需把整段内容传入上下文。仅限工作区内文件。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区)或工作区内绝对路径" },
				"start_anchor": { "type": "string", "description": "删除区间起始行的整行文本(必须与文件中某一行完全一致且唯一)" },
				"end_anchor": { "type": "string", "description": "删除区间结束行的整行文本(必须与文件中某一行完全一致且唯一,须位于 start_anchor 之后)" },
				"inclusive": { "type": "boolean", "description": "可选:是否包含两个锚行,默认 true;false 表示保留锚行只删中间" }
			},
			"required": ["path", "start_anchor", "end_anchor"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path        string `json:"path"`
				StartAnchor string `json:"start_anchor"`
				EndAnchor   string `json:"end_anchor"`
				Inclusive   *bool  `json:"inclusive"` // 指针:未传 = 默认 true(连同锚行删除)
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, _, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			if p.StartAnchor == "" || p.EndAnchor == "" {
				return "", fmt.Errorf("start_anchor 与 end_anchor 不能为空")
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", fmt.Errorf("无法访问 %s: %v", p.Path, err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,delete_range 只支持文件", p.Path)
			}
			if info.Size() > 2<<20 {
				return "", fmt.Errorf("文件过大(超过 2MB),请改用 run_command 或分片处理")
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			lines := strings.Split(string(data), "\n")
			total := len(lines)
			if total > 0 && lines[total-1] == "" {
				total-- // 文件以 \n 结尾时 split 多出空串,不算行
			}
			// 锚定位:整行(去行尾 \r)与锚完全一致,且必须唯一
			sIdx, eIdx := -1, -1
			for i := 0; i < total; i++ {
				line := strings.TrimSuffix(lines[i], "\r")
				if line == p.StartAnchor {
					if sIdx != -1 {
						return "", fmt.Errorf("start_anchor 匹配到多行,请提供更具体的行文本")
					}
					sIdx = i
				}
				if line == p.EndAnchor {
					if eIdx != -1 {
						return "", fmt.Errorf("end_anchor 匹配到多行,请提供更具体的行文本")
					}
					eIdx = i
				}
			}
			if sIdx == -1 {
				return "", fmt.Errorf("未找到 start_anchor 所在行: %q", truncate(p.StartAnchor, 40))
			}
			if eIdx == -1 {
				return "", fmt.Errorf("未找到 end_anchor 所在行: %q", truncate(p.EndAnchor, 40))
			}
			if sIdx > eIdx {
				return "", fmt.Errorf("start_anchor 所在行(%d)在 end_anchor(%d)之后,无法删除", sIdx+1, eIdx+1)
			}
			if p.Inclusive != nil && !*p.Inclusive {
				// 保留两个锚行:只删中间
				if sIdx+1 >= eIdx {
					return "", fmt.Errorf("两锚行相邻,中间没有可删除的内容(或传 inclusive:true 连同锚行一起删除)")
				}
				sIdx++
				eIdx--
			}
			removed := eIdx - sIdx + 1
			var kept []string
			kept = append(kept, lines[:sIdx]...)
			kept = append(kept, lines[eIdx+1:]...)
			newContent := strings.Join(kept, "\n")
			if err := os.WriteFile(full, []byte(newContent), 0o644); err != nil {
				return "", err
			}
			noteChangedFile(ctx, full)
			return fmt.Sprintf("已删除第 %d-%d 行(共 %d 行);剩余 %d 行:\n- %d | %s\n- %d | %s",
				sIdx+1, eIdx+1, removed, total-removed,
				sIdx+1, truncate(lines[sIdx], 60), eIdx+1, truncate(lines[eIdx], 60)), nil
		},
	})
}

/* ---------------- move_file:工作区内移动/重命名 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "move_file",
		Description: "移动/重命名工作区内的文件(源与目标都必须在当前对话工作区内;目标已存在时拒绝覆盖;目标父目录自动创建)。用于整理文件:归档、改名、调整目录结构。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"source_path": { "type": "string", "description": "源文件路径(相对工作区或绝对路径,必须位于工作区内)" },
				"destination_path": { "type": "string", "description": "目标路径(相对工作区或绝对路径,必须位于工作区内且不存在)" }
			},
			"required": ["source_path", "destination_path"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Source      string `json:"source_path"`
				Destination string `json:"destination_path"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			ws := ctxWorkspace(ctx)
			if ws == "" {
				return "", fmt.Errorf("当前对话无工作区,无法移动文件")
			}
			src, err := resolveInWorkspace(ctx, p.Source)
			if err != nil {
				return "", err
			}
			// 源也限制在工作区内:移动会删除源文件,绝不允许破坏工作区外文件
			if !pathInWorkspace(ws, src) {
				return "", fmt.Errorf("拒绝:源文件在工作区之外(移动会删除工作区外文件)")
			}
			info, err := os.Stat(src)
			if err != nil {
				return "", fmt.Errorf("无法访问源文件 %s: %v", p.Source, err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("move_file 目前只支持文件;移动目录请用 run_command")
			}
			/* 目标:相对路径锚定工作区;绝对路径原样(与写工具一致,均经校验) */
			var dst string
			if filepath.IsAbs(p.Destination) {
				dst = filepath.Clean(p.Destination)
			} else {
				dst = filepath.Join(ws, filepath.Clean(p.Destination))
			}
			if err := secureWriteTarget(ws, dst); err != nil {
				return "", err
			}
			if _, err := os.Lstat(dst); err == nil {
				return "", fmt.Errorf("目标 %s 已存在,拒绝覆盖;请先删除目标或换路径", p.Destination)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return "", err
			}
			if err := os.Rename(src, dst); err != nil {
				// 跨卷等场景 rename 失败:退化为复制+删除(目标仍保证完整)
				data, rerr := os.ReadFile(src)
				if rerr != nil {
					return "", fmt.Errorf("移动失败: %v", err)
				}
				if werr := os.WriteFile(dst, data, 0o644); werr != nil {
					return "", fmt.Errorf("移动失败(rename 与复制均失败): %v / %v", err, werr)
				}
				if rerr := os.Remove(src); rerr != nil {
					return "", fmt.Errorf("文件已复制到目标但源删除失败: %v", rerr)
				}
			}
			noteChangedFile(ctx, dst)
			relSrc, _ := filepath.Rel(ws, src)
			relDst, _ := filepath.Rel(ws, dst)
			return fmt.Sprintf("已移动: %s → %s", filepath.ToSlash(relSrc), filepath.ToSlash(relDst)), nil
		},
	})
}
