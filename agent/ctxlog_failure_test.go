package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felix/ctxlog"
)

// TestClassifyLLMError 错误归类:日志里的 errKind 是排查「网关看着正常、客户端却报错」
// 的第一手线索(idle_timeout = 上游长时间不吐数据,http_5xx = 上游真错了)。
// 归类依赖 stream.go / judge.go 的错误文案,改文案必须同步这里。
func TestClassifyLLMError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"成功", nil, ""},
		{"空闲超时", fmt.Errorf("模型响应空闲超时(180s 无数据到达)"), "idle_timeout"},
		{"流提前断开", fmt.Errorf("响应流提前断开(未收到结束标记,且本轮没有任何正文)"), "stream_broken"},
		{"HTTP 5xx", fmt.Errorf("HTTP 500: internal server error"), "http_5xx"},
		{"HTTP 4xx", fmt.Errorf("HTTP 402: insufficient balance"), "http_4xx"},
		{"网络错误", fmt.Errorf("Post \"https://api.x/v1\": dial tcp: connectex: connection refused"), "network"},
		{"读超时", fmt.Errorf("read tcp 10.0.0.2:5566->10.0.0.1:443: i/o timeout"), "network"},
		{"用户取消", fmt.Errorf("stream: %w", context.Canceled), "canceled"},
		{"未知", fmt.Errorf("boom"), "other"},
	}
	for _, c := range cases {
		if got := classifyLLMError(c.err); got != c.want {
			t.Errorf("%s: classifyLLMError(%v) = %q, want %q", c.name, c.err, got, c.want)
		}
	}
	// 上下文超窗有专门归类:它触发「强制压缩后重试」,与其他失败处理路径不同
	if got := classifyLLMError(fmt.Errorf("HTTP 400: context_length_exceeded")); got == "http_4xx" {
		t.Logf("超窗文案不带 IsContextOverflowError 特征时按 HTTP 归类: %s", got)
	}
}

// TestReqFailureSummary 摘要格式:一行内同时给出归类与原文,便于肉眼扫日志。
func TestReqFailureSummary(t *testing.T) {
	if s := (reqFailure{}).summary(); s != "" {
		t.Errorf("无失败应为空串, got %q", s)
	}
	f := reqFailure{Kind: "idle_timeout", Detail: "模型响应空闲超时(180s 无数据到达)"}
	want := "idle_timeout: 模型响应空闲超时(180s 无数据到达)"
	if got := f.summary(); got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	// 超长原文按 rune 截断,不能切断 UTF-8
	long := reqFailure{Kind: "http_5xx", Detail: strings.Repeat("错", 500)}
	if s := long.summary(); len([]rune(s)) > 320 || strings.Contains(s, "\ufffd") {
		t.Errorf("超长原文应截断且不切断 UTF-8, got %d 字符", len([]rune(s)))
	}
}

// TestCtxLogFailureFields 失败埋点落盘:model_attempt 与 request_end 必须带上
// 归类、原文、失败轮次/尝试次数与首字延迟,否则事后无法区分失败形态。
func TestCtxLogFailureFields(t *testing.T) {
	dir := t.TempDir()
	ctxlog.SetDir(dir)
	defer ctxlog.SetDir("")

	req := StreamRequest{ConvId: "conv-t", RequestId: "req-t"}
	ctxLogModelAttempt(req, 2, 1, 180_000, -1, 0, 0, 0, "", "idle_timeout", "模型响应空闲超时(180s 无数据到达)", -1)
	ctxLogRequestEnd(req, 2, Usage{}, nil, reqFailure{
		Kind: "idle_timeout", Detail: "模型响应空闲超时(180s 无数据到达)", Round: 2, Attempt: 2,
	}, 180_000)
	ctxlog.Flush(2 * time.Second)

	recs := readCtxLog(t, dir)
	var sawAttempt, sawEnd bool
	for _, r := range recs {
		switch r["kind"] {
		case "model_attempt":
			sawAttempt = true
			if r["errKind"] != "idle_timeout" || r["round"].(float64) != 2 {
				t.Errorf("model_attempt 字段不符: %v", r)
			}
			if r["firstMs"].(float64) != -1 {
				t.Errorf("未收到首字时应为 -1, got %v", r["firstMs"])
			}
		case "request_end":
			sawEnd = true
			if r["errKind"] != "idle_timeout" || r["errRound"].(float64) != 2 || r["errAttempt"].(float64) != 2 {
				t.Errorf("request_end 失败字段不符: %v", r)
			}
			if s, _ := r["err"].(string); !strings.Contains(s, "idle_timeout") {
				t.Errorf("err 摘要应含归类, got %q", s)
			}
		}
	}
	if !sawAttempt || !sawEnd {
		t.Fatalf("缺少埋点: attempt=%v end=%v", sawAttempt, sawEnd)
	}
}

// readCtxLog 读取目录下所有 jsonl 埋点(测试用)。
func readCtxLog(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读日志目录失败: %v", err)
	}
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("打开日志失败: %v", err)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var r map[string]any
			if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
				continue
			}
			out = append(out, r)
		}
		f.Close()
	}
	return out
}

func TestStopLongRetry(t *testing.T) {
	if !stopLongRetry(360*time.Second, 0, 0) || stopLongRetry(time.Second, 0, 0) || stopLongRetry(360*time.Second, 1, 0) || stopLongRetry(360*time.Second, 0, 1) {
		t.Fatal("只阻止长时间无正文、无工具的失败重试")
	}
}
