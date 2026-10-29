package main

import (
	"fmt"
	"slices"
	"strings"

	"felix/agent"
)

/* ================= 图片发送预处理:与 view_image 共用同一套管线 =================
 *
 * 用户附件(选图/拖拽/粘贴)与模型自己调用 view_image 读到的图片,本质上都是「一张
 * 图要进上下文」,因此预处理完全共用 vision_budget.go 的 prepareViewImage:长边超过
 * maxViewImageSide 等比缩小、体积压到 maxViewImageBytes、超大像素先拒绝;张数上限也
 * 共用 agent.MaxAttachedImages。两条路径对同一张图产出的 data URI、限额判定与失败
 * 文案因此完全一致。
 *
 * 区别只在入口与降级:模型不支持图片输入时,用户附件不读像素,而是把图片复制到
 * 临时目录并拼出链接文本(模型可自行调用 view_image,由读图模型代看)。
 */

// prepareImages 在进入引擎前预处理本次请求附加的图片:
//   - 张数先截断到 agent.MaxAttachedImages(与 view_image 同一上限),超出的在 prompt 中注明;
//   - 模型支持图片输入(VisionModels 含该模型)→ 逐张走 prepareViewImage 后填入 VisionImages;
//   - 不支持(或全部处理失败)→ 复制到临时目录,把本地文件路径以文本拼入 Prompt。
func (a *App) prepareImages(req *agent.StreamRequest, cfg Settings, model string) {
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
	failed := make([]string, 0, len(req.Images))
	if slices.Contains(cfg.VisionModels, model) {
		for _, img := range req.Images {
			prepared, err := prepareViewImage(img.Path)
			if err != nil {
				// 单张失败不影响其它图片;全部失败时下方降级为链接文本。
				// 失败原因要记下来:否则用户附的图会凭空消失,模型也不知道少看了什么。
				failed = append(failed, fmt.Sprintf("%s(%v)", img.Name, err))
				continue
			}
			req.VisionImages = append(req.VisionImages, agent.VisionImage{DataURI: prepared.DataURI, Name: img.Name})
		}
		if len(req.VisionImages) > 0 {
			req.Prompt = withFailedImageNote(req.Prompt, failed)
			return // 至少一张成功即走 vision 直发
		}
		// 全部失败:降级为链接文本(继续走下方逻辑)
	}
	// 模型不支持图片输入,或全部图片处理失败:降级为本地路径文本
	req.Prompt = withFailedImageNote(withImageLinks(req.ConvId, req.Prompt, req.Images), failed)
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

// withFailedImageNote 在 prompt 末尾注明处理失败的图片(空列表原样返回)。
// 部分失败时若不说明,用户附的图会静默消失,模型也无从得知少看了什么。
func withFailedImageNote(prompt string, failed []string) string {
	if len(failed) == 0 {
		return prompt
	}
	var sb strings.Builder
	sb.WriteString(prompt)
	if strings.TrimSpace(prompt) != "" {
		sb.WriteString("\n\n")
	}
	sb.WriteString(fmt.Sprintf("(有 %d 张图片处理失败,已跳过:%s;请告知用户,需要时可让其重新提供)",
		len(failed), strings.Join(failed, "、")))
	return sb.String()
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
