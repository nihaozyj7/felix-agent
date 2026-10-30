package main

import "felix/agent"

// ThinkingCaps 返回指定模型的思考模式能力(可选档位、每档标签与说明)。
//
// 前端思考下拉完全据此自适应:不能关闭思考的模型不出现「关闭思考」,
// 只有开关没有强度档的模型把三档折叠成「开启思考」,纯推理模型固定一项。
// 规则只在 agent 包(thinkingCapsRules)里定义一份,前端不再按模型名自己猜;
// 它和实际下发参数的 thinkingStrengthRules 由单测保证逐条对应。
func (a *App) ThinkingCaps(model string) agent.ThinkingCaps {
	return agent.ThinkingCapabilities(model)
}
