package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// goOnlySettingsFields 后端 Settings 有、前端 Settings 接口没有的字段。
// 集合必须与实测差异恰好相等(既不能多也不能少),每条都写明为什么不算漂移。
var goOnlySettingsFields = map[string]string{
	"codeCollapsed": "代码块折叠开关只影响旧版渲染,前端已不读取;字段留在结构体里避免旧 settings.json 往返丢键",
	"searchBaseURL": "内置搜索服务地址固定走 DeepSeek 官方,前端不暴露该设置",
}

// tsMissingDefaultFields 后端有默认值、前端 DEFAULT_SETTINGS 刻意不写的字段。
var tsMissingDefaultFields = map[string]string{
	"titleThinking":        "可选思考档位:前端缺省 = 未设置(跟随默认),由 normalizeSettings 兜底",
	"visionHelperThinking": "可选思考档位:前端缺省 = 未设置",
	"compactThinking":      "可选思考档位:后端默认 off,前端缺省在设置界面按 off 展示",
	"loopThinking":         "可选思考档位:前端缺省 = 跟随对话",
}

// settingsDefaultDiffs 两侧默认值不同但语义等价的字段(必须同时写出两侧的期望值,
// 任何一侧改了值都会失败,提醒顺手核对另一侧)。
type settingsDefaultDiff struct {
	goVal  any
	tsVal  any
	reason string
}

var settingsDefaultDiffs = map[string]settingsDefaultDiff{
	"fontFamily":       {goVal: "", tsVal: "system", reason: "后端空串 = 跟随系统字体,前端用 'system' 作显式哨兵"},
	"notifySoundStyle": {goVal: "", tsVal: "classic", reason: "后端空串 = classic(音色表首项),前端显式写默认 key"},
}

// 直接跑 Go 测试时允许纯后端环境;交付门禁要求安装前端依赖。
func TestSettingsFrontendSync(t *testing.T) {
	if _, err := os.Stat("frontend/node_modules/typescript"); os.IsNotExist(err) && os.Getenv("FELIX_CHECK_SETTINGS") == "" {
		t.Skip("未安装前端依赖,跳过 Settings 契约检查")
	}
	cmd := exec.Command("node", "../scripts/settings-schema.mjs")
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var ui struct {
		Fields   []string
		Defaults map[string]any
	}
	if err := json.Unmarshal(data, &ui); err != nil {
		t.Fatal(err)
	}
	fields := map[string]bool{}
	for _, key := range ui.Fields {
		if fields[key] {
			t.Errorf("前端重复字段 %s", key)
		}
		fields[key] = true
	}
	backend := map[string]bool{}
	for _, field := range reflect.VisibleFields(reflect.TypeOf(Settings{})) {
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if key == "-" || !field.IsExported() {
			continue
		}
		if key == "" || backend[key] {
			t.Fatalf("Settings.%s 的 json tag 缺失或重复: %q", field.Name, key)
		}
		backend[key] = true
		_, exempt := goOnlySettingsFields[key]
		if fields[key] == exempt {
			t.Errorf("%s: 前端字段存在=%t, 登记为后端独有=%t", key, fields[key], exempt)
		}
	}
	for key := range fields {
		if !backend[key] {
			t.Errorf("前端字段 %s 在 Go Settings 中缺失,保存会丢失", key)
		}
	}
	for key := range goOnlySettingsFields {
		if !backend[key] {
			t.Errorf("后端独有字段豁免过期: %s", key)
		}
	}

	raw, err := json.Marshal(defaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	var defaults map[string]any
	if err := json.Unmarshal(raw, &defaults); err != nil {
		t.Fatal(err)
	}
	for key := range fields {
		got, present := ui.Defaults[key]
		want, ok := defaults[key]
		if _, optional := tsMissingDefaultFields[key]; optional && !present {
			continue
		}
		if diff, allowed := settingsDefaultDiffs[key]; allowed && ok && present && reflect.DeepEqual(want, diff.goVal) && reflect.DeepEqual(got, diff.tsVal) {
			continue
		}
		if !ok || !present || !reflect.DeepEqual(got, want) {
			t.Errorf("%s 默认值不一致: Go=%v, 前端=%v", key, want, got)
		}
	}
	for key := range tsMissingDefaultFields {
		if _, present := ui.Defaults[key]; present || !fields[key] {
			t.Errorf("默认值缺省豁免过期: %s", key)
		}
	}
	for key, diff := range settingsDefaultDiffs {
		if !fields[key] || reflect.DeepEqual(defaults[key], ui.Defaults[key]) {
			t.Errorf("默认值差异豁免过期: %s (%s)", key, diff.reason)
		}
	}
}
