package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

/* ---------------- 工具执行上下文(ToolContext) ---------------- */

// CtxKey 工具执行上下文的键类型。
type CtxKey string

// 工具执行上下文中携带的键(引擎注入,工具 handler 读取)。
const (
	WorkspaceKey    CtxKey = "workspace"    // 当前对话工作区绝对路径
	HostKey         CtxKey = "app"          // 宿主能力接口(工具 handler 经此访问宿主;值沿用历史键名 "app")
	ConvIdKey       CtxKey = "convId"       // 当前对话 id
	ChangedFilesKey CtxKey = "changedFiles" // 本次请求写操作变更的文件(*[]string,相对工作区路径)
	CallIdKey       CtxKey = "callId"       // 当前工具调用 id
	RequestIdKey    CtxKey = "requestId"    // 当前请求 id
	OutsideWriteKey CtxKey = "outsideWrite" // 本次调用已获用户授权写工作区外路径(bool)
)

// OutsideWriteApproved 判断本次工具调用是否已获用户授权写工作区外路径。
// 引擎在确认条放行后注入,写工具据此跳过工作区归属校验。
func OutsideWriteApproved(ctx context.Context) bool {
	v, _ := ctx.Value(OutsideWriteKey).(bool)
	return v
}

// Workspace 取当前对话工作区绝对路径。
func Workspace(ctx context.Context) string {
	if v, ok := ctx.Value(WorkspaceKey).(string); ok {
		return v
	}
	return ""
}

// ConvId 取当前对话 id。
func ConvId(ctx context.Context) string {
	if v, ok := ctx.Value(ConvIdKey).(string); ok {
		return v
	}
	return ""
}

// CallId 取当前工具调用 id。
func CallId(ctx context.Context) string {
	if v, ok := ctx.Value(CallIdKey).(string); ok {
		return v
	}
	return ""
}

// RequestId 取当前请求 id。
func RequestId(ctx context.Context) string {
	if v, ok := ctx.Value(RequestIdKey).(string); ok {
		return v
	}
	return ""
}

// HostFrom 取工具执行上下文中的宿主接口。
func HostFrom(ctx context.Context) Host {
	if h, ok := ctx.Value(HostKey).(Host); ok {
		return h
	}
	return nil
}

// ChangedFiles 取本次请求写工具成功修改过的文件列表(相对工作区路径)。
func ChangedFiles(ctx context.Context) *[]string {
	if v, ok := ctx.Value(ChangedFilesKey).(*[]string); ok {
		return v
	}
	return nil
}

// NoteChangedFile 写工具成功修改文件后登记,供消息末尾以附件形式展示。
// 存相对工作区路径(去重)。
func NoteChangedFile(ctx context.Context, full string) {
	lst := ChangedFiles(ctx)
	if lst == nil {
		return
	}
	rel := full
	if ws := Workspace(ctx); ws != "" {
		if r, err := filepath.Rel(ws, full); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
	}
	for _, f := range *lst {
		if f == rel {
			return
		}
	}
	*lst = append(*lst, rel)
}

// AttachChangedFiles 把本次写操作变更的文件组装为 show_files 附件列表
// (已删除的文件跳过;按登记顺序展示)。
func AttachChangedFiles(ctx context.Context) []Attachment {
	lst := ChangedFiles(ctx)
	if lst == nil {
		return nil
	}
	out := make([]Attachment, 0, len(*lst))
	for _, rel := range *lst {
		full := rel
		if !filepath.IsAbs(full) {
			full = filepath.Join(Workspace(ctx), rel)
		}
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			out = append(out, Attachment{Path: full, Name: filepath.Base(full), Size: info.Size()})
		}
	}
	return out
}

// AttsNames 提取附件文件名列表(供工具结果文案展示)。
func AttsNames(atts []Attachment) []string {
	names := make([]string, 0, len(atts))
	for _, a := range atts {
		names = append(names, a.Name)
	}
	return names
}
