package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

/* ================= 常驻上下文查看/编辑 API(顶栏「上下文」面板) =================
 *
 * 面板管的是三份「每轮无条件注入 system prompt 前缀」的文件,改完即生效:
 * SystemContext 每轮组装时重新读盘,不需要重启对话、也不需要重新加载工作区。
 *
 *   - agents   工作区 AGENTS.md(项目规范,常驻指令)
 *   - project  工作区 MEMORY.md(工作区记忆,由 memory 工具维护)
 *   - global   %AppData%\Felix\global_memory.md(全局记忆,所有对话共享)
 *
 * AGENTS.md 不是记忆,但和另外两份是同一类资产(改完影响下一轮、体积按字节计成本),
 * 放进同一个面板省得用户在「文件管理器」和「记忆面板」之间来回切。
 */

// MemoryFileView 一份常驻上下文文件的展示快照。
type MemoryFileView struct {
	Scope   string `json:"scope"`   // agents = 工作区规范;project = 工作区记忆;global = 全局记忆
	Label   string `json:"label"`   // 显示名
	Path    string `json:"path"`    // 文件绝对路径(空 = 没有可用目录)
	Content string `json:"content"` // 当前正文
	Budget  int    `json:"budget"`  // 字节上限(0 = 不限)
	Used    int    `json:"used"`    // 当前已用字节数
	Exists  bool   `json:"exists"`  // 文件是否已存在(首次保存前为 false)
}

// MemorySnapshot 面板一次取齐的三份常驻上下文。
type MemorySnapshot struct {
	WorkspacePath string         `json:"workspacePath"` // 当前对话工作区(空 = 无工作区)
	Agents        MemoryFileView `json:"agents"`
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

// GetMemories 读取当前对话的常驻上下文(AGENTS.md / MEMORY.md / 全局记忆),供面板展示。
//
// convId 为空/非法(例如面板在「还没有任何对话」时被打开)不算错误:此时只返回
// 全局记忆,agents/project 视图的 Path 为空,前端据此把这两个 tab 设为只读并提示。
// 面板是「读盘展示」,不该因为少一个 id 就整块不可用——全局记忆本来与对话无关。
func (a *App) GetMemories(convId string) (MemorySnapshot, error) {
	var snap MemorySnapshot
	convId = strings.TrimSpace(convId)
	if isValidConvID(convId) {
		/* 记忆面板要给出可编辑的文件路径,未登记时仍走懒创建(workspaceFor);
		 * 懒创建用「已有登记优先」写盘(setIfAbsent),不会覆盖 ReuseWorkspace 的显式登记,
		 * 所以这里保留创建语义是安全的 */
		ws, err := workspaceFor(convId)
		if err != nil {
			return snap, err
		}
		snap.WorkspacePath = ws
		snap.Agents = memoryFileView(ws, "agents", "项目规范", agentsFile)
		snap.Project = memoryFileView(ws, "project", "工作区记忆", memoryFile)
	} else {
		snap.Agents = memoryFileView("", "agents", "项目规范", agentsFile)
		snap.Project = memoryFileView("", "project", "工作区记忆", memoryFile)
	}
	dir, err := settingsDir()
	if err != nil {
		return snap, err
	}
	snap.Global = memoryFileView(dir, "global", "全局记忆", globalMemoryFile)
	return snap, nil
}

// memoryScopeTarget 解析 scope 对应的文件(与 memory 工具的 project/global 同口径)。
func memoryScopeTarget(convId, scope string) (dir, name, label string, err error) {
	switch scope {
	case "agents":
		ws, err := workspaceFor(strings.TrimSpace(convId))
		if err != nil {
			return "", "", "", err
		}
		return ws, agentsFile, "项目规范", nil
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
		return "", "", "", fmt.Errorf("scope 必须是 agents、project 或 global,收到 %q", scope)
	}
}

// SaveMemory 整体覆盖一份常驻上下文文件(面板「保存」)。内容为空即清空该文件。
// 记忆两份仍受体积预算约束:每轮全量注入 system prompt,与 memory 工具同一上限,
// 不因为「用户手写」就放过。AGENTS.md 不设上限(项目规范由用户自己把握篇幅)。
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
