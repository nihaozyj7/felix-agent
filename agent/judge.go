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

// judgeSystemPrompt 异常结束判断的 system prompt:让模型对回复结尾做
// 「正常收尾 / 被中断」二分类,输出紧凑 JSON。
const judgeSystemPrompt = `你是一个对话完整性判断器。判断一段 AI 助手的回复结尾是否为「被异常中断」。
判为异常(被中断)的典型特征:
- 以冒号、逗号、破折号等收尾,明显话没说完(如"现在读取代码,定位问题根源:")
- 宣布即将执行某个动作(读取文件/运行命令/继续分析)但之后没有任何内容
- 句子在半截处停止,语义不完整
判为正常收尾的典型特征:
- 已给出结论、答案或完整的总结
- 礼貌性结束语(如"如果还有问题请告诉我")
- 提出后续建议但当前回答本身已完整
只输出 JSON,不要输出任何其他文字:{"abnormal": true/false, "reason": "简短中文理由"}`

// JudgeAbnormalEnd 判断助手最后一段回复是否被异常中断(话没说完就被截断)。
// 非流式调用同一 API,返回 (是否异常, 判断理由, 错误)。调用失败时返回错误,
// 由调用方按「正常结束」处理(fail-open,不打断用户)。
func JudgeAbnormalEnd(ctx context.Context, client *http.Client, baseURL, apiKey, model, lastText string) (bool, string, error) {
	if strings.TrimSpace(lastText) == "" {
		return false, "", nil
	}
	jctx, cancel := context.WithTimeout(ctx, judgeTimeout)
	defer cancel()
	body := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": judgeSystemPrompt},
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
