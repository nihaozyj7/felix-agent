package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// 模拟极危分类与执行端，绝不启动真实命令。
type approvalHost struct {
	loopToolHost
	allow  bool
	asks   []string
	signed bool
}

func (h *approvalHost) AskTool(_ context.Context, ev StreamEvent, _, _ string) bool {
	h.asks = append(h.asks, ev.PermissionReason)
	return h.allow
}
func (h *approvalHost) ExecuteTool(ctx context.Context, _ string, args json.RawMessage) (string, error) {
	h.executed.Add(1)
	h.signed = CriticalApproved(ctx, args) && !CriticalApproved(ctx, json.RawMessage(`{}`))
	return "ok", nil
}
func TestCriticalApproval(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		allow      bool
		asked, ran int
	}{
		{"ask", true, 0, 0}, {"auto", true, 0, 0}, {"yolo", false, 1, 0}, {"yolo", true, 1, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var bodies [][]byte
			srv := toolLoopServer(t, `{"tool_calls":[{"index":0,"id":"one","type":"function","function":{"name":"shell","arguments":"{\"command\":\"mock\",\"background\":true}"}}]}`, &bodies)
			defer srv.Close()
			h := &approvalHost{allow: tc.allow}
			cfg := Config{ShellName: "shell", CommandRisk: func(string) string { return "模拟极危" }, PermissionMode: tc.mode, ToolPermissions: map[string]string{"shell": "auto"}, PromptFunc: func(string, string, map[string]any) string { return "system" }}
			NewEngine(h).Run(StreamRequest{Prompt: "q", RequestId: "r", ConvId: "c"}, cfg, t.TempDir(), srv.URL, "k", "m")
			if len(bodies) != 2 || len(h.asks) != tc.asked || int(h.executed.Load()) != tc.ran || h.signed != (tc.ran > 0) || (tc.asked > 0 && h.asks[0] != "critical:模拟极危") || (tc.asked == 0 && !strings.Contains(string(bodies[1]), "模拟极危")) {
				t.Fatalf("asks=%v executions=%d signed=%v", h.asks, h.executed.Load(), h.signed)
			}
		})
	}
}
