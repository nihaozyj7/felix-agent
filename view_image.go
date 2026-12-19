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
 * 默认原图直接送视觉通道(不缩放/不压缩);两个可选参数由模型自己决定:
 *   - crop:{x,y,w,h} 只发原图的一块区域(放大细节、定位小目标;坐标原图像素);
 *   - grid 在图上叠加带坐标刻度的网格参考线,刻度恒为原图像素(裁剪后也按原图标注)。
 *   - paths 一次看多张(共用 grid;crop 只配合单张)。
 * 回执一律写明原图尺寸与本次实际发送的区域——模型按坐标操作时得知道自己看的是哪一块。
 * 单轮最多附图 agent.MaxAttachedImages 张,超出即拒绝并提示分批。
 */

// view_image 的参数随能力变化:支持读图的模型只要 path;不支持的模型必须带 prompt
// (交给读图模型代看)。描述文字在提示词文件里按同一组变量分档渲染。

// viewImageSchema 返回 view_image 的参数 schema:需要 prompt 时(读图模型代看)列为必填。
// 字段逐个拼再 join,不在字符串里留尾逗号(那会让整个 schema 不是合法 JSON)。
func viewImageSchema(needPrompt bool) json.RawMessage {
	props := []string{
		`"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" }`,
		`"paths": { "type": "array", "items": { "type": "string" }, "description": "可选:一次再看多张图片(与 path 一起构成本次查看的图片列表);每张都会附图/代看;crop 只能配合单张使用" }`,
	}
	req := []string{`"path"`}
	if needPrompt {
		props = append(props, `"prompt": { "type": "string", "description": "你想从图中获取的信息(必填,如「描述画面内容」「读出图中的报错文字」)" }`)
		req = append(req, `"prompt"`)
	}
	props = append(props,
		`"grid": { "type": "number", "description": "可选:网格间距(像素,如 100)。需要从图中读出像素坐标时传(如按坐标点击/拖拽/裁剪、定位界面元素);叠加带坐标刻度的网格参考线后再发给模型,刻度是该图片的原图像素坐标(裁剪后仍按原图标注);不传则不加(也兼容 {step, labels} 与 true)" }`,
		`"crop": { "type": "object", "description": "可选:只查看原图的一块区域(原图像素坐标,原点左上角),用于放大细节、定位小目标。x/y/w/h 均可省(缺省 x=0、y=0,w/h 到右/下边界),越界自动夹到图内;回执会写明实际查看区域;传了 crop 的图会重编码为 PNG/JPEG", "properties": { "x": { "type": "number", "description": "区域左上角 x(原图像素)" }, "y": { "type": "number", "description": "区域左上角 y(原图像素)" }, "w": { "type": "number", "description": "区域宽(像素)" }, "h": { "type": "number", "description": "区域高(像素)" } } }`,
	)
	return json.RawMessage(`{ "type": "object", "properties": { ` + strings.Join(props, ", ") + ` }, "required": [` + strings.Join(req, ", ") + `] }`)
}

// viewImageTarget 是一张准备完成的图片(名字 + 数据 + 是否多帧 GIF)。
type viewImageTarget struct {
	name      string
	img       preparedImage
	gifFrames int // >1 表示多帧 GIF(只能看到第一帧)
}

// viewImageDesc 生成回执里对一张图的说明:名字(尺寸/查看区域/处理说明)。
// 模型据此判断自己看到的是整张原图还是其中一块、刻度按什么坐标读。
func viewImageDesc(t viewImageTarget) string {
	var parts []string
	if d := t.img.DimsNote(); d != "" {
		parts = append(parts, d)
	}
	if n := t.img.Note(); n != "" {
		parts = append(parts, n)
	}
	if t.gifFrames > 1 {
		parts = append(parts, fmt.Sprintf("注意:%s 是多帧 GIF 动图,共 %d 帧;只能看到第一帧,后续帧与动画过程读取不到", t.name, t.gifFrames))
	}
	if len(parts) == 0 {
		return t.name
	}
	return fmt.Sprintf("%s(%s)", t.name, strings.Join(parts, ";"))
}

// collectViewPaths 合并 path 与 paths(去空、去重,保持顺序)。
func collectViewPaths(path string, paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range append([]string{path}, paths...) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// prepareViewTargets 逐张准备图片:个别失败不影响其余,失败项以文字记在 errs 里。
func prepareViewTargets(ctx context.Context, paths []string, opt viewImageOptions) (targets []viewImageTarget, errs []string) {
	for _, p := range paths {
		full, err := resolveInWorkspace(ctx, p)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s:%v", p, err))
			continue
		}
		info, err := os.Stat(full)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s:%v", p, err))
			continue
		}
		if info.IsDir() {
			errs = append(errs, fmt.Sprintf("%s 是目录,不是图片", p))
			continue
		}
		name := relToWorkspace(ctx, full)
		img, err := prepareViewImageWithOptions(full, opt)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s 无法作为图片读取:%v", name, err))
			continue
		}
		t := viewImageTarget{name: name, img: img}
		// 多帧 GIF:图片通道只能读到第一帧(见 gifanim.go),动画过程必然丢失。
		// 照常返回首帧,但必须在结论里点明帧数,否则模型会把第一格当全貌。
		if isAnimatedGIF(full) {
			t.gifFrames = gifFrameCount(full)
		}
		targets = append(targets, t)
	}
	return targets, errs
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
				Paths  []string        `json:"paths"`
				Prompt string          `json:"prompt"`
				Grid   json.RawMessage `json:"grid"`
				Crop   json.RawMessage `json:"crop"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			grid, err := parseViewGridArgument(p.Grid)
			if err != nil {
				return "", err
			}
			crop, err := parseViewCropArgument(p.Crop)
			if err != nil {
				return "", err
			}
			paths := collectViewPaths(p.Path, p.Paths)
			if len(paths) == 0 {
				return "", fmt.Errorf("缺少 path:要查看的图片路径(一次看多张用 paths)")
			}
			if len(paths) > 1 && crop.Enabled {
				return "", fmt.Errorf("crop 只能配合单张图片使用:要裁剪查看就只传一张,多张请去掉 crop 分开调用")
			}
			opts := viewImageOptions{Grid: grid, Crop: crop}
			targets, errs := prepareViewTargets(ctx, paths, opts)
			if len(targets) == 0 {
				return "", fmt.Errorf("%s", strings.Join(errs, "; "))
			}
			failedNote := ""
			if len(errs) > 0 {
				failedNote = "\n未查看(读取失败):\n- " + strings.Join(errs, "\n- ")
			}

			// 当前模型能直接看图:把图片附带进本轮上下文,由模型自己看
			if agent.VisionCapable(ctx) {
				var attached, blocked []string
				for _, t := range targets {
					if !agent.AttachImage(ctx, agent.VisionImage{DataURI: t.img.DataURI, Name: t.name}) {
						blocked = append(blocked, viewImageDesc(t))
						continue
					}
					attached = append(attached, viewImageDesc(t))
				}
				var b strings.Builder
				if len(attached) == 1 && len(paths) == 1 {
					fmt.Fprintf(&b, "已把图片 %s 附加到你的上下文(本轮可见),请直接查看图片内容。", attached[0])
				} else {
					fmt.Fprintf(&b, "已把 %d 张图片附加到你的上下文(本轮可见),请直接查看图片内容:\n- %s",
						len(attached), strings.Join(attached, "\n- "))
				}
				if len(blocked) > 0 {
					fmt.Fprintf(&b, "\n未附加 %d 张(本轮已附加 %d 张图片,达到单轮上限 %d):\n- %s\n"+
						"请先分析已经看到的图片;若确实还要看这些图,请在后续轮次重新调用 view_image。",
						len(blocked), agent.MaxAttachedImages, agent.MaxAttachedImages, strings.Join(blocked, "\n- "))
				}
				b.WriteString(failedNote)
				return b.String(), nil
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
			var b strings.Builder
			var descErrs []string
			for _, t := range targets {
				desc, derr := host.VisionDescribe(ctx, t.img.DataURI, prompt)
				if derr != nil {
					descErrs = append(descErrs, fmt.Sprintf("%s:%v", t.name, derr))
					continue
				}
				if len(targets) == 1 {
					fmt.Fprintf(&b, "图片 %s 已由读图模型查看,结论如下:\n%s", viewImageDesc(t), desc)
				} else {
					fmt.Fprintf(&b, "图片 %s 已由读图模型查看,结论如下:\n%s\n\n", viewImageDesc(t), desc)
				}
			}
			if b.Len() == 0 {
				return "", fmt.Errorf("%s", strings.Join(descErrs, "; "))
			}
			out := strings.TrimRight(b.String(), "\n")
			if len(descErrs) > 0 {
				out += "\n未查看(读图失败):\n- " + strings.Join(descErrs, "\n- ")
			}
			return out + failedNote, nil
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
