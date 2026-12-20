package main

import (
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"
)

/* ================= 工具写文件的原子性与编码安全 =================
 *
 * agent 的 write / edit 直接改写用户的工作区文件,一旦写坏就是真实数据损坏。
 * 这里统一收口两件事:
 *   1. 原子写:先写同目录临时文件 → 落盘 → rename 覆盖,避免「先截断再写」
 *      在进程崩溃/断电时留下半截文件(此时原内容也已经丢了)。
 *   2. 权限沿用:目标已存在时保留它的权限位,不把 0755 的可执行文件写成 0644,
 *      也不把 0600 的私密文件放宽成 0644。
 */

// atomicWriteFile 原子写入文件。perm 仅在目标文件不存在时生效。
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	return stageFile(path, data, perm, func(tmp string) error { return os.Rename(tmp, path) })
}

// stageFile 在同目录落盘并设置权限后再提交。普通写入直接改名;
// write/edit 在提交点复核版本和路径,不把临时文件的写入时间算进检查后的窗口。
func stageFile(path string, data []byte, perm os.FileMode, commit func(string) error) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".felix-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// 任何失败路径都要清掉临时文件(成功改名后置空,不再清理)
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	// 先 fsync 再改名:否则可能 rename 成功但数据仍在页缓存,断电后文件变空
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp 建的文件是 0600,显式改回目标权限
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := commit(tmpName); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// requireUTF8Text 校验待编辑内容是 UTF-8 文本。
// edit 按字节精确匹配并原样写回,对 GBK / UTF-16 文件会写出
// 「原有编码字节 + UTF-8 新片段」的混合编码文件:命令报成功,文件实际已损坏。
// 因此直接拒绝,并提示改用 write 整体覆盖(那是以 UTF-8 重写整份内容)。
func requireUTF8Text(path string, data []byte) error {
	if utf8.Valid(data) {
		return nil
	}
	return fmt.Errorf("%s 不是 UTF-8 文本(可能是 GBK/UTF-16 编码),edit 写回会损坏文件;请改用 write 整体覆盖,或先用 %s 转码",
		filepath.Base(path), shellToolName())
}
