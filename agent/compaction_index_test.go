package agent

import "testing"

// TestResetIndexesAfterCompact R18:压缩重建 messages 后,所有按旧下标寻址的
// 跨轮状态都必须重置,否则微压缩边界/真实水位/待降级附图全部错位。
func TestResetIndexesAfterCompact(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "u"},
		{"role": "assistant", "content": "a"},
		{"role": "user", "content": "u2"},
	}
	roundMsgStart := []int{0, 5, 9, 12}
	lastPromptTokens, lastPromptMsgCount := 1234, 7
	pendingVisionIdx := 2
	imgs := []VisionImage{{DataURI: "data:image/png;base64,xx"}}
	vids := []VisionVideo{{DataURI: "data:video/mp4;base64,yy"}}

	resetIndexesAfterCompact(messages, &roundMsgStart, &lastPromptTokens, &lastPromptMsgCount, &pendingVisionIdx, &imgs, &vids)

	if len(roundMsgStart) != 1 || roundMsgStart[0] != len(messages) {
		t.Errorf("roundMsgStart = %v, want [%d](从当前长度重新起算)", roundMsgStart, len(messages))
	}
	if lastPromptTokens != 0 || lastPromptMsgCount != 0 {
		t.Errorf("真实水位基准应归零, got tokens=%d msgs=%d", lastPromptTokens, lastPromptMsgCount)
	}
	if pendingVisionIdx != -1 {
		t.Errorf("pendingVisionIdx = %d, want -1", pendingVisionIdx)
	}
	if imgs != nil || vids != nil {
		t.Errorf("待降级附图/视频应作废, got %v / %v", imgs, vids)
	}

	// 传 nil 指针不得 panic(便于调用方只重置关心的字段)
	resetIndexesAfterCompact(messages, nil, nil, nil, nil, nil, nil)
}
