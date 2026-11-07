package main

import (
	"strings"
	"testing"
)

/* ================= 表单回答的结构化回传 ================= */

// TestRenderFormAnswers 结构化回传渲染:每行带 id,取消与提交文案不同
func TestRenderFormAnswers(t *testing.T) {
	payload := `{"answers":[
		{"id":"scope","title":"执行范围","type":"single","required":true,"values":["B"]},
		{"id":"branch","title":"分支策略","type":"single","values":[]},
		{"id":"deliver","title":"交付内容","type":"multi","values":["完整改动","测试清单"]},
		{"id":"extra","title":"补充要求","type":"text","values":["保持现状"]},
		{"id":"hide","title":"条件题","type":"text","skipped":true}
	],"note":"别动配置项命名"}`
	text, ok := renderFormAnswers(payload)
	if !ok {
		t.Fatal("结构化回传应被识别")
	}
	for _, want := range []string{
		"用户提交了表单回答",
		"- [scope] 执行范围 · 单选 · 必填 → B",
		"- [branch] 分支策略 · 单选 → (未填写)",
		"- [deliver] 交付内容 · 多选 → 完整改动;测试清单",
		"- [extra] 补充要求 · 文本 → 保持现状",
		"- [hide] 条件题 · 文本 → (条件不满足,未向用户展示)",
		"补充说明:别动配置项命名",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("渲染结果缺少 %q,got:\n%s", want, text)
		}
	}
	if strings.Contains(text, "请勿假定") {
		t.Fatalf("提交态不应出现取消提示,got:\n%s", text)
	}
}

// TestRenderFormAnswersCancelled 取消:保留已填内容但不当作已确认
func TestRenderFormAnswersCancelled(t *testing.T) {
	payload := `{"cancelled":true,"answers":[{"id":"scope","title":"执行范围","type":"single","values":["B"]}]}`
	text, ok := renderFormAnswers(payload)
	if !ok {
		t.Fatal("取消回传应被识别")
	}
	if !strings.Contains(text, "取消了本次提问") || !strings.Contains(text, "请勿假定") {
		t.Fatalf("取消文案不完整,got:\n%s", text)
	}
	if !strings.Contains(text, "- [scope] 执行范围 · 单选 → B") {
		t.Fatalf("取消时应保留已填内容,got:\n%s", text)
	}
}

// TestRenderFormAnswersLegacy 旧格式/非结构化载荷原样返回,保证兼容
func TestRenderFormAnswersLegacy(t *testing.T) {
	cases := []string{
		"方案：x",
		"",
		"{}",
		`{"foo":"bar"}`,
		`[1,2,3]`,
	}
	for _, raw := range cases {
		text, ok := renderFormAnswers(raw)
		if ok {
			t.Fatalf("%q 不应被识别为结构化回传", raw)
		}
		if text != raw {
			t.Fatalf("非结构化回传应原样返回,got %q", text)
		}
	}
}

// TestFormAnswersForModel 空回传(超时跳过)返回可读说明而不是错误文本
func TestFormAnswersForModel(t *testing.T) {
	if got := formAnswersForModel(""); !strings.Contains(got, "没有填写") {
		t.Fatalf("空回传应给跳过说明,got %q", got)
	}
	if got := formAnswersForModel("方案：x"); got != "方案：x" {
		t.Fatalf("旧格式应原样透传,got %q", got)
	}
}
