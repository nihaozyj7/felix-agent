package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 记忆查看/编辑 API(顶栏「记忆」面板) =================
 *
 * 记忆由模型侧的 memory 工具(action=add/replace/remove)维护,这里给用户
 * 一个直接读写同一份文件的门:面板里改完即生效——SystemContext 每轮组装
 * system prompt 时重新读盘,不需要重启对话、也不需要重新加载工作区。
 *
 * 只管两份记忆文件:
 *   - 工作区记忆 %AppData%\Felix\workspace\<convId>\MEMORY.md(需当前对话有工作区)
 *   - 全局记忆 %AppData%\Felix\global_memory.md(所有对话共享)
 * 工作区的 AGENTS.md 是「常驻指令」而非记忆,不在这里编辑。
 */

// MemoryFileView 一份记忆文件的展示快照。
type MemoryFileView struct {
	Scope   string `json:"scope"`   // project = 工作区记忆;global = 全局记忆
	Label   string `json:"label"`   // 显示名
	Path    string `json:"path"`    // 文件绝对路径(空 = 没有可用目录)
	Content string `json:"content"` // 当前正文
	Budget  int    `json:"budget"`  // 字节上限(0 = 不限)
	Used    int    `json:"used"`    // 当前已用字节数
	Exists  bool   `json:"exists"`  // 文件是否已存在(首次保存前为 false)
}

// MemorySnapshot 面板一次取齐的两份记忆。
type MemorySnapshot struct {
	WorkspacePath string         `json:"workspacePath"` // 当前对话工作区(空 = 无工作区)
	Project       MemoryFileView `json:"project"`
	Global        MemoryFileView `json:"global"`
}

// memoryFileView 读盘组装一份记忆文件的展示快照(文件不存在时 Content 为空)。
func memoryFileView(dir, scope, label, name string) MemoryFileView {
	v := MemoryFileView{Scope: scope, Label: label, Budget: memoryBudget(name)}
	if dir == "" {
		return v
	}
	v.Path = filepath.Join(dir, name)
	if data, err := os.ReadFile(v.Path); err == nil {
		v.Content, v.Exists = string(data), true
	}
	v.Used = len(v.Content)
	return v
}

// GetMemories 读取当前对话的工作区记忆与全局记忆(供顶栏「记忆」面板展示)。
//
// convId 为空/非法(例如面板在「还没有任何对话」时被打开)不算错误:此时只返回
// 全局记忆,project 视图的 Path 为空,前端据此把工作区 tab 设为只读并提示。
// 面板是「读盘展示」,不该因为少一个 id 就整块不可用——全局记忆本来与对话无关。
func (a *App) GetMemories(convId string) (MemorySnapshot, error) {
	var snap MemorySnapshot
	convId = strings.TrimSpace(convId)
	if isValidConvID(convId) {
		ws, err := workspaceFor(convId)
		if err != nil {
			return snap, err
		}
		snap.WorkspacePath = ws
		snap.Project = memoryFileView(ws, "project", "工作区记忆", memoryFile)
	} else {
		snap.Project = memoryFileView("", "project", "工作区记忆", memoryFile)
	}
	dir, err := settingsDir()
	if err != nil {
		return snap, err
	}
	snap.Global = memoryFileView(dir, "global", "全局记忆", globalMemoryFile)
	return snap, nil
}

// memoryScopeTarget 解析 scope 对应的记忆文件(与 memory 工具的 project/global 同口径)。
func memoryScopeTarget(convId, scope string) (dir, name, label string, err error) {
	switch scope {
	case "project":
		ws, err := workspaceFor(strings.TrimSpace(convId))
		if err != nil {
			return "", "", "", err
		}
		return ws, memoryFile, "工作区记忆", nil
	case "global":
		d, err := settingsDir()
		if err != nil {
			return "", "", "", err
		}
		return d, globalMemoryFile, "全局记忆", nil
	default:
		return "", "", "", fmt.Errorf("scope 必须是 project 或 global,收到 %q", scope)
	}
}

// SaveMemory 整体覆盖一份记忆文件(面板「保存」)。内容为空即清空该份记忆。
// 仍受体积预算约束:记忆每轮全量注入 system prompt,与 memory 工具同一上限,
// 不因为「用户手写」就放过。
func (a *App) SaveMemory(convId, scope, content string) (MemoryFileView, error) {
	scope = strings.TrimSpace(scope)
	dir, name, label, err := memoryScopeTarget(convId, scope)
	if err != nil {
		return MemoryFileView{}, err
	}
	// 统一成 LF 存盘:与模型侧写入的文件同一种行尾,避免混排后条目按行处理时出错
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if limit := memoryBudget(name); limit > 0 && len(content) > limit {
		return MemoryFileView{}, fmt.Errorf("超出体积上限(%d 字节上限,当前 %d 字节):记忆每轮全量注入 system prompt,请精简后再保存", limit, len(content))
	}
	if err := rewriteMemoryFile(dir, name, content); err != nil {
		return MemoryFileView{}, err
	}
	return memoryFileView(dir, scope, label, name), nil
}
