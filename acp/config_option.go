package acp

import (
	"context"
	"encoding/json"
	"strings"
)

/* ================= ACP session configOptions(模型与思考等级) =================
 *
 * ACP v1 的 Session Config Options:会话在 session/new 响应里带一份 configOptions,
 * 客户端用 session/set_config_option 改值。模型与思考等级均由宿主提供。
 *
 * 旧的 models 字段与 session/set_model 方法原样保留(老客户端还在用):
 * 两条入口读写的是同一份会话模型状态,互相同步。
 */

// thoughtSetter 由支持思考档位切换的宿主实现。
type thoughtSetter interface {
	SetThoughtLevel(context.Context, string, string) (SessionModels, error)
}

const (
	ThoughtLevelID        = "thought_level"
	configOptionModelID   = "model"
	configOptionSelect    = "select"
	configOptionCatModel  = "model"
	configOptionModelName = "Model"
)

// SessionConfigOption 一个会话级配置项(协议 SessionConfigOption)。
// 本实现只发 select 型,currentValue 恒为字符串;字段名按 ACP v1 schema。
type SessionConfigOption struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name"`
	Description  string                      `json:"description,omitempty"`
	Category     string                      `json:"category,omitempty"`
	Type         string                      `json:"type"`
	CurrentValue string                      `json:"currentValue"`
	Options      []SessionConfigSelectOption `json:"options,omitempty"`
}

// SessionConfigSelectOption select 型配置项的一个候选值(协议 SessionConfigSelectOption)。
type SessionConfigSelectOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SetConfigOptionParams session/set_config_option 的请求参数。
// Value 保留原始 JSON:先判类型再取值,布尔/数字不会被当成模型名。
type SetConfigOptionParams struct {
	SessionID string          `json:"sessionId"`
	ConfigID  string          `json:"configId"`
	Type      string          `json:"type,omitempty"`
	Value     json.RawMessage `json:"value"`
}

// SetConfigOptionResult session/set_config_option 的响应:协议要求回完整配置集合。
type SetConfigOptionResult struct {
	ConfigOptions []SessionConfigOption `json:"configOptions"`
}

// modelConfigOptions 把会话模型集合翻成 configOptions。
// 没有可选模型时返回 nil(响应里整个字段省略,客户端不画下拉)。
func modelConfigOptions(m SessionModels) []SessionConfigOption {
	if len(m.AvailableModels) == 0 {
		return nil
	}
	opts := make([]SessionConfigSelectOption, 0, len(m.AvailableModels))
	for _, mi := range m.AvailableModels {
		name := mi.Name
		if name == "" {
			name = mi.ModelID
		}
		opts = append(opts, SessionConfigSelectOption{
			Value:       mi.ModelID,
			Name:        name,
			Description: mi.Description,
		})
	}
	result := []SessionConfigOption{{
		ID:           configOptionModelID,
		Name:         configOptionModelName,
		Description:  "该会话使用的模型",
		Category:     configOptionCatModel,
		Type:         configOptionSelect,
		CurrentValue: m.CurrentModelID,
		Options:      opts,
	}}
	if m.ThoughtLevel != nil {
		result = append(result, *m.ThoughtLevel)
	}
	return result
}

// configStringValue 取 select 型配置项的值:必须是 JSON 字符串。
func configStringValue(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", false
	}
	return v, true
}

// parseSessionConfigOptions 校验 session/new 里客户端带的初始 configOptions 形状。
// 协议要求「缺 configId / 重复 configId / value 类型不对」整条请求报 invalid params;
// 未知 configId、type 不符、值不被接受则忽略该项(留到 applySessionConfigOptions 判)。
func parseSessionConfigOptions(raw json.RawMessage) ([]SetConfigOptionParams, *RPCError) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var entries []SetConfigOptionParams
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 的 configOptions 不是数组: " + err.Error()}
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if strings.TrimSpace(e.ConfigID) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 的 configOptions 有缺 configId 的项"}
		}
		if seen[e.ConfigID] {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 的 configOptions 里 configId 重复: " + e.ConfigID}
		}
		seen[e.ConfigID] = true
		if len(e.Value) == 0 || string(e.Value) == "null" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 的 configOptions 项 " + e.ConfigID + " 缺 value"}
		}
		// 模型与思考等级均为 select:值不是字符串即与类型对不上
		if (e.ConfigID == configOptionModelID || e.ConfigID == ThoughtLevelID) && (e.Type == "" || e.Type == configOptionSelect) {
			if _, ok := configStringValue(e.Value); !ok {
				return nil, &RPCError{Code: CodeInvalidParams, Message: "session/new 的 configOptions 项 " + e.ConfigID + " 的 value 不是字符串"}
			}
		}
	}
	return entries, nil
}

// applySessionConfigOptions 按列表顺序应用初始 configOptions(等价于逐个调
// session/set_config_option)。未知 configId、type 不符、值不被接受(模型不在列表里)
// 一律忽略并保留当前值,由响应里的 currentValue 告诉客户端实际生效的结果。
func (s *Server) applySessionConfigOptions(ctx context.Context, sessionID string, entries []SetConfigOptionParams) {
	// 先确定模型,再按其能力校验档位,不依赖客户端传入顺序。
	for _, id := range []string{configOptionModelID, ThoughtLevelID} {
		for _, e := range entries {
			if e.ConfigID != id {
				continue
			}
			if e.Type != "" && e.Type != configOptionSelect {
				continue
			}
			value, ok := configStringValue(e.Value)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			_, _ = s.setOption(ctx, sessionID, id, value)
		}
	}
}

// setSessionModel 调 Agent.SetModel 并把错误归一成 invalid params。
// session/set_model 与 session/set_config_option 两条入口共用。
func (s *Server) setSessionModel(ctx context.Context, sessionID, modelID string) (SessionModels, *RPCError) {
	m, err := s.agent.SetModel(ctx, sessionID, modelID)
	if err != nil {
		return SessionModels{}, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
	}
	return m, nil
}

func (s *Server) setOption(ctx context.Context, sessionID, id, value string) (SessionModels, *RPCError) {
	if id == configOptionModelID {
		return s.setSessionModel(ctx, sessionID, value)
	}
	if h, ok := s.agent.(thoughtSetter); ok && id == ThoughtLevelID {
		m, err := h.SetThoughtLevel(ctx, sessionID, value)
		if err != nil {
			return SessionModels{}, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		return m, nil
	}
	return SessionModels{}, &RPCError{Code: CodeInvalidParams, Message: "未知配置项: " + id}
}

func (s *Server) setConfigOption(ctx context.Context, params json.RawMessage) (any, *RPCError) {
	var p SetConfigOptionParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_config_option 参数解析失败: " + err.Error()}
	}
	if strings.TrimSpace(p.SessionID) == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_config_option 缺少 sessionId"}
	}
	if strings.TrimSpace(p.ConfigID) == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_config_option 缺少 configId"}
	}
	if p.ConfigID != configOptionModelID && p.ConfigID != ThoughtLevelID {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "未知配置项: " + p.ConfigID}
	}
	if p.Type != "" && p.Type != configOptionSelect {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "配置项 " + p.ConfigID + " 的类型是 select,不接受 type=" + p.Type}
	}
	value, ok := configStringValue(p.Value)
	if !ok || strings.TrimSpace(value) == "" {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "session/set_config_option 缺少字符串 value"}
	}
	m, rpcErr := s.setOption(ctx, p.SessionID, p.ConfigID, value)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return SetConfigOptionResult{ConfigOptions: modelConfigOptions(m)}, nil
}
