package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felix/agent"
)

/* ---------------- 测试辅助 ---------------- */

// writePromptOverrideForTest 按单文件格式写入/替换一段自定义内容。
func writePromptOverrideForTest(t *testing.T, key, text string) {
	t.Helper()
	docs, err := readPromptOverrideDocs()
	if err != nil {
		t.Fatalf("读自定义提示词文件失败: %v", err)
	}
	docs[key] = text
	if err := writePromptOverrideDocs(docs); err != nil {
		t.Fatalf("写自定义提示词文件失败: %v", err)
	}
}

// writePromptFileForTest 直接覆盖用户提示词文件原文(用于制造格式错误)。
func writePromptFileForTest(t *testing.T, content string) {
	t.Helper()
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

/* ---------------- 文档解析 ---------------- */

// 单文件格式:「# [片段名]」分段,文件头与片段之外的文字被忽略
func TestParsePromptDoc(t *testing.T) {
	doc := `<!-- 文件头说明 -->
# [base]

你是助手。
{{if .Workspace}}工作区 {{.Workspace}}{{end}}

# [tool.ls]

## 记忆约定
### 小标题属于正文
列出目录。

# [tail]
没有。
`
	docs, err := parsePromptDoc(doc)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(docs) != 3 {
		t.Fatalf("应解析出 3 段,实际 %d: %v", len(docs), docs)
	}
	if !strings.Contains(docs["base"], "{{if .Workspace}}") {
		t.Errorf("base 正文被截断: %q", docs["base"])
	}
	if !strings.Contains(docs["tool.ls"], "### 小标题属于正文") {
		t.Errorf("普通 markdown 标题应留在正文里: %q", docs["tool.ls"])
	}
	if docs["tail"] != "没有。" {
		t.Errorf("末段正文异常: %q", docs["tail"])
	}
}

// 正文里的普通 markdown 标题(中文标题、英文小标题、带方括号的小标题)一律算正文,
// 只有「# [片段名]」一级标题才是分段标记——这是「key 与标题长得一样」问题的修复点
func TestParsePromptDocHeadingsAreBody(t *testing.T) {
	doc := `# [base]
## 记忆约定
### Prerequisites
## [prerequisites]
base
# [tool.ls]
列目录。
`
	docs, err := parsePromptDoc(doc)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	body := docs["base"]
	for _, want := range []string{"## 记忆约定", "### Prerequisites", "## [prerequisites]", "base"} {
		if !strings.Contains(body, want) {
			t.Errorf("base 正文应包含普通标题 %q: %q", want, body)
		}
	}
	if len(docs) != 2 || docs["tool.ls"] != "列目录。" {
		t.Fatalf("只能被「# [片段名]」切段,实际 %v", docs)
	}
}

// 写错的分段标记(「## 片段名」漏方括号、「###[片段名]」级别不对)出现在用户文件里时
// 明确报错(而不是静默把内容当正文吞掉);但正文里恰好写成「## ls」这类
// 非片段名的英文小标题不受影响
func TestParsePromptDocLegacySection(t *testing.T) {
	if _, err := parsePromptDoc("## base\n甲\n"); err == nil ||
		!strings.Contains(err.Error(), "# [base]") {
		t.Fatalf("漏方括号的旧格式应报错并给出新写法,实际 %v", err)
	}
	if _, err := parsePromptDoc("### [base]\n甲\n"); err == nil ||
		!strings.Contains(err.Error(), "# [base]") {
		t.Fatalf("级别的旧标记(### [x])应报错并给出新写法,实际 %v", err)
	}
	docs, err := parsePromptDoc("# [base]\n## ls\n正文\n")
	if err != nil || docs["base"] != "## ls\n正文" {
		t.Fatalf("非片段名的旧式标题应算正文,实际 %v / %v", docs, err)
	}
}

// 格式错误要报错:重复段名、空正文、非法段名
func TestParsePromptDocErrors(t *testing.T) {
	cases := []struct{ name, doc, want string }{
		{"重复", "# [base]\n甲\n# [base]\n乙\n", "重复"},
		{"空正文", "# [base]\n\n# [tool.ls]\n列目录\n", "没有正文"},
		{"非法段名", "# [Tool.LS]\n列目录\n", "不合法"},
		{"漏方括号", "## base\n甲\n", "# [base]"},
		{"级别不对", "### [base]\n甲\n", "# [base]"},
	}
	for _, c := range cases {
		_, err := parsePromptDoc(c.doc)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 期望错误含 %q,实际 %v", c.name, c.want, err)
		}
	}
}

// 写回的文档能被重新解析成同样内容(序列化/解析一致)
func TestSerializePromptDocRoundTrip(t *testing.T) {
	docs := map[string]string{
		"base": "你是助手。",
		"tool.ls":  "列目录。\n\n第二段。",
		"custom":   "手写片段",
	}
	text := serializePromptDoc(docs)
	back, err := parsePromptDoc(text)
	if err != nil {
		t.Fatalf("回写内容无法解析: %v\n%s", err, text)
	}
	for k, v := range docs {
		if back[k] != v {
			t.Errorf("片段 %s 往返不一致:\n%q\n%q", k, back[k], v)
		}
	}
	// 顺序:系统片段在前,未登记的按字母序在后
	if strings.Index(text, "# [base]") > strings.Index(text, "# [tool.ls]") {
		t.Error("系统提示词应排在内置工具之前")
	}
}

/* ---------------- 内置默认 ---------------- */

// 出厂默认:全部系统提示词片段都有内容;引擎片段与 agent 侧读到的一致(同一份来源)
func TestBuiltinPromptDefaultsPresent(t *testing.T) {
	for _, s := range promptSpecs {
		def := builtinPromptDefault(s.Key)
		if strings.TrimSpace(def) == "" {
			t.Errorf("片段 %s 缺少内置默认(prompts/default.md)", s.Key)
		}
		if s.Title == "" || s.Desc == "" {
			t.Errorf("片段 %s 缺少标题或说明", s.Key)
		}
	}
	for _, key := range []string{agent.PromptBase} {
		def := builtinPromptDefault(key)
		if strings.TrimSpace(def) == "" {
			t.Errorf("引擎片段 %s 缺少内置默认", key)
		}
		if agent.PromptDefault(key) != def {
			t.Errorf("引擎片段 %s 与提示词文件不一致(引擎应回落到同一份来源)", key)
		}
	}
}

// 提示词文件里不能有「没有使用方」的片段(段名拼错时及时发现)
func TestBuiltinPromptDocSectionsKnown(t *testing.T) {
	for key := range builtinPromptDocs() {
		if !promptExists(key) {
			t.Errorf("片段 %s 没有对应的使用方(段名写错?)", key)
		}
	}
}

// 片段名校验:路径穿越/非法字符一律拒绝
func TestPromptKeyValidation(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"base", true},
		{"memory_convention", true},
		{"tool.ls", true},
		{"tool.background", true},
		{"../evil", false},
		{"tool..ls", false},
		{"Identity", false},
		{"", false},
		{"a b", false},
		{strings.Repeat("a", 65), false},
	}
	for _, c := range cases {
		if got := isValidPromptKey(c.key); got != c.want {
			t.Errorf("isValidPromptKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}

/* ---------------- 用户自定义生效 ---------------- */

// 工具使用约定:随 base 片段注入 system prompt(与是否有工作区无关),且支持用户自定义
func TestToolGuideInSystemPrompt(t *testing.T) {
	isolateAppData(t)
	for _, ws := range []string{t.TempDir(), ""} {
		sys := buildAgentSystem(defaultSettings(), ws)
		if !strings.Contains(sys, "## 工具使用约定") {
			t.Fatalf("system prompt 缺少工具使用约定(ws=%q): %q", ws, sys)
		}
	}
	writePromptOverrideForTest(t, "base", "## 工具使用约定\n- 自定义纪律")
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "自定义纪律") {
		t.Fatalf("工具使用约定的自定义内容未生效: %q", sys)
	}
}

// 自定义片段优先,模板变量照常替换
func TestPromptTextOverride(t *testing.T) {
	isolateAppData(t)
	vars := map[string]any{"Language": "日语"}
	if got := promptText("base", vars); !strings.Contains(got, "你是 Felix") {
		t.Fatalf("未自定义时应返回内置默认,got %q", got)
	}
	writePromptOverrideForTest(t, "base", "覆盖:请用{{.Language}}回答")
	if got := promptText("base", vars); got != "覆盖:请用日语回答" {
		t.Fatalf("自定义内容未生效,got %q", got)
	}
}

// 自定义内容损坏(模板语法错误 / 文件格式错误)时回落出厂默认,不能影响对话可用性
func TestPromptTextFallbackOnBrokenOverride(t *testing.T) {
	isolateAppData(t)
	vars := map[string]any{"Language": "英语"}
	// 1. 模板语法错误
	writePromptOverrideForTest(t, "base", "坏模板:{{.Language")
	if got := promptText("base", vars); !strings.Contains(got, "你是 Felix") {
		t.Fatalf("坏模板应回落默认,got %q", got)
	}
	// 2. 整个文件格式错误(重复段名):读取失败也要回落默认
	writePromptFileForTest(t, "# [base]\n甲\n# [base]\n乙\n")
	if got := promptText("base", vars); !strings.Contains(got, "你是 Felix") {
		t.Fatalf("坏文件应回落默认,got %q", got)
	}
}

// 未提供的模板变量渲染为空(不产生 <no value> 噪音)
func TestPromptMissingVarRendersEmpty(t *testing.T) {
	isolateAppData(t)
	writePromptOverrideForTest(t, "base", "语言「{{.Language}}」工作区[{{.Missing}}]")
	got := promptText("base", map[string]any{"Language": "中文"})
	if strings.Contains(got, "<no value>") {
		t.Fatalf("缺失变量不应输出 <no value>: %q", got)
	}
	if got != "语言「中文」工作区[]" {
		t.Fatalf("got %q", got)
	}
}

// 自定义内容能一路生效到 agent 引擎的 system prompt(经 Config.PromptFunc)
func TestBuildAgentSystemUsesOverride(t *testing.T) {
	isolateAppData(t)
	writePromptOverrideForTest(t, "base", "自定义身份，语言 {{.Language}}")
	sys := buildAgentSystem(defaultSettings(), "")
	if !strings.Contains(sys, "自定义身份，语言 中文") {
		t.Fatalf("自定义未注入 system prompt:\n%s", sys)
	}
	// 删掉自定义段后回到出厂措辞
	if err := (&App{}).ResetPrompt("base"); err != nil {
		t.Fatal(err)
	}
	if sys := buildAgentSystem(defaultSettings(), ""); !strings.Contains(sys, "你是 Felix。") {
		t.Fatalf("重置后未回落默认:\n%s", sys)
	}
}

// 常驻片段支持整段自定义(记忆约定、工具使用约定、探索纪律都在同一段里)
func TestMemoryPromptsOverride(t *testing.T) {
	isolateAppData(t)
	ws := t.TempDir()
	writePromptOverrideForTest(t, "base", "## 记忆约定\n- 自定义约定\n\n## 探索纪律\n- 自定义纪律")
	sys := buildAgentSystem(defaultSettings(), ws)
	if !strings.Contains(sys, "自定义约定") || !strings.Contains(sys, "自定义纪律") {
		t.Fatalf("自定义内容未生效:\n%s", sys)
	}
}

// 引擎常驻模板:工作区为空时不输出工作区行,语言照常注入
func TestAgentIdentityTemplate(t *testing.T) {
	tpl := agent.PromptDefault(agent.PromptBase)
	withWS, ok := agent.RenderPromptTemplate(tpl, map[string]any{"Workspace": `C:\ws`, "Language": "中文"})
	if !ok {
		t.Fatal("base 模板渲染失败")
	}
	if !strings.Contains(withWS, "当前位置（工作区）: C:\\ws") || !strings.Contains(withWS, "必须使用「中文」进行回复和思考") {
		t.Fatalf("工作区/语言未注入:\n%s", withWS)
	}
	noWS, ok := agent.RenderPromptTemplate(tpl, map[string]any{"Workspace": "", "Language": "英文"})
	if !ok {
		t.Fatal("base 模板渲染失败")
	}
	if strings.Contains(noWS, "当前位置") {
		t.Fatalf("工作区为空时不应输出工作区行:\n%s", noWS)
	}
	if !strings.Contains(noWS, "必须使用「英文」进行回复和思考") {
		t.Fatalf("语言未注入:\n%s", noWS)
	}
	// 纪律段与工作区无关:无工作区时同样在
	if !strings.Contains(noWS, "## 探索纪律") || !strings.Contains(noWS, "## 记忆约定") {
		t.Fatalf("常驻纪律段不应依赖工作区:\n%s", noWS)
	}
}

// 用户文件里多余的空行/CRLF 不该影响解析
func TestPromptDocCRLFAndBlankLines(t *testing.T) {
	docs, err := parsePromptDoc("# [base]\r\n\r\n你是助手。\r\n\r\n\r\n# [tool.ls]\r\n列目录。\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if docs["base"] != "你是助手。" || docs["tool.ls"] != "列目录。" {
		t.Fatalf("CRLF/空行处理异常: %v", docs)
	}
}

// 旧格式用户文件:启动提示一次 + 整份备份,内容不丢且不再被当作生效配置
func TestMigrateLegacyPromptOverride(t *testing.T) {
	isolateAppData(t)
	writePromptFileForTest(t, "## base\n你是自定义身份。\n")
	msg := migrateLegacyPromptOverride()
	if !strings.Contains(msg, "旧语法") || !strings.Contains(msg, promptLegacyBackupSuffix) {
		t.Fatalf("应给出迁移提示,实际 %q", msg)
	}
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("旧文件应已移走,实际 err=%v", err)
	}
	if data, err := os.ReadFile(path + promptLegacyBackupSuffix); err != nil || !strings.Contains(string(data), "自定义身份") {
		t.Fatalf("备份内容丢失: %v %q", err, string(data))
	}
	// 已经备份过:再探测不重复提示,且自定义内容回到内置默认
	if msg := migrateLegacyPromptOverride(); msg != "" {
		t.Fatalf("备份后不应重复提示,实际 %q", msg)
	}
	// 中间版本的「### [base]」级别不对,同样触发备份与提示
	writePromptFileForTest(t, "### [base]\n你是自定义身份。\n")
	if msg := migrateLegacyPromptOverride(); msg == "" {
		t.Fatal("「### [x]」级别的旧标记也应触发迁移提示")
	}
	if got := promptText("base", map[string]any{"Language": "中文"}); !strings.Contains(got, "你是 Felix") {
		t.Fatalf("应回落内置默认,got %q", got)
	}
}

// 新格式用户文件不触发迁移;正文里的英文小标题也不触发
func TestMigrateLegacyPromptOverrideNoop(t *testing.T) {
	isolateAppData(t)
	writePromptFileForTest(t, "# [base]\n## Prerequisites\n你是自定义身份。\n")
	if msg := migrateLegacyPromptOverride(); msg != "" {
		t.Fatalf("新格式不应提示,实际 %q", msg)
	}
	if got := promptText("base", map[string]any{"Language": "中文"}); !strings.Contains(got, "自定义身份") {
		t.Fatalf("新格式内容应生效,got %q", got)
	}
}

// 已废弃的片段名(合并进 base 的 identity / tool_guide / …):整份备份并提示,
// 而不是让用户的自定义静默失效
func TestMigrateRetiredPromptKey(t *testing.T) {
	isolateAppData(t)
	writePromptFileForTest(t, "# [base]\n你是自定义身份。\n\n# [tool_guide]\n- 自定义纪律\n")
	msg := migrateLegacyPromptOverride()
	if !strings.Contains(msg, "tool_guide") || !strings.Contains(msg, promptLegacyBackupSuffix) {
		t.Fatalf("应指出已废弃的片段名并给出备份位置,实际 %q", msg)
	}
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path + promptLegacyBackupSuffix); err != nil || !strings.Contains(string(data), "自定义纪律") {
		t.Fatalf("备份内容丢失: %v %q", err, string(data))
	}
	// 备份后自定义不再生效,回落内置默认
	if got := promptText("base", map[string]any{"Language": "中文"}); !strings.Contains(got, "你是 Felix") {
		t.Fatalf("应回落内置默认,got %q", got)
	}
}

// 提示词文件路径固定在 prompts/default.md
func TestPromptOverridePath(t *testing.T) {
	isolateAppData(t)
	path, err := promptOverridePath()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != promptDocName || filepath.Base(filepath.Dir(path)) != promptDirName {
		t.Fatalf("自定义文件路径异常: %s", path)
	}
}
