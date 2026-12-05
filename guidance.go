package main

import (
	"strings"

	"felix/agent"
)

/* ================= 引导注入(对话不中断的纠错) ================= */

// InjectGuidance 给指定对话正在进行的回复投递一条「引导」。
//
// 与「停止后再发送」不同,引导不打断本轮:已生成的输出、已执行的工具结果全部保留,
// 引擎在模型下一次请求前把引导作为 user 消息追加进消息序列,模型带着纠错继续同一任务。
//
// 引导同样可以带附件:附件与普通发送同构——只把本地路径清单(按 attach_note 模板)
// 拼进引导文本,由模型自行决定 read / view_image 还是不用,不复制、不预读。
//
// 返回实际注入给模型的完整文本(原话 + 附件清单)与是否投递成功;第一个返回值供前端
// 把 guidance / guidance_lost 事件对上号(退回排队时要用它取回原始附件)。
// ok 为 false 表示该对话当前没有正在运行的回复(前端据此退回普通发送)。
func (a *App) InjectGuidance(convId, text string, images []agent.ImageInput, videos []agent.VideoInput, files []agent.FileInput) (string, bool) {
	if a == nil || a.engine == nil {
		return "", false
	}
	req := agent.StreamRequest{Prompt: text, Images: images, Videos: videos, Files: files}
	a.prepareFiles(&req)
	attachAttachmentPrefix(&req)
	/* 与引擎侧保持同一份文本(引擎注入前会 TrimSpace),否则事件里拿到的 content 与它不等 */
	injected := strings.TrimSpace(req.Prompt)
	if !a.engine.InjectGuidance(convId, injected) {
		return "", false
	}
	return injected, true
}
