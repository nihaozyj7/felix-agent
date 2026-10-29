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
	WorkspaceKey     CtxKey = "workspace"     // 当前对话工作区绝对路径
	HostKey          CtxKey = "app"           // 宿主能力接口(工具 handler 经此访问宿主;值沿用历史键名 "app")
	ConvIdKey        CtxKey = "convId"        // 当前对话 id
	ChangedFilesKey  CtxKey = "changedFiles"  // 本次请求写操作变更的文件(*[]string,相对工作区路径)
	CallIdKey        CtxKey = "callId"        // 当前工具调用 id
	RequestIdKey     CtxKey = "requestId"     // 当前请求 id
	OutsideWriteKey  CtxKey = "outsideWrite"  // 本次调用已获用户授权写工作区外路径(bool)
	ModelKey         CtxKey = "model"         // 本轮对话使用的模型名(string),工具可据此判断自身能力
	VisionCapableKey CtxKey = "visionCapable" // 本轮模型是否支持图片输入(bool)
	AttachImagesKey  CtxKey = "attachImages"  // 工具主动附图收集器(*[]VisionImage)
	VideoCapableKey  CtxKey = "videoCapable"  // 本轮模型是否支持视频输入(bool)
	AttachVideosKey  CtxKey = "attachVideos"  // 工具主动附视频收集器(*[]VisionVideo)
	AttachFilesKey   CtxKey = "attachFiles"   // 工具主动交付文件收集器(*[]Attachment,show_files 用)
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

// AttachFiles 取「工具主动交付文件」收集器(show_files 把要展示给用户的文件登记到这里,
// 引擎在本轮 tool_result 事件上附带,前端渲染为文件卡片)。
func AttachFiles(ctx context.Context) *[]Attachment {
	if v, ok := ctx.Value(AttachFilesKey).(*[]Attachment); ok {
		return v
	}
	return nil
}

// NoteAttachedFile 工具把交付文件登记到收集器;无收集器(未在引擎内运行)时忽略。
func NoteAttachedFile(ctx context.Context, a Attachment) {
	lst := AttachFiles(ctx)
	if lst == nil {
		return
	}
	for _, f := range *lst {
		if f.Path == a.Path {
			return // 同一次调用内去重
		}
	}
	*lst = append(*lst, a)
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

/* ---------------- 图片附图(view_image 用) ---------------- */

// Model 取本轮对话使用的模型名。
func Model(ctx context.Context) string {
	if v, ok := ctx.Value(ModelKey).(string); ok {
		return v
	}
	return ""
}

// VisionCapable 判断本轮模型是否支持图片输入(能直接把图片带进上下文)。
func VisionCapable(ctx context.Context) bool {
	v, _ := ctx.Value(VisionCapableKey).(bool)
	return v
}

// MaxAttachedImages 单轮工具附图的张数上限。图片是整张进上下文的,单张就按
// EstimateImageTokens 计入预算,模型一口气看太多张既烧 token 也容易被服务端拒绝;
// 需要更多时让模型分批查看(看完的图会在下一轮降级为一行占位)。
const MaxAttachedImages = 4

// AttachImage 登记一张要在本轮附加给模型的图片。
// 引擎在本轮工具调用结束后,把它们合并成一条 user vision 消息追加到
// tool 消息之后(Chat Completions 的 tool 消息本身不能带图),并在下一次
// 模型调用成功后立刻把该消息降级为一行占位(图片只存活一轮)。
// 返回 false 表示本轮已达张数上限(MaxAttachedImages)或收集器未就绪,图片未被附加。
func AttachImage(ctx context.Context, img VisionImage) bool {
	lst, ok := ctx.Value(AttachImagesKey).(*[]VisionImage)
	if !ok || lst == nil {
		return false
	}
	if len(*lst) >= MaxAttachedImages {
		return false
	}
	*lst = append(*lst, img)
	return true
}

/* ---------------- 视频附图(view_video 用) ---------------- */

// VideoCapable 判断本轮模型是否支持视频输入(能直接把视频带进上下文)。
func VideoCapable(ctx context.Context) bool {
	v, _ := ctx.Value(VideoCapableKey).(bool)
	return v
}

// MaxAttachedVideos 单轮工具附视频的个数上限。
// 视频比图片重得多(一帧就要几百 token,2fps 的十秒视频轻松上万),
// 所以单轮只允许一条;需要更多就让模型看完再重调(用完立即降级为占位)。
const MaxAttachedVideos = 1

// AttachVideo 登记一个要在本轮附加给模型的视频(与图片共用同一条 user 消息)。
// 返回 false 表示本轮已达视频个数上限(MaxAttachedVideos)或收集器未就绪。
func AttachVideo(ctx context.Context, vid VisionVideo) bool {
	lst, ok := ctx.Value(AttachVideosKey).(*[]VisionVideo)
	if !ok || lst == nil {
		return false
	}
	if len(*lst) >= MaxAttachedVideos {
		return false
	}
	*lst = append(*lst, vid)
	return true
}
