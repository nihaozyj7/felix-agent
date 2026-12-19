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
 * 图片不再自动裁切/缩放/压缩,原图直接送视觉通道;可选 grid 参数会在图上叠加
 * 带坐标刻度的网格参考线,便于模型按坐标定位目标。
 * 单轮最多附图 agent.MaxAttachedImages 张,超出即拒绝并提示分批。
 */

// view_image 的参数随能力变化:支持读图的模型只要 path;不支持的模型必须带 prompt
// (交给读图模型代看)。描述文字在提示词文件里按同一组变量分档渲染。

// viewImageSchema 返回 view_image 的参数 schema:需要 prompt 时(读图模型代看)列为必填。
func viewImageSchema(needPrompt bool) json.RawMessage {
	gridField := `"grid": { "type": "number", "description": "可选:网格间距(像素,如 100)。提供后在图片上叠加带坐标刻度的网格参考线再发送给模型,便于按坐标定位目标;不传则不加(也兼容 {step, labels} 与 true)" }`
	if !needPrompt {
		return json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" },
				` + gridField + `
			},
			"required": ["path"]
		}`)
	}
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" },
			"prompt": { "type": "string", "description": "你想从图中获取的信息(必填,如「描述画面内容」「读出图中的报错文字」)" },
			` + gridField + `
		},
		"required": ["path", "prompt"]
	}`)
}

func init() {
	registerTool(&Tool{
		Name:     "view_image",
		ReadOnly: true,
		Schema:   viewImageSchema(false),
		// 按当前模型能力切换参数:支持读图的模型只需 path;
		// 不支持的模型必须带 prompt(交给读图模型),未配置读图模型时明确劝阻调用。
		DynamicSchema: func(v agent.ToolView) json.RawMessage {
			return viewImageSchema(!v.VisionCapable)
		},
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Path   string          `json:"path"`
				Prompt string          `json:"prompt"`
				Grid   json.RawMessage `json:"grid"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			grid, gerr := parseViewGridArgument(p.Grid)
			if gerr != nil {
				return "", gerr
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
			// 多帧 GIF:图片通道只能读到第一帧(见 gifanim.go),动画过程必然丢失。
			// 照常返回首帧,但必须在结论里点明帧数,否则模型会把第一格当全貌。
			gifNote := ""
			if isAnimatedGIF(full) {
				gifNote = fmt.Sprintf("(注意:%s 是多帧 GIF 动图,共 %d 帧;只能看到第一帧,后续帧与动画过程读取不到) ",
					name, gifFrameCount(full))
			}
			// 原图透传(不缩放/不裁剪);按需叠加网格参考线。
			img, err := prepareViewImageWithGrid(full, grid)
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
				return fmt.Sprintf("%s已把图片 %s%s 附加到你的上下文(本轮可见),请直接查看图片内容。", gifNote, name, note), nil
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
			return fmt.Sprintf("%s图片 %s%s 已由读图模型查看,结论如下:\n%s", gifNote, name, note, desc), nil
		},
	})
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
