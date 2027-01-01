package main

import (
	"log"
	"os"
	"path/filepath"
)

/* ================= 应用数据目录 ================= */

/* 数据目录名:位于用户配置目录之下(Windows 上是 %AppData%\Felix)。
 * 改名历史:Bee → Felix,旧目录名见 legacyAppDirName。 */
const appDirName = "Felix"

// legacyAppDirName 旧版本使用的数据目录名,首次启动时整体迁移到 appDirName
const legacyAppDirName = "bee"

// appDir 返回应用数据目录(不存在则创建);首次升级时把旧目录迁移过来,避免丢失设置与对话
func appDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, appDirName)
	migrateLegacyAppDir(base, dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

/* migrateLegacyAppDir 把旧数据目录整体搬到新目录:
 * 仅当新目录不存在、旧目录存在时才动手,天然幂等;改名失败(如被占用)就保持原状,
 * 让应用以空配置启动,不阻断启动流程。 */
func migrateLegacyAppDir(base, dir string) {
	if base == "" || dir == "" || filepath.Base(dir) == legacyAppDirName {
		return
	}
	old := filepath.Join(base, legacyAppDirName)
	if _, err := os.Stat(dir); err == nil {
		return // 新目录已存在,已迁移过
	}
	if info, err := os.Stat(old); err != nil || !info.IsDir() {
		return // 没有旧数据(全新安装)
	}
	if err := os.Rename(old, dir); err != nil {
		log.Printf("迁移旧数据目录失败(%s → %s): %v", old, dir, err)
	}
}
