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

// judgeTimeout 异常结束判断调用的超时:轻量分类任务(输出一个短 JSON),
// 不需要长等待。这个调用位于「回复收尾 → done 事件」的关键路径上:
// 判定跑完前端才收到 done,原先 60s 超时意味着最坏情况用户多等一分钟。
// 收到数秒级后,超时按「正常结束」处理(fail-open),用户最多多等几秒。
// 声明为变量便于测试覆盖。
var judgeTimeout = 8 * time.Second

// judgeMaxOutputTokens 判定输出的 token 上限:只需要一个 short JSON
// ({"abnormal":bool,"reason":"..."}),不限制输出会让模型先长篇思考再回答,
// 拖慢收尾——思考参数在下文显式关闭,输出上限兜住「关不掉思考」的模型。
const judgeMaxOutputTokens = 512

// judgeSystemPrompt 异常结束判断的内置默认 system prompt。
// 唯一来源是提示词文件 prompts/default.md 的 judge 段;用户覆盖经宿主注入。
func judgeSystemPrompt() string { return PromptDefault(PromptJudge) }

// JudgeAbnormalEnd 判断助手最后一段回复是否被异常中断(话没说完就被截断)。
// sysPrompt 为判定用的 system prompt(来自提示词文件 prompts/default.md 的 judge 段),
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
		"stream":     false,
		"max_tokens": judgeMaxOutputTokens,
	}
	// 对已收录思考家族的模型显式关闭思考:判定只是轻量分类,思考态纯属浪费收尾时间
	// 与 token。无法关闭思考的家族(如 Always 档)不注入参数,由输出上限兜住。
	for k, v := range ThinkingParamFor(model, ThinkingOff) {
		body[k] = v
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
	defer func() { _ = resp.Body.Close() }()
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
