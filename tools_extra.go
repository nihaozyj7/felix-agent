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

	"bee/agent"
)

/* ================= 增强工具(参考 reasonix 工具面按轻量定位裁剪) =================
 *
 * 借鉴 reasonix 内置工具中性价比最高的两项,补充现有工具面的短板:
 *   - glob:按模式找文件(支持 ** 递归),补充 ls 不递归、摸结构要逐层翻的问题
 *   - edit:单处精确文本替换(old → new),多处/多文件靠一次回复并行发起多个 edit 完成
 *
 * 安全模型与现有工具一致:写入类目标一律经 secureWriteTarget 校验(工作区所有权)。
 */

// applyReplace 在 content 上应用一次精确文本替换,返回替换后的内容与替换次数。
// 供 edit 使用:
//   - old 为空报错;
//   - 未找到报错(提示确认原文精确匹配);
//   - 多处匹配时默认只替换第一处(返回 replaced < matched);传 replaceAll 则全部替换。
func applyReplace(content, old, new string, replaceAll bool) (out string, matched, replaced int, err error) {
	if old == "" {
		return "", 0, 0, fmt.Errorf("old(要替换的原文)不能为空")
	}
	matched = strings.Count(content, old)
	if matched == 0 {
		return "", 0, 0, fmt.Errorf("未找到要替换的内容(请确认原文精确匹配)")
	}
	if replaceAll || matched == 1 {
		return strings.ReplaceAll(content, old, new), matched, matched, nil
	}
	// 多处匹配且未要求全部:只替换第一处
	idx := strings.Index(content, old)
	return content[:idx] + new + content[idx+len(old):], matched, 1, nil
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

/* ---------------- edit:单处精确替换 ---------------- */

func init() {
	registerTool(&Tool{
		Name:        "edit",
		Description: "对文件做一处精确文本替换(把 old 替换成 new)。参数传 {path, old, new, replace_all}。old 必须精确匹配原文(含换行用 \\n),否则报错;old 出现多次时默认只替换第一处,需全部替换可传 replace_all:true;new 留空表示删除该片段。仅限工作区内文件。需要改多处或改多文件时,在一次回复里并行发起多个 edit 调用即可。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区)或工作区内绝对路径" },
				"old": { "type": "string", "description": "要被替换的原文(必须精确匹配,含换行用 \\n)" },
				"new": { "type": "string", "description": "替换成的新内容;留空表示删除该片段" },
				"replace_all": { "type": "boolean", "description": "可选:true = 替换所有匹配处;默认 false 时多处匹配只替换第一处" }
			},
			"required": ["path", "old"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path       string `json:"path"`
				Old        string `json:"old"`
				New        string `json:"new"`
				ReplaceAll bool   `json:"replace_all"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path 不能为空")
			}
			full, err := resolveWritePath(ctx, p.Path)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", fmt.Errorf("无法访问 %s: %v", p.Path, err)
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,edit 只支持文件", p.Path)
			}
			if info.Size() > 2<<20 {
				return "", fmt.Errorf("文件过大(超过 2MB),请改用 run_command 或分片处理")
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			replaced, _, count, aerr := applyReplace(string(data), p.Old, p.New, p.ReplaceAll)
			if aerr != nil {
				return "", aerr
			}
			if err := os.WriteFile(full, []byte(replaced), 0o644); err != nil {
				return "", fmt.Errorf("%s 写入失败: %v", p.Path, err)
			}
			noteChangedFile(ctx, full)
			return fmt.Sprintf("%s: 已替换 %d 处", p.Path, count), nil
		},
	})

	registerTool(&Tool{
		Name:        "ask_user",
		Description: "向用户提问收集信息(表单)。参数传对象 {title, questions:[...]},questions 为问题列表,每项 {id, title, type, options, required, placeholder};type 为 single(单选)/multi(多选)/text(输入框),single/multi 需提供 options(字符串数组),text 可提供 placeholder(输入提示)。用于需要用户补充信息才能继续的场景(如选择方案、补充参数、确认偏好),调用后暂停等待用户填写并提交。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title": { "type": "string", "description": "表单标题(可选)" },
				"questions": {
					"type": "array",
					"description": "问题列表",
					"items": {
						"type": "object",
						"properties": {
							"id": { "type": "string", "description": "问题唯一标识(回传结果用)" },
							"title": { "type": "string", "description": "问题标题" },
							"type": { "type": "string", "enum": ["single", "multi", "text"], "description": "题型:single 单选 / multi 多选 / text 输入框" },
							"options": { "type": "array", "items": { "type": "string" }, "description": "选项列表(single/multi 必填)" },
							"required": { "type": "boolean", "description": "是否必填" },
							"placeholder": { "type": "string", "description": "输入框提示(text 可选)" }
						},
						"required": ["id", "title", "type"]
					},
					"minItems": 1
				}
			},
			"required": ["questions"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			// 校验表单定义(非法则直接报错,不发事件)
			if _, err := parseAskForm(args); err != nil {
				return "", err
			}
			host := agent.HostFrom(ctx)
			convId := agent.ConvId(ctx)
			callId := agent.CallId(ctx)
			requestId := agent.RequestId(ctx)
			if callId == "" {
				return "", fmt.Errorf("ask_user 缺少工具调用上下文(callId)")
			}
			// 发表单事件并阻塞等待用户提交
			return host.AskForm(ctx, convId, requestId, callId, string(args))
		},
	})
}

// askFormQuestion 一个表单问题
type askFormQuestion struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Type        string   `json:"type"` // single / multi / text
	Options     []string `json:"options"`
	Required    bool     `json:"required"`
	Placeholder string   `json:"placeholder"`
}

// parseAskForm 解析并校验 ask_user 的表单参数,返回规范化后的表单 JSON。
func parseAskForm(args json.RawMessage) (string, error) {
	var form struct {
		Title     string            `json:"title"`
		Questions []askFormQuestion `json:"questions"`
	}
	if err := json.Unmarshal(args, &form); err != nil {
		return "", fmt.Errorf("表单参数解析失败: %v", err)
	}
	if len(form.Questions) == 0 {
		return "", fmt.Errorf("questions 至少需要 1 项")
	}
	for i, q := range form.Questions {
		if strings.TrimSpace(q.ID) == "" {
			return "", fmt.Errorf("第 %d 个问题缺少 id", i+1)
		}
		if strings.TrimSpace(q.Title) == "" {
			return "", fmt.Errorf("第 %d 个问题(%s)缺少 title", i+1, q.ID)
		}
		switch q.Type {
		case "single", "multi":
			if len(q.Options) == 0 {
				return "", fmt.Errorf("第 %d 个问题(%s)单选/多选需提供 options", i+1, q.ID)
			}
		case "text":
			// 无额外校验
		default:
			return "", fmt.Errorf("第 %d 个问题(%s)type 非法:%s(应为 single/multi/text)", i+1, q.ID, q.Type)
		}
	}
	return string(args), nil
}

