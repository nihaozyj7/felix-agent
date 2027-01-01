package webdoc

/* 本文件 = profile 目录的属主标记。
 *
 * 启动清扫要删「上次运行遗留」的配置目录、杀「上次运行遗留」的浏览器进程,但同一台
 * 机器可能同时跑着两个 felix 实例(或者一个实例的抓取已经跑了超过一分钟)。仅靠目录
 * 修改时间 / 进程创建时间这类「时间宽限」判断并不可靠:浏览器运行时不一定会刷新 profile
 * 父目录的 mtime,长抓取的进程也会早早越过宽限窗口,于是活跃实例会被自己清掉。
 *
 * 因此每个 profile 目录在创建时写一个属主 pid 文件,清扫时先看属主进程是否还活着:
 * 活着 = 正在使用,一律不动;死了才按残留处理。
 */

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ownerFileName profile 目录里的属主标记文件名。
const ownerFileName = "felix-owner.pid"

// writeOwnerFile 在 profile 目录写入当前进程 pid(失败静默:清扫只是兜底保护)。
func writeOwnerFile(dir string) {
	_ = os.WriteFile(filepath.Join(dir, ownerFileName), []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// ownerAlive 报告 profile 目录的属主进程是否仍存活。
// 无标记文件(旧版本残留)或读不出 pid 时返回 false,由调用方的宽限策略兜底。
func ownerAlive(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ownerFileName))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	return processAlive(pid)
}

// hasOwnerFile 报告目录里是否存在属主标记(用于区分「旧版本残留」与「本版本残留」)。
func hasOwnerFile(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ownerFileName))
	return err == nil
}
