package main

import (
	"maps"

	"felix/agent"
)

/* 本文件 = 前端初始化数据(单一来源)。
 *
 * 工具中文名与附图张数上限原先在前端各存了一份:Go 侧新增工具或调整上限时,
 * 前端那份很容易漏改,于是同一条数据在两个地方漂移。这里把后端那份作为唯一
 * 来源下发给前端,前端只在「拿不到后端数据」时用本地兜底表(纯浏览器预览模式)。
 */

// ToolLabelSets 工具显示名数据(内置工具 / MCP 服务 / MCP 工具 / 本机 shell 名)。
type ToolLabelSets struct {
	Builtin    map[string]string            `json:"builtin"`
	McpServers map[string]string            `json:"mcpServers"`
	McpTools   map[string]map[string]string `json:"mcpTools"`
	// Shell 命令执行工具的名字(pwsh / powershell / cmd / sh):它就是本机 shell 名,
	// 前端据此把「执行命令」类的参数标签、摘要文案对齐到实际工具名。
	Shell string `json:"shell"`
}

// ToolLabelSets 返回工具中文显示名表,供前端启动时覆盖本地兜底映射。
func (a *App) ToolLabelSets() ToolLabelSets {
	tools := make(map[string]map[string]string, len(mcpToolLabels))
	for server, m := range mcpToolLabels {
		tools[server] = maps.Clone(m)
	}
	return ToolLabelSets{
		Builtin:    maps.Clone(builtinToolLabels),
		McpServers: maps.Clone(mcpServerLabels),
		McpTools:   tools,
		Shell:      shellToolName(),
	}
}

// AttachImageLimit 单条消息可附带的图片张数上限。
// 用户附件与 view_image 共用 agent.MaxAttachedImages,前端据此限制选图数量。
func (a *App) AttachImageLimit() int { return agent.MaxAttachedImages }
