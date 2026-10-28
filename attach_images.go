package main

import (
	"slices"

	"felix/agent"
)

/* ================= 图片发送预处理:与 view_image 共用同一套管线 =================
 *
 * 用户附件(选图/拖拽/粘贴)与模型自己调用 view_image 读到的图片,本质上都是「一张
 * 图要进上下文」,因此预处理完全共用 vision_budget.go 的 prepareViewImage:长边超过
 * maxViewImageSide 等比缩小、体积压到 maxViewImageBytes、超大像素先拒绝。两条路径
 * 对同一张图产出的 data URI、限额判定与失败文案因此完全一致。
 *
 * 区别只在入口与降级:模型不支持图片输入时,用户附件不读像素,而是把图片复制到
 * 临时目录并拼出链接文本(模型可自行调用 view_image,由读图模型代看)。
 */

// prepareImages 在进入引擎前预处理本次请求附加的图片:
//   - 模型支持图片输入(VisionModels 含该模型)→ 逐张走 prepareViewImage(与 view_image
//     同一套限额)后填入 VisionImages;
//   - 不支持(或全部处理失败)→ 复制到临时目录,把本地文件路径以文本拼入 Prompt。
func (a *App) prepareImages(req *agent.StreamRequest, cfg Settings, model string) {
	if len(req.Images) == 0 {
		return
	}
	if slices.Contains(cfg.VisionModels, model) {
		for _, img := range req.Images {
			prepared, err := prepareViewImage(img.Path)
			if err != nil {
				continue // 单张失败不影响其它图片;全部失败时下方降级为链接文本
			}
			req.VisionImages = append(req.VisionImages, agent.VisionImage{DataURI: prepared.DataURI, Name: img.Name})
		}
		if len(req.VisionImages) > 0 {
			return // 至少一张成功即走 vision 直发
		}
		// 全部失败:降级为链接文本(继续走下方逻辑)
	}
	req.Prompt = withImageLinks(req.ConvId, req.Prompt, req.Images)
}
