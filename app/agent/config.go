package agent

// Config 是 agent 引擎所需的精简配置子集(与宿主完整设置解耦)。
// 引擎只依赖这些字段,便于脱离具体应用复用;宿主在启动对话时
// 从自身设置中提取后传入 Engine.Run。
func loopRoundsForLevel(level string) int {
	switch level {
	case "standard":
		return 2
	case "strict":
		return 5
	default:
		return 1
	}
}

type Config struct {
	// Language 回复语言(注入 system prompt 强制模型使用该语言回复)。
	Language string
	// CompressThreshold 上下文压缩阈值(%),占比达到后触发压缩。
	CompressThreshold float64
	// PermissionMode 工具权限模式:"auto" | "ask" | "yolo"。
	PermissionMode    string
	CurrentPermission func() string // 每次工具判定前获取对话实时权限
	// ToolPermissions 单工具权限覆盖:工具名 → "auto" | "ask"。
	ToolPermissions map[string]string
	// DisabledTools 禁用的工具名列表(内置名或 mcp__server__tool 全名)。
	DisabledTools []string
	// VisionModels 当前支持下述「图片输入」的模型名列表(设置页 VisionModels 的子集)。
	// 引擎据此判断本轮模型能否直接看图:能则 view_image 把图片附进上下文,
	// 不能则工具侧改走读图模型(由宿主实现)。
	VisionModels []string
	LoopPersist  func([]byte) error
	// LoopLevel 为验收档位:fast/standard/strict。LoopRounds 是由档位解析出的固定检测轮次。
	LoopLevel    string
	LoopRounds   int
	LoopModel    string
	LoopThinking string
	LoopOutput   int
	// ShellName 本机 shell 名,即命令执行工具的名字(pwsh/powershell/cmd/sh)。
	// 由宿主探测后注入:系统提示词 base 片段里用 {{.shell}} 引用它,
	// 换机器时提示词文件不需要改。
	ShellName string
	// CommandRisk 返回极危操作的具体原因。
	CommandRisk func(string) string
	// PromptFunc 渲染可编辑提示词片段(用户覆盖优先);为 nil 时用内置默认模板。
	// 由宿主注入,引擎不感知覆盖文件的具体位置与格式。
	PromptFunc PromptFunc
}
