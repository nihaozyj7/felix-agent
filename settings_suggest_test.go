package main

import (
	"encoding/json"
	"testing"
)

// TestFollowupSuggestSettingDefault 校验「后续推荐」开关:出厂默认开启,
// 且旧配置(文件里没有该字段)读出来仍为开启;用户显式关闭时保持关闭。
func TestFollowupSuggestSettingDefault(t *testing.T) {
	if !defaultSettings().FollowupSuggest {
		t.Fatal("出厂默认应开启后续推荐")
	}

	// 旧配置缺字段 → 默认值保留(true)
	cfg := defaultSettings()
	if err := json.Unmarshal([]byte(`{"theme":"light"}`), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !cfg.FollowupSuggest {
		t.Fatal("旧配置缺字段时应保持默认开启")
	}

	// 用户显式关闭 → false 生效
	cfg = defaultSettings()
	if err := json.Unmarshal([]byte(`{"followupSuggest":false}`), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.FollowupSuggest {
		t.Fatal("显式关闭应生效")
	}
}
