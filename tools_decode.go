package main

import (
	"encoding/json"

	"felix/agent"
)

/* ---------------- 工具参数解析 ---------------- */

// decodeToolArgs 是 agent.DecodeToolArgs 的包内别名:内置工具的参数解析一律经它。
//
// 它拒绝目标结构体没声明的字段并报出「未知字段 + 可用参数」。不能退回裸
// json.Unmarshal:那样字段名拼错(如给 grep 传 path 而不是 dir)会被静默忽略、
// 落回默认值,工具照样「成功」返回,模型只看到结果范围不对却查不出原因。
// 写工具尤其不能退让——误拼 mode / expected_version 这类保护参数时,静默忽略
// 会退化成无条件覆盖。
func decodeToolArgs(args json.RawMessage, dst any) error {
	return agent.DecodeToolArgs(args, dst)
}
