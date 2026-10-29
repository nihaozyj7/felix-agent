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

/* ================= view_image:让模型主动把图片带进上下文 =================
 *
 * read 只能返回文本,图片必须走视觉通道。本工具由模型自己决定「要不要看、
 * 看哪一张」,而不是把图片无脑塞进上下文(否则一轮几十张截图会直接撑爆预算)。
 *
 * 双模(说明与参数按当前模型能力动态渲染,见 Tool.Dynamic):
 *   - 当前模型支持图片输入 → 图片作为 vision part 附加进本轮上下文,看完即降级为一行占位;
 *   - 当前模型不支持 → 传 prompt,转调设置里的「读图模型」,把它的文字结论回填给当前模型。
 *
 * 限额(见 vision_budget.go):单张读入后长边缩到 maxViewImageSide、体积压到
 * maxViewImageBytes;单轮最多附图 agent.MaxAttachedImages 张,超出即拒绝并提示分批。
 */

// view_image 三种能力视图下的描述文本(力求简短:只讲清「调用后发生什么」与参数)。
const (
	// 支持读图:图片作为视觉输入进上下文,返回一句确认(缩放的图会带括号备注)。
	viewImageDescSelf = "查看指定图片内容。调用后该图片会作为视觉输入直接附加到本轮上下文," +
		"返回结果是一句确认;图片仅本轮可见、不持久保存。" +
		"参数 path:图片路径(相对工作区或绝对路径)。"
	viewImageDescHelperPrefix = "向支持多模态的大模型询问关于指定图片的信息。当前模型不支持图片输入," +
		"本工具会把图片交给读图模型("
	viewImageDescHelperSuffix = ")代看,返回它的文字描述。" +
		"参数 path:图片路径(相对工作区或绝对路径);prompt:你想知道的关于图片的信息(必填)。"
	viewImageDescNoHelper = "向支持多模态的大模型询问关于指定图片的信息,但当前模型不支持图片输入且尚未配置读图模型,调用会失败。" +
		"请提示用户在「设置 → 模型」里指定读图模型;在此之前不要调用本工具。" +
		"参数 path:图片路径;prompt:你想知道的关于图片的信息(必填)。"
)

// viewImageLimitNote 描述里的张数说明(与 agent.MaxAttachedImages 同口径),避免模型一次塞太多图。
func viewImageLimitNote() string {
	return fmt.Sprintf("单轮最多携带 %d 张图片。", agent.MaxAttachedImages)
}

// viewImageSchema 返回 view_image 的参数 schema:需要 prompt 时(读图模型代看)列为必填。
func viewImageSchema(needPrompt bool) json.RawMessage {
	if !needPrompt {
		return json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" }
			},
			"required": ["path"]
		}`)
	}
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" },
			"prompt": { "type": "string", "description": "你想从图中获取的信息(必填,如「描述画面内容」「读出图中的报错文字」)" }
		},
		"required": ["path", "prompt"]
	}`)
}

func init() {
	registerTool(&Tool{
		Name: "view_image",
		Description: "查看图片内容。当前模型支持图片输入时,图片会作为视觉输入直接附加到本轮上下文;" +
			"不支持时把图片交给设置中的「读图模型」代看(此时必须传 prompt)。",
		ReadOnly: true,
		Schema:   viewImageSchema(false),
		// 按当前模型能力切换「说明 + 参数」:支持读图的模型只需 path;
		// 不支持的模型必须带 prompt(交给读图模型),未配置读图模型时明确劝阻调用。
		Dynamic: func(v agent.ToolView) (string, json.RawMessage) {
			if v.VisionCapable {
				return viewImageDescSelf + viewImageLimitNote(), viewImageSchema(false)
			}
			if v.HelperModel != "" {
				return viewImageDescHelperPrefix + v.HelperModel + viewImageDescHelperSuffix, viewImageSchema(true)
			}
			return viewImageDescNoHelper, viewImageSchema(true)
		},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path   string `json:"path"`
				Prompt string `json:"prompt"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			full, err := resolveInWorkspace(ctx, p.Path)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(full)
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				return "", fmt.Errorf("%s 是目录,不是图片", p.Path)
			}
			name := relToWorkspace(ctx, full)
			// 多帧 GIF:图片通道只会读到第一帧(见 gifanim.go),动画过程必然丢失。
			// 这里不返回首帧,直接引导改调 view_video 抽帧,避免模型把第一格当全貌。
			if isAnimatedGIF(full) {
				return animatedGIFViewImageHint(name, gifFrameCount(full)), nil
			}
			// 限额处理:缩放到长边上限、压到体积上限(超限直接给模型可读的失败原因)
			img, err := prepareViewImage(full)
			if err != nil {
				return "", fmt.Errorf("%s 无法作为图片读取:%v", name, err)
			}
			note := ""
			if n := img.Note(); n != "" {
				note = "(" + n + ")"
			}

			// 当前模型能直接看图:把图片附带进本轮上下文,由模型自己看
			if agent.VisionCapable(ctx) {
				ok := agent.AttachImage(ctx, agent.VisionImage{DataURI: img.DataURI, Name: name})
				if !ok {
					return fmt.Sprintf("本轮已附加 %d 张图片,达到单轮上限,图片 %s 未能附加到上下文。"+
						"请先分析已经看到的图片;若确实还要看这张,请在后续轮次重新调用 view_image。",
						agent.MaxAttachedImages, name), nil
				}
				return fmt.Sprintf("已把图片 %s%s 附加到你的上下文(本轮可见),请直接查看图片内容。", name, note), nil
			}
			// 不能看图:交给读图模型,要求模型说明想知道什么
			prompt := strings.TrimSpace(p.Prompt)
			if prompt == "" {
				return "", fmt.Errorf("当前模型不支持图片输入,必须传 prompt 说明想从图中获取什么信息(如「描述画面内容」),由读图模型代看")
			}
			host := agent.HostFrom(ctx)
			if host == nil {
				return "", fmt.Errorf("读图能力不可用(宿主未就绪)")
			}
			desc, err := host.VisionDescribe(ctx, img.DataURI, prompt)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("图片 %s%s 已由读图模型查看,结论如下:\n%s", name, note, desc), nil
		},
	})
}

// animatedGIFViewImageHint 是 view_image 命中多帧 GIF 时返回给模型的提示:
// 不返回首帧,而是说明原因并引导改用 view_video 抽帧。
func animatedGIFViewImageHint(name string, frames int) string {
	return fmt.Sprintf("%s 是多帧 GIF 动图(共 %d 帧),不适合用 view_image 查看:"+
		"图片通道只会保留第一帧,后续帧与动画过程会全部丢失。"+
		"请改用 view_video(path 传该路径)按帧抽取,描述词针对动效本身拟定"+
		"(如「元素如何位移、速度有无变化」「循环的节奏与周期」)。",
		name, frames)
}

// relToWorkspace 把绝对路径转成相对工作区的短路径(工作区外原样返回)。
func relToWorkspace(ctx context.Context, full string) string {
	ws := ctxWorkspace(ctx)
	if ws == "" {
		return full
	}
	if rel, err := filepath.Rel(ws, full); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return full
}
