package main

import (
	"fmt"
	"os"
	"strings"

	"felix/agent"
)

/* ================= 附件路径清单:统一前置 =================
 *
 * 用户在输入框附带的四类对象(文件、文件夹、图片、视频)在发送时都只发**本地路径**,
 * 不预读内容、不直发 vision,由模型自行决定用哪个工具去查看(文件夹→ls、文件→read、
 * 图片→view_image、视频→view_video)。
 *
 * 路径清单统一拼在**用户原话前面**:模型先读到「本条消息附带哪些本地对象」,再读用户
 * 需求,不会出现「已经答完才想起还有附件」;四类口径一致,也不会出现图片说明在前、
 * 视频说明在后的分裂行为(旧实现是追加在 prompt 之后)。
 *
 * 各级片段的措辞都可编辑:`prompts/file_attach.md` / `image_attach.md` /
 * `video_attach.md` / `video_attach_gif.md`。
 */

// prepareFiles 预处理本次请求附加的文件与文件夹。
// 不做任何读取:只按路径是否存在决定是否标注,清单由 attachAttachmentPrefix 前置。
func (a *App) prepareFiles(req *agent.StreamRequest) {
	if len(req.Files) == 0 {
		return
	}
	// 去重:同一路径既拖放又粘贴时只保留一条
	seen := make(map[string]bool, len(req.Files))
	kept := req.Files[:0]
	for _, f := range req.Files {
		p := strings.TrimSpace(f.Path)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if f.Name == "" {
			f.Name = p
		}
		kept = append(kept, f)
	}
	req.Files = kept
}

// filesAttachNote 生成文件/文件夹路径清单片段(不含原 prompt)。
// 文件夹带「(文件夹)」后缀并提示用 ls,文件提示用 read,让模型不必猜路径是哪种。
func filesAttachNote(files []agent.FileInput) string {
	var lines strings.Builder
	for _, f := range files {
		suffix := ""
		if f.IsDir {
			suffix = "(文件夹)"
		}
		if _, err := os.Stat(f.Path); err != nil {
			fmt.Fprintf(&lines, "- %s%s(已不存在,无法访问)\n", f.Path, suffix)
			continue
		}
		fmt.Fprintf(&lines, "- %s%s\n", f.Path, suffix)
	}
	return promptText("file_attach", map[string]any{"Files": strings.TrimRight(lines.String(), "\n")})
}

// attachAttachmentPrefix 把本次请求各类附件的路径清单统一拼到 prompt 最前面。
// 顺序固定为「文件/文件夹 → 图片 → 视频(含动图说明)」,方便模型按清单逐项处理。
func attachAttachmentPrefix(req *agent.StreamRequest) {
	var blocks []string
	if len(req.Files) > 0 {
		blocks = append(blocks, filesAttachNote(req.Files))
	}
	if len(req.Images) > 0 {
		blocks = append(blocks, imageAttachNote(req.Images))
	}
	if len(req.Videos) > 0 {
		blocks = append(blocks, videoAttachNote(req.Videos))
		if gif := animatedGIFNote(req.Videos); gif != "" {
			blocks = append(blocks, gif)
		}
	}
	if len(blocks) == 0 {
		return
	}
	var sb strings.Builder
	for _, b := range blocks {
		b = strings.TrimRight(b, "\n")
		if b == "" {
			continue
		}
		sb.WriteString(b)
		sb.WriteString("\n\n")
	}
	sb.WriteString(req.Prompt)
	req.Prompt = sb.String()
}
