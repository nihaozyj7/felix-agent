package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"felix/agent"
)

/* ================= 增强工具(参考 reasonix 工具面按轻量定位裁剪) =================
 *
 * 借鉴 reasonix 内置工具中性价比最高的两项,补充现有工具面的短板:
 *   - glob:按模式找文件(支持 ** 递归),补充 ls 不递归、摸结构要逐层翻的问题
 *   - edit:单处精确文本替换(old → new),多处/多文件靠一次回复并行发起多个 edit 完成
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

// applyReplace 在 content 上应用一次精确文本替换,返回替换后的内容与替换次数。
// 供 edit 使用:
//   - old 为空报错;
//   - 未找到报错(提示确认原文精确匹配,并给出定位线索);
//   - 多处匹配时默认只替换第一处(返回 replaced < matched);传 replaceAll 则全部替换。
//
// 容错策略(让调用方不必关心文件的行尾风格与 BOM):
//  1. 换行符:old/new 里写 \n 或 \r\n 都能命中 CRLF 文件与 LF 文件;未改动的字节保持原样,
//     只有插入的 new 采用文件自身的主换行风格(CRLF 文件仍写 CRLF,LF 文件仍写 LF);
//  2. BOM:文件开头的 UTF-8 BOM 不参与匹配,写回时原样保留;
//  3. 行尾空白:多行 old 命中失败时,再做一次逐行(忽略行尾空格/tab)的整行对齐匹配;
//     这条路径是「猜」,所以多义必须报错、重叠必须跳过,命中成功后由 applyReplaceDetail
//     回报 loose,让调用方在结果里注明「需要复核」。
func applyReplace(content, old, new string, replaceAll bool) (out string, matched, replaced int, err error) {
	out, matched, replaced, _, err = applyReplaceDetail(content, old, new, replaceAll)
	return out, matched, replaced, err
}

// applyReplaceDetail 同 applyReplace,并额外返回是否走了「忽略行尾空白」的宽松匹配。
func applyReplaceDetail(content, old, new string, replaceAll bool) (out string, matched, replaced int, loose bool, err error) {
	if old == "" {
		return "", 0, 0, false, fmt.Errorf("old(要替换的原文)不能为空:先用 read 读出目标位置(start_line/end_line 小范围读),再把原文整段填进 old")
	}
	// BOM 不参与匹配,写回时补回(必须 Ordinal 比较,否则 U+FEFF 会被语言学比较忽略)
	bom := ""
	if strings.HasPrefix(content, "\ufeff") {
		bom = "\ufeff"
		content = strings.TrimPrefix(content, "\ufeff")
	}
	oldLF, newLF := normalizeEOL(old), normalizeEOL(new)
	// 候选换行风格:文件自身风格优先(尽量不动未命中的字节),再退到纯 LF / 纯 CRLF 兜底
	style := detectEOL(content)
	usedOld, usedNew := "", ""
	for _, eol := range []string{style, eolLF, eolCRLF} {
		cand := expandEOL(oldLF, eol)
		if n := strings.Count(content, cand); n > 0 {
			matched, usedOld, usedNew = n, cand, expandEOL(newLF, eol)
			break
		}
	}
	if matched == 0 {
		// 兜底:逐行对齐匹配,忽略行尾空白差异(仅多行 old,避免误伤同行其它内容)
		fixed, m, r, ok, ferr := replaceIgnoringTrailingSpace(content, old, new, replaceAll, style)
		if ferr != nil {
			return "", m, 0, false, ferr
		}
		if ok {
			return bom + fixed, m, r, true, nil
		}
		return "", 0, 0, false, fmt.Errorf("未找到要替换的内容(请确认原文精确匹配;先用 read 带 start_line/end_line 确认该处当前内容;文件行尾为 %s,edit 已自动兼容 CRLF/LF%s)", eolName(style), editMissHint(content, old))
	}
	if replaceAll || matched == 1 {
		return bom + strings.ReplaceAll(content, usedOld, usedNew), matched, matched, false, nil
	}
	// 多处匹配且未要求全部:只替换第一处
	idx := strings.Index(content, usedOld)
	return bom + content[:idx] + usedNew + content[idx+len(usedOld):], matched, 1, false, nil
}

// replaceIgnoringTrailingSpace 逐行匹配时忽略行尾空白差异,用于容忍原文行尾多/少空格或 tab。
// 要求整行对齐(匹配段的首行从行首开始、末行到行尾结束),因此不会破坏同行其它内容。
// 仅在 old 为多行文本时启用(单行 old 的空白差异由普通匹配覆盖)。
//
// 这条路径本质是猜(行尾空白不同也照样命中),因此两条安全约束:
//  1. 命中多处且未要求全部替换时报错,不再静默取第一处——否则 new 会被插到语义不同的
//     等价块上,表现为「该改的那段没动、另一段被替换」,看上去就是原文凭空消失了;
//  2. replaceAll 下逐处跳过与前一次替换区间重叠的命中,避免切片下界大于上界而 panic
//     (old 各行为重复内容时必然重叠,例如三行内容相同的块)。
func replaceIgnoringTrailingSpace(content, old, new string, replaceAll bool, style string) (fixed string, matched, replaced int, ok bool, err error) {
	oldLF := normalizeEOL(old)
	if !strings.Contains(oldLF, "\n") {
		return "", 0, 0, false, nil
	}
	oldLines := strings.Split(strings.TrimSuffix(oldLF, "\n"), "\n")
	for i := range oldLines {
		oldLines[i] = strings.TrimRight(oldLines[i], " \t")
	}
	// 把内容切成行,记录每行的字节区间(end 不含 \n,但含 CRLF 里的 \r)
	type lineSpan struct{ start, end int }
	var spans []lineSpan
	start := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			spans = append(spans, lineSpan{start, i})
			start = i + 1
		}
	}
	spans = append(spans, lineSpan{start, len(content)})
	lineText := func(k int) string {
		raw := strings.TrimSuffix(content[spans[k].start:spans[k].end], "\r")
		return strings.TrimRight(raw, " \t")
	}
	// 找出所有整行对齐的命中起点
	var hits []int
	for i := 0; i+len(oldLines) <= len(spans); i++ {
		hit := true
		for j := range oldLines {
			if lineText(i+j) != oldLines[j] {
				hit = false
				break
			}
		}
		if hit {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return "", 0, 0, false, nil
	}
	if len(hits) > 1 && !replaceAll {
		lines := make([]string, 0, len(hits))
		for _, h := range hits {
			lines = append(lines, strconv.Itoa(h+1))
		}
		return "", len(hits), 0, false, fmt.Errorf("原文在文件中按行尾空白宽松匹配到 %d 处(第 %s 行),无法确定改哪一处:请把 old 写长一些(带上相邻的独特行)以区分目标,或确认要全部替换时传 replace_all:true", len(hits), strings.Join(lines, "、"))
	}
	pick := hits
	if !replaceAll {
		pick = hits[:1]
	}
	insert := expandEOL(normalizeEOL(new), style)
	// 末行行尾的 \r 不纳入替换区间,使 CRLF 行尾留在未改动部分(与原样匹配路径语义一致)
	blockEnd := func(h int) int {
		last := h + len(oldLines) - 1
		end := spans[last].end
		if end > spans[last].start && content[end-1] == '\r' {
			end--
		}
		return end
	}
	var b strings.Builder
	prev := 0
	for _, h := range pick {
		if spans[h].start < prev {
			continue // 与前一次替换区间重叠(如 old 各行为重复内容),跳过以免切片越界
		}
		b.WriteString(content[prev:spans[h].start])
		b.WriteString(insert)
		prev = blockEnd(h)
		replaced++
	}
	b.WriteString(content[prev:])
	return b.String(), len(hits), replaced, true, nil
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
		Name:        "glob",
		Description: "按 glob 模式递归查找文件/目录(支持 * ? [] 与 ** 递归通配)。自动跳过 .git/node_modules 等目录;返回最多 200 条,目录带 / 后缀。",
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
				// 用户已停止/请求已取消:立刻收工
				if walkCanceled(ctx) {
					return filepath.SkipAll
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
		Description: "对文件做一处精确文本替换(old → new)。old 必须精确匹配原文(含换行用 \\n;CRLF/LF 与文件开头 BOM 均容错);默认只替换第一处,replace_all:true 全部替换;new 留空表示删除该片段。精确匹配失败时会退回「忽略行尾空白」的整行宽松匹配,命中多处会报错要求写长 old,单义命中时结果中会注明。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径;支持相对路径(相对当前对话工作区)或绝对路径(工作区外需用户确认一次)" },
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
				return "", fmt.Errorf("path 不能为空(edit 需要目标文件路径;不确定文件在哪就先用 glob 或 ls 看清目录结构)")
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
				return "", fmt.Errorf("文件过大(超过 2MB),请改用 %s 或分片处理", shellToolName())
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return "", err
			}
			if err := requireUTF8Text(full, data); err != nil {
				return "", err
			}
			replaced, matched, count, loose, aerr := applyReplaceDetail(string(data), p.Old, p.New, p.ReplaceAll)
			if aerr != nil {
				return "", aerr
			}
			if err := atomicWriteFile(full, []byte(replaced), info.Mode().Perm()); err != nil {
				return "", fmt.Errorf("%s 写入失败: %v", p.Path, err)
			}
			noteChangedFile(ctx, full)
			forgetReads(ctx) // 文件内容已变,之前的「读取未变化」记录作废(见 readcache.go)
			msg := fmt.Sprintf("%s: 已替换 %d 处", p.Path, count)
			if count < matched {
				msg += fmt.Sprintf("(原文共命中 %d 处,只替换了第一处;要全部替换请传 replace_all:true,要改其它处请把 old 写得更独特)", matched)
			}
			if loose {
				msg += "(原文行尾空白与文件不一致,已按整行宽松匹配;请复核该处上下文)"
			}
			return msg, nil
		},
	})

	registerTool(&Tool{
		Name:        "ask_user",
		Description: "向用户提问收集信息(表单)。参数 {title, questions:[...]},每项 {id, title, type, options, required, placeholder, default, allowOther, showIf};type 为 single(单选)/multi(多选)/text(输入框),single/multi 需提供 options,default 可预填。allowOther=true 时选项末尾追加「其他…」自由输入;showIf={id,values} 让该题只在父题选中指定值时出现(父题未满足时该题不显示、不计必填)。表单末尾始终提供自由输入框;调用后暂停等待用户提交,用户提交/取消/超时都会返回对应的说明文本。",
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
							"placeholder": { "type": "string", "description": "输入框提示(text 可选)" },
							"default": { "type": "string", "description": "默认值:文本/单选取该值;多选可用逗号或顿号分隔多个选项(可选,用于预填减少用户输入)" },
							"allowOther": { "type": "boolean", "description": "选项末尾追加「其他…」自由输入行(仅 single/multi,可选)" },
							"showIf": {
								"type": "object",
								"description": "条件显示:父题(必须是本表单中更前面的题)选中 values 中任一值时,本題才出现",
								"properties": {
									"id": { "type": "string", "description": "父题 id" },
									"values": { "type": "array", "items": { "type": "string" }, "description": "触发显示的父题选项值" }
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
	AllowOther  bool           `json:"allowOther"` // 选项末尾追加「其他…」自由输入
	ShowIf      *askFormShowIf `json:"showIf"`    // 条件显示:父题选中指定值时才出现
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
		} else if q.AllowOther {
			// 输入框本来就能自由填写,allowOther 无意义:静默清掉,不因此让表单失败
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
		Name:        "show_files",
		Description: "把文件作为「交付物」展示给用户:气泡里出现文件卡片,用户可查看内容、预览、用默认程序打开、另存、打开所在位置。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"files": {
					"type": "array",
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
