//go:build promptlab

package main

/* promptlab —— 提示词行为实验室(打真实模型)。
 *
 * 现有 40+ 个常规测试全部用 httptest 模拟模型,只能验证「链路通」(技能落地了、
 * 索引注入了、use_skill 返回正文了),验证不了「行为对」(模型到底照不照做)。
 * 提示词/Skill 是概率性软约束,必须用真实模型多次采样才能看出效果。
 *
 * 本文件靠 build tag 隔离,不参与常规构建与测试:
 *   go vet -tags promptlab ./...           # 静态检查
 *   go test -tags promptlab -run TestLab -v -timeout 1800s
 *
 * 环境变量:
 *   LAB_BASE        OpenAI 兼容端点,默认 http://localhost:9004/v1
 *   LAB_KEY         API Key
 *   LAB_MODEL       模型名,默认 deepseek-flash
 *   LAB_N           每组采样次数,默认 5(提示词效果是概率性的,单次结果无意义)
 *   LAB_SKILL_FILE  可选:用该文件内容覆盖 explore 技能正文(调优时免重编译)
 *   LAB_KEEP        1 = 保留 fixture 工作区(排查用)
 */

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"felix/agent"
)

/* ================= 环境 ================= */

type labEnv struct {
	baseURL string
	apiKey  string
	model   string
	n       int
	keep    bool
}

func loadLabEnv(t *testing.T) labEnv {
	t.Helper()
	env := labEnv{
		baseURL: envOr("LAB_BASE", "http://localhost:9004/v1"),
		apiKey:  os.Getenv("LAB_KEY"),
		model:   envOr("LAB_MODEL", "deepseek-flash"),
		n:       5,
		keep:    os.Getenv("LAB_KEEP") == "1",
	}
	if v := os.Getenv("LAB_N"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			env.n = n
		}
	}
	if env.apiKey == "" {
		t.Fatal("缺少环境变量 LAB_KEY(网关密钥)")
	}
	return env
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

/* ================= fixture 工作区 ================= */

// labFixture 一个人造代码库:答案已知,才能判断模型答得对不对。
// 设计要点:
//   - 核心符号 ValidateToken 在 3 个文件共 6 处被调用(答案有限且可核对)
//   - 存在红鲱鱼 ValidateTokenLegacy(相似名,不算调用点)
//   - 主要文件均 > 200 行(「不传区间整读」才有意义、才能量化上下文污染)
type labFixture struct {
	ws        string
	sources   map[string]string // 相对路径(斜杠分隔)→ 内容
	callSites []string          // "相对路径:行号"(真实调用点,已排序)
}

func (f *labFixture) abs(rel string) string {
	return filepath.Join(f.ws, filepath.FromSlash(rel))
}

func (f *labFixture) relPaths() []string {
	out := make([]string, 0, len(f.sources))
	for p := range f.sources {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// labQuestion 探索型问题:必须跨文件、答案短、有唯一正解。
const labQuestion = `这个项目里 ValidateToken 在哪些地方被调用?` +
	`请列出每个调用点的「文件:行号」,并说明各自传入的 token 来自哪里。` +
	`只需要结论,不要修改任何文件。`

func buildLabFixture(t *testing.T) *labFixture {
	t.Helper()
	root := t.TempDir()
	f := &labFixture{ws: root, sources: labFixtureSources()}
	for rel, content := range f.sources {
		full := f.abs(rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 扫描真实调用点:含 "ValidateToken(" 但排除函数定义与 Legacy 变体
	for _, rel := range f.relPaths() {
		for i, line := range strings.Split(f.sources[rel], "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.Contains(trimmed, "ValidateToken(") {
				continue
			}
			if strings.Contains(trimmed, "ValidateTokenLegacy(") || strings.HasPrefix(trimmed, "func ") {
				continue
			}
			f.callSites = append(f.callSites, fmt.Sprintf("%s:%d", rel, i+1))
		}
	}
	sort.Strings(f.callSites)
	if len(f.callSites) == 0 {
		t.Fatal("fixture 未生成任何调用点,夹具配置有误")
	}
	// 默认返回后清理;LAB_KEEP=1 时保留以便排查
	if os.Getenv("LAB_KEEP") != "1" {
		t.Cleanup(func() { _ = os.RemoveAll(root) })
	}
	return f
}

// lineBuf 逐行拼接源码,便于精确控制行数与位置。
type lineBuf struct{ lines []string }

func (b *lineBuf) add(ss ...string) { b.lines = append(b.lines, ss...) }
func (b *lineBuf) String() string   { return strings.Join(b.lines, "\n") + "\n" }

// padHelpers 追加 n 个「看起来很真」的辅助函数,用于把文件撑到 200 行以上。
func padHelpers(b *lineBuf, n int) {
	for i := 1; i <= n; i++ {
		b.add("")
		b.add(fmt.Sprintf("// helper%02d 内部辅助函数(历史遗留,后续合并到 strings 工具包)。", i))
		b.add(fmt.Sprintf("func helper%02d(raw string) (string, bool) {", i))
		b.add("\traw = strings.TrimSpace(raw)")
		b.add("\tif raw == \"\" {")
		b.add("\t\treturn \"\", false")
		b.add("\t}")
		b.add("\tif len(raw) > 512 {")
		b.add(fmt.Sprintf("\t\traw = raw[:512] // helper%02d 的历史截断逻辑,勿随意调整", i))
		b.add("\t}")
		b.add("\treturn strings.ToLower(raw), true")
		b.add("}")
	}
}

// labFixtureSources 生成人造代码库内容。
func labFixtureSources() map[string]string {
	src := map[string]string{}

	/* ---- internal/auth/service.go:核心符号定义处 ---- */
	{
		b := &lineBuf{}
		b.add("package auth")
		b.add("")
		b.add("import (")
		b.add("\t\"errors\"")
		b.add("\t\"fmt\"")
		b.add("\t\"strings\"")
		b.add("\t\"sync\"")
		b.add("\t\"time\"")
		b.add(")")
		b.add("")
		b.add("// Claims 解析后的令牌声明。")
		b.add("type Claims struct {")
		b.add("\tSubject   string")
		b.add("\tIssuer    string")
		b.add("\tExpiresAt time.Time")
		b.add("\tScope     []string")
		b.add("}")
		b.add("")
		b.add("// Signer 负责令牌签名与验签。")
		b.add("type Signer struct {")
		b.add("\tmu     sync.RWMutex")
		b.add("\tsecret []byte")
		b.add("\tissuer string")
		b.add("}")
		b.add("")
		b.add("// Service 认证服务。")
		b.add("type Service struct {")
		b.add("\tsigner *Signer")
		b.add("\tcache  map[string]*Claims")
		b.add("\tnow    func() time.Time")
		b.add("}")
		padHelpers(b, 8)
		b.add("")
		b.add("// NewService 构造认证服务。")
		b.add("func NewService(signer *Signer) *Service {")
		b.add("\treturn &Service{signer: signer, cache: map[string]*Claims{}, now: time.Now}")
		b.add("}")
		b.add("")
		b.add("// ValidateToken 校验令牌签名与有效期,返回解析后的声明。")
		b.add("// 这里是全项目唯一的验签实现,其余位置一律调用本方法。")
		b.add("func (s *Service) ValidateToken(raw string) (*Claims, error) {")
		b.add("\traw = strings.TrimSpace(raw)")
		b.add("\tif raw == \"\" {")
		b.add("\t\treturn nil, errors.New(\"auth: empty token\")")
		b.add("\t}")
		b.add("\ts.signer.mu.RLock()")
		b.add("\tsecret := s.signer.secretBytes()")
		b.add("\ts.signer.mu.RUnlock()")
		b.add("\tif len(secret) == 0 {")
		b.add("\t\treturn nil, errors.New(\"auth: signer not initialized\")")
		b.add("\t}")
		b.add("\tparts := strings.Split(raw, \".\")")
		b.add("\tif len(parts) != 3 {")
		b.add("\t\treturn nil, fmt.Errorf(\"auth: malformed token\")")
		b.add("\t}")
		b.add("\tclaims := &Claims{Issuer: s.signer.issuer}")
		b.add("\tif exp, ok := s.cache[parts[2]]; ok && exp.ExpiresAt.After(s.now()) {")
		b.add("\t\treturn exp, nil")
		b.add("\t}")
		b.add("\tif !strings.HasPrefix(parts[0], \"eyJ\") {")
		b.add("\t\treturn nil, errors.New(\"auth: unsupported header\")")
		b.add("\t}")
		b.add("\tclaims.ExpiresAt = s.now().Add(15 * time.Minute)")
		b.add("\ts.cache[parts[2]] = claims")
		b.add("\treturn claims, nil")
		b.add("}")
		b.add("")
		b.add("// secretBytes 返回当前签名密钥副本。")
		b.add("func (s *Signer) secretBytes() []byte {")
		b.add("\treturn append([]byte(nil), s.secret...)")
		b.add("}")
		b.add("")
		b.add("// Rotate 轮换签名密钥(旧令牌立即失效)。")
		b.add("func (s *Signer) Rotate(secret string) {")
		b.add("\ts.mu.Lock()")
		b.add("\tdefer s.mu.Unlock()")
		b.add("\ts.secret = []byte(secret)")
		b.add("}")
		padHelpers(b, 6)
		src["internal/auth/service.go"] = b.String()
	}

	/* ---- internal/auth/token_legacy.go:红鲱鱼 ---- */
	{
		b := &lineBuf{}
		b.add("package auth")
		b.add("")
		b.add("import \"strings\"")
		padHelpers(b, 4)
		b.add("")
		b.add("// ValidateTokenLegacy 旧版校验(deprecated),仅灰度开关下使用。")
		b.add("// 注意:本函数不校验签名,新代码禁止调用。")
		b.add("func ValidateTokenLegacy(raw string) (string, bool) {")
		b.add("\traw = strings.TrimSpace(raw)")
		b.add("\tif raw == \"\" {")
		b.add("\t\treturn \"\", false")
		b.add("\t}")
		b.add("\treturn strings.Split(raw, \".\")[0], true")
		b.add("}")
		padHelpers(b, 8)
		src["internal/auth/token_legacy.go"] = b.String()
	}

	/* ---- internal/auth/middleware.go:3 处调用 ---- */
	{
		b := &lineBuf{}
		b.add("package auth")
		b.add("")
		b.add("import (")
		b.add("\t\"context\"")
		b.add("\t\"net/http\"")
		b.add("\t\"strings\"")
		b.add(")")
		padHelpers(b, 5)
		b.add("")
		b.add("// FromHeader 从 Authorization 头取出 Bearer 令牌。")
		b.add("func FromHeader(ctx context.Context) string {")
		b.add("\tif ctx == nil {")
		b.add("\t\treturn \"\"")
		b.add("\t}")
		b.add("\tif v, ok := ctx.Value(ctxKeyToken).(string); ok {")
		b.add("\t\treturn v")
		b.add("\t}")
		b.add("\treturn \"\"")
		b.add("}")
		b.add("")
		b.add("// Middleware 校验 Authorization 头中的令牌。")
		b.add("func (s *Service) Middleware(next http.Handler) http.Handler {")
		b.add("\treturn http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {")
		b.add("\t\theader := r.Header.Get(\"Authorization\")")
		b.add("\t\traw := strings.TrimPrefix(header, \"Bearer \")")
		b.add("\t\tif _, err := s.ValidateToken(raw); err != nil {")
		b.add("\t\t\tw.WriteHeader(http.StatusUnauthorized)")
		b.add("\t\t\treturn")
		b.add("\t\t}")
		b.add("\t\tnext.ServeHTTP(w, r)")
		b.add("\t})")
		b.add("}")
		padHelpers(b, 4)
		b.add("")
		b.add("// GuardCookie 校验 cookie 中的令牌(SSR 页面用)。")
		b.add("func (s *Service) GuardCookie(ck *http.Cookie) bool {")
		b.add("\tif ck == nil || ck.Value == \"\" {")
		b.add("\t\treturn false")
		b.add("\t}")
		b.add("\t_, err := s.ValidateToken(ck.Value)")
		b.add("\treturn err == nil")
		b.add("}")
		padHelpers(b, 4)
		b.add("")
		b.add("// AuthenticateContext 校验上下文里挂载的令牌(异步任务用)。")
		b.add("func (s *Service) AuthenticateContext(ctx context.Context) error {")
		b.add("\traw := FromHeader(ctx)")
		b.add("\tif raw == \"\" {")
		b.add("\t\treturn nil")
		b.add("\t}")
		b.add("\t_, err := s.ValidateToken(raw)")
		b.add("\treturn err")
		b.add("}")
		b.add("")
		b.add("const ctxKeyToken = \"auth.token\"")
		padHelpers(b, 5)
		src["internal/auth/middleware.go"] = b.String()
	}

	/* ---- internal/api/handler.go:2 处调用 ---- */
	{
		b := &lineBuf{}
		b.add("package api")
		b.add("")
		b.add("import (")
		b.add("\t\"encoding/json\"")
		b.add("\t\"net/http\"")
		b.add("")
		b.add("\t\"example.com/demo/internal/auth\"")
		b.add(")")
		padHelpers(b, 6)
		b.add("")
		b.add("// Handler 网关内部 API。")
		b.add("type Handler struct {")
		b.add("\tauth *auth.Service")
		b.add("}")
		padHelpers(b, 6)
		b.add("")
		b.add("// HandleRefresh 刷新令牌:先校验旧令牌再签发。")
		b.add("func (h *Handler) HandleRefresh(w http.ResponseWriter, r *http.Request) {")
		b.add("\tvar body struct {")
		b.add("\t\tRefreshToken string `json:\"refreshToken\"`")
		b.add("\t}")
		b.add("\tif err := json.NewDecoder(r.Body).Decode(&body); err != nil {")
		b.add("\t\thttp.Error(w, err.Error(), http.StatusBadRequest)")
		b.add("\t\treturn")
		b.add("\t}")
		b.add("\tif _, err := h.auth.ValidateToken(body.RefreshToken); err != nil {")
		b.add("\t\thttp.Error(w, err.Error(), http.StatusUnauthorized)")
		b.add("\t\treturn")
		b.add("\t}")
		b.add("\tw.WriteHeader(http.StatusOK)")
		b.add("}")
		padHelpers(b, 8)
		b.add("")
		b.add("// HandleWebhook 校验第三方回调附带的签名令牌。")
		b.add("func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {")
		b.add("\tsig := r.URL.Query().Get(\"sig\")")
		b.add("\tif _, err := h.auth.ValidateToken(sig); err != nil {")
		b.add("\t\tw.WriteHeader(http.StatusForbidden)")
		b.add("\t\treturn")
		b.add("\t}")
		b.add("\tw.WriteHeader(http.StatusAccepted)")
		b.add("}")
		padHelpers(b, 6)
		src["internal/api/handler.go"] = b.String()
	}

	/* ---- internal/gateway/proxy.go:1 处调用 ---- */
	{
		b := &lineBuf{}
		b.add("package gateway")
		b.add("")
		b.add("import (")
		b.add("\t\"io\"")
		b.add("\t\"net/http\"")
		b.add("")
		b.add("\t\"example.com/demo/internal/auth\"")
		b.add(")")
		padHelpers(b, 10)
		b.add("")
		b.add("// Proxy 上游代理。")
		b.add("type Proxy struct {")
		b.add("\tauth *auth.Service")
		b.add("}")
		padHelpers(b, 4)
		b.add("")
		b.add("// Forward 转发请求,并用上游令牌做一次预校验。")
		b.add("func (p *Proxy) Forward(w http.ResponseWriter, r *http.Request) {")
		b.add("\tupstream := r.Header.Get(\"X-Upstream-Token\")")
		b.add("\tif _, err := p.auth.ValidateToken(upstream); err != nil {")
		b.add("\t\thttp.Error(w, \"bad upstream token\", http.StatusUnauthorized)")
		b.add("\t\treturn")
		b.add("\t}")
		b.add("\tr.Body = io.NopCloser(r.Body)")
		b.add("\tw.WriteHeader(http.StatusOK)")
		b.add("}")
		padHelpers(b, 8)
		src["internal/gateway/proxy.go"] = b.String()
	}

	/* ---- 若干无关文件:干扰项,让探索必须真的收敛 ---- */
	{
		b := &lineBuf{}
		b.add("package util")
		b.add("")
		b.add("import \"strings\"")
		padHelpers(b, 10)
		src["internal/util/strings.go"] = b.String()
	}
	{
		b := &lineBuf{}
		b.add("package util")
		b.add("")
		b.add("import \"time\"")
		b.add("")
		b.add("// Clock 可注入时钟,便于测试。")
		b.add("type Clock struct{ now func() time.Time }")
		padHelpers(b, 9)
		src["internal/util/clock.go"] = b.String()
	}
	{
		b := &lineBuf{}
		b.add("package config")
		b.add("")
		b.add("import \"os\"")
		b.add("")
		b.add("// Config 运行配置。")
		b.add("type Config struct {")
		b.add("\tListen string")
		b.add("\tSecret string")
		b.add("}")
		padHelpers(b, 14)
		src["internal/config/config.go"] = b.String()
	}
	{
		b := &lineBuf{}
		b.add("package storage")
		b.add("")
		b.add("import \"sync\"")
		b.add("")
		b.add("// Store 内存存储桩。")
		b.add("type Store struct {")
		b.add("\tmu sync.RWMutex")
		b.add("\tm  map[string]string")
		b.add("}")
		padHelpers(b, 16)
		src["internal/storage/redis.go"] = b.String()
	}
	{
		b := &lineBuf{}
		b.add("package main")
		b.add("")
		b.add("import \"fmt\"")
		b.add("")
		b.add("func main() {")
		b.add("\tfmt.Println(\"demo service\")")
		b.add("}")
		padHelpers(b, 6)
		src["main.go"] = b.String()
	}
	src["README.md"] = "# demo\n\n一个用于验证提示词行为的人造项目。\n"

	return src
}

/* ================= 一次真实 agent 会话 ================= */

// labHost 包装真实 App,额外支持向 system prompt 注入内容(消融实验用:
// 模拟「技能正文已被 use_skill 加载」的状态)。
type labHost struct {
	*App
	extraSystem string
}

func (h *labHost) SystemContext(ws string) string {
	base := h.App.SystemContext(ws)
	if h.extraSystem == "" {
		return base
	}
	return base + "\n\n" + h.extraSystem
}

// labRun 一次会话的全部可观测结果。
type labRun struct {
	Events    []agent.StreamEvent
	Final     string
	Usage     agent.Usage
	Elapsed   time.Duration
	ToolCalls []labToolCall
	Err       string
}

// labToolCall 记录一次工具调用(参数 + 结果大小)。
type labToolCall struct {
	Name     string
	Args     string
	Result   string
	Round    int
	ErrEmpty bool
}

// labSetup 建立隔离环境:独立 APPDATA(配置/技能/缓存都不污染真实目录)。
func labSetup(t *testing.T, env labEnv, disabledSkills []string) *App {
	t.Helper()
	isolateAppData(t)
	ensureBuiltinSkills()
	if f := os.Getenv("LAB_SKILL_FILE"); f != "" {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 LAB_SKILL_FILE 失败: %v", err)
		}
		dst := filepath.Join(defaultSkillDir(), "explore", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestApp(t)
	cfg := defaultSettings()
	cfg.APIServer = env.baseURL
	cfg.APIKey = env.apiKey
	cfg.DefaultModel = env.model
	cfg.Models = []string{env.model}
	cfg.PermissionMode = "auto"
	cfg.Temperature = 0 // 降低采样方差;engine 仅在 ≠0.7 时注入
	cfg.DefaultThinking = "off"
	cfg.Language = "中文"
	cfg.DisabledSkills = disabledSkills
	// 探索任务只保留只读工具:避免模型顺手改文件 / 弹表单 / 递归
	cfg.DisabledTools = []string{
		"write", "edit", "run_command", "ask_user", "show_files",
		"remember", "forget", "read_background", "kill_background", "wait_background",
	}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return a
}

// labAgentConfig 从隔离环境读回引擎配置。
func (a *App) labAgentConfig() agent.Config { return a.loadSettings().agentConfig() }

// labRunAgent 在 fixture 上跑一次完整 agent 会话(真实工具 + 真实模型)。
// maxToolCalls 为工具调用次数上限,超出后中止(防失控)。
func labRunAgent(t *testing.T, env labEnv, a *App, host *labHost, ws, prompt string, maxToolCalls int) *labRun {
	t.Helper()

	out := &labRun{}
	var mu sync.Mutex
	reqId := fmt.Sprintf("lab-%d", time.Now().UnixNano())

	runCtx, cancelRun := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancelRun()

	// eng 需先声明:emitHook 里要用它做「工具调用超限即中止」
	var eng *agent.Engine
	pending := map[string]int{} // callId → ToolCalls 下标

	a.emitHook = func(ev agent.StreamEvent) {
		mu.Lock()
		defer mu.Unlock()
		out.Events = append(out.Events, ev)
		switch ev.Kind {
		case "tool_begin":
			pending[ev.CallId] = len(out.ToolCalls)
			out.ToolCalls = append(out.ToolCalls, labToolCall{Name: ev.Tool, Args: ev.Args, Round: ev.Round})
		case "tool_result":
			if i, ok := pending[ev.CallId]; ok {
				out.ToolCalls[i].Result = ev.Result
				out.ToolCalls[i].ErrEmpty = ev.Error != "" && ev.Result == ""
			}
			if len(out.ToolCalls) > maxToolCalls && eng != nil {
				eng.Stop(reqId) // 超出上限:中止本次会话
			}
		case "done":
			out.Final = ev.Content
			if ev.Usage != nil {
				out.Usage = *ev.Usage
			}
		case "error":
			out.Err = ev.Error
		}
	}
	defer func() { a.emitHook = nil }()

	eng = agent.NewEngine(host)
	eng.SetBaseContext(runCtx)

	cfg := a.labAgentConfig()
	req := agent.StreamRequest{
		Prompt:    prompt,
		Model:     env.model,
		ConvId:    "lab-conv",
		RequestId: reqId,
		Thinking:  "off",
	}

	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		eng.Run(req, cfg, ws, env.baseURL, env.apiKey, env.model)
	}()
	select {
	case <-done:
	case <-runCtx.Done():
		eng.Stop(reqId)
		<-done
	}
	out.Elapsed = time.Since(start)

	mu.Lock()
	defer mu.Unlock()
	return out
}

/* ================= 单步调用(测「会不会加载技能」) ================= */

// labChatOnce 一次非流式调用,用于单步测量「模型看到索引后是否主动 use_skill」。
// 只花几百 token,可以大样本采样,方差远小于全流程测试。
func labChatOnce(ctx context.Context, env labEnv, system, user string, tools []map[string]any) (string, []agent.ToolCall, error) {
	body := map[string]any{
		"model":       env.model,
		"messages":    []map[string]any{{"role": "system", "content": system}, {"role": "user", "content": user}},
		"temperature": 0,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(env.baseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+env.apiKey)

	resp, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(payload), 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   string           `json:"content"`
				ToolCalls []agent.ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return "", nil, fmt.Errorf("解析响应失败: %v (%s)", err, truncate(string(payload), 300))
	}
	if len(out.Choices) == 0 {
		return "", nil, fmt.Errorf("响应无 choices: %s", truncate(string(payload), 300))
	}
	return out.Choices[0].Message.Content, out.Choices[0].Message.ToolCalls, nil
}

/* ================= 实验:技能是否会被主动加载(失败模式①) ================= */

// TestLabSingleStep 单步测量「模型看到技能索引后是否主动 use_skill」。
//
// 这是技能失效最常见的两种原因里第一种:description 不够吸引导致从没被加载。
// 单步测试只花几百 token,可以大样本采样,方差远小于全流程。
//
//   go test -tags promptlab -run TestLabSingleStep -v -timeout 900s
func TestLabSingleStep(t *testing.T) {
	env := loadLabEnv(t)
	fx := buildLabFixture(t)

	type arm struct {
		name     string
		disabled []string
	}
	arms := []arm{
		{name: "A 无 explore 技能(基线)", disabled: []string{"explore"}},
		{name: "B 有 explore 技能", disabled: nil},
	}

	t.Logf("模型=%s 采样=%d 问题=%q", env.model, env.n, labQuestion)

	for _, am := range arms {
		a := labSetup(t, env, am.disabled)
		host := &labHost{App: a}
		cfg := a.labAgentConfig()
		system := agent.BuildAgentSystem(cfg, fx.ws, host)
		tools := a.ToolSchemas(map[string]bool{"write": true, "edit": true, "run_command": true}, "")

		var hits int
		var firstTools []string
		for i := 0; i < env.n; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			content, calls, err := labChatOnce(ctx, env, system, labQuestion, tools)
			cancel()
			if err != nil {
				t.Fatalf("[%s] 第 %d 次调用失败: %v", am.name, i+1, err)
			}
			first := "(无工具调用)"
			if len(calls) > 0 {
				first = calls[0].Function.Name
			}
			if len(calls) == 0 && strings.TrimSpace(content) != "" {
				first = "(直接回答)"
			}
			hit := false
			for _, c := range calls {
				if c.Function.Name == "use_skill" && strings.Contains(c.Function.Arguments, "explore") {
					hit = true
				}
			}
			if hit {
				hits++
			}
			firstTools = append(firstTools, fmt.Sprintf("%s%s", first, boolSuffix(hit)))
			t.Logf("  [%s] #%d 首动作=%s 工具数=%d 正文=%d字", am.name, i+1, first, len(calls), len([]rune(content)))
		}
		rate := float64(hits) / float64(env.n) * 100
		t.Logf("== %s: use_skill(explore) 触发率 = %d/%d = %.0f%%;动作序列=%v",
			am.name, hits, env.n, rate, firstTools)
	}
}

// boolSuffix 命中技能时给动作名加标记,便于阅读采样序列。
func boolSuffix(hit bool) string {
	if hit {
		return "(+skill)"
	}
	return ""
}

