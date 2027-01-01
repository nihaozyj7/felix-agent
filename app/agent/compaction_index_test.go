package agent

import "testing"

// TestResetIndexesAfterCompact 只重置「确实无法恢复」的跨轮状态,基线保持:
// roundMsgStart 从当前长度重新起算、真实水位归零、已被压掉的待降级附图作废。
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

	resetIndexesAfterCompact(messages, &roundMsgStart, &lastPromptTokens, &lastPromptMsgCount, &pendingVisionIdx, &imgs)

	if len(roundMsgStart) != 1 || roundMsgStart[0] != len(messages) {
		t.Errorf("roundMsgStart = %v, want [%d](从当前长度重新起算)", roundMsgStart, len(messages))
	}
	if lastPromptTokens != 0 || lastPromptMsgCount != 0 {
		t.Errorf("真实水位基准应归零, got tokens=%d msgs=%d", lastPromptTokens, lastPromptMsgCount)
	}
	if pendingVisionIdx != -1 {
		t.Errorf("pendingVisionIdx = %d, want -1", pendingVisionIdx)
	}
	if imgs != nil {
		t.Errorf("待降级附图应作废, got %v", imgs)
	}

	// 传 nil 指针不得 panic(便于调用方只重置关心的字段)
	resetIndexesAfterCompact(messages, nil, nil, nil, nil, nil)
}

// TestResetIndexesRelocatesPendingVision B04:压缩重建 messages 后,幸存的
// 工具附图消息下标会漂移(前面插入摘要块/删掉旧回合),必须找回来继续
// 「调用成功后降级」,否则附图 base64 永久留在上下文里。
func TestResetIndexesRelocatesPendingVision(t *testing.T) {
	attach := mediaAttachMessage([]VisionImage{{DataURI: "data:image/png;base64,QUJD", Name: "shot.png"}})
	userAttach := userMessageWithMedia("看看这张图", []VisionImage{{DataURI: "data:image/png;base64,REVG", Name: "user.png"}})
	imgs := []VisionImage{{DataURI: "data:image/png;base64,QUJD", Name: "shot.png"}}

	cases := []struct {
		name    string
		oldIdx  int
		msgs    []map[string]any
		wantIdx int
		wantImg bool
	}{
		{
			name:   "摘要块插在前、旧回合被删,附图下标后移",
			oldIdx: 3,
			msgs: []map[string]any{
				{"role": "user", "content": SummaryMsgPrefix + "\n摘要"},
				SummaryAckMessage(),
				{"role": "assistant", "content": "a"},
				{"role": "tool", "tool_call_id": "t", "content": "ok"},
				attach,
			},
			wantIdx: 4,
			wantImg: true,
		},
		{
			name:   "附图被压缩删掉",
			oldIdx: 2,
			msgs: []map[string]any{
				{"role": "user", "content": "u"},
				{"role": "assistant", "content": "a"},
			},
			wantIdx: -1,
			wantImg: false,
		},
		{
			name:   "用户附件附图不被当成待降级工具附图",
			oldIdx: 2,
			msgs: []map[string]any{
				userAttach,
				{"role": "assistant", "content": "a"},
			},
			wantIdx: -1,
			wantImg: false,
		},
		{
			name:   "工具附图与用户附件共存时定位工具附图",
			oldIdx: 4,
			msgs: []map[string]any{
				userAttach,
				{"role": "assistant", "content": "a"},
				{"role": "tool", "tool_call_id": "t", "content": "ok"},
				attach,
			},
			wantIdx: 3,
			wantImg: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			idx := c.oldIdx
			pending := append([]VisionImage(nil), imgs...)
			resetIndexesAfterCompact(c.msgs, nil, nil, nil, &idx, &pending)
			if idx != c.wantIdx {
				t.Fatalf("pendingVisionIdx = %d, want %d", idx, c.wantIdx)
			}
			if (pending != nil) != c.wantImg {
				t.Fatalf("pendingImages 保留状态 = %v, want 保留=%v", pending != nil, c.wantImg)
			}
			if c.wantIdx >= 0 && !isToolAttachMessage(c.msgs[c.wantIdx]) {
				t.Fatalf("定位到的 messages[%d] 不是工具附图消息", idx)
			}
		})
	}
}

// TestResetIndexesNoPendingNorFalseRelocate 压前就没有待降级附图时,
// 压缩后也不得把用户附件附图误标成待降级(pendingVisionIdx 必须保持 -1)。
func TestResetIndexesNoPendingNorFalseRelocate(t *testing.T) {
	msgs := []map[string]any{
		userMessageWithMedia("看图", []VisionImage{{DataURI: "data:image/png;base64,REVG", Name: "user.png"}}),
		mediaAttachMessage([]VisionImage{{DataURI: "data:image/png;base64,QUJD", Name: "shot.png"}}),
	}
	idx := -1
	var pending []VisionImage
	resetIndexesAfterCompact(msgs, nil, nil, nil, &idx, &pending)
	if idx != -1 || pending != nil {
		t.Fatalf("无待降级附图时不得新标一个: idx=%d pending=%v", idx, pending)
	}
}
