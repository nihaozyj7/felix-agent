package agent

import (
	"context"
	"felix/ctxlog"
	"net/http/httptrace"
	"time"
)

// 仅在失败后判定,不限制正常长思考的时长。
func stopLongRetry(elapsed time.Duration, text, tools int) bool {
	return elapsed >= 180*time.Second && text == 0 && tools == 0
}

type modelTraceKey struct{}
type modelTrace func(string, int, string)

// 写出成功不代表网关已受理。分阶段记录,不记录密钥、请求体或响应正文。
func withModelTrace(ctx context.Context, req StreamRequest, round, attempt int, model string, start time.Time) context.Context {
	if !ctxlog.Enabled() {
		return ctx
	}
	log := modelTrace(func(stage string, status int, id string) {
		ctxlog.Emit(req.ConvId, "model_http", map[string]any{"reqId": req.RequestId, "round": round, "attempt": attempt, "model": model, "stage": stage, "ms": time.Since(start).Milliseconds(), "status": status, "gatewayId": id})
	})
	log("start", 0, "")
	return httptrace.WithClientTrace(context.WithValue(ctx, modelTraceKey{}, log), &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err != nil {
			log("write_failed", 0, "")
			return
		}
		log("written", 0, "")
	}})
}
