package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 用户画像:全局 markdown 文件 =================
 *
 * 定位:用一个所有对话共享的 markdown 文件维护用户画像(偏好、行事准则、
 * 习惯等长期事实),用于让 AI 了解用户。
 *
 * 设计(参考用户意见):
 *   - 不提供专用工具:AI 用现有通用工具自行读写——read_file 读取了解用户,
 *     write_file / replace_in_file / multi_edit 更新画像
 *   - 提示词引导:system prompt 注入文件路径与维护说明(不注入内容,
 *     需要时 AI 自行 read_file,省 token)
 *   - 安全:该文件是全局唯一允许写工具写入的工作区外路径(白名单,
 *     见 tools.go 的 resolveWritePath),其余全局路径仍受工作区所有权约束
 *
 * 存储:%AppData%\nyaachat\memory\user-profile.md
 */

const userProfileFileName = "user-profile.md"

// userProfilePath 返回用户画像文件绝对路径(确保目录存在)
func userProfilePath() (string, error) {
	dir, err := settingsDir()
	if err != nil {
		return "", err
	}
	memDir := filepath.Join(dir, "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(memDir, userProfileFileName), nil
}

// userProfileTemplate 画像文件初始模板(首次创建时写入)
func userProfileTemplate() string {
	return `# 用户画像

> 本文件记录用户的长期事实(偏好、行事准则、习惯等),所有对话共享,
> 用于让 AI 了解用户。更新时保持「- 内容」条目格式,归入对应分类小节;
> 没有合适的小节时可新增「## 小节名」。

## 偏好

- 用户偏好简体中文回复

## 行事准则

- 回复要简洁,先给结论

## 习惯

- (暂无记录)
`
}

// ensureUserProfile 确保画像文件存在;不存在时写入初始模板。
// 在构建 system prompt 时调用一次,保证 AI 随时可 read_file 读取。
func ensureUserProfile() (string, error) {
	p, err := userProfilePath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if werr := os.WriteFile(p, []byte(userProfileTemplate()), 0o644); werr != nil {
			return "", werr
		}
	}
	return p, nil
}

// userProfileGuideText 生成注入 system prompt 的用户画像指引段(不含内容,
// AI 需要时自行 read_file 读取;固定文本利于 prompt cache)。
func userProfileGuideText() string {
	p, err := ensureUserProfile()
	if err != nil {
		return "" // 路径不可用时静默跳过,不阻塞对话
	}
	return fmt.Sprintf(`## 用户画像
用户画像文件位于: %s
它记录用户的长期事实(偏好、行事准则、习惯等),所有对话共享,用于让 AI 了解用户:
- 需要了解用户时:用 read_file 读取该文件
- 对话中了解到新的用户偏好/行事准则/习惯时:用 write_file 或 replace_in_file/multi_edit 更新该文件,按现有分类小节用「- 内容」格式追加;没有合适小节时可新增「## 小节名」
- 只记录与用户画像相关的长期事实,不要写入对话内容或临时信息`, p)
}

// isUserProfilePath 判断目标路径是否为全局用户画像文件(写工具白名单,
// 允许 AI 用 write_file 等维护的唯一工作区外路径)。
func isUserProfilePath(target string) bool {
	p, err := userProfilePath()
	if err != nil {
		return false
	}
	profAbs, err1 := filepath.Abs(p)
	tgtAbs, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(profAbs), filepath.Clean(tgtAbs))
}

// removeLegacyMemoryFile 删除旧版向量记忆库数据文件 memories.jsonl
// (已被用户画像 markdown 取代,用户已确认清理;文件不存在时静默跳过)。
func removeLegacyMemoryFile() {
	dir, err := settingsDir()
	if err != nil {
		return
	}
	_ = os.Remove(filepath.Join(dir, "memory", "memories.jsonl"))
}
