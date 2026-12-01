package main

import (
	"strings"
	"testing"

	"felix/agent"
)

// TestPromptVarCommentsDeclareBodyVars 校验提示词文件的自解释性:每个片段正文里
// 引用的变量,都必须在该片段上方的「<!-- 变量: … -->」注释行里声明——
// 否则「默认内容本身」就会被保存时的变量校验拒绝,而且用户看不到能写哪些变量。
func TestPromptVarCommentsDeclareBodyVars(t *testing.T) {
	for key, def := range builtinPromptDocs() {
		spec := promptSpec{Key: key, Vars: builtinPromptVars(key)}
		used := promptUndeclaredVars(def, spec)
		if len(used) == 0 {
			continue
		}
		t.Errorf("片段 %s 引用了未在变量注释行声明的变量 %v(声明:%v);正文第一行应写「<!-- 变量: .X 说明 -->」",
			key, used, spec.Vars)
	}
	// 常驻段的三个变量必须都可写(用户自定义 base 时会用到)
	for _, want := range []string{"Workspace", "Language", "shell"} {
		if !strings.Contains(strings.Join(builtinPromptVars(agent.PromptBase), " "), want) {
			t.Errorf("base 片段未声明变量 %s", want)
		}
	}
}

// TestParsePromptVarComment 变量注释行的解析:中英文分号、句号、点前缀、无注释。
func TestParsePromptVarComment(t *testing.T) {
	cases := []struct {
		body string
		want []string
	}{
		{"<!-- 变量: .A 说明甲; .B 说明乙 -->\n正文", []string{"A 说明甲", "B 说明乙"}},
		{"<!-- 变量: .A 说明甲；.B 说明乙。 -->\n正文", []string{"A 说明甲", "B 说明乙"}},
		{"正文里没有注释", nil},
		{"正文\n<!-- 变量: .A 说明 -->", nil}, // 只认片段开头那一行
	}
	for _, c := range cases {
		got := parsePromptVarComment(c.body)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("parsePromptVarComment(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

// 变量注释行不能进提示词(它只是给人看的文档)
func TestPromptVarCommentStrippedFromBody(t *testing.T) {
	docs, err := parsePromptDoc("# [base]\n<!-- 变量: .A 说明 -->\n正文\n")
	if err != nil {
		t.Fatal(err)
	}
	if docs["base"] != "正文" {
		t.Fatalf("注释行应被剥掉,实际 %q", docs["base"])
	}
}

// TestSavePromptRejectsUnknownVars 校验保存时把写错的变量名直接报出来,
// 而不是静默渲染成空内容。
func TestSavePromptRejectsUnknownVars(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()

	err := a.SavePrompt("base", "工作区:{{.Workspace}} 语言:{{.Languge}}")
	if err == nil {
		t.Fatalf("未知变量 Languge 应被拒绝")
	}
	if !strings.Contains(err.Error(), "Languge") || !strings.Contains(err.Error(), "Workspace") {
		t.Errorf("错误文案应点名未知变量并列出可用变量,实际 %q", err.Error())
	}
	// 只引用声明变量的模板可以保存
	if err := a.SavePrompt("base", "工作区:{{.Workspace}} 语言:{{.Language}}"); err != nil {
		t.Fatalf("合法模板应可保存:%v", err)
	}
	// 片段只接受自己声明过的变量
	if err := a.SavePrompt("attach_note", "{{.Anything}}"); err == nil {
		t.Fatalf("片段不应接受未声明的变量引用")
	}
	// 工具描述也是模板(可按模型能力分档),同样校验变量名
	if err := a.SavePrompt("tool.ls", "列出目录 {{.Whatever}}"); err == nil {
		t.Fatalf("工具描述引用未知变量应被拒绝")
	}
	if err := a.SavePrompt("tool.view_image", "查看图片,单轮最多 {{.MaxImages}} 张"); err != nil {
		t.Fatalf("工具描述引用已声明变量应可保存:%v", err)
	}
}

// TestPreviewPromptRejectsUnknownVars 预览与保存用同一套校验。
func TestPreviewPromptRejectsUnknownVars(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := NewApp()
	if _, err := a.PreviewPrompt("base", "{{.Nope}}"); err == nil {
		t.Fatalf("预览未知变量应报错")
	}
	got, err := a.PreviewPrompt("base", "语言:{{.Language}}")
	if err != nil {
		t.Fatalf("合法模板预览应成功:%v", err)
	}
	if !strings.Contains(got, "中文") {
		t.Errorf("预览应替换样例变量,实际 %q", got)
	}
}
