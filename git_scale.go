package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 影子仓库规模熔断 =================
 *
 * 大项目(解包后的 APK、依赖目录等)动辄数万文件:即便只在提交时做一次
 * 「只 stat、不读内容」的遍历,也会让每轮对话结束的收尾变成可感知的卡顿;
 * 大二进制反复变化更会让 objects 目录无上限膨胀(go-git 不做 gc)。
 *
 * 因此只在**首次**为某对话创建影子仓库前探测一次工作区规模:超限就整体关闭
 * 该对话的自动快照,并留下标记文件,避免之后每轮都重新探测。熔断只关闭
 * 「自动版本快照」——对话消息照常保存(快照写在工作区外),只是「回退到此回复」
 * 对该对话失效,并在提交结果里给出明确提示。
 */

var (
	// shadowRepoMaxFiles 工作区文件数上限
	shadowRepoMaxFiles = 20000
	// shadowRepoMaxFileBytes 单个文件大小上限
	shadowRepoMaxFileBytes = int64(50 << 20)
)

// shadowRepoMarkerPath 熔断标记文件路径(%AppData%\Felix\git\<convId>.disabled)。
// 故意放在 git 目录外一层:目录存在与否表示「仓库是否已创建」,标记文件表示
// 「已判定熔断」,两者互不干扰。
func shadowRepoMarkerPath(convId string) (string, error) {
	dir, err := gitDirFor(convId)
	if err != nil {
		return "", err
	}
	return dir + ".disabled", nil
}

// shadowRepoDisabledReason 返回该对话的熔断原因;空串表示未熔断。
func shadowRepoDisabledReason(convId string) string {
	p, err := shadowRepoMarkerPath(convId)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	reason := strings.TrimSpace(string(data))
	if reason == "" {
		reason = "工作区规模超出内置版本管理上限"
	}
	return reason
}

// markShadowRepoDisabled 落熔断标记。失败不阻断主流程(下次会重新探测一遍)。
func markShadowRepoDisabled(convId, reason string) {
	p, err := shadowRepoMarkerPath(convId)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(p, []byte(reason), 0o644)
}

// scanWorkspaceScale 统计「会被纳入版本管理」的文件数与最大单文件字节数。
// 口径必须与提交侧一致:用户 .gitignore 排除掉的大文件与解包目录不算数 ——
// 否则用户明明已经治理过工作区,程序还按原始体积误判熔断,把该有的版本历史砍掉。
func scanWorkspaceScale(ws string) (files int, maxSize int64) {
	ignore := newWorkspaceIgnore(ws, shadowRepoExcludes())
	ignore.walk(ws, nil, func(rel string, info fs.FileInfo) {
		files++
		if sz := info.Size(); sz > maxSize {
			maxSize = sz
		}
	})
	return files, maxSize
}

// checkShadowRepoScale 首次建仓前的规模检查:超限则落熔断标记并返回非空原因。
// 已经有仓库的对话不再探测(保持历史对话行为不变)。
func checkShadowRepoScale(convId, ws, gitDir string) string {
	if _, err := os.Stat(gitDir); err == nil {
		return ""
	}
	files, maxSize := scanWorkspaceScale(ws)
	if files <= shadowRepoMaxFiles && maxSize <= shadowRepoMaxFileBytes {
		return ""
	}
	reason := fmt.Sprintf("工作区规模超出内置版本管理上限(约 %d 个文件、最大单文件 %s),已关闭该对话的自动版本快照",
		files, humanBytes(maxSize))
	markShadowRepoDisabled(convId, reason)
	return reason
}

// humanBytes 人类可读的体积文本
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
