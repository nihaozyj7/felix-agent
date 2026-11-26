package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

/* ================= 影子仓库规模熔断 =================
 *
 * 大项目(解包后的 APK、依赖目录等)动辄数万文件:即便只在提交时做一次
 * 「只 stat、不读内容」的遍历,也会让每轮对话结束的收尾变成可感知的卡顿;
 * 大二进制反复变化更会让 objects 目录无上限膨胀(go-git 不做 gc)。
 *
 * 因此对每个对话的工作区探测规模:建仓前必探一次;已有仓库的按间隔复核(见
 * shadowRepoScaleRecheck,避免「先建仓、后膨胀」的工作区永远逃过熔断)。超限就
 * 整体关闭该对话的自动快照,并留下标记文件,之后每轮直接读标记、仅按复核间隔重探。
 * 熔断只关闭「自动版本快照」——对话消息照常保存(快照写在工作区外),只是「回退到此
 * 回复」对该对话失效,并在提交结果里给出明确提示。熔断不是永久的:工作区缩小或
 * 忽略口径收紧后,复核通过即清除标记、恢复自动快照。
 */

var (
	// shadowRepoMaxFiles 工作区文件数上限
	shadowRepoMaxFiles = 20000
	// shadowRepoMaxFileBytes 单个文件大小上限
	shadowRepoMaxFileBytes = int64(50 << 20)
	// shadowRepoScaleRecheck 已有仓库的规模复核间隔。复核要遍历工作区(本机最大工作区
	// 实测 122ms),不能每轮都做;但只在建仓前判一次又会让「先建仓、后膨胀」的工作区
	// 永远逃过熔断(报告 §2.7)。折中:隔一段时间复核一次。
	shadowRepoScaleRecheck = 6 * time.Hour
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

// shadowRepoScaleStampPath 规模复核的时间戳文件(与熔断标记并列,互不干扰)。
func shadowRepoScaleStampPath(convId string) (string, error) {
	dir, err := gitDirFor(convId)
	if err != nil {
		return "", err
	}
	return dir + ".scale", nil
}

// scaleCheckDue 判断是否需要复核工作区规模:没有时间戳(从没探过)或已过间隔。
func scaleCheckDue(convId string) bool {
	p, err := shadowRepoScaleStampPath(convId)
	if err != nil {
		return false
	}
	fi, err := os.Stat(p)
	if err != nil {
		return true
	}
	return time.Since(fi.ModTime()) >= shadowRepoScaleRecheck
}

// markScaleChecked 记录本次复核时刻(写失败只会让下次多探一次,不影响正确性)。
func markScaleChecked(convId string) {
	p, err := shadowRepoScaleStampPath(convId)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(p, []byte(time.Now().Format(time.RFC3339)), 0o644)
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

// clearShadowRepoDisabled 清除熔断标记,恢复该对话的自动版本快照(不存在即无事可做)。
func clearShadowRepoDisabled(convId string) {
	p, err := shadowRepoMarkerPath(convId)
	if err != nil {
		return
	}
	_ = os.Remove(p)
}

// scanWorkspaceScale 统计「会被纳入版本管理」的文件数与最大单文件字节数。
// 口径必须与提交侧一致:忽略规则(内置默认清单 + 用户 git 配置)排除掉的依赖目录、
// 大文件与解包目录不算数 —— 否则用户明明已经治理过工作区,程序还按原始体积误判熔断,
// 把该有的版本历史砍掉。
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

// checkShadowRepoScale 规模检查:超限则落熔断标记并返回非空原因。
//
// 建仓前必须探一次(否则会给几万文件的工作区硬建仓库);已有仓库的对话则按
// shadowRepoScaleRecheck 间隔复核 —— 否则它只在建仓那一刻被判定过,之后再怎么膨胀
// 都逃过熔断(本机就有个 54526 文件的工作区一直在提交,见报告 §2.7)。
// 判定口径:按影子仓库同一份忽略规则(内置默认清单 + 用户 git 配置)过滤后剩下的文件,
// 依赖/构建产物目录不计入规模。
func checkShadowRepoScale(convId, ws, gitDir string) string {
	if _, err := os.Stat(gitDir); err == nil && !scaleCheckDue(convId) {
		return ""
	}
	files, maxSize := scanWorkspaceScale(ws)
	markScaleChecked(convId)
	if files <= shadowRepoMaxFiles && maxSize <= shadowRepoMaxFileBytes {
		// 不再超限(工作区缩小/忽略口径收紧,如内置清单不再把 node_modules 计入):
		// 清除熔断标记,恢复该对话的自动版本快照
		clearShadowRepoDisabled(convId)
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
