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

/* ================= 读图模型:让不支持图片的模型也能「看图」 =================
 *
 * 当前对话模型不支持图片输入时,view_image 把图片交给设置里的「读图模型」,
 * 由它看,再把文字结论回填给当前模型。这样纯文本模型也能获得图片信息,
 * 只是拿到的是一次性描述(不会持久保存在上下文里)。
 */

// VisionDescribe 用设置中的读图模型描述一张图片(agent.Host 实现)。
func (a *App) VisionDescribe(ctx context.Context, dataURI, prompt string) (string, error) {
	cfg := a.loadSettings()
	helper := normalizeVisionHelper(cfg.VisionHelperModel, cfg.VisionModels)
	if helper == "" {
		return "", fmt.Errorf("未配置读图模型:请在「设置 → 模型」里选定一个支持图片输入的模型作为读图模型")
	}
	if strings.TrimSpace(prompt) == "" {
		prompt = "请详细描述这张图片的内容;若为截图,重点说明界面元素与可读文字。"
	}
	text, err := callLLMVision(ctx, sharedLLMClient120(), cfg.APIServer, cfg.APIKey, helper, prompt, dataURI, cfg.VisionHelperThinking)
	if err != nil {
		return "", fmt.Errorf("读图模型 %s 调用失败:%v", helper, err)
	}
	return text, nil
}

// callLLMVision 以 vision content(text + image_url data URI)做一次非流式调用。
// 与 callLLMWithCtx 的区别只有 content 结构:图片必须是数组型 content。
func callLLMVision(ctx context.Context, client *http.Client, baseURL, apiKey, model, prompt, dataURI string, thinking ...string) (string, error) {
	content := []map[string]any{
		{"type": "text", "text": prompt},
		{"type": "image_url", "image_url": map[string]any{"url": dataURI}},
	}
	body := map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": content}},
		"stream":   false,
	}
	if len(thinking) > 0 && thinking[0] != "" {
		for k, v := range thinkingParamFor(model, thinking[0]) {
			body[k] = v
		}
	}
	payload, err := json.Marshal(body)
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
		return "", fmt.Errorf("读图请求失败(HTTP %d):%s", resp.StatusCode, truncate(string(data), 300))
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
		return "", fmt.Errorf("读图模型返回空 choices")
	}
	text := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if text == "" {
		// 空结论不能当成功回填:上层会拼出「结论如下:」后面什么都没有的半句话
		return "", fmt.Errorf("读图模型返回了空结论(可能被内容过滤或触到长度上限),请换个提问方式重试")
	}
	return text, nil
}
