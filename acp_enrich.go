package main

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"

	"felix/acp"
)

/* ================= ACP 事件富化:任务清单 / 文件位置 / diff =================
 *
 * 只把 Felix 已经算出来、已经带在 StreamEvent 里的数据翻成 ACP 的展示字段,
 * 不额外读盘、不新增引擎事件:
 *   - plan 工具执行成功后,用现有 ReadPlanTasks 解析工作区 plan.md → session/update "plan";
 *   - 工具参数里的 path(show_files 的文件清单、结果附件)→ tool_call.locations;
 *   - edit 参数里的 old/new、write(mode=create) 的 content → tool_call_update 的 diff 内容。
 *
 * 为什么 diff 只认参数里的现成文本:写工具的执行和事件投递不在一个 goroutine 上
 * (事件走缓冲通道),ACP 侧收到 tool_begin 时文件可能已经被写完了,拿不到可靠的
 * 写前内容;项目里也没有逐次工具调用的旧内容快照。所以只有参数自带前后文本时
 * 才发 diff,其余情况不发——宁可不显示,也不显示一份错的前后对照。
 *
 * acp_bridge.go 的 handleEvent 只在 tool_begin / tool_result / 终态事件里插入调用,
 * 其余逻辑与测试都在本文件。
 */

/* ---------------- ACP Plan ---------------- */

// acpPlanUpdate session/update 的 plan 变体(任务清单变更通知)。
type acpPlanUpdate struct {
	SessionUpdate string         `json:"sessionUpdate"` // 固定 "plan"
	Entries       []acpPlanEntry `json:"entries"`
}

// acpPlanEntry 任务清单里的一项(协议要求 content / priority / status 三个字段)。
type acpPlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"` // high | medium | low
	Status   string `json:"status"`   // pending | in_progress | completed
}

// acpPlanUpdateFromSnapshot 把现有任务面板快照翻成 ACP Plan。
// 现有 plan 只有「完成 / 未完成」两态,如实映射成 completed / pending,不编造进行中。
func acpPlanUpdateFromSnapshot(snap PlanSnapshot) acpPlanUpdate {
	entries := make([]acpPlanEntry, 0, len(snap.Tasks))
	for _, t := range snap.Tasks {
		content := strings.TrimSpace(t.Text)
		if content == "" {
			content = t.Id
		}
		status := "pending"
		if t.Done {
			status = "completed"
		}
		entries = append(entries, acpPlanEntry{Content: content, Priority: "medium", Status: status})
	}
	return acpPlanUpdate{SessionUpdate: "plan", Entries: entries}
}

// acpEmitPlanUpdate plan 工具成功后推送最新的任务清单(复用 ReadPlanTasks 与 plan.md,
// 不重建一份任务状态)。文件被清掉时发空 entries,让客户端同步清空;读取出错时静默跳过。
func (h *acpHost) acpEmitPlanUpdate(s *acpSession, c acp.Client, ev StreamEvent) {
	if h == nil || h.app == nil || s == nil || ev.Tool != "plan" || ev.Error != "" {
		return
	}
	convId := s.convId
	if convId == "" {
		convId = s.id
	}
	snap := h.app.ReadPlanTasks(convId)
	if snap.Error != "" {
		return
	}
	h.update(c, s.id, acpPlanUpdateFromSnapshot(snap))
}

/* ---------------- 工具调用参数暂存 ---------------- */

// 每轮只有 Prompt 的事件消费者读写;流式预告可能不带参数。
func (s *acpSession) rememberToolCall(ev StreamEvent) {
	args := strings.TrimSpace(ev.Args)
	if ev.CallId == "" || args == "" || args == "null" {
		return
	}
	if s.toolArgs == nil {
		s.toolArgs = make(map[string]string)
	}
	s.toolArgs[ev.CallId] = args
}

/* ---------------- 文件位置(locations) ---------------- */

// acpToolCallLocations 从 tool_begin 的参数里取文件位置;拿不到就是 nil。
func acpToolCallLocations(ev StreamEvent, ws string) []acp.ToolCallLocation {
	return acpLocationsForArgs(ev.Tool, ev.Args, ws)
}

// acpLocationsForArgs 只认参数里现成的路径字段,不解析工具结果文本。
func acpLocationsForArgs(tool, args, ws string) []acp.ToolCallLocation {
	args = strings.TrimSpace(args)
	if args == "" {
		return nil
	}
	var p struct {
		Path      string   `json:"path"`
		StartLine *int     `json:"start_line"`
		Files     []string `json:"files"`
	}
	if err := json.Unmarshal([]byte(args), &p); err != nil {
		return nil
	}
	switch tool {
	case "read":
		if loc, ok := acpFileLocation(ws, p.Path); ok {
			if p.StartLine != nil && *p.StartLine > 0 {
				line := *p.StartLine
				loc.Line = &line
			}
			return []acp.ToolCallLocation{loc}
		}
	case "write", "edit", "view_image", "ocr", "ls":
		if loc, ok := acpFileLocation(ws, p.Path); ok {
			return []acp.ToolCallLocation{loc}
		}
	case "show_files":
		var out []acp.ToolCallLocation
		for _, f := range p.Files {
			if loc, ok := acpFileLocation(ws, f); ok {
				out = append(out, loc)
			}
		}
		return out
	}
	return nil
}

// acpFileLocation 把工具参数里的路径解析成绝对路径(相对路径按会话工作区算)。
func acpFileLocation(ws, p string) (acp.ToolCallLocation, bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return acp.ToolCallLocation{}, false
	}
	if !filepath.IsAbs(p) {
		if ws == "" {
			return acp.ToolCallLocation{Path: filepath.Clean(p)}, true
		}
		p = filepath.Join(ws, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return acp.ToolCallLocation{Path: filepath.Clean(p)}, true
}

// acpToolResultLocations 结果事件上的位置:参数里的路径 + show_files 的附件路径。
func acpToolResultLocations(tool, args, ws string, attachments []Attachment) []acp.ToolCallLocation {
	locs := acpLocationsForArgs(tool, args, ws)
	for _, a := range attachments {
		if p := strings.TrimSpace(a.Path); p != "" {
			locs = append(locs, acp.ToolCallLocation{Path: filepath.Clean(p)})
		}
	}
	return acpDedupLocations(locs)
}

func acpDedupLocations(locs []acp.ToolCallLocation) []acp.ToolCallLocation {
	if len(locs) < 2 {
		return locs
	}
	seen := make(map[string]bool, len(locs))
	out := locs[:0]
	for _, loc := range locs {
		key := loc.Path
		if loc.Line != nil {
			key += ":" + strconv.Itoa(*loc.Line)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, loc)
	}
	return out
}

/* ---------------- diff(仅参数里的现成数据) ---------------- */

// acpToolCallDiff tool_call_update content 里的 diff 项(文件改动前后对照)。
type acpToolCallDiff struct {
	Type    string  `json:"type"` // 固定 "diff"
	Path    string  `json:"path"`
	OldText *string `json:"oldText,omitempty"` // 新文件省略
	NewText string  `json:"newText"`
}

// acpToolResultUpdate 覆盖 acp.ToolCallUpdate 的 Content 字段:acp.ToolCallContent
// 只有文本一种变体,装不下 diff。外层同名字段会遮蔽内嵌字段,序列化后仍是平铺的
// tool_call_update 载荷(不修改 acp/ 包)。
type acpToolResultUpdate struct {
	acp.ToolCallUpdate
	Content []any `json:"content,omitempty"`
}

// acpToolCallDiffs 从工具参数里的现成文本生成 diff 项;工具失败或没有现成文本时不发。
func acpToolCallDiffs(tool, args, ws string, failed bool) []acpToolCallDiff {
	if failed || strings.TrimSpace(args) == "" {
		return nil
	}
	switch tool {
	case "edit":
		return acpEditDiffs(args, ws)
	case "write":
		if d, ok := acpWriteDiff(args, ws); ok {
			return []acpToolCallDiff{d}
		}
	}
	return nil
}

// acpEditDiffs edit 参数里每处 old → new 就是现成的前后对照;批量编辑逐项发。
func acpEditDiffs(args, ws string) []acpToolCallDiff {
	var p struct {
		Path  string  `json:"path"`
		Old   string  `json:"old"`
		New   *string `json:"new"`
		Edits []struct {
			Old string  `json:"old"`
			New *string `json:"new"`
		} `json:"edits"`
	}
	if err := json.Unmarshal([]byte(args), &p); err != nil {
		return nil
	}
	loc, ok := acpFileLocation(ws, p.Path)
	if !ok {
		return nil
	}
	type pair struct{ old, new string }
	var pairs []pair
	if len(p.Edits) > 0 {
		for _, e := range p.Edits {
			if e.New == nil || e.Old == "" {
				continue
			}
			pairs = append(pairs, pair{e.Old, *e.New})
		}
	} else if p.New != nil && p.Old != "" {
		pairs = append(pairs, pair{p.Old, *p.New})
	}
	out := make([]acpToolCallDiff, 0, len(pairs))
	for _, pr := range pairs {
		oldText := pr.old
		out = append(out, acpToolCallDiff{Type: "diff", Path: loc.Path, OldText: &oldText, NewText: pr.new})
	}
	return out
}

// acpWriteDiff write 参数只带新内容,写前内容不在参数里。只有 mode=create 能确定
// 文件原先不存在(协议允许新文件省略 oldText),其余模式没有现成的旧内容就不发 diff。
func acpWriteDiff(args, ws string) (acpToolCallDiff, bool) {
	var p struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
		Mode    string  `json:"mode"`
	}
	if err := json.Unmarshal([]byte(args), &p); err != nil {
		return acpToolCallDiff{}, false
	}
	if p.Content == nil || !strings.EqualFold(strings.TrimSpace(p.Mode), "create") {
		return acpToolCallDiff{}, false
	}
	loc, ok := acpFileLocation(ws, p.Path)
	if !ok {
		return acpToolCallDiff{}, false
	}
	return acpToolCallDiff{Type: "diff", Path: loc.Path, NewText: *p.Content}, true
}

// acpDecorateToolResult 给 tool_result 的更新补上文件位置与 diff。
// result 事件不带 Args,参数取 tool_begin 时记下的那份。
func (s *acpSession) decorateToolResult(tc acp.ToolCallUpdate, ev StreamEvent, ws string) any {
	args := s.toolArgs[ev.CallId]
	delete(s.toolArgs, ev.CallId)
	if locs := acpToolResultLocations(ev.Tool, args, ws, ev.Attachments); len(locs) > 0 {
		tc.Locations = locs
	}
	diffs := acpToolCallDiffs(ev.Tool, args, ws, ev.Error != "")
	if len(diffs) == 0 {
		return tc
	}
	items := make([]any, 0, len(tc.Content)+len(diffs))
	for _, c := range tc.Content {
		items = append(items, c)
	}
	for i := range diffs {
		items = append(items, diffs[i])
	}
	return acpToolResultUpdate{ToolCallUpdate: tc, Content: items}
}
