package main

import (
	"fmt"
	"strings"

	"felix/agent"
)

/* ================= 图片发送预处理:一律只发路径 =================
 *
 * 用户附件(选图/拖拽/粘贴)发送时**不再把图片内容塞进请求体**,只把本地文件路径
 * 拼进提示词,由模型自行决定要不要调用 view_image 去看。
 *
 * 为什么不再直发 vision:
 *   - 可复用:图片一旦以 base64 进入当轮请求,后续轮次的上下文里就只剩「用户说了
 *     一句话」,再追问细节时模型手里已经没有那张图;路径留在消息里则任何时候都能
 *     重新读(agent.ImageInput 只存路径,历史消息也是路径)。
 *   - 省 token:一次直发一张大图就是几千 token,而多数提问根本不需要再看图。
 *   - 口径统一:视频本就是「只发路径 + view_video 按需抽帧」,图片沿用同一套语义,
 *     不会出现「附视频时模型要主动看、附图片时被动看」的分裂行为。
 *
 * 代价是模型可能不看就答,因此提示片段(prompts/image_attach.md)必须明确「本条消息
 * 附带本地文件路径,需要时用 view_image 查看」——已在片段里写明。
 *
 * 注意:view_image 工具内部仍会把图片以 data URI / vision part 附进本轮上下文
 * (见 vision_budget.go),那是工具自己的调用语义,与这里的用户附件无关。
 */

// prepareImages 在进入引擎前预处理本次请求附加的图片:
//   - 动图(GIF)先摘出去转走视频链路,不占图片名额;
//   - 张数截断到 agent.MaxAttachedImages(与 view_image 同一上限),超出的在 prompt 中注明;
//   - 其余一律把本地路径拼进 Prompt,不读像素、不填 VisionImages。
func (a *App) prepareImages(req *agent.StreamRequest) {
	if len(req.Images) == 0 {
		return
	}
	// 动图分流必须在「按图片名额截断」之前:多帧 GIF 不属于图片通道,不该占图片名额。
	// 三种入口(拖放/文件对话框/粘贴)最终都汇到 req.Images,所以只在这里分流一次。
	req.Images = detachAnimatedGIFs(req)
	if len(req.Images) == 0 {
		return // 全是动图:已转交视频链路,交由 prepareVideos 处理
	}
	req.Images, req.Prompt = limitRequestImages(req.Images, req.Prompt)
	req.Prompt = withImageLinks(req.Prompt, req.Images)
}

// detachAnimatedGIFs 把多帧 GIF(动图)从图片列表摘出来、改挂到视频列表,
// 返回剩下的真·静态图片。
//
// 为什么必须摘:GIF 进 vision 通道时,Go 的解码器与 OpenAI 兼容端点都只取首帧
// (见 vision_budget.go 顶部注释),动画信息会静默丢失,而模型会拿首帧当全貌描述。
// 转到 req.Videos 后由 prepareVideos 走既有的「路径文本 + view_video 抽帧代看」链路。
func detachAnimatedGIFs(req *agent.StreamRequest) []agent.ImageInput {
	keep := make([]agent.ImageInput, 0, len(req.Images))
	for _, img := range req.Images {
		if isAnimatedGIF(img.Path) {
			req.Videos = append(req.Videos, agent.VideoInput{Path: img.Path, Name: img.Name})
			continue
		}
		keep = append(keep, img)
	}
	return keep
}

// limitRequestImages 把一条消息携带的图片截断到 agent.MaxAttachedImages 张(与 view_image 同一上限)。
// 超出的图片直接丢弃,并在 prompt 末尾注明,让模型知道有图被忽略,而不是被静默吞掉。
func limitRequestImages(images []agent.ImageInput, prompt string) ([]agent.ImageInput, string) {
	limit := agent.MaxAttachedImages
	if len(images) <= limit {
		return images, prompt
	}
	skipped := len(images) - limit
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(fmt.Sprintf("(本条消息附带了 %d 张图片,超过单轮 %d 张上限,只处理前 %d 张,其余 %d 张已忽略)",
		len(images), limit, limit, skipped))
	return images[:limit], sb.String()
}
