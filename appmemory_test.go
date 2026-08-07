package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/* ---------------- 余弦相似度 ---------------- */

func TestCosine(t *testing.T) {
	cases := []struct {
		name string
		a, b []float32
		want float32
	}{
		{"相同向量", []float32{1, 2, 3}, []float32{1, 2, 3}, 1},
		{"正交向量", []float32{1, 0}, []float32{0, 1}, 0},
		{"反向向量", []float32{1, 0}, []float32{-1, 0}, -1},
		{"零向量", []float32{0, 0}, []float32{1, 1}, 0},
		{"部分相似", []float32{1, 0, 0}, []float32{1, 1, 0}, 0.70710677},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := cosine(c.a, c.b)
			if got < c.want-1e-4 || got > c.want+1e-4 {
				t.Fatalf("cosine(%v,%v)=%v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

/* ---------------- 存储层 ---------------- */

func newTestStore(t *testing.T) *MemoryStore {
	t.Helper()
	return &MemoryStore{path: filepath.Join(t.TempDir(), memoryFileName)}
}

func TestMemoryStoreAddListDelete(t *testing.T) {
	s := newTestStore(t)
	e, err := s.Add("第一条记忆", []float32{1, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == "" || e.Content != "第一条记忆" || e.TS == "" {
		t.Fatalf("Add 返回异常: %+v", e)
	}
	if _, err := s.Add("第二条记忆", []float32{0, 1, 0}); err != nil {
		t.Fatal(err)
	}
	items := s.List()
	if len(items) != 2 {
		t.Fatalf("List 应有 2 条,got %d", len(items))
	}
	contents := map[string]bool{}
	for _, it := range items {
		contents[it.Content] = true
	}
	if !contents["第一条记忆"] || !contents["第二条记忆"] {
		t.Fatalf("List 应包含两条记忆,got %+v", items)
	}
	// 删除
	if err := s.Delete(e.ID); err != nil {
		t.Fatal(err)
	}
	items = s.List()
	if len(items) != 1 || items[0].Content != "第二条记忆" {
		t.Fatalf("删除后应剩 1 条,got %+v", items)
	}
	// 重复删除报错
	if err := s.Delete(e.ID); err == nil {
		t.Fatal("删除不存在的 id 应报错")
	}
}

func TestMemoryStoreMaxLen(t *testing.T) {
	s := newTestStore(t)
	long := strings.Repeat("长", maxMemoryLen+1)
	if _, err := s.Add(long, []float32{1, 0, 0}); err == nil {
		t.Fatal("超过长度上限应报错")
	}
	ok := strings.Repeat("好", maxMemoryLen)
	if _, err := s.Add(ok, []float32{1, 0, 0}); err != nil {
		t.Fatalf("恰好等于上限应成功: %v", err)
	}
}

func TestMemoryStoreSearch(t *testing.T) {
	s := newTestStore(t)
	s.Add("关于苹果", []float32{1, 0, 0})
	s.Add("关于香蕉", []float32{0, 1, 0})
	s.Add("关于苹果派", []float32{0.9, 0.1, 0})
	s.Add("维度不一致", []float32{1, 0}) // 应被跳过

	hits := s.Search([]float32{1, 0, 0}, 2)
	if len(hits) != 2 {
		t.Fatalf("top-2 应返回 2 条,got %d", len(hits))
	}
	if hits[0].Content != "关于苹果" || hits[1].Content != "关于苹果派" {
		t.Fatalf("相似度排序错误: %+v", hits)
	}
	if hits[0].Similarity <= hits[1].Similarity {
		t.Fatalf("应降序排列: %+v", hits)
	}
}

func TestMemoryStoreCacheRefresh(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add("缓存内条目", []float32{1, 0, 0}); err != nil {
		t.Fatal(err)
	}
	// 模拟外部进程追加一行(size 变化触发重载)
	ext := `{"id":"ext-1","content":"外部写入条目","vector":[0,1,0],"ts":"2026-01-01T00:00:00Z"}` + "\n"
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(ext); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	hits := s.Search([]float32{0, 1, 0}, 5)
	found := false
	for _, h := range hits {
		if h.Content == "外部写入条目" {
			found = true
		}
	}
	if !found {
		t.Fatalf("外部写入的条目未在重载后出现: %+v", hits)
	}
	// 外部删除文件 → 缓存清空
	if err := os.Remove(s.path); err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != 0 {
		t.Fatalf("文件被删后 List 应为空,got %+v", got)
	}
}

/* ---------------- 嵌入配置解析 ---------------- */

func TestEmbeddingConfig(t *testing.T) {
	// 独立配置优先
	cfg := Settings{
		EmbeddingServer: "https://embed.example/v1/",
		EmbeddingKey:    "ek",
		EmbeddingModel:  "bge-m3",
		APIServer:       "https://chat.example/v1",
		APIKey:          "ck",
	}
	b, k, m, err := embeddingConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if b != "https://embed.example/v1" || k != "ek" || m != "bge-m3" {
		t.Fatalf("独立配置应优先: %q %q %q", b, k, m)
	}
	// 留空继承对话配置
	cfg2 := Settings{APIServer: "https://chat.example/v1", APIKey: "ck", EmbeddingModel: "m2"}
	b, k, m, err = embeddingConfig(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	if b != "https://chat.example/v1" || k != "ck" || m != "m2" {
		t.Fatalf("应继承对话配置: %q %q %q", b, k, m)
	}
	// 模型缺失报错
	if _, _, _, err := embeddingConfig(Settings{APIServer: "https://x", APIKey: "k"}); err == nil {
		t.Fatal("缺模型应报错")
	}
}

/* ---------------- 嵌入 API 调用 ---------------- */

func TestEmbedText(t *testing.T) {
	var gotPath, gotAuth, gotModel, gotInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		gotInput, _ = body["input"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,-0.2,0.3]}]}`))
	}))
	defer srv.Close()

	cfg := Settings{EmbeddingServer: srv.URL, EmbeddingKey: "secret-key", EmbeddingModel: "test-model"}
	vec, err := embedText(cfg, "测试文本")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/embeddings" {
		t.Fatalf("请求路径应为 /embeddings,got %q", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Fatalf("认证头错误: %q", gotAuth)
	}
	if gotModel != "test-model" || gotInput != "测试文本" {
		t.Fatalf("请求体错误: model=%q input=%q", gotModel, gotInput)
	}
	if len(vec) != 3 || vec[0] != 0.1 || vec[2] != 0.3 {
		t.Fatalf("向量解析错误: %v", vec)
	}

	// 非 200
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer srvErr.Close()
	if _, err := embedText(Settings{EmbeddingServer: srvErr.URL, EmbeddingKey: "k", EmbeddingModel: "m"}, "x"); err == nil {
		t.Fatal("401 应报错")
	}

	// 空向量
	srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srvEmpty.Close()
	if _, err := embedText(Settings{EmbeddingServer: srvEmpty.URL, EmbeddingKey: "k", EmbeddingModel: "m"}, "x"); err == nil {
		t.Fatal("空 data 应报错")
	}

	// 未配置
	if _, err := embedText(Settings{}, "x"); err == nil {
		t.Fatal("未配置应报错")
	}
}

/* ---------------- App 方法端到端 ---------------- */

// memoryEnvTest 隔离配置目录并注入记忆库桩,返回 App 与清理函数
func memoryEnvTest(t *testing.T, store *MemoryStore) *App {
	t.Helper()
	old := os.Getenv("APPDATA")
	if err := os.Setenv("APPDATA", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Setenv("APPDATA", old) })
	setMemoryStoreStub(store)
	t.Cleanup(func() { setMemoryStoreStub(nil) })
	return &App{}
}

func TestSaveMemoryValidation(t *testing.T) {
	a := memoryEnvTest(t, newTestStore(t))
	if _, err := a.SaveMemory("   "); err == nil {
		t.Fatal("空内容应报错")
	}
}

func TestQueryMemory(t *testing.T) {
	store := newTestStore(t)
	store.Add("用户偏好简体中文回复", []float32{1, 0, 0})
	a := memoryEnvTest(t, store)

	// mock /embeddings + /chat/completions(嵌入按输入简单区分:无关问题返回正交向量)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embeddings":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			inp, _ := body["input"].(string)
			if strings.Contains(inp, "无关") {
				_, _ = w.Write([]byte(`{"data":[{"embedding":[0,1,0]}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0,0]}]}`))
		case "/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"用户偏好简体中文回复"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 写入隔离配置(明文 key,loadSettings 迁移逻辑会处理)
	dir, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Settings{
		APIServer: srv.URL, APIKey: "sk", DefaultModel: "chat-model",
		EmbeddingServer: srv.URL, EmbeddingKey: "ek", EmbeddingModel: "emb-model",
	}
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(dir, settingsFile), data, 0o644); err != nil {
		t.Fatal(err)
	}

	// 正常询问
	res := a.QueryMemory("用户喜欢用什么语言回复")
	if res.Error != "" {
		t.Fatalf("询问出错: %s", res.Error)
	}
	if res.Source != "llm" || res.Answer != "用户偏好简体中文回复" {
		t.Fatalf("询问结果异常: %+v", res)
	}
	if len(res.Hits) != 1 || res.Hits[0].Content != "用户偏好简体中文回复" {
		t.Fatalf("命中异常: %+v", res.Hits)
	}

	// 空问题
	if res := a.QueryMemory("  "); res.Error == "" {
		t.Fatal("空问题应报错")
	}

	// 无命中(向量正交)
	res = a.QueryMemory("完全无关的问题")
	if res.Source != "empty" || res.Answer == "" {
		t.Fatalf("无命中分支异常: %+v", res)
	}

	// 未配置嵌入 → 报错
	a2 := memoryEnvTest(t, store)
	dir2, err := settingsDir()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir2, settingsFile), []byte(`{"apiServer":"","apiKey":"","defaultModel":""}`), 0o644)
	if res := a2.QueryMemory("问题"); !strings.Contains(res.Error, "向量模型") {
		t.Fatalf("未配置应提示向量模型,got %q", res.Error)
	}
}

func TestListDeleteMemories(t *testing.T) {
	store := newTestStore(t)
	e, _ := store.Add("待删条目", []float32{1, 0, 0})
	a := memoryEnvTest(t, store)

	items := a.ListMemories()
	if len(items) != 1 || items[0].Content != "待删条目" {
		t.Fatalf("ListMemories 异常: %+v", items)
	}
	if err := a.DeleteMemory(e.ID); err != nil {
		t.Fatal(err)
	}
	if got := a.ListMemories(); len(got) != 0 {
		t.Fatalf("删除后应为空,got %+v", got)
	}
}

/* ---------------- agent 工具 ---------------- */

func TestAgentMemoryTools(t *testing.T) {
	store := newTestStore(t)
	store.Add("已有记忆:用户是程序员", []float32{1, 0, 0})
	a := memoryEnvTest(t, store)

	// mock 嵌入端点
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0,0]}]}`))
	}))
	defer srv.Close()
	dir, _ := settingsDir()
	cfg := Settings{APIServer: srv.URL, APIKey: "sk", EmbeddingServer: srv.URL, EmbeddingKey: "ek", EmbeddingModel: "em"}
	data, _ := json.Marshal(cfg)
	_ = os.WriteFile(filepath.Join(dir, settingsFile), data, 0o644)

	ctx := context.WithValue(context.Background(), agentCtxKey("app"), a)
	// save_memory
	tool := findBuiltinTool("save_memory")
	if tool == nil {
		t.Fatal("未注册 save_memory 工具")
	}
	out, err := tool.Handler(ctx, json.RawMessage(`{"note":"用户偏好早起"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "已保存") {
		t.Fatalf("save_memory 返回异常: %s", out)
	}
	if got := store.List(); len(got) != 2 {
		t.Fatalf("保存后应有 2 条,got %d", len(got))
	}
	// query_memory
	tool = findBuiltinTool("query_memory")
	if tool == nil {
		t.Fatal("未注册 query_memory 工具")
	}
	out, err = tool.Handler(ctx, json.RawMessage(`{"question":"用户职业?"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "程序员") {
		t.Fatalf("query_memory 应命中已有记忆,got %s", out)
	}
}
