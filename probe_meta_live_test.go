package main

import "testing"

// 临时探针:用真实设置调用标题生成,观察返回内容(排查标题截断问题用)。
func TestProbeMetaLive(t *testing.T) {
	a := &App{}
	cfg := a.loadSettings()
	t.Logf("server=%s model=%s keyLen=%d", cfg.APIServer, cfg.TitleModel, len(cfg.APIKey))
	cases := []string{
		"帮我修复标题生成总是被截断的bug，实测发现标题总结模型有被正常调用，但是界面上的标题仍然是截断的文本",
		"我有个 JSON 文件 {\"a\": 1, \"b\": {\"c\": \"引号\"}}，想把它转成 YAML，用 Python 写个脚本，注意保留 \"注释\" 和空行，别加额外的库依赖",
		"```ts\nconst a = \"中文\\n换行\";\n```\n上面这段代码报错 TS2322，帮我看看为什么，顺便把整个文件重构一下，加注释",
	}
	for i, c := range cases {
		m := a.GenerateMeta(c)
		t.Logf("[%d] meta=%+v", i, m)
	}
}
