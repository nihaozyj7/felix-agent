package main

import (
	"encoding/json"
	"strings"
	"testing"

	"felix/agent"
)

// 使用宿主实际的渲染器和解析器检查输入、输出协议，不绑定中文标题或指令措辞。
func TestDefaultPromptInputAndOutput(t *testing.T) {
	isolateAppData(t)
	const input = "示例消息\n\"\"\" {{.Text}} {\"key\":42}"
	for _, key := range []string{"meta", "compaction", "compact_oneshot"} {
		t.Run(key, func(t *testing.T) {
			field := "Conversation"
			if key == "meta" {
				field = "Text"
			}
			got := promptText(key, map[string]any{field: input})
			if strings.Count(got, input) != 1 {
				t.Fatalf("输入应原样注入一次: %q", got)
			}
			// 只检查模板提供的输出格式，不能误拿原始消息里的 JSON 或标签当示例。
			format := strings.Replace(got, input, "", 1)
			switch key {
			case "meta":
				var example map[string]string
				if err := json.Unmarshal([]byte(extractJSON(format)), &example); err != nil {
					t.Fatalf("标题与摘要格式不是合法 JSON: %v", err)
				}
				if len(example) != 2 || example["title"] == "" || example["summary"] == "" {
					t.Fatalf("示例应只含 title 和 summary: %v", example)
				}
			case "compact_oneshot":
				body, tagged := parseStateSnapshot(format)
				if !tagged || body == "" || !strings.Contains(format, stateSnapshotClose) {
					t.Fatalf("缺少完整的快照输出协议: %q", format)
				}
			}
		})
	}
}

func TestDefaultCompactPromptChapter(t *testing.T) {
	isolateAppData(t)
	segs := []compactSegment{{ID: "abc01234"}, {ID: "def56789"}}
	list := renderSegmentList(segs)
	for _, quality := range []string{compactQualityHigh, compactQualityMax} {
		got := promptText("compact", map[string]any{
			"Segments": list, "SegmentNum": len(segs), "Quality": qualityDesc(quality),
		})
		for _, token := range []string{list, qualityDesc(quality), "start_line", "out/chapter.json"} {
			if !strings.Contains(got, token) {
				t.Errorf("档位 %s 缺少 %q", quality, token)
			}
		}
		var ch compactChapter
		if err := json.Unmarshal([]byte(extractJSON(got)), &ch); err != nil {
			t.Fatalf("chapter.json 示例与宿主结构不兼容: %v", err)
		}
		if len(ch.Segments) == 0 || ch.Goal == "" || len(ch.Constraints) == 0 || len(ch.Decisions) == 0 ||
			len(ch.State) == 0 || len(ch.Artifacts) == 0 || len(ch.OpenItems) == 0 ||
			len(ch.Verbatim) == 0 || ch.Verbatim[0].Seg == "" || ch.Verbatim[0].Quote == "" {
			t.Errorf("档位 %s 的 chapter.json 示例缺少交接字段: %+v", quality, ch)
		}
	}
}

// base 同时注入两种身份，不能常驻某一侧独有的工具；协同协议只注入协同侧。
func TestDefaultPromptRoleBoundaries(t *testing.T) {
	a := newCollabTestApp(t)
	base := promptText(agent.PromptBase, map[string]any{"Language": "中文"})
	for _, names := range []map[string]bool{collabMainOnlyTools, collabAgentOnlyTools} {
		for name := range names {
			if strings.Contains(base, name) {
				t.Errorf("常驻提示词不应引用角色专属工具 %s", name)
			}
		}
	}
	role := promptText("collab", nil)
	h := &collabHost{app: a}
	if !strings.Contains(h.SystemContext(""), role) || strings.Contains(a.SystemContext(""), role) {
		t.Fatal("协同提示词未按身份隔离")
	}
	for _, token := range []string{"agent_ask", "agent_report", "agent_transcript", "done=true"} {
		if !strings.Contains(role, token) {
			t.Errorf("协同通信协议缺少 %s", token)
		}
	}
}

// 默认描述应能完整放入精简预算，不能靠截断换取省字而丢失后半段的操作限制。
func TestDefaultToolPromptBudget(t *testing.T) {
	isolateAppData(t)
	for _, view := range []agent.ToolView{{VisionCapable: true}, {HelperModel: "helper-model"}} {
		for _, schema := range builtinToolSchemasFor(view) {
			fn, _ := schema["function"].(map[string]any)
			desc, _ := fn["description"].(string)
			if shortDescription(desc, compactToolDescChars) != desc {
				t.Errorf("%v 的默认描述在精简模式会被截断: %s", fn["name"], desc)
			}
		}
	}
}
