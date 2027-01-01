package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"felix/agent"
)

// TestCallLLMVisionBody 校验读图请求体:vision 数组 content(model + 图片 data URI)。
func TestCallLLMVisionBody(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"一只白猫"}}]}`))
	}))
	defer srv.Close()

	out, err := callLLMVision(context.Background(), srv.Client(), srv.URL, "sk-test", "vision-helper",
		"描述这张图", "data:image/png;base64,AAA")
	if err != nil {
		t.Fatalf("调用失败:%v", err)
	}
	if out != "一只白猫" {
		t.Fatalf("返回解析错误:%q", out)
	}
	if got["model"] != "vision-helper" {
		t.Fatalf("model 应传给读图模型,实际 %v", got["model"])
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages 数量 = %d", len(msgs))
	}
	content, _ := msgs[0].(map[string]any)["content"].([]any)
	if len(content) != 2 || content[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("content 应为 text + image_url 数组,实际 %v", content)
	}
}

// TestVisionDescribeRequiresHelper 未配置读图模型时给出明确错误。
func TestVisionDescribeRequiresHelper(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()
	if _, err := a.VisionDescribe(context.Background(), "data:image/png;base64,AAA", "看看"); err == nil ||
		!strings.Contains(err.Error(), "读图模型") {
		t.Fatalf("未配置读图模型应报错提示,实际 %v", err)
	}
}

// TestVisionDescribeViaSettings 配置读图模型后走 helper 完成一次读图。
func TestVisionDescribeViaSettings(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		gotModel, _ = body["model"].(string)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"界面里有一处报错:超时"}}]}`))
	}))
	defer srv.Close()

	a := NewApp()
	cfg := a.loadSettings()
	cfg.APIServer = srv.URL
	cfg.APIKey = "sk-test"
	cfg.Models = []string{"text-only", "vision-helper"}
	cfg.VisionModels = []string{"vision-helper"}
	cfg.VisionHelperModel = "vision-helper"
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatalf("保存设置失败:%v", err)
	}
	desc, err := a.VisionDescribe(context.Background(), "data:image/png;base64,AAA", "读出报错文字")
	if err != nil {
		t.Fatalf("读图失败:%v", err)
	}
	if !strings.Contains(desc, "超时") || gotModel != "vision-helper" {
		t.Fatalf("读图结果异常:desc=%q model=%q", desc, gotModel)
	}
}

// TestViewImageSchemaByModel 校验 view_image 的说明与参数随当前模型能力切换。
func TestViewImageSchemaByModel(t *testing.T) {
	find := func(view agent.ToolView) (string, map[string]any) {
		for _, s := range builtinToolSchemasFor(view) {
			fn, _ := s["function"].(map[string]any)
			if fn["name"] == "view_image" {
				desc, _ := fn["description"].(string)
				params, _ := fn["parameters"].(map[string]any)
				return desc, params
			}
		}
		t.Fatal("未找到 view_image schema")
		return "", nil
	}

	// 当前模型支持图片:说明已渲染(无模板残片),只要求 path
	desc, params := find(agent.ToolView{Model: "vision-helper", VisionCapable: true})
	if strings.TrimSpace(desc) == "" || strings.Contains(desc, "{{") {
		t.Fatalf("支持读图时的描述应已渲染:%s", desc)
	}
	if req, _ := params["required"].([]any); len(req) != 1 || req[0] != "path" {
		t.Fatalf("支持读图时 required 应只有 path,实际 %v", params["required"])
	}

	// 不支持但配了读图模型:说明点名读图模型,要求 prompt
	descHelper, params := find(agent.ToolView{Model: "text-only", VisionCapable: false, HelperModel: "vision-helper"})
	if !strings.Contains(descHelper, "vision-helper") {
		t.Fatalf("应点名读图模型:%s", descHelper)
	}
	if _, ok := params["properties"].(map[string]any)["prompt"]; !ok {
		t.Fatal("代看分支必须提供 prompt 参数")
	}
	if descHelper == desc {
		t.Fatalf("配了读图模型时应换成「代看」那一档文案:%s", descHelper)
	}
	if req, _ := params["required"].([]any); len(req) != 2 {
		t.Fatalf("不支持读图时 required 应为 path+prompt,实际 %v", params["required"])
	}

	// 无可用读图路径时不暴露工具。
	for _, item := range builtinToolSchemasFor(agent.ToolView{Model: "text-only"}) {
		if item["function"].(map[string]any)["name"] == "view_image" {
			t.Fatal("不应暴露不可用的读图工具")
		}
	}
}

// TestNormalizeVisionHelper 读图模型必须落在 VisionModels 内。
func TestNormalizeVisionHelper(t *testing.T) {
	cases := []struct {
		helper string
		vision []string
		want   string
	}{
		{"vision-helper", []string{"vision-helper"}, "vision-helper"},
		{"gone", []string{"vision-helper"}, ""},
		{"", []string{"vision-helper"}, ""},
		{"  vision-helper  ", []string{"vision-helper"}, "vision-helper"},
	}
	for _, c := range cases {
		if got := normalizeVisionHelper(c.helper, c.vision); got != c.want {
			t.Fatalf("normalizeVisionHelper(%q, %v) = %q,想要 %q", c.helper, c.vision, got, c.want)
		}
	}
}
