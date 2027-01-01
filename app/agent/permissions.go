package agent

import (
	"context"
	"encoding/json"
	"strings"
)

type criticalApproval struct{}

// CriticalApproved 仅引擎在极危审批通过后签发，随单次工具上下文失效。
func CriticalApproved(ctx context.Context, args json.RawMessage) bool {
	approved, ok := ctx.Value(criticalApproval{}).(string)
	return ok && approved == string(args)
}

// DecidePermissionArgs 单工具设置只能收紧权限。工作目录不是安全边界，
// 非 YOLO 下任意命令和外部服务都不能依靠只读声明免审。
func DecidePermissionArgs(tool *Tool, args json.RawMessage, cfg Config, confirmed bool) (bool, string) {
	name := tool.Name
	yolo := cfg.PermissionMode == "yolo"
	ask := cfg.ToolPermissions[name] == "ask"
	if name != "" && name == cfg.ShellName {
		var p struct {
			Command string `json:"command"`
		}
		if cfg.CommandRisk != nil && json.Unmarshal(args, &p) == nil {
			if reason := cfg.CommandRisk(strings.TrimSpace(p.Command)); reason != "" {
				return false, "critical:" + reason
			}
		}
		if !yolo || ask {
			return false, "shell"
		}
	}
	if (strings.HasPrefix(name, "mcp__") || name == "web_fetch") && (!yolo || ask) {
		return false, "external"
	}
	if name == "memory" && !yolo {
		var p struct {
			Scope string `json:"scope"`
		}
		if json.Unmarshal(args, &p) != nil || strings.TrimSpace(p.Scope) != "project" {
			return false, "outside"
		}
	}
	if tool.AlwaysAsk && !confirmed {
		return false, "always"
	}
	if confirmed || tool.IsReadOnly(args) || tool.NoConfirm {
		return true, ""
	}
	if ask || (!yolo && cfg.PermissionMode != "auto") {
		return false, "ask"
	}
	return true, ""
}

// 预取与串行路径共用判定。工作区外写入始终需要单次授权。
func toolPermission(host Host, tool *Tool, args json.RawMessage, cfg Config, ws string) (bool, string, string) {
	allowed, why := DecidePermissionArgs(tool, args, cfg, false)
	outside := host.OutsideWriteTarget(tool.Name, args, ws)
	if outside != "" {
		if !tool.IsReadOnly(args) {
			return false, "outside", outside
		}
		if cfg.PermissionMode != "yolo" {
			return false, "outsideRead", outside
		}
	}
	return allowed, why, outside
}
