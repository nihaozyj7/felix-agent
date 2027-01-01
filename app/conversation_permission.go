package main

import "felix/agent"

// SetConversationPermission 只更新当前对话，不改新对话默认值。
func (a *App) SetConversationPermission(convId, mode string) {
	if convId == "" {
		return
	}
	if mode != "auto" && mode != "yolo" {
		mode = "ask"
	}
	a.convPermissions.Store(convId, mode)
}

func (a *App) conversationConfig(cfg Settings, convId string) agent.Config {
	config := cfg.agentConfig()
	fallback := cfg.PermissionMode
	config.CurrentPermission = func() string {
		if mode, ok := a.convPermissions.Load(convId); ok {
			return mode.(string)
		}
		return fallback
	}
	config.PermissionMode = config.CurrentPermission()
	return config
}
