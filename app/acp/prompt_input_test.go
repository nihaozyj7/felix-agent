package acp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

/* ================= prompt 内联输入(图片 / 内嵌文本)专项测试 =================
 *
 * 重点:
 *   - image 块的 base64 解码后原样交给 agent,超限/损坏在协议层就报错(不静默丢失);
 *   - resource 块的内嵌文本原样交给 agent;二进制 blob 拒绝;空资源忽略;
 *   - 张数/体积上限生效(客户端可控的任意大 JSON,必须在解码前拦住);
 *   - 端到端:session/prompt 带 image + resource 时 agent 收到的是解码后的内容。
 */

// 1x1 PNG 的最小字节(内容不重要,只验证字节原样往返)。
var tinyPNG = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}

func imageBlock(mime string, data []byte) contentBlock {
	return contentBlock{Type: "image", MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}
}

func resourceBlock(uri, mime, text string) contentBlock {
	return contentBlock{Type: "resource", Resource: &embeddedResource{URI: uri, MimeType: mime, Text: text}}
}

// 文本 / resource_link / image / resource 混合输入:四类各自归位,文本按序合并。
func TestParsePromptInputMixed(t *testing.T) {
	in, err := parsePromptInput([]contentBlock{
		{Type: "text", Text: "看看这张图和这段代码"},
		{Type: "resource_link", URI: "file:///C:/work/a.go"},
		imageBlock("image/png", tinyPNG),
		resourceBlock("file:///C:/work/b.go", "text/x-go", "package b"),
		{Type: "audio", Data: "AAAA"}, // 未声明支持:忽略
	})
	if err != nil {
		t.Fatalf("parsePromptInput 报错: %v", err)
	}
	if in.Text != "看看这张图和这段代码" {
		t.Errorf("text = %q", in.Text)
	}
	if len(in.Files) != 1 || in.Files[0] != "C:/work/a.go" {
		t.Errorf("files = %v", in.Files)
	}
	if len(in.Images) != 1 {
		t.Fatalf("images = %d, want 1", len(in.Images))
	}
	if in.Images[0].MimeType != "image/png" || !bytes.Equal(in.Images[0].Data, tinyPNG) {
		t.Errorf("图片解码结果不符: %+v", in.Images[0])
	}
	if len(in.Resources) != 1 {
		t.Fatalf("resources = %d, want 1", len(in.Resources))
	}
	r := in.Resources[0]
	if r.URI != "file:///C:/work/b.go" || r.MimeType != "text/x-go" || r.Text != "package b" {
		t.Errorf("resource = %+v", r)
	}
}

// 上限与坏输入:每一条都应报错(而不是静默丢掉用户内容),且报错信息能看出是哪一项。
func TestParsePromptInputRejects(t *testing.T) {
	tooManyImages := make([]contentBlock, 0, MaxPromptImages+1)
	for i := 0; i <= MaxPromptImages; i++ {
		tooManyImages = append(tooManyImages, imageBlock("image/png", tinyPNG))
	}
	tooLargeImage := contentBlock{Type: "image", MimeType: "image/png",
		Data: strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxPromptImageBytes)+8)}

	okText := strings.Repeat("x", MaxPromptResourceBytes)
	cases := []struct {
		name   string
		blocks []contentBlock
		want   string
	}{
		{"图片张数超限", tooManyImages, "图片最多"},
		{"单张图片过大", []contentBlock{tooLargeImage}, "上限"},
		{"图片缺 data", []contentBlock{{Type: "image", MimeType: "image/png"}}, "缺少 base64"},
		{"图片 mime 不对", []contentBlock{{Type: "image", MimeType: "text/plain", Data: "QUJD"}}, "不支持的图片类型"},
		{"图片 base64 损坏", []contentBlock{{Type: "image", MimeType: "image/png", Data: "!!!不是base64!!!"}}, "解码失败"},
		{"单资源过大", []contentBlock{resourceBlock("file:///a", "text/plain", okText+"y")}, "上限"},
		{"资源总量过大", []contentBlock{
			resourceBlock("file:///a", "text/plain", okText),
			resourceBlock("file:///b", "text/plain", okText),
			resourceBlock("file:///c", "text/plain", okText),
		}, "总量"},
		{"资源缺 resource 字段", []contentBlock{{Type: "resource"}}, "缺少 resource"},
		{"二进制 blob 资源", []contentBlock{{Type: "resource", Resource: &embeddedResource{URI: "file:///a.bin", Blob: "AAAA"}}}, "不支持二进制"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parsePromptInput(c.blocks)
			if err == nil {
				t.Fatalf("应当报错, 实际通过")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("错误信息 = %q, 期望含 %q", err.Error(), c.want)
			}
		})
	}
}

// 内嵌文本资源的个数上限。
func TestParsePromptInputResourceCountLimit(t *testing.T) {
	blocks := make([]contentBlock, 0, MaxPromptResources+1)
	for i := 0; i <= MaxPromptResources; i++ {
		blocks = append(blocks, resourceBlock("file:///a.txt", "text/plain", "x"))
	}
	if _, err := parsePromptInput(blocks); err == nil || !strings.Contains(err.Error(), "最多") {
		t.Fatalf("超过资源个数上限应报错, got %v", err)
	}
}

// 空资源(既无 text 也无 blob)忽略,不产生资源项也不报错。
func TestParsePromptInputEmptyResourceIgnored(t *testing.T) {
	in, err := parsePromptInput([]contentBlock{
		{Type: "text", Text: "hi"},
		resourceBlock("file:///empty.txt", "text/plain", ""),
		{Type: "resource", Resource: &embeddedResource{URI: "file:///blank.txt", Text: "   "}},
	})
	if err != nil {
		t.Fatalf("空资源不该报错: %v", err)
	}
	if len(in.Resources) != 0 {
		t.Errorf("空资源应被忽略, got %+v", in.Resources)
	}
	if in.Text != "hi" {
		t.Errorf("text = %q", in.Text)
	}
}

// 端到端:session/prompt 里的 image 与 resource 块经协议分发后,agent 拿到解码后的内容;
// 超限时回 invalid params 而不是把请求交给 agent。
func TestSessionPromptInlineBlocksToAgent(t *testing.T) {
	agent := &fakeAgent{}
	h := newHarness(t, agent)
	h.call(1, "initialize", map[string]any{"protocolVersion": 1})
	h.call(2, "session/new", map[string]any{"cwd": `C:\work`})

	resp, _ := h.call(3, "session/prompt", map[string]any{
		"sessionId": "sess-1",
		"prompt": []map[string]any{
			{"type": "text", "text": "看图并读内嵌代码"},
			{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(tinyPNG)},
			{"type": "resource", "resource": map[string]any{
				"uri": "file:///C:/work/b.go", "mimeType": "text/x-go", "text": "package b",
			}},
		},
	})
	if resp["error"] != nil {
		t.Fatalf("session/prompt 返回错误: %s", resp["error"])
	}
	got := agent.lastPrompt()
	if got.Text != "看图并读内嵌代码" {
		t.Errorf("agent 收到 text = %q", got.Text)
	}
	if len(got.Images) != 1 || got.Images[0].MimeType != "image/png" || !bytes.Equal(got.Images[0].Data, tinyPNG) {
		t.Errorf("agent 收到 images = %+v", got.Images)
	}
	if len(got.Resources) != 1 || got.Resources[0].Text != "package b" || got.Resources[0].URI != "file:///C:/work/b.go" {
		t.Errorf("agent 收到 resources = %+v", got.Resources)
	}

	// 超限:图片张数超上限 → invalid params,且不会进 agent.Prompt
	before := len(agent.prompts)
	over := make([]map[string]any, 0, MaxPromptImages+1)
	for i := 0; i <= MaxPromptImages; i++ {
		over = append(over, map[string]any{"type": "image", "mimeType": "image/png",
			"data": base64.StdEncoding.EncodeToString(tinyPNG)})
	}
	resp, _ = h.call(4, "session/prompt", map[string]any{"sessionId": "sess-1", "prompt": over})
	if resp["error"] == nil {
		t.Fatal("超过图片张数上限应返回错误")
	}
	var rpcErr RPCError
	if err := json.Unmarshal(resp["error"], &rpcErr); err != nil {
		t.Fatalf("解析错误响应失败: %v", err)
	}
	if rpcErr.Code != CodeInvalidParams {
		t.Errorf("错误码 = %d, want %d", rpcErr.Code, CodeInvalidParams)
	}
	if len(agent.prompts) != before {
		t.Errorf("超限请求不应交给 agent, prompts: %d → %d", before, len(agent.prompts))
	}
}

// 内嵌文本资源的文本不进正文,只作为独立资源交给宿主(由宿主落盘成附件)。
func TestParsePromptInputResourceNotInText(t *testing.T) {
	in, err := parsePromptInput([]contentBlock{
		{Type: "text", Text: "总结"},
		resourceBlock("file:///C:/work/b.go", "text/x-go", "package b"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(in.Text, "package b") || in.Text != "总结" {
		t.Errorf("内嵌文本不应混进正文: %q", in.Text)
	}
}
