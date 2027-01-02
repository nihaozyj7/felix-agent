package main

import (
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"time"

	"felix/perfmon"
)

/* ================= 前端 UI 状态存储(localStorage 的后端替代) =================
 *
 * 历史问题:前端原先用 WebView2 的 localStorage 保存对话索引(wrc-chat-index-v1)
 * 与各类界面偏好(wrc-theme / wrc-chat-model / wrc-sidebar-* 等)。WebView2 的用户
 * 数据目录按「exe 文件名」隔离(%AppData%\<exe名>\EBWebView\...),一旦应用改名
 * (bee.exe → felix.exe)或换 exe 名,前端读到的是全新空目录 —— 对话列表、偏好
 * 全部"消失",只能靠手工搬 LevelDB。
 *
 * 本文件把这类状态统一搬到后端存放,与 exe 名彻底解耦:
 *
 *   %AppData%\Felix\uistate\<净化 key>_<crc32>.json  内容 {"key":..,"value":..}
 *
 * 设计取舍:
 *   - value 是前端序列化好的字符串(通常是 JSON),后端只做原样存取、不解析 schema,
 *     避免前后端模型漂移、升级时互相打架;
 *   - 一个 key 一个文件:写一个偏好不会重写整个状态文件,损坏也只影响单个键;
 *   - 文件名用「净化后的 key + crc32」:既能大致看懂来源,又避免非法字符、
 *     超长、以及 Windows 大小写不敏感导致的键冲突;
 *   - 原子写(复用 atomicWriteFile),避免断电留半截文件。
 */

// uiStateSubdir UI 状态子目录名(位于 %AppData%\Felix 之下)
const uiStateSubdir = "uistate"

// uiStateKeyMaxLen 文件名中保留的 key 前缀最大长度(超出部分靠 crc32 区分)
const uiStateKeyMaxLen = 64

// uiStateEntry 单个键值条目(文件内保留原始 key,Load 时无需反推文件名)
type uiStateEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// UIStateSnapshot 一次性读出全部键值(前端启动预热用)
type UIStateSnapshot struct {
	Values map[string]string `json:"values"`          // key → 原始字符串值
	Error  string            `json:"error,omitempty"` // 非空表示读取目录失败(前端按空状态处理)
}

// uiStateDir 返回 UI 状态目录(%AppData%\Felix\uistate),不存在时创建。
func uiStateDir() (string, error) {
	base, err := appDataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, uiStateSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// safeUIStateName 把 key 净化成可用作文件名的片段:只保留字母数字与 . _ -,
// 其余替换为 '_',并截断到 uiStateKeyMaxLen,空结果给 "key"。
func safeUIStateName(key string) string {
	var b strings.Builder
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), "._-")
	if name == "" {
		name = "key"
	}
	if len(name) > uiStateKeyMaxLen {
		name = name[:uiStateKeyMaxLen]
	}
	return name
}

// uiStateFilePath 返回某个 key 对应的存储路径。
// 末尾附 crc32(十六进制)保证不同 key(含仅大小写不同)永不撞名。
func uiStateFilePath(dir, key string) string {
	sum := crc32.ChecksumIEEE([]byte(key))
	return filepath.Join(dir, fmt.Sprintf("%s_%08x.json", safeUIStateName(key), sum))
}

// uiStateWrite 写入单个 UI 状态文件:写临时文件 → rename 覆盖,**不 fsync**。
//
// 为什么去掉 fsync:UIStateSave 走在前端同步交互路径上(改宽度、切对话、切主题都会调),
// 而 fsync 在磁盘忙 / 杀软扫描时要 1 秒(实测 UIStateSave 峰值 1028ms),用户直接感知为
// 「界面顿一下」。界面偏好丢了只是回到上一次的值(重新点一次就好),而 rename 已经保证
// 「要么旧内容、要么新内容」不会留半截文件 —— 只有蓝屏/断电这种场景才可能丢最后一次,
// 代价完全可接受。
//
// 也不用「rename 之后后台补 fsync」:那需要打开目标文件句柄,而 Windows 上普通打开的
// 句柄会挡住别人对这个文件的覆盖 rename 与删除(实测 UIStateDelete 直接失败),为一次
// 可省略的落盘引入真实的功能故障,不划算。工具写工作区文件另走 atomicWriteFile(同步
// fsync),那里不能丢内容。
func uiStateWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".felix-ui-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// Windows 上目标被其他进程独占时会失败,此时原文件保持不变(不会损坏)
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// UIStateLoad 读出全部 UI 状态,供前端在挂载前一次性预热内存镜像。
// 目录不存在/为空时返回空 map(视为首次启动,不报错);
// 单个文件损坏只跳过该键,不影响其它键。
func (a *App) UIStateLoad() UIStateSnapshot {
	start := time.Now()
	values := map[string]string{}
	var bytesRead int64
	defer func() {
		perfmon.Emit("uistate.load", map[string]any{
			"ms": time.Since(start).Milliseconds(), "bytes": bytesRead, "keys": len(values),
		})
	}()
	dir, err := uiStateDir()
	if err != nil {
		return UIStateSnapshot{Values: values, Error: err.Error()}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return UIStateSnapshot{Values: values, Error: err.Error()}
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		bytesRead += int64(len(raw))
		var e uiStateEntry
		if err := json.Unmarshal(raw, &e); err != nil || e.Key == "" {
			continue
		}
		values[e.Key] = e.Value
	}
	return UIStateSnapshot{Values: values}
}

// UIStateSave 写入一个键值(不存在则创建,存在则覆盖)。
// 返回空字符串表示成功,否则为错误信息(前端 toast 提示但继续运行)。
func (a *App) UIStateSave(key, value string) string {
	if key == "" {
		return "key 不能为空"
	}
	// 性能埋点:界面每次交互(宽度、主题、索引)都会落盘,磁盘忙时这里会拖慢前端响应
	defer perfmon.Start("uistate", 100, map[string]any{"key": key}).End(nil)
	dir, err := uiStateDir()
	if err != nil {
		return err.Error()
	}
	data, err := json.Marshal(uiStateEntry{Key: key, Value: value})
	if err != nil {
		return err.Error()
	}
	if err := uiStateWrite(uiStateFilePath(dir, key), data); err != nil {
		return err.Error()
	}
	return ""
}

// UIStateDelete 删除一个键(不存在不算错误)。
// 返回空字符串表示成功,否则为错误信息。
func (a *App) UIStateDelete(key string) string {
	if key == "" {
		return "key 不能为空"
	}
	dir, err := uiStateDir()
	if err != nil {
		return err.Error()
	}
	if err := os.Remove(uiStateFilePath(dir, key)); err != nil && !os.IsNotExist(err) {
		return err.Error()
	}
	return ""
}
