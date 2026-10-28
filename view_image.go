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
 * 双模:
 *   - 当前模型支持图片输入 → 图片作为 vision part 附加进本轮上下文,看完即降级为地址文本;
 *   - 当前模型不支持 → 转调设置里的「读图模型」,由它描述,再把文字结论回填给当前模型。
 */

func init() {
	registerTool(&Tool{
		Name: "view_image",
		Description: "查看一张图片的真实内容(不是只看文件名)。read 只能读文本,看图片必须用本工具。" +
			"当前模型支持图片输入时,图片会直接附加到你的上下文,由你自己看;" +
			"当前模型不支持图片输入时,本工具会把图片交给设置中的「读图模型」,请同时传 prompt 说明你想从图中知道什么。" +
			"图片只在本轮可见,不会被持久保存:需要再次查看时重新调用本工具。",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "图片路径(相对工作区或绝对路径)" },
				"prompt": { "type": "string", "description": "可选:当前模型不支持图片输入时,说明想从图中获取什么信息(如「描述画面内容」「读出图中的报错文字」)" }
			},
			"required": ["path"]
		}`),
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
			if !agent.VisionCapable(ctx) {
				return "", fmt.Errorf("当前模型 %s 不支持图片输入,请在设置 → 模型里指定「读图模型」后再调用本工具", agent.Model(ctx))
			}
			uri, err := imageDataURI(full)
			if err != nil {
				return "", fmt.Errorf("%s 无法作为图片读取:%v", name, err)
			}
			agent.AttachImage(ctx, agent.VisionImage{DataURI: uri, Name: name})
			return fmt.Sprintf("已把图片 %s 附加到你的上下文(本轮可见),请直接查看图片内容。", name), nil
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
