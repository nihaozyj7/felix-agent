package builtinmcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

// 固定一份官方响应样本(见 api-docs.deepseek.com/zh-cn/api/search)
const sampleSearchJSON = `{
  "results": [
    {
      "rerank_score": 2.4,
      "title": "DeepSeek V4 模型发布",
      "url": "https://example.com/deepseek-v4",
      "snippet": "DeepSeek V4 已上线,支持工具调用与长上下文。",
      "summary": "DeepSeek 发布了 V4 模型,改进了工具调用与长上下文能力。",
      "content": "",
      "site_name": "Example News",
      "site_icon": null,
      "date": "2026-06-01T00:00:00+00:00",
      "authority": 3
    },
    {
      "rerank_score": 0,
      "title": "",
      "url": "https://example.com/no-title",
      "snippet": "只有短摘要的结果。",
      "summary": "",
      "content": "第一行正文\n\n第二行正文",
      "site_name": null,
      "site_icon": null,
      "date": null,
      "authority": -1
    }
  ]
}`

// newSearchRequest 构造一次 tool 调用请求
func newSearchRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "search", Arguments: args}}
}

// toolText 取出工具结果的纯文本
func toolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil {
		t.Fatal("结果为空")
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestSpecsAndBuild(t *testing.T) {
	specs := Specs()
	if len(specs) != 2 || specs[0].Name != DeepSeekName || specs[1].Name != DrawName {
		t.Fatalf("内置 server 清单异常: %+v", specs)
	}
	if !IsBuiltin(DeepSeekName) || !IsBuiltin(DrawName) {
		t.Fatal("IsBuiltin 未识别内置 server")
	}
	if IsBuiltin("not-exist") {
		t.Fatal("IsBuiltin 对未知名称返回 true")
	}
	if _, ok := Build("not-exist", nil); ok {
		t.Fatal("Build 对未知名称返回 true")
	}
}

func TestSearchSuccessFormat(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		buf, _ := io.ReadAll(r.Body)
		gotBody = string(buf)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleSearchJSON))
	}))
	defer srv.Close()

	cfg := func() Config { return Config{BaseURL: srv.URL, APIKey: "sk-test"} }
	res, err := runDeepSeekSearch(context.Background(), cfg, newSearchRequest(map[string]any{
		"query":        "DeepSeek V4 发布",
		"count":        float64(2),
		"ori_question": "V4 什么时候发布",
		"need_content": true,
	}))
	if err != nil {
		t.Fatalf("调用报错: %v", err)
	}
	if res.IsError {
		t.Fatalf("不应为错误结果: %s", toolText(t, res))
	}

	if gotPath != deepSeekSearchPath {
		t.Errorf("请求路径 = %q,期望 %q", gotPath, deepSeekSearchPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	var sent searchRequest
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("请求体不是合法 JSON: %v", err)
	}
	if sent.Query != "DeepSeek V4 发布" || sent.Count != 2 || sent.OriQuestion != "V4 什么时候发布" || !sent.NeedContent {
		t.Errorf("请求体字段不符: %+v", sent)
	}

	text := toolText(t, res)
	for _, want := range []string{
		"命中 2 条结果",
		"**DeepSeek V4 模型发布**",               // 标题加粗
		"https://example.com/deepseek-v4",    // 链接
		"Example News · 2026-06-01 · 评分 2.4", // 元信息(日期只留年月日)
		"权威 3",
		"改进了工具调用与长上下文能力",                   // summary 优先
		"**https://example.com/no-title**", // 标题缺失时用链接代替
		"第一行正文 第二行正文",                      // need_content 正文压平空白
	} {
		if !strings.Contains(text, want) {
			t.Errorf("结果缺少 %q\n---\n%s", want, text)
		}
	}
	if strings.Contains(text, "权威 -1") {
		t.Errorf("authority=-1(未知)不应展示:\n%s", text)
	}
}

func TestSearchCountClampAndNoContent(t *testing.T) {
	var sent searchRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()
	cfg := func() Config { return Config{BaseURL: srv.URL, APIKey: "k"} }

	cases := []struct {
		name  string
		args  map[string]any
		want  int
		empty bool
	}{
		{name: "缺省 count 用默认值", args: map[string]any{"query": "a"}, want: searchDefaultCount},
		{name: "过小夹到 1", args: map[string]any{"query": "a", "count": float64(0)}, want: searchMinCount},
		{name: "过大夹到 50", args: map[string]any{"query": "a", "count": float64(999)}, want: searchMaxCount},
	}
	for _, c := range cases {
		res, err := runDeepSeekSearch(context.Background(), cfg, newSearchRequest(c.args))
		if err != nil {
			t.Fatalf("%s: 调用报错 %v", c.name, err)
		}
		if sent.Count != c.want {
			t.Errorf("%s: count = %d,期望 %d", c.name, sent.Count, c.want)
		}
		if sent.NeedContent {
			t.Errorf("%s: need_content 默认应为 false", c.name)
		}
		if !strings.Contains(toolText(t, res), "没有命中任何结果") {
			t.Errorf("%s: 空结果应给出提示,实际: %s", c.name, toolText(t, res))
		}
	}
}

func TestSearchArgumentErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("参数校验失败时不应发出请求")
	}))
	defer srv.Close()

	cases := []struct {
		name string
		args map[string]any
		key  string // 空 key 表示配置里没有密钥
		want string
	}{
		{name: "query 为空", args: map[string]any{"query": "   "}, key: "k", want: "query 不能为空"},
		{name: "query 过长", args: map[string]any{"query": strings.Repeat("长", searchMaxQueryRunes+1)}, key: "k", want: "query 过长"},
		{name: "缺少密钥", args: map[string]any{"query": "a"}, key: "", want: "未配置 DeepSeek 搜索密钥"},
	}
	for _, c := range cases {
		fn := func() Config { return Config{BaseURL: srv.URL, APIKey: c.key} }
		res, err := runDeepSeekSearch(context.Background(), fn, newSearchRequest(c.args))
		if err != nil {
			t.Fatalf("%s: 调用报错 %v", c.name, err)
		}
		if !res.IsError {
			t.Errorf("%s: 应返回错误结果", c.name)
		}
		if !strings.Contains(toolText(t, res), c.want) {
			t.Errorf("%s: 期望含 %q,实际 %s", c.name, c.want, toolText(t, res))
		}
	}
}

func TestSearchHTTPErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{status: http.StatusUnauthorized, body: `{"error":{"message":"invalid key"}}`, want: "API Key 缺失或无效"},
		{status: http.StatusPaymentRequired, body: ``, want: "余额不足"},
		{status: http.StatusTooManyRequests, body: ``, want: "超过 QPS 限制"},
		{status: http.StatusBadGateway, body: `bad gateway`, want: "服务端错误"},
	}
	for _, c := range cases {
		status := c.status
		body := c.body
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		cfg := func() Config { return Config{BaseURL: srv.URL, APIKey: "k"} }
		res, err := runDeepSeekSearch(context.Background(), cfg, newSearchRequest(map[string]any{"query": "a"}))
		srv.Close()
		if err != nil {
			t.Fatalf("HTTP %d: 调用报错 %v", status, err)
		}
		if !res.IsError || !strings.Contains(toolText(t, res), c.want) {
			t.Errorf("HTTP %d: 期望错误提示含 %q,实际 %s", status, c.want, toolText(t, res))
		}
	}
}

// TestInProcessEndToEnd 走真实的 MCP 进程内链路:客户端能列出 search 工具(带只读注解)并调用成功。
func TestInProcessEndToEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sampleSearchJSON))
	}))
	defer srv.Close()

	mcpServer, ok := Build(DeepSeekName, func() Config { return Config{BaseURL: srv.URL, APIKey: "k"} })
	if !ok {
		t.Fatal("Build 失败")
	}
	c, err := client.NewInProcessClient(mcpServer)
	if err != nil {
		t.Fatalf("创建进程内 client 失败: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx := context.Background()
	if _, err := c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
		ClientInfo:      mcp.Implementation{Name: "felix-test", Version: "0.1.0"},
	}}); err != nil {
		t.Fatalf("握手失败: %v", err)
	}

	list, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("列出工具失败: %v", err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "search" {
		t.Fatalf("工具列表异常: %+v", list.Tools)
	}
	if ro := list.Tools[0].Annotations.ReadOnlyHint; ro == nil || !*ro {
		t.Error("search 应带只读注解(便于权限默认放行)")
	}

	res, err := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "search",
		Arguments: map[string]any{"query": "DeepSeek", "count": float64(2)},
	}})
	if err != nil {
		t.Fatalf("调用工具失败: %v", err)
	}
	if res.IsError {
		t.Fatalf("工具返回错误: %s", toolText(t, res))
	}
	if !strings.Contains(toolText(t, res), "DeepSeek V4 模型发布") {
		t.Errorf("结果内容异常: %s", toolText(t, res))
	}
}
