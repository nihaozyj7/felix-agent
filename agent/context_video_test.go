package agent

import (
	"context"
	"strings"
	"testing"
)

// TestVideoPartShape 校验 video_url part 的结构:fps / media_resolution 与 url 同级,
// 未设置时不出现(交给服务端取默认)。
func TestVideoPartShape(t *testing.T) {
	part := videoPart(VisionVideo{DataURI: "data:video/mp4;base64,AA", Name: "a.mp4", FPS: 2, Resolution: "max"})
	if part["type"] != "video_url" {
		t.Fatalf("type = %v, 期望 video_url", part["type"])
	}
	vu, ok := part["video_url"].(map[string]any)
	if !ok || vu["url"] != "data:video/mp4;base64,AA" {
		t.Fatalf("video_url 结构不对:%+v", part["video_url"])
	}
	if part["fps"] != 2.0 || part["media_resolution"] != "max" {
		t.Fatalf("fps/media_resolution 未设置:%+v", part)
	}

	bare := videoPart(VisionVideo{DataURI: "data:video/mp4;base64,BB"})
	if _, ok := bare["fps"]; ok {
		t.Fatal("未设置 fps 时不应带该字段")
	}
	if _, ok := bare["media_resolution"]; ok {
		t.Fatal("未设置精度档位时不应带该字段")
	}
}

// TestVideoPartFPSClamp 校验越界 fps 被夹到 0.1~10:写出 fps=50 这类值会被服务端
// 拒绝或异常计费(images 模式 interval 极小反推帧率时会撞上)。
func TestVideoPartFPSClamp(t *testing.T) {
	cases := map[float64]float64{50: 10, 0.01: 0.1, 2: 2, 10: 10, 0.1: 0.1}
	for in, want := range cases {
		part := videoPart(VisionVideo{DataURI: "data:video/mp4;base64,AA", FPS: in})
		if part["fps"] != want {
			t.Fatalf("fps %v 应夹到 %v,实际 %v", in, want, part["fps"])
		}
	}
}

// TestBuildMessagesWithVideo 校验带视频的请求:最后一条 user 消息为 vision 数组,
// 含 text 与 video_url part,且图片与视频可以同时出现。
func TestBuildMessagesWithVideo(t *testing.T) {
	msgs := BuildAgentMessagesWithMedia(nil, "", 0, "看看这个动画",
		[]VisionImage{{DataURI: "data:image/png;base64,AA", Name: "a.png"}},
		[]VisionVideo{{DataURI: "data:video/mp4;base64,BB", Name: "a.mp4", FPS: 2}})
	if len(msgs) != 1 {
		t.Fatalf("消息数 = %d, 期望 1", len(msgs))
	}
	parts, ok := msgs[0]["content"].([]map[string]any)
	if !ok {
		t.Fatalf("content 应为 vision 数组,实际 %T", msgs[0]["content"])
	}
	var hasImg, hasVideo bool
	for _, p := range parts {
		switch p["type"] {
		case "image_url":
			hasImg = true
		case "video_url":
			hasVideo = true
		}
	}
	if !hasImg || !hasVideo {
		t.Fatalf("应同时含 image_url 与 video_url,实际 %+v", parts)
	}
}

// TestAttachVideoLimit 校验单轮视频附加上限。
func TestAttachVideoLimit(t *testing.T) {
	var sink []VisionVideo
	ctx := context.WithValue(context.Background(), AttachVideosKey, &sink)
	for i := 0; i < MaxAttachedVideos; i++ {
		if !AttachVideo(ctx, VisionVideo{Name: "v.mp4"}) {
			t.Fatalf("第 %d 个视频应能附加", i+1)
		}
	}
	if AttachVideo(ctx, VisionVideo{Name: "extra.mp4"}) {
		t.Fatalf("超过上限(%d)应拒绝附加", MaxAttachedVideos)
	}
	if AttachVideo(context.Background(), VisionVideo{Name: "x.mp4"}) {
		t.Fatal("收集器未就绪时应返回 false")
	}
}

// TestMediaPlaceholderText 校验降级占位文案按媒体类型区分。
func TestMediaPlaceholderText(t *testing.T) {
	cases := []struct {
		imgs []VisionImage
		vids []VisionVideo
		want string
	}{
		{[]VisionImage{{Name: "a"}}, nil, "[图片已查看(图片内容不保留在上下文中)]"},
		{nil, []VisionVideo{{Name: "v"}}, "[视频已查看(视频内容不保留在上下文中)]"},
		{[]VisionImage{{Name: "a"}}, []VisionVideo{{Name: "v"}}, "[图片/视频已查看(媒体内容不保留在上下文中)]"},
	}
	for _, c := range cases {
		got, _ := mediaPlaceholder(c.imgs, c.vids)["content"].(string)
		if got != c.want {
			t.Fatalf("占位文案 = %q, 期望 %q", got, c.want)
		}
	}
}

// TestEstimateVideoPartTokens 校验视频估算按 fps 缩放:越长/帧率越高的视频估算越大,
// 且有上下限(旧实现取定值 8000,长视频严重低估)。
func TestEstimateVideoPartTokens(t *testing.T) {
	low := estimateVideoPartTokens(0.5)
	def := estimateVideoPartTokens(2)
	high := estimateVideoPartTokens(10)
	if !(low < def && def < high) {
		t.Fatalf("估算应随 fps 递增:0.5fps=%d 2fps=%d 10fps=%d", low, def, high)
	}
	if def != EstimateVideoTokens {
		t.Fatalf("2fps 默认估算 = %d, 期望 %d", def, EstimateVideoTokens)
	}
	if def <= 8000 {
		t.Fatalf("默认估算 %d 应明显高于旧定值 8000(长视频低估)", def)
	}
	if got := estimateVideoPartTokens(0); got != def {
		t.Fatalf("未给 fps 时应用默认口径:%d vs %d", got, def)
	}
	if high > estimateVideoTokensMax {
		t.Fatalf("估算未封顶:%d > %d", high, estimateVideoTokensMax)
	}
	if low < estimateVideoTokensMin {
		t.Fatalf("估算未兜底:%d < %d", low, estimateVideoTokensMin)
	}
}

// TestEstimateVideoTokensUsesPartFPS 校验消息估算读 part 里的 fps:
// 同一段视频 fps 越高,估出的 token 越多。
func TestEstimateVideoTokensUsesPartFPS(t *testing.T) {
	slow := []map[string]any{userMessageWithMedia("", nil, []VisionVideo{{DataURI: "data:video/mp4;base64,AA", FPS: 1}})}
	fast := []map[string]any{userMessageWithMedia("", nil, []VisionVideo{{DataURI: "data:video/mp4;base64,AA", FPS: 8}})}
	if EstimateMessagesTokens(fast) <= EstimateMessagesTokens(slow) {
		t.Fatalf("高 fps 视频应估得更多:fast=%d slow=%d",
			EstimateMessagesTokens(fast), EstimateMessagesTokens(slow))
	}
}

// TestEstimateVideoTokens 校验带视频的消息 token 估算把视频计入(不再只算文本)。
func TestEstimateVideoTokens(t *testing.T) {
	plain := []map[string]any{{"role": "user", "content": "hi"}}
	withVideo := []map[string]any{userMessageWithMedia("hi", nil, []VisionVideo{{DataURI: "data:video/mp4;base64,AA"}})}
	diff := EstimateMessagesTokens(withVideo) - EstimateMessagesTokens(plain)
	if diff < EstimateVideoTokens {
		t.Fatalf("视频 token 未计入:差值 %d < %d", diff, EstimateVideoTokens)
	}
	if !hasVisionContent(withVideo) {
		t.Fatal("带视频的请求应被 hasVisionContent 识别(跳过 bias 校准)")
	}
	if strings.Contains(mediaPlaceholder(nil, nil)["content"].(string), "视频") {
		t.Fatal("无媒体时占位文案不应出现视频")
	}
}
