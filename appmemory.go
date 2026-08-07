package main

/* ================= 应用级持久记忆(所有对话共享,语义检索) =================
 *
 * 与对话工作区记忆(MEMORY.md)的区别:
 *   - MEMORY.md:对话级,少量稳定事实,每轮全量注入 system prompt
 *   - 本文件:应用级记忆库,规模化事实,按需向量检索(embedding + 余弦)
 *
 * 存储:%AppData%\nyaachat\memory\memories.jsonl,每行一条 JSON。
 * 读取策略:首次访问全量载入内存缓存;写入走"追加 + 更新缓存";
 * 查询前比对文件 size/mtime 侦测外部修改,变了自动重载。
 * 规模说明:个人记忆库量级(数千条)下线性余弦扫描毫秒级,无需引入
 * 数据库/向量库依赖;存储层保留接口,未来量级暴涨可替换实现。
 */

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	memoryFileName  = "memories.jsonl"          // 记忆库文件名
	memoryTopK      = 5                         // 询问默认召回条数
	maxMemoryLen    = 4000                      // 单条记忆最大字符数(rune),防畸形超长内容
	memoryEmbedding = "向量模型未配置:请在 设置→模型 中填写 向量模型(嵌入) 的接口地址/密钥/模型名" // 缺配置提示
)

// MemoryEntry 一条记忆记录(JSONL 一行)
type MemoryEntry struct {
	ID      string    `json:"id"`
	Content string    `json:"content"`
	Vector  []float32 `json:"vector"`
	TS      string    `json:"ts"` // RFC3339
	Deleted bool      `json:"deleted,omitempty"`
}

// MemoryItem 前端视图(不含向量,省流量)
type MemoryItem struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	TS      string `json:"ts"`
}

// MemoryHit 检索命中(带相似度)
type MemoryHit struct {
	Content    string  `json:"content"`
	Similarity float32 `json:"similarity"`
}

// MemoryStore 记忆库:JSONL 文件 + 内存缓存
type MemoryStore struct {
	mu      sync.Mutex
	path    string
	entries []*MemoryEntry
	size    int64     // 文件字节数(缓存失效侦测)
	modTime time.Time // 文件修改时间(缓存失效侦测)
}

var (
	memoryStoreOnce   sync.Once
	memoryStoreInst   *MemoryStore
	memoryStoreStubMu sync.RWMutex
	memoryStoreStub   *MemoryStore // 测试覆盖点:非空时优先返回(避免测试触碰真实用户记忆库)
)

// appMemoryStore 返回记忆库单例(懒初始化,不访问磁盘)
func appMemoryStore() *MemoryStore {
	memoryStoreStubMu.RLock()
	stub := memoryStoreStub
	memoryStoreStubMu.RUnlock()
	if stub != nil {
		return stub
	}
	memoryStoreOnce.Do(func() {
		dir, err := settingsDir()
		if err != nil {
			// settingsDir 失败(罕见)则退回当前目录,保证单例可用
			dir = "."
		}
		inst := &MemoryStore{path: filepath.Join(dir, "memory", memoryFileName)}
		memoryStoreInst = inst
	})
	return memoryStoreInst
}

// setMemoryStoreStub 供测试注入/清除记忆库桩
func setMemoryStoreStub(s *MemoryStore) {
	memoryStoreStubMu.Lock()
	defer memoryStoreStubMu.Unlock()
	memoryStoreStub = s
}

/* ---------------- 加载与缓存失效 ---------------- */

// loadLocked 从文件全量载入内存(不存在视为空库)
func (s *MemoryStore) loadLocked() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.entries = nil
			s.size = 0
			s.modTime = time.Time{}
			return nil
		}
		return err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	entries := make([]*MemoryEntry, 0)
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20) // 单行上限 8MB,防畸形超长行
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e MemoryEntry
		if json.Unmarshal(line, &e) != nil {
			continue // 跳过损坏行,不因单条坏数据放弃整个库
		}
		entries = append(entries, &e)
	}
	s.entries = entries
	s.size = int64(len(data))
	s.modTime = info.ModTime()
	return nil
}

// refreshLocked 缓存失效侦测:文件被外部修改/删除则重载
func (s *MemoryStore) refreshLocked() error {
	info, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) && s.size == 0 {
			return nil // 文件尚未创建,无需重载
		}
		if os.IsNotExist(err) {
			// 文件被外部删除:清空缓存
			s.entries = nil
			s.size = 0
			s.modTime = time.Time{}
			return nil
		}
		return err
	}
	if s.size != info.Size() || !s.modTime.Equal(info.ModTime()) {
		return s.loadLocked()
	}
	return nil
}

/* ---------------- 增删查 ---------------- */

// Add 追加一条记忆(写入文件 + 更新缓存)
func (s *MemoryStore) Add(content string, vector []float32) (MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return MemoryEntry{}, err
	}
	if len([]rune(content)) > maxMemoryLen {
		return MemoryEntry{}, fmt.Errorf("记忆内容过长(上限 %d 字)", maxMemoryLen)
	}
	e := MemoryEntry{
		ID:      newMemoryID(),
		Content: content,
		Vector:  vector,
		TS:      time.Now().Format(time.RFC3339),
	}
	line, err := json.Marshal(e)
	if err != nil {
		return MemoryEntry{}, err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return MemoryEntry{}, err
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return MemoryEntry{}, err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return MemoryEntry{}, err
	}
	if err := f.Close(); err != nil {
		return MemoryEntry{}, err
	}
	s.entries = append(s.entries, &e)
	s.size += int64(len(line) + 1)
	s.modTime = time.Now()
	return e, nil
}

// Delete 删除一条记忆(未删除条目全量重写,天然压缩)
func (s *MemoryStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return err
	}
	found := false
	kept := make([]*MemoryEntry, 0, len(s.entries))
	for _, e := range s.entries {
		if e.ID == id && !e.Deleted {
			found = true
			continue
		}
		if e.Deleted {
			continue // 顺带清掉历史逻辑删除条目
		}
		kept = append(kept, e)
	}
	if !found {
		return fmt.Errorf("未找到记忆 %q", id)
	}
	return s.persistLocked(kept)
}

// persistLocked 用给定条目列表全量重写文件并更新缓存
func (s *MemoryStore) persistLocked(entries []*MemoryEntry) error {
	var buf bytes.Buffer
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.entries = entries
	s.size = int64(buf.Len())
	s.modTime = time.Now()
	return nil
}

// List 返回全部未删除记忆(按时间倒序)
func (s *MemoryStore) List() []MemoryItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshLocked()
	out := make([]MemoryItem, 0, len(s.entries))
	for _, e := range s.entries {
		if e.Deleted {
			continue
		}
		out = append(out, MemoryItem{ID: e.ID, Content: e.Content, TS: e.TS})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS > out[j].TS })
	return out
}

// Search 余弦相似度取 top-k(维度不一致的条目跳过)
func (s *MemoryStore) Search(vec []float32, k int) []MemoryHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.refreshLocked()
	type scored struct {
		content string
		sim     float32
	}
	scores := make([]scored, 0, len(s.entries))
	for _, e := range s.entries {
		if e.Deleted || len(e.Vector) == 0 || len(e.Vector) != len(vec) {
			continue
		}
		sim := cosine(vec, e.Vector)
		if sim <= 0 {
			continue // 负相关/正交不算命中,保证"无命中"分支可达
		}
		scores = append(scores, scored{content: e.Content, sim: sim})
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i].sim > scores[j].sim })
	if len(scores) > k {
		scores = scores[:k]
	}
	out := make([]MemoryHit, 0, len(scores))
	for _, sc := range scores {
		out = append(out, MemoryHit{Content: sc.content, Similarity: sc.sim})
	}
	return out
}

/* ---------------- 余弦相似度 ---------------- */

func cosine(a, b []float32) float32 {
	var dot, na, nb float32
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / float32(math.Sqrt(float64(na*nb)))
}

/* ---------------- 嵌入调用(OpenAI 兼容 /embeddings) ---------------- */

// embeddingConfig 解析向量模型配置:独立配置优先,留空继承对话配置
func embeddingConfig(cfg Settings) (baseURL, apiKey, model string, err error) {
	baseURL = strings.TrimRight(strings.TrimSpace(cfg.EmbeddingServer), "/")
	apiKey = strings.TrimSpace(cfg.EmbeddingKey)
	model = strings.TrimSpace(cfg.EmbeddingModel)
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(cfg.APIServer), "/")
	}
	if apiKey == "" {
		apiKey = strings.TrimSpace(cfg.APIKey)
	}
	if baseURL == "" || apiKey == "" || model == "" {
		return "", "", "", fmt.Errorf("%s", memoryEmbedding)
	}
	return baseURL, apiKey, model, nil
}

// embedText 调用 /embeddings 把文本向量化
func embedText(cfg Settings, text string) ([]float32, error) {
	baseURL, apiKey, model, err := embeddingConfig(cfg)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"model": model,
		"input": text,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/embeddings", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := sharedLLMClient120() // 复用共享连接池客户端(120s 超时)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("嵌入请求失败: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("嵌入 http %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	var parsed struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return nil, fmt.Errorf("嵌入接口错误: %s", parsed.Error.Message)
	}
	if len(parsed.Data) == 0 || len(parsed.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("嵌入接口返回空向量")
	}
	return parsed.Data[0].Embedding, nil
}

/* ---------------- ID 生成 ---------------- */

func newMemoryID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("mem_%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("mem_%d_%s", time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

/* ---------------- App 方法(前端 window.go 可见) ---------------- */

// SaveMemory 储存一条记忆(向量化后入库)
func (a *App) SaveMemory(content string) (MemoryItem, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return MemoryItem{}, fmt.Errorf("记忆内容不能为空")
	}
	cfg := a.loadSettings()
	vec, err := embedText(cfg, content)
	if err != nil {
		return MemoryItem{}, err
	}
	e, err := appMemoryStore().Add(content, vec)
	if err != nil {
		return MemoryItem{}, err
	}
	return MemoryItem{ID: e.ID, Content: e.Content, TS: e.TS}, nil
}

// MemoryQueryResult 询问结果
type MemoryQueryResult struct {
	Answer string       `json:"answer"` // 由 LLM 基于命中条目生成的回答
	Hits   []MemoryHit  `json:"hits"`   // 命中的记忆条目(供前端展示来源)
	Source string       `json:"source"` // "llm" = 有命中并生成回答;"empty" = 无命中
	Error  string       `json:"error"`
}

// QueryMemory 向记忆库提问:向量召回 top-k → LLM 基于命中生成回答
func (a *App) QueryMemory(question string) MemoryQueryResult {
	question = strings.TrimSpace(question)
	if question == "" {
		return MemoryQueryResult{Error: "问题不能为空"}
	}
	cfg := a.loadSettings()
	vec, err := embedText(cfg, question)
	if err != nil {
		return MemoryQueryResult{Error: err.Error()}
	}
	hits := appMemoryStore().Search(vec, memoryTopK)
	if len(hits) == 0 {
		return MemoryQueryResult{Source: "empty", Answer: "记忆库中暂无相关内容。", Hits: []MemoryHit{}}
	}
	var sb strings.Builder
	sb.WriteString("以下是应用记忆库中与用户问题最相关的条目:\n")
	for i, h := range hits {
		sb.WriteString(fmt.Sprintf("[%d] %s\n", i+1, h.Content))
	}
	sb.WriteString("\n请基于以上记忆条目回答用户的问题;若条目不足以回答,如实说明缺什么,不要编造。问题:")
	sb.WriteString(question)

	baseURL, apiKey, model := cfg.APIServer, cfg.APIKey, resolveModel("", cfg)
	if baseURL == "" || apiKey == "" {
		return MemoryQueryResult{Error: "对话模型未配置,无法生成回答"}
	}
	answer, err := callLLMWithCtx(context.Background(), sharedLLMClient120(),
		strings.TrimRight(baseURL, "/"), apiKey, model, sb.String(), nil)
	if err != nil {
		return MemoryQueryResult{Error: err.Error()}
	}
	return MemoryQueryResult{Answer: answer, Hits: hits, Source: "llm"}
}

// ListMemories 列出全部记忆(按时间倒序)
func (a *App) ListMemories() []MemoryItem {
	return appMemoryStore().List()
}

// DeleteMemory 删除一条记忆
func (a *App) DeleteMemory(id string) error {
	return appMemoryStore().Delete(strings.TrimSpace(id))
}

// EmbeddingTestRequest 向量配置测试入参(留空继承已保存配置)
type EmbeddingTestRequest struct {
	Server string `json:"server"`
	Key    string `json:"key"`
	Model  string `json:"model"`
}

// EmbeddingTestResult 测试结果
type EmbeddingTestResult struct {
	OK    bool   `json:"ok"`
	Dim   int    `json:"dim"`   // 返回向量维度(0 表示失败)
	Error string `json:"error"` // 失败原因
}

// TestEmbedding 用给定(或已保存)配置发一次真实嵌入请求验证连通性
func (a *App) TestEmbedding(req EmbeddingTestRequest) EmbeddingTestResult {
	cfg := a.loadSettings()
	if strings.TrimSpace(req.Server) != "" {
		cfg.EmbeddingServer = req.Server
	}
	if strings.TrimSpace(req.Key) != "" {
		cfg.EmbeddingKey = req.Key
	}
	if strings.TrimSpace(req.Model) != "" {
		cfg.EmbeddingModel = req.Model
	}
	vec, err := embedText(cfg, "测试")
	if err != nil {
		return EmbeddingTestResult{Error: err.Error()}
	}
	return EmbeddingTestResult{OK: true, Dim: len(vec)}
}

/* ---------------- agent 工具:应用级记忆(与对话工作区 remember/forget 并存) ---------------- */

// toolAppFromCtx 从工具执行上下文取 App 实例(用于读设置;取不到返回零值 App)
func toolAppFromCtx(ctx context.Context) *App {
	if a, ok := ctx.Value(agentCtxKey("app")).(*App); ok && a != nil {
		return a
	}
	return &App{}
}

func init() {
	registerTool(&Tool{
		Name:        "save_memory",
		Description: "把一条事实保存到应用级记忆库(所有对话共享)。适合记录跨对话需要记住的用户偏好、项目约束、长期事实;与 remember(仅当前对话工作区)不同,此记忆可被其他对话语义检索到。",
		ReadOnly:    false,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"note": { "type": "string", "description": "要保存的事实,如 \"用户偏好简体中文回复\"" }
			},
			"required": ["note"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Note string `json:"note"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			p.Note = strings.TrimSpace(p.Note)
			if p.Note == "" {
				return "", fmt.Errorf("note 不能为空")
			}
			a := toolAppFromCtx(ctx)
			cfg := a.loadSettings()
			vec, err := embedText(cfg, p.Note)
			if err != nil {
				return "", err
			}
			e, err := appMemoryStore().Add(p.Note, vec)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("已保存到应用级记忆(id=%s)。", e.ID), nil
		},
	})

	registerTool(&Tool{
		Name:        "query_memory",
		Description: "在应用级记忆库中做语义检索,返回与问题最相关的记忆条目(含相似度)。用于回答需要调用跨对话记忆的问题;若无命中会明确说明。",
		ReadOnly:    true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"question": { "type": "string", "description": "要检索的问题或关键词" }
			},
			"required": ["question"]
		}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var p struct {
				Question string `json:"question"`
			}
			if err := json.Unmarshal(args, &p); err != nil {
				return "", err
			}
			p.Question = strings.TrimSpace(p.Question)
			if p.Question == "" {
				return "", fmt.Errorf("question 不能为空")
			}
			a := toolAppFromCtx(ctx)
			vec, err := embedText(a.loadSettings(), p.Question)
			if err != nil {
				return "", err
			}
			hits := appMemoryStore().Search(vec, memoryTopK)
			if len(hits) == 0 {
				return "记忆库中未检索到与问题相关的内容(请如实告知用户,不要编造)。", nil
			}
			var sb strings.Builder
			sb.WriteString("检索到以下相关记忆条目:\n")
			for i, h := range hits {
				sb.WriteString(fmt.Sprintf("[%d] %s(相似度 %.3f)\n", i+1, h.Content, h.Similarity))
			}
			return strings.TrimSpace(sb.String()), nil
		},
	})
}
