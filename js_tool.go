package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/buke/quickjs-go"
)

/* ================= run_js:QuickJS 沙箱执行 =================
 *
 * 让模型在沙箱里执行 JavaScript,适合计算、数据转换、逻辑验证等
 * (如日期推算、正则测试、JSON 整理)。QuickJS 沙箱无文件/网络/进程
 * 能力,视为只读工具,任何权限模式直接放行。
 * 提供 console.log 收集输出;超时(默认 2s)由 InterruptHandler 中断,
 * 内存上限 64MB 防失控。
 */

func init() {
	registerTool(&Tool{
		Name: "run_js",
		Description: "用 QuickJS 沙箱执行 JavaScript 代码,适合计算、数据转换、逻辑验证等(无文件/网络能力)。" +
			"console.log 的输出会返回;最后一行表达式的值也会附带。",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"code": { "type": "string", "description": "要执行的 JavaScript 代码" },
				"timeout": { "type": "number", "description": "可选:超时秒数,默认 2,上限 30" }
			},
			"required": ["code"]
		}`),
		Handler: runJSHandler,
	})
}

func runJSHandler(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Code    string  `json:"code"`
		Timeout float64 `json:"timeout"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.Code) == "" {
		return "", fmt.Errorf("code 不能为空")
	}
	timeout := 2.0
	if p.Timeout > 0 {
		timeout = p.Timeout
	}
	if timeout > 30 {
		timeout = 30
	}
	if timeout < 0.1 {
		timeout = 0.1
	}

	rt := quickjs.NewRuntime(quickjs.WithMemoryLimit(64<<20), quickjs.WithMaxStackSize(4<<20))
	defer rt.Close()
	deadline := time.Now().Add(time.Duration(timeout * float64(time.Second)))
	rt.SetInterruptHandler(func() int {
		if time.Now().After(deadline) {
			return 1 // 请求中断
		}
		return 0
	})

	jsCtx := rt.NewContext()
	defer jsCtx.Close()

	// 注入 console.log / console.error / console.warn
	// 注意:logFn/console 被 globals 容器持有,不手动 Free(否则与容器释放
	// 冲突造成 double-free 崩溃),由 jsCtx.Close / rt.Close 统一回收。
	// 三个 console 方法必须各自独立函数:同一 Value 多次 Set 到不同属性
	// 在 quickjs-go 会引用计数失衡导致 Free 崩溃。
	var logs []string
	mkLog := func() *quickjs.Value {
		return jsCtx.NewFunction(func(c *quickjs.Context, _ *quickjs.Value, args []*quickjs.Value) *quickjs.Value {
			parts := make([]string, 0, len(args))
			for _, a := range args {
				if a != nil {
					parts = append(parts, a.ToString())
				}
			}
			logs = append(logs, strings.Join(parts, " "))
			return c.Undefined()
		})
	}
	console := jsCtx.NewObject()
	console.Set("log", mkLog())
	console.Set("error", mkLog())
	console.Set("warn", mkLog())
	jsCtx.Globals().Set("console", console)

	// 执行(同步;超时由 interrupt handler 中断)
	result := jsCtx.Eval(p.Code)
	if result.IsException() {
		// 异常:Exception() 内部已 GetException+Free 释放该引用,
		// 此处不能再 result.Free()(否则 double-free 崩溃),交由 rt 回收。
		err := jsCtx.Exception()
		out := strings.Join(logs, "\n")
		if out != "" {
			out += "\n"
		}
		return out + "JS 执行异常: " + err.Error(), fmt.Errorf("JS 执行异常: %v", err)
	}
	defer result.Free()

	out := strings.Join(logs, "\n")
	if !result.IsUndefined() {
		val := strings.TrimSpace(result.ToString())
		if val != "" && val != "undefined" {
			if out != "" {
				out += "\n"
			}
			out += "=> " + val
		}
	}
	if out == "" {
		out = "(无输出)"
	}
	return out, nil
}
