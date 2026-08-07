
package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func runJS(t *testing.T, code string, timeout float64) (string, error) {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"code": code, "timeout": timeout})
	return runJSHandler(t.Context(), json.RawMessage(args))
}

func TestRunJSBasic(t *testing.T) {
	// 计算 + 最后表达式值
	out, err := runJS(t, "const x = 6 * 7;\nx", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "=> 42") {
		t.Fatalf("out = %q", out)
	}
	// console.log
	out, err = runJS(t, "console.log('hello', 1+2)", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hello 3") {
		t.Fatalf("out = %q", out)
	}
	// JSON 整理
	out, err = runJS(t, "const o = {b:2,a:1}; console.log(JSON.stringify(Object.entries(o).sort()))", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `[["a",1],["b",2]]`) {
		t.Fatalf("out = %q", out)
	}
}

func TestRunJSTimeout(t *testing.T) {
	start := time.Now()
	_, err := runJS(t, "while(true){}", 1)
	if err == nil {
		t.Fatal("无限循环应超时报错")
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("超时中断过慢: %v", elapsed)
	}
}

func TestRunJSError(t *testing.T) {
	_, err := runJS(t, "throw new Error('boom')", 2)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("应报 JS 异常, got %v", err)
	}
	_, err = runJS(t, "syntax error here", 2)
	if err == nil {
		t.Fatal("语法错误应报错")
	}
}
