package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// judgeTimeout 异常结束判断调用的超时:轻量分类任务,不需要长等待。
const judgeTimeout = 60 * time.Second

// judgeSystemPrompt 异常结束判断的内置默认 system prompt。
// 唯一来源是可编辑片段 prompts/judge.md(嵌入二进制);用户覆盖经宿主注入。
func judgeSystemPrompt() string { return PromptDefault(PromptJudge) }

// JudgeAbnormalEnd 判断助手最后一段回复是否被异常中断(话没说完就被截断)。
// sysPrompt 为判定用的 system prompt(来自可编辑片段 prompts/judge.md),
// 传空则用内置默认渲染。非流式调用同一 API,返回 (是否异常, 判断理由, 错误)。
// 调用失败时返回错误,由调用方按「正常结束」处理(fail-open,不打断用户)。
func JudgeAbnormalEnd(ctx context.Context, client *http.Client, baseURL, apiKey, model, lastText, sysPrompt string) (bool, string, error) {
	if strings.TrimSpace(sysPrompt) == "" {
		sysPrompt = judgeSystemPrompt()
	}
	if strings.TrimSpace(lastText) == "" {
		return false, "", nil
	}
	jctx, cancel := context.WithTimeout(ctx, judgeTimeout)
	defer cancel()
	body := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": "以下是助手回复的最后部分,请判断结尾是否被异常中断:\n\n" + truncate(lastText, 2000)},
		},
		"stream": false,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return false, "", err
	}
	req, err := http.NewRequestWithContext(jctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return false, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return false, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return false, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, "", err
	}
	if len(out.Choices) == 0 {
		return false, "", fmt.Errorf("无返回内容")
	}
	return parseJudgeResult(out.Choices[0].Message.Content)
}

// parseJudgeResult 宽松解析判断结果:从回复中提取 JSON 的 abnormal/reason;
// 解析失败视为「正常结束」(fail-open)。
func parseJudgeResult(content string) (bool, string, error) {
	content = strings.TrimSpace(content)
	start := strings.IndexByte(content, '{')
	end := strings.LastIndexByte(content, '}')
	if start < 0 || end <= start {
		return false, "", fmt.Errorf("无法解析判断结果")
	}
	var r struct {
		Abnormal bool   `json:"abnormal"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &r); err != nil {
		return false, "", err
	}
	return r.Abnormal, r.Reason, nil
}
