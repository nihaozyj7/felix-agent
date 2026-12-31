// Package builtinmcp 提供 felix 内置的 MCP server。
//
// 与用户自行配置的 MCP server(stdio/http/sse,见根包 mcp.go)不同,内置 server
// 直接在本进程内运行:根包用 client.NewInProcessClient 连接,工具仍然以
// `mcp__<server>__<tool>` 命名暴露给模型,因此权限判定、状态展示与外部
// server 完全一致,但无需额外安装任何进程或服务。
package builtinmcp

import (
	"context"

	"github.com/mark3labs/mcp-go/server"
)

// Version 内置 server 对外声明的版本号(仅用于 MCP 握手信息)
const Version = "0.1.0"

// Config 内置 server 运行所需的动态配置。
//
// 由宿主(根包)在每次工具调用时通过 ConfigFunc 读取,因此用户在设置里改动
// 密钥/地址后即时生效,不需要断开重连 MCP。
type Config struct {
	BaseURL string // 搜索服务地址(空 = 使用各 server 的默认地址)
	APIKey  string // 搜索密钥(空 = 报错提示用户去设置)
	// DrawBaseURL / DrawAPIKey 绘图服务(OpenAI 兼容 images 接口)。
	// 绘图密钥为空时宿主根本不会接入 DrawName 这个 server(设置界面填了密钥才启用)。
	DrawBaseURL string
	DrawAPIKey  string
	// DrawOutDir 返回本次绘图结果要保存的目录(宿主传当前对话工作区的 drawings/);
	// nil 或返回空串 = 拿不到工作区,工具报错
	DrawOutDir func(ctx context.Context) string
}

// ConfigFunc 返回当前配置的取值函数
type ConfigFunc func() Config

// Spec 描述一个内置 MCP server 的静态信息
type Spec struct {
	Name        string // 唯一名,工具全名 mcp__<name>__<tool>
	Title       string // 界面显示名
	Description string // 说明
}

// 内置 server 名(工具全名 = mcp__<Name>__<tool>)
const (
	DeepSeekName = "deepseek" // DeepSeek 网页搜索
	// DrawName(AI 绘图)定义在 draw.go
)

// Specs 返回全部内置 server 的描述(顺序稳定)
func Specs() []Spec {
	return []Spec{
		{
			Name:        DeepSeekName,
			Title:       "DeepSeek 网页搜索",
			Description: "DeepSeek 官方搜索接口,按 query 返回标题/链接/摘要",
		},
		{
			Name:        DrawName,
			Title:       "AI 绘图",
			Description: "OpenAI 兼容 images 接口:文生图与参考图编辑,需在设置里填写绘图密钥",
		},
	}
}

// Build 构造指定内置 server;名称未知时返回 false。
// cfg 可为 nil(工具调用时会报告未配置密钥)。
func Build(name string, cfg ConfigFunc) (*server.MCPServer, bool) {
	switch name {
	case DeepSeekName:
		return newDeepSeekServer(cfg), true
	case DrawName:
		return newDrawServer(cfg), true
	}
	return nil, false
}

// IsBuiltin 判断名称是否属于内置 server
func IsBuiltin(name string) bool {
	_, ok := Build(name, nil)
	return ok
}
