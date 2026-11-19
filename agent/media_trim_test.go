package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPayloadBytesCountsBase64 token 估算看不见内联媒体的真实体积,
// 护栏只能靠序列化;这里保证它确实把 base64 体积算进去。
func TestPayloadBytesCountsBase64(t *testing.T) {
	big := strings.Repeat("A", 1<<20) // 1MB base64 正文
	msgs := []map[string]any{
		{"role": "user", "content": "看看这张图"},
		visionAttachMessage([]VisionImage{{DataURI: "data:image/png;base64," + big, Name: "a.png"}}),
	}
	got := PayloadBytes(msgs)
	if got < 1<<20 {
		t.Fatalf("PayloadBytes = %d,应把 1MB 图片正文算进去", got)
	}
	// 纯文本消息远小于媒体消息
	if tiny := PayloadBytes([]map[string]any{{"role": "user", "content": "hi"}}); tiny > 200 {
		t.Fatalf("纯文本 PayloadBytes = %d,异常偏大", tiny)
	}
}

// TestDegradeOldestVisionMessage 护栏:从最早的一条媒体消息开始降级,
// 末尾 keep 条保留(最近一轮刚附的那条还要送给模型看)。
func TestDegradeOldestVisionMessage(t *testing.T) {
	imgs := func(name string) map[string]any {
		return mediaAttachMessage([]VisionImage{{DataURI: "data:image/png;base64,AAA", Name: name}}, nil)
	}
	msgs := []map[string]any{
		{"role": "user", "content": "开始"},
		imgs("old1.png"),
		{"role": "assistant", "content": "看过了"},
		imgs("old2.png"),
		imgs("new.png"),
	}

	// 第 1 次:最早那条被降级,仍是纯文本占位
	if !degradeOldestVisionMessage(msgs, 1) {
		t.Fatal("应能降级最早一条媒体消息")
	}
	if _, ok := msgs[1]["content"].([]map[string]any); ok {
		t.Fatalf("msgs[1] 应已降级为文本,实际仍是数组")
	}
	if txt, ok := msgs[1]["content"].(string); !ok || !strings.Contains(txt, "已移除") {
		t.Fatalf("降级占位文案异常:%v", msgs[1]["content"])
	}
	// 被降级的那条不再序列化出 base64
	b, _ := json.Marshal(msgs[1])
	if strings.Contains(string(b), "base64") {
		t.Fatalf("降级后仍残留 base64:%s", string(b))
	}

	// 第 2 次:降掉 old2,只剩最近一条
	if !degradeOldestVisionMessage(msgs, 1) {
		t.Fatal("应能降级第二条媒体消息")
	}
	// 第 3 次:只剩 keep 条,不能再降
	if degradeOldestVisionMessage(msgs, 1) {
		t.Fatal("最近 keep 条不应被降级")
	}
	if _, ok := msgs[4]["content"].([]map[string]any); !ok {
		t.Fatal("最近一条媒体消息应保持原样")
	}

	// 纯文本消息不受影响
	if msgs[2]["content"] != "看过了" {
		t.Fatalf("非媒体消息被误改:%v", msgs[2]["content"])
	}
}

// TestDegradeOldestVisionSkipsTextParts 只含 text part 的数组型 content
// 不算媒体消息(不应被护栏降级覆盖)。
func TestDegradeOldestVisionSkipsTextParts(t *testing.T) {
	msgs := []map[string]any{
		{"role": "user", "content": []map[string]any{{"type": "text", "text": "纯文本 part"}}},
	}
	if degradeOldestVisionMessage(msgs, 0) {
		t.Fatal("不含 image_url/video_url 的消息不应被降级")
	}
	if parts, ok := msgs[0]["content"].([]map[string]any); !ok || parts[0]["type"] != "text" {
		t.Fatalf("消息被误改:%v", msgs[0]["content"])
	}
}
