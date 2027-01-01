package main

import (
	"felix/builtinmcp"
	"felix/drawmcp"
)

/* ================= 工具中文显示名 =================
 *
 * 界面上的工具条、权限确认弹窗、事件 label 统一用中文名:用户看不懂 ls / mcp__deepseek__search
 * 这类内部标识符。本文件的表是唯一来源,启动时经 App.ToolLabelSets 下发给前端
 * (frontend/src/utils/toolNames.ts 只保留兜底映射,用于纯浏览器预览模式与旧数据),
 * tool_labels_test.go 会校验每个内置工具都有中文名。
 */

// builtinToolLabels 内置工具的中文显示名
var builtinToolLabels = map[string]string{
	"ls":         "列出目录",
	"read":       "读取文件",
	"write":      "写入文件",
	"edit":       "编辑文件",
	"glob":       "搜索文件",
	"grep":       "搜索文本",
	"memory":     "记忆",
	"plan":       "任务清单",
	"ocr":        "文字识别",
	"use_skill":  "加载技能",
	"ask_user":   "向你提问",
	"show_files": "展示文件",
	"background": "后台任务",
	"view_image": "读图",
	// view_video 已随视频能力移除;标签留着只为让历史对话里的旧气泡仍显示中文名
	"view_video": "看视频",
	"web_fetch":  "网页抓取",
	// 协同 agent(多对话互联)工具
	"agent_spawn":      "派出协同 agent",
	"agent_send":       "给协同 agent 发消息",
	"agent_inbox":      "协同来信",
	"agent_wait":       "等待协同 agent",
	"agent_transcript": "读对方对话",
	"agent_retry":      "重试协同 agent",
	"agent_stop":       "销毁协同 agent",
	"agent_ask":        "向主对话提问",
	"agent_report":     "上报主对话",
	// screenshot 已随页面截图能力移除;标签留着只为让历史对话里的旧气泡仍显示中文名
	"screenshot": "页面截图",
}

// 命令执行工具的显示名:工具名随探测到的 shell 变化(pwsh/powershell/cmd/sh),
// 静态表里登记不了,由 init 补上;历史对话里的旧名 run_command 一并保留,
// 旧气泡照样显示中文。
func init() {
	builtinToolLabels[shellToolName()] = "执行命令"
	builtinToolLabels["run_command"] = "执行命令"
}

// mcpServerLabels MCP 服务的中文显示名(未登记的沿用服务名本身)
var mcpServerLabels = map[string]string{
	builtinmcp.DeepSeekName: "深度求索",
	drawmcp.DrawName:        "AI 绘图",
}

// mcpToolLabels 各 MCP 服务下工具的中文显示名,按服务名分组
var mcpToolLabels = map[string]map[string]string{
	builtinmcp.DeepSeekName: {"search": "网页搜索"},
	drawmcp.DrawName:        {"draw": "生成 / 编辑图片"},
}

// mcpServerLabel 取 MCP 服务的中文名,未登记则原样返回
func mcpServerLabel(server string) string {
	if l, ok := mcpServerLabels[server]; ok {
		return l
	}
	return server
}

// mcpToolLabelOf 取某个 MCP 服务下工具的中文名,未登记则原样返回
func mcpToolLabelOf(server, tool string) string {
	if m, ok := mcpToolLabels[server]; ok {
		if l, ok := m[tool]; ok {
			return l
		}
	}
	return tool
}

// toolDisplayLabel 返回工具的可读显示名:内置工具取中文名,MCP 工具为「服务 / 工具」
// (内置服务与工具同样中文化),其他名称返回空串(前端据此回落自己的映射表)。
func toolDisplayLabel(name string) string {
	if l, ok := builtinToolLabels[name]; ok {
		return l
	}
	return mcpToolLabel(name)
}
