package main

import (
	"os"
	"strings"

	"felix/agent"
)

/* ================= 附件路径清单:统一附在用户消息之后 =================
 *
 * 用户在输入框附带的三类对象(文件、文件夹、图片)在发送时都只发**本地路径**:
 * 不复制文件、不预读内容、不直发 vision。怎么用这些路径完全交给模型判断
 * (文件夹→ls、文本→read、图片→view_image,也可以完全不用)。
 * 视频不再单独成类:它按普通文件走 req.Files(扩展名判定即普通文件),由模型自己决定怎么处理。
 *
 * 提示词只给一份路径清单,不写任何「怎么用」的指导语:工具怎么用属于工具自己的
 * 文档(提示词文件 base 片段的「工具使用约定」与工具描述),塞进附件说明里只会干扰对用户问题的回答。
 *
 * 清单放在**用户原话之后**,读起来就是「用户说了什么 + 附了哪些文件」,不与问题
 * 正文抢注意力。措辞可编辑:提示词文件 prompts/default.md 的 attach_note 段。
 */

// prepareFiles 预处理本次请求附加的文件与文件夹:只做去重与名称补全,不读取内容。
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

// attachPaths 按固定顺序收集本次请求三类附件的本地路径(文件/文件夹 → 图片)。
// 已不存在的路径直接丢弃:把一个死路径发给模型只会让它白调一次工具。
func attachPaths(req *agent.StreamRequest) []string { return collectPaths(req, true) }

func collectPaths(req *agent.StreamRequest, checkExists bool) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		if checkExists {
			if _, err := os.Stat(p); err != nil {
				return
			}
		}
		paths = append(paths, p)
	}
	for _, f := range req.Files {
		p := f.Path
		// 文件夹用结尾的反斜杠标示(不额外加字),模型据此知道该用 ls 而不是 read
		if f.IsDir && !strings.HasSuffix(p, `\`) && !strings.HasSuffix(p, "/") {
			p += `\`
		}
		add(p)
	}
	for _, img := range req.Images {
		add(img.Path)
	}
	return paths
}

// attachAttachmentPrefix 把本次请求所有附件的路径清单拼到用户原话之后。
//
// 名字保留历史(调用点在 host_adapter.go),但语义已从「前缀」变为「后置清单」。
func attachAttachmentPrefix(req *agent.StreamRequest) {
	appendPathNote(req, attachPaths(req))
}

func appendPathNote(req *agent.StreamRequest, paths []string) {
	if len(paths) == 0 {
		return
	}
	// 模板是可编辑文件,Windows 上很容易存成 CRLF;统一归一成 \n,
	// 否则发出去的 prompt 里会夹 \r,拼出的清单行尾也不一致。
	note := strings.TrimRight(strings.ReplaceAll(promptText("attach_note", map[string]any{
		"Paths": strings.Join(paths, "\n"),
	}), "\r\n", "\n"), "\n")
	if note == "" {
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		req.Prompt = note
		return
	}
	req.Prompt = prompt + "\n\n" + note
}

// 历史在快照、预算计算与压缩前恢复成与首发一致的文本。
func attachHistoryPaths(history []agent.ChatMsg) {
	for i := range history {
		m := &history[i]
		if m.Role != "user" || len(m.Files) == 0 {
			continue
		}
		req := agent.StreamRequest{Prompt: m.Content, Files: m.Files}
		appendPathNote(&req, collectPaths(&req, false)) // 历史路径不重复访问磁盘
		m.Content, m.Files = req.Prompt, nil
	}
}
