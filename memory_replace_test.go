package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// memory(action=replace) 定位唯一一条并整行改写,其余条目保持原样。
func TestMemoryReplace(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("memory")
	if tool == nil {
		t.Fatal("memory 缺失")
	}
	for _, note := range []string{"用户偏好简体中文", "构建用 wails build"} {
		if _, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"`+note+`","scope":"project"}`)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := tool.Handler(ctx, json.RawMessage(`{"action":"replace","keyword":"简体中文","note":"用户要求全中文回复(含思考)","scope":"project"}`))
	if err != nil {
		t.Fatalf("replace 应成功: %v", err)
	}
	if !strings.Contains(res, "已改写 1 条") {
		t.Fatalf("res = %q", res)
	}
	mem := readWorkspaceFile(ws, memoryFile)
	if !strings.Contains(mem, "全中文回复") || strings.Contains(mem, "用户偏好简体中文") {
		t.Fatalf("MEMORY.md = %q", mem)
	}
	if !strings.Contains(mem, "wails build") {
		t.Fatalf("其他条目不应受影响: %q", mem)
	}
}

// 命中多条时中止并回填条目清单:避免一键改掉多条记忆。
func TestMemoryReplaceAmbiguous(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("memory")
	for _, note := range []string{"用户偏好简体中文", "用户要求每轮编译"} {
		if _, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"`+note+`","scope":"project"}`)); err != nil {
			t.Fatal(err)
		}
	}
	before := readWorkspaceFile(ws, memoryFile)
	_, err := tool.Handler(ctx, json.RawMessage(`{"action":"replace","keyword":"用户","note":"合并后的一条","scope":"project"}`))
	if err == nil || !strings.Contains(err.Error(), "命中 2 条") {
		t.Fatalf("命中多条应中止,got %v", err)
	}
	if got := readWorkspaceFile(ws, memoryFile); got != before {
		t.Fatal("中止后文件不应变化")
	}
}

// 未命中时回填现有条目清单(字节数 + 正文),让模型知道该改哪条。
func TestMemoryReplaceMissListsEntries(t *testing.T) {
	ws := t.TempDir()
	ctx := context.WithValue(context.Background(), agentCtxKey("workspace"), ws)
	tool := findBuiltinTool("memory")
	if _, err := tool.Handler(ctx, json.RawMessage(`{"action":"add","note":"构建用 wails build","scope":"project"}`)); err != nil {
		t.Fatal(err)
	}
	_, err := tool.Handler(ctx, json.RawMessage(`{"action":"replace","keyword":"不存在的关键字","note":"x","scope":"project"}`))
	if err == nil {
		t.Fatal("未命中应报错")
	}
	if !strings.Contains(err.Error(), "未找到") || !strings.Contains(err.Error(), "字节]") || !strings.Contains(err.Error(), "wails build") {
		t.Fatalf("错误应回填条目清单,got %v", err)
	}
}

// 体积超限时回填条目清单,而不是只报一个总数(否则模型只能猜该删哪条)。
func TestMemoryBudgetErrorListsEntries(t *testing.T) {
	ws := t.TempDir()
	if _, err := appendMemoryFile(ws, memoryFile, "- 构建用 wails build"); err != nil {
		t.Fatal(err)
	}
	if _, err := appendMemoryFile(ws, memoryFile, "- "+strings.Repeat("x", memoryBudgetProject-40)); err != nil {
		t.Fatal(err)
	}
	_, err := appendMemoryFile(ws, memoryFile, "- 再多一条")
	if err == nil {
		t.Fatal("超过 8KB 应拒绝写入")
	}
	if !strings.Contains(err.Error(), "字节]") || !strings.Contains(err.Error(), "wails build") {
		t.Fatalf("超限错误应回填条目清单,got %v", err)
	}
}

// replace 后仍超限时拒绝写入并保持文件不变。
func TestMemoryReplaceBudget(t *testing.T) {
	ws := t.TempDir()
	if _, err := appendMemoryFile(ws, memoryFile, "- 短条目"); err != nil {
		t.Fatal(err)
	}
	if _, err := appendMemoryFile(ws, memoryFile, "- "+strings.Repeat("x", memoryBudgetProject-40)); err != nil {
		t.Fatal(err)
	}
	before := readWorkspaceFile(ws, memoryFile)
	if _, err := replaceMemoryLine(ws, memoryFile, "短条目", strings.Repeat("y", 400)); err == nil {
		t.Fatal("改写后超限应拒绝")
	}
	if got := readWorkspaceFile(ws, memoryFile); got != before {
		t.Fatal("拒绝后文件不应变化")
	}
}
