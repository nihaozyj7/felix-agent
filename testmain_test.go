package main

import (
	"os"
	"testing"
)

/* TestMain 在跑任何测试之前把配置目录指向临时目录,让整个测试进程与真实用户配置隔离。
 *
 * 历史事故:TestInitPerfLogRespectsSwitch 没有调用 isolateAppData,却用零值
 * Settings{DisablePerfLog: true} 调 SaveConfig;而 SaveConfig 是整文件覆盖写,
 * 于是真实的 %AppData%\Felix\settings.json 被写成空壳(API 地址、密钥、模型列表全空),
 * 表现为「每次跑完 go test 都要重配密钥」。
 *
 * 逐个用例补 isolateAppData 靠自觉,新增用例很容易再漏;这里在进程级兜住整批,
 * 将来再漏也只是写进临时目录。单个用例若需要独立目录,仍可继续用 isolateAppData
 * (t.Setenv 会在用例结束后自动还原)。 */
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "felix-test-config-")
	if err != nil {
		os.Exit(m.Run())
	}
	// Windows 走 %AppData%,类 Unix 走 XDG_CONFIG_HOME,两者都指向同一个临时目录
	_ = os.Setenv("APPDATA", dir)
	_ = os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
