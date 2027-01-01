package compact

import (
	"encoding/json"

	"felix/agent"
)

// decodeToolArgs 解析压缩子 agent 的工具参数:与内置工具同一套严格口径,
// 未知字段报错而不是静默忽略(见 agent.DecodeToolArgs)。
func decodeToolArgs(args json.RawMessage, dst any) error {
	return agent.DecodeToolArgs(args, dst)
}
