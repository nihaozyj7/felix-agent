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
// Wails v2 只传递一个普通返回值。非空即注入全文，空串表示未投递。
func (a *App) InjectGuidance(convId, requestID, guideID, text string, images []agent.ImageInput, files []agent.FileInput) string {
	if a == nil || a.engine == nil || requestID == "" || guideID == "" {
		return ""
	}
	req := agent.StreamRequest{Prompt: text, Images: images, Files: files}
	a.prepareFiles(&req)
	attachAttachmentPrefix(&req)
	injected := strings.TrimSpace(req.Prompt)
	if !a.engine.InjectGuidanceFor(convId, requestID, guideID, injected) {
		return ""
	}
	return injected
}
