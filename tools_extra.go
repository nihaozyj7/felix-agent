package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"felix/agent"
)

/* ================= 增强工具(参考 reasonix 工具面按轻量定位裁剪) =================
 *
 * 借鉴 reasonix 内置工具中性价比最高的两项,补充现有工具面的短板:
 *   - glob:按模式找文件(支持 ** 递归),补充 ls 不递归、摸结构要逐层翻的问题
 *   - edit:同一文件的单项或批量文本替换,默认要求匹配唯一
 *
 * 安全模型与现有工具一致:写入类目标一律经 secureWriteTarget 校验(工作区所有权)。
 */

/* ---------------- 换行符 / BOM 容错辅助 ---------------- */

const (
	eolLF   = "\n"
	eolCRLF = "\r\n"
)

// normalizeEOL 把文本里的 CRLF 统一成 LF,便于与工具入参做稳定比较。
func normalizeEOL(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// expandEOL 把以 LF 表述的文本展开成指定换行风格。
func expandEOL(s, eol string) string {
	if eol == eolCRLF {
		return strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

// detectEOL 探测文本的主换行风格:出现过 CRLF 即按 CRLF 处理,否则按 LF。
func detectEOL(s string) string {
	if strings.Contains(s, "\r\n") {
		return eolCRLF
	}
	return eolLF
}

// eolName 返回换行风格的展示名(用于错误提示)。
func eolName(eol string) string {
	if eol == eolCRLF {
		return "CRLF"
	}
	return "LF"
}

// editMissHint 在精确匹配失败时给出定位线索:old 首行(去缩进后)在文件中出现过则报出行号。
func editMissHint(content, old string) string {
	first := normalizeEOL(old)
	if i := strings.Index(first, "\n"); i >= 0 {
		first = first[:i]
	}
	first = strings.TrimSpace(first)
	if first == "" {
		return ""
	}
	for i, ln := range strings.Split(normalizeEOL(content), "\n") {
		if strings.TrimSpace(strings.TrimSuffix(ln, "\r")) == first {
			return fmt.Sprintf(";原文首行出现在第 %d 行,请核对缩进/行尾字符", i+1)
		}
	}
	return ""
}

/* ---------------- glob:按模式找文件 ---------------- */

func init() {
	registerTool(&Tool{
		Name:     "glob",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"type": {"type":"string","enum":["all","file","dir"],"description":"限定文件或目录,默认全部"},
				"offset": {"type":"integer","minimum":0,"description":"跳过匹配的前 N 项"},
				"limit": {"type":"integer","minimum":1,"maximum":1000,"description":"每页条数上限"},
				"pattern": { "type": "string", "description": "glob 模式,** 匹配任意层目录,如 \"**/*.go\"" },
				"dir": { "type": "string", "description": "搜索根目录;支持相对路径(相对当前对话工作区,如 \"docs\" 或 \"./docs\")或绝对路径;留空表示工作区根目录" }
			},
			"required": ["pattern"]
		}`),
		Handler: listFiles(true),
	})
}

// normalizeGlobPattern 归一化用户输入的 glob 模式:反斜杠转正斜杠,去首尾斜杠。
func normalizeGlobPattern(p string) string {
	return strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
}

func globMatch(pattern, name string) bool {
	return globParts(strings.Split(strings.Trim(pattern, "/"), "/")).match(name)
}

func init() {
	registerEditTool()

	registerTool(&Tool{
		Name:     "ask_user",
		ReadOnly: true,
		// 自带超时(等用户填写,由 userAnswerTimeout 控制):引擎不再套 300s 硬超时,
		// 否则用户还没提交就会被判「工具取消」,agent 自己继续跑,表单面板变僵尸。
		NoTimeout: true,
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
							"options": { "type": "array", "items": { "type": "string" }, "description": "single/multi 必填:至少一个选项,无需提供「其他…」" },
							"required": { "type": "boolean", "description": "是否必填" },
							"placeholder": { "type": "string", "description": "输入框提示(text 可选)" },
							"default": { "type": "string", "description": "默认值:文本/单选取该值;多选可用逗号或顿号分隔多个选项(可选,用于预填减少用户输入)" },
							"showIf": {
								"type": "object",
								"description": "条件显示:父题选中 values 中任一值时显示本题;引用同一表单内的其他问题",
								"properties": {
									"id": { "type": "string", "description": "父题 id" },
									"values": { "type": "array", "minItems": 1, "items": { "type": "string" }, "description": "触发显示的父题选项值" }
								},
								"required": ["id", "values"]
							}
						},
						"required": ["id", "title", "type"]
					},
					"minItems": 1
				}
			},
			"required": ["questions"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			// 校验并规范化表单定义(非法则直接报错,不发事件)
			formJSON, err := parseAskForm(args)
			if err != nil {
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
			return host.AskForm(ctx, convId, requestId, callId, formJSON)
		},
	})
}

// askFormQuestion 一个表单问题
type askFormQuestion struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Type        string         `json:"type"` // single / multi / text
	Options     []string       `json:"options"`
	Required    bool           `json:"required"`
	Placeholder string         `json:"placeholder"`
	Default     string         `json:"default"`
	AllowOther  bool           `json:"allowOther"` // 选择题恒为 true(见 parseAskForm)
	ShowIf      *askFormShowIf `json:"showIf"`     // 条件显示:父题选中指定值时才出现
}

// askFormShowIf 条件题:父题的选中项(任一命中)包含 values 中的值时本題才显示
type askFormShowIf struct {
	ID     string   `json:"id"`
	Values []string `json:"values"`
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
	ids := make(map[string]bool, len(form.Questions))
	for i, q := range form.Questions {
		if strings.TrimSpace(q.ID) == "" {
			return "", fmt.Errorf("第 %d 个问题缺少 id", i+1)
		}
		if ids[q.ID] {
			return "", fmt.Errorf("第 %d 个问题 id 重复:%s", i+1, q.ID)
		}
		ids[q.ID] = true
	}
	for i, q := range form.Questions {
		if strings.TrimSpace(q.Title) == "" {
			return "", fmt.Errorf("第 %d 个问题(%s)缺少 title", i+1, q.ID)
		}
		// type 容错:枚举值写错(checkbox/select/radio/大小写)不该让整张表单失败——
		// 那等于把一次用户交互换成一次往返重试。归一化后回写:有 options 按多选,否则按输入框。
		typ := strings.ToLower(strings.TrimSpace(q.Type))
		switch typ {
		case "single", "multi", "text":
		case "":
			typ = "text"
		default:
			if len(q.Options) > 0 {
				typ = "multi"
			} else {
				typ = "text"
			}
		}
		form.Questions[i].Type = typ
		if typ != "text" {
			if len(q.Options) == 0 {
				return "", fmt.Errorf("第 %d 个问题(%s)单选/多选需提供 options", i+1, q.ID)
			}
			// 选择题一律附带「其他…」自由输入行:模型给的选项常不可靠,用户必须能自己写答案。
			// 不再取决于模型是否传 allowOther(它可能忘传);输入框本来就能自由填写,text 恒为 false。
			form.Questions[i].AllowOther = true
		} else {
			form.Questions[i].AllowOther = false
		}
		// 条件题:父题必须存在,且必须给出至少一个触发值
		if q.ShowIf != nil {
			if !ids[q.ShowIf.ID] {
				return "", fmt.Errorf("第 %d 个问题(%s)的 showIf.id 不存在:%s", i+1, q.ID, q.ShowIf.ID)
			}
			if q.ShowIf.ID == q.ID {
				return "", fmt.Errorf("第 %d 个问题(%s)的 showIf 不能指向自己", i+1, q.ID)
			}
			if len(q.ShowIf.Values) == 0 {
				return "", fmt.Errorf("第 %d 个问题(%s)的 showIf.values 不能为空", i+1, q.ID)
			}
		}
	}
	out, err := json.Marshal(form)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

/* ---------------- show_files:把文件作为交付物展示给用户 ----------------
 *
 * 与「写工具改了什么就自动罗列什么」相反:这个工具由模型按用户需求主动调用,
 * 只展示用户真正需要的成果文件(PDF/PPT/视频/可运行的 HTML 等),并附一句说明。
 * 展示只是让用户在卡片上查看/预览/打开/另存/定位,不读取文件内容。
 */

func init() {
	registerTool(&Tool{
		Name:     "show_files",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"files": {
					"type": "array",
					"minItems": 1,
					"items": { "type": "string" },
					"description": "要交付给用户的文件路径列表(相对工作区或绝对路径;只能传文件,不能传目录)"
				},
				"intro": {
					"type": "string",
					"description": "一句话说明:这批文件是什么、用户拿到后怎么用(如「给你的 PPT 已生成,双击即可用 PowerPoint 打开」)"
				},
				"group": {
					"type": "string",
					"description": "可选:多个文件时的分组标题(如「PPT 素材」);单个文件可省略"
				}
			},
			"required": ["files", "intro"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Files []string `json:"files"`
				Intro string   `json:"intro"`
				Group string   `json:"group"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", fmt.Errorf("参数解析失败: %v", err)
			}
			if len(p.Files) == 0 {
				return "", fmt.Errorf("files 不能为空:请传入要展示给用户的文件路径")
			}
			ws := ctxWorkspace(ctx)
			intro := strings.TrimSpace(p.Intro)
			group := strings.TrimSpace(p.Group)
			shown := make([]string, 0, len(p.Files))
			bad := make([]string, 0)
			for _, raw := range p.Files {
				if strings.TrimSpace(raw) == "" {
					continue
				}
				full, rerr := resolveInWorkspace(ctx, raw)
				if rerr != nil {
					bad = append(bad, fmt.Sprintf("%s(%v)", raw, rerr))
					continue
				}
				info, serr := os.Stat(full)
				if serr != nil {
					bad = append(bad, filepath.Base(full)+"(不存在)")
					continue
				}
				if info.IsDir() {
					bad = append(bad, filepath.Base(full)+"(是目录,只能展示文件)")
					continue
				}
				att := agent.Attachment{
					Path: full, Name: filepath.Base(full), Size: info.Size(),
					Group: group, Intro: intro,
					// 工作区外的文件本来就在用户磁盘上:前端据此把「另存为」换成「打开所在位置」
					External: ws == "" || !pathInWorkspace(ws, full),
				}
				agent.NoteAttachedFile(ctx, att)
				shown = append(shown, att.Name)
			}
			if len(shown) == 0 {
				return "", fmt.Errorf("没有可展示的文件:%s", strings.Join(bad, "、"))
			}
			msg := fmt.Sprintf("已向用户展示 %d 个文件:%s。用户可在卡片上预览/另存/打开所在位置,正文里不必再重复路径。",
				len(shown), strings.Join(shown, "、"))
			if len(bad) > 0 {
				msg += fmt.Sprintf("未展示:%s。", strings.Join(bad, "、"))
			}
			return msg, nil
		},
	})
}
