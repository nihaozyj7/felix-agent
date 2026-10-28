package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

/* ================= 视频代看模型:让不支持视频的模型也能「看视频」 =================
 *
 * 当前对话模型不支持视频输入时,view_video / 视频附件把视频交给设置里的
 * 「视频代看模型」,由它看,再把文字结论回填给当前模型。与读图模型的区别只有
 * content part(video_url 而不是 image_url)。
 */

// VideoDescribe 用设置中的视频代看模型描述一段视频(agent.Host 实现)。
func (a *App) VideoDescribe(ctx context.Context, dataURI string, fps float64, prompt string) (string, error) {
	cfg := a.loadSettings()
	helper := normalizeVideoHelper(cfg.VideoHelperModel, cfg.VideoModels)
	if helper == "" {
		return "", fmt.Errorf("未配置视频代看模型:请在「设置 → 模型」里选定一个支持视频输入的模型作为视频代看模型")
	}
	if strings.TrimSpace(prompt) == "" {
		prompt = "请详细描述这段视频的内容:画面主体、动作变化、场景与节奏;若为动画或游戏画面,说明镜头与关键动作。"
	}
	if fps <= 0 {
		fps = normalizeVideoFps(cfg.VideoFps)
	}
	text, err := callLLMVideo(ctx, sharedLLMClient120(), cfg.APIServer, cfg.APIKey, helper, prompt, dataURI, fps)
	if err != nil {
		return "", fmt.Errorf("视频代看模型 %s 调用失败:%v", helper, err)
	}
	return text, nil
}

// VideoPrefs 返回视频处理设置:ffmpeg 路径(空 = 自动探测 PATH)与默认抽帧帧率。
func (a *App) VideoPrefs() (string, float64) {
	cfg := a.loadSettings()
	return cfg.FFmpegPath, normalizeVideoFps(cfg.VideoFps)
}

// callLLMVideo 以 vision content(text + video_url data URI)做一次非流式调用。
func callLLMVideo(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt, dataURI string, fps float64) (string, error) {
	video := map[string]any{"type": "video_url", "video_url": map[string]any{"url": dataURI}}
	if fps > 0 {
		video["fps"] = fps
	}
	content := []map[string]any{
		{"type": "text", "text": prompt},
		video,
	}
	payload, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": content}},
		"stream":   false,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("视频代看请求失败(HTTP %d):%s", resp.StatusCode, truncate(string(data), 300))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("视频代看模型返回空 choices")
	}
	text := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if text == "" {
		return "", fmt.Errorf("视频代看模型返回了空结论(可能被内容过滤或触到长度上限),请换个提问方式重试")
	}
	return text, nil
}
