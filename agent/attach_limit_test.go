package agent

import (
	"context"
	"testing"
)

// TestAttachImageLimit 校验单轮附图张数上限:超过 MaxAttachedImages 的登记被拒绝并返回 false。
func TestAttachImageLimit(t *testing.T) {
	var sink []VisionImage
	ctx := context.WithValue(context.Background(), AttachImagesKey, &sink)

	for i := 0; i < MaxAttachedImages; i++ {
		if !AttachImage(ctx, VisionImage{Name: "img.png"}) {
			t.Fatalf("第 %d 张应允许附加", i+1)
		}
	}
	if AttachImage(ctx, VisionImage{Name: "extra.png"}) {
		t.Fatalf("超过上限(%d)应拒绝附加", MaxAttachedImages)
	}
	if len(sink) != MaxAttachedImages {
		t.Fatalf("收集器数量 = %d,期望 %d", len(sink), MaxAttachedImages)
	}

	// 收集器未注入(直接调用时)返回 false,不 panic
	if AttachImage(context.Background(), VisionImage{Name: "x.png"}) {
		t.Fatalf("无收集器时应返回 false")
	}
}
