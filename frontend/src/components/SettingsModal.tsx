import { useEffect, useRef, useState } from 'react'
import type { MCPServer, MCPStatus, Settings, ShortcutConfig, Skill } from '../types'
import { FONT_OPTIONS } from '../utils/fonts'
import { CloseIcon, EyeIcon, EyeOffIcon, XSmallIcon } from './icons'

interface SettingsModalProps {
  open: boolean
  initial: Settings
  onClose: () => void
  onSave: (data: Settings) => void
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>
  /** 测试向量模型连接(包装 Go TestEmbedding;浏览器模式返回 Promise.reject) */
  onTestEmbedding: (req: { server: string; key: string; model: string }) => Promise<{ ok: boolean; dim: number; error: string }>
  /** MCP:刷新连接并返回状态 */
  onRefreshMCP: () => Promise<MCPStatus[]>
  /** 技能:扫描列表 */
  onListSkills: () => Promise<Skill[]>
  /** 技能:默认目录(始终扫描) */
  onDefaultSkillDir: () => Promise<string>
  /** 选择文件夹(浏览器模式返回 null) */
  onBrowseFolder: () => Promise<string | null>
  /** 技能:在系统资源管理器中打开目录 */
  onOpenDir: (path: string) => void
}

/** 设置页签(带导航图标) */
const SET_TABS = [
  { key: 'appearance', label: '基本', icon: <><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M3 9h18M9 3v18" /></> },
  { key: 'models', label: '模型', icon: <><rect x="4" y="7" width="16" height="10" rx="2" /><path d="M8 21h8M12 17v4" /></> },
  { key: 'mcp', label: 'MCP', icon: <><rect x="3" y="4" width="18" height="6" rx="1.5" /><rect x="3" y="14" width="18" height="6" rx="1.5" /><path d="M7 7h.01M7 17h.01" /></> },
  { key: 'skills', label: '技能', icon: <path d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" /> },
  { key: 'tools', label: '工具', icon: <><path d="M14.5 6.5a4.2 4.2 0 1 1 3 7.2l-9.5 9.5a2.1 2.1 0 0 1-3-3l9.5-9.5a4.2 4.2 0 0 1 0-4.2Z" /><path d="m14.5 6.5 3-3" /></> },
] as const
type SetTabKey = (typeof SET_TABS)[number]['key']

/* ---- MCP 编辑表单草稿 ---- */
interface MCPServerDraft {
  name: string
  type: 'stdio' | 'http' | 'sse'
  command: string
  args: string
  env: string // KEY=VALUE 每行
  url: string
  headers: string // KEY=VALUE 每行
}

const emptyServerDraft = (): MCPServerDraft => ({
  name: '',
  type: 'stdio',
  command: '',
  args: '',
  env: '',
  url: '',
  headers: '',
})

const parseKV = (text: string): Record<string, string> => {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const t = line.trim()
    if (!t) continue
    const i = t.indexOf('=')
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim()
  }
  return out
}

const kvToText = (kv?: Record<string, string>): string =>
  kv ? Object.entries(kv).map(([k, v]) => `${k}=${v}`).join('\n') : ''

/* ---- 内置工具清单(设置界面开关用;readOnly 只影响权限下拉是否可用) ---- */
const BUILTIN_TOOLS: { name: string; desc: string; readOnly?: boolean; alwaysAsk?: boolean }[] = [
  { name: 'list_dir', desc: '列出目录内容', readOnly: true },
  { name: 'read_file', desc: '读取文件内容(offset/limit 翻页,line_from/line_to 按行读取)', readOnly: true },
  { name: 'write_file', desc: '写入文件(整文件覆盖,限工作区内)' },
  { name: 'replace_in_file', desc: '文件中精确替换文本片段' },
  { name: 'multi_edit', desc: '一次调用原子应用多处文本替换' },
  { name: 'delete_range', desc: '按起止行锚删除文件中的连续段落' },
  { name: 'move_file', desc: '移动/重命名工作区内文件' },
  { name: 'glob', desc: '按模式递归搜索文件(支持 **)', readOnly: true },
  { name: 'grep', desc: '递归搜索文本', readOnly: true },
  { name: 'remember', desc: '记入工作区记忆(MEMORY.md)' },
  { name: 'forget', desc: '删除工作区记忆条目' },
  { name: 'use_skill', desc: '加载技能(Skill)正文', readOnly: true },
  { name: 'show_files', desc: '展示文件为附件(可另存)' },
  { name: 'run_command', desc: '执行命令行命令(yolo 低危放行,高危仍确认;background 可后台启动)', alwaysAsk: true },
  { name: 'run_js', desc: 'QuickJS 沙箱执行 JavaScript(计算/转换)', readOnly: true },
  { name: 'read_background', desc: '读取后台任务输出与状态', readOnly: true },
  { name: 'kill_background', desc: '终止后台任务' },
  { name: 'wait_background', desc: '等待后台任务结束', readOnly: true },
];

/* ---- 外观选项 ---- */
const UI_FONT_OPTIONS = [12, 13, 14, 15, 16]
const BUBBLE_FONT_OPTIONS = [13, 14, 15, 16, 17, 18, 20]
const HISTORY_OPTIONS: { v: number; label: string }[] = [
  { v: 0, label: '不限制' },
  { v: 50, label: '最近 50 条' },
  { v: 100, label: '最近 100 条' },
  { v: 200, label: '最近 200 条' },
  { v: 500, label: '最近 500 条' },
]

/* ---- 上下文数量预设(生成参数;选 auto 时按内置模型上下文表匹配) ---- */
const CTX_PRESETS: { key: string; label: string; value: number }[] = [
  { key: '128k', label: '128K', value: 131072 },
  { key: '256k', label: '256K', value: 262144 },
  { key: '512k', label: '512K', value: 524288 },
  { key: '1m', label: '1M', value: 1048576 },
]
const DEFAULT_SC: ShortcutConfig = { ctrl: true, alt: true, shift: false, meta: false, code: 'KeyK' }

/** 快捷键键名 → 显示名 */
function codeLabel(code: string): string {
  const map: Record<string, string> = {
    Comma: ',', Period: '.', Slash: '/', Semicolon: ';', Quote: "'", Backquote: '`',
    BracketLeft: '[', BracketRight: ']', Minus: '-', Equal: '=', Backslash: '\\',
    Space: '空格', Enter: '回车', Tab: 'Tab', Backspace: '退格', Delete: 'Del', Escape: 'Esc',
    ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→',
  }
  if (map[code]) return map[code]
  const m = /^Key([A-Z])$/.exec(code)
  if (m) return m[1]
  const d = /^Digit([0-9])$/.exec(code)
  if (d) return d[1]
  if (/^F\d{1,2}$/.test(code)) return code
  return code
}

/** 与内置快捷键的冲突检测 */
function shortcutConflict(s: ShortcutConfig): string | null {
  const ctrl = !!s.ctrl, alt = !!s.alt, shift = !!s.shift, meta = !!s.meta, code = s.code
  if (ctrl && !alt && !shift && !meta && code === 'KeyB') return '折叠侧栏'
  if (ctrl && !alt && !shift && !meta && code === 'KeyN') return '新建会话'
  if (ctrl && !alt && !shift && !meta && code === 'Comma') return '打开设置(Ctrl+,)'
  if (code === 'Enter') return '发送消息'
  return null
}

export function SettingsModal({ open, initial, onClose, onSave, onFetchModels, onTestEmbedding, onRefreshMCP, onListSkills, onDefaultSkillDir, onBrowseFolder, onOpenDir }: SettingsModalProps) {
  const [draft, setDraft] = useState<Settings>(initial)
  const [tab, setTab] = useState<SetTabKey>('appearance')
  const [showKey, setShowKey] = useState(false)
  const [fetching, setFetching] = useState(false)
  const [candidates, setCandidates] = useState<string[] | null>(null)
  const [fetchError, setFetchError] = useState<string | null>(null)
  const [customModel, setCustomModel] = useState('')
  /* 连接测试状态 */
  const [connState, setConnState] = useState<{ text: string; ok: boolean | null }>({ text: '— 未测试', ok: null })
  const [testing, setTesting] = useState(false)
  /* 向量模型测试状态 */
  const [embedState, setEmbedState] = useState<{ text: string; ok: boolean | null }>({ text: '— 未测试', ok: null })
  const [embedTesting, setEmbedTesting] = useState(false)
  const [embedShowKey, setEmbedShowKey] = useState(false)

  /* MCP tab 状态 */
  const [mcpStatus, setMcpStatus] = useState<MCPStatus[] | null>(null)
  const [mcpDraft, setMcpDraft] = useState<MCPServerDraft>(emptyServerDraft())
  const [editingServer, setEditingServer] = useState<string | null>(null)
  const [mcpBusy, setMcpBusy] = useState(false)
  const [mcpError, setMcpError] = useState<string | null>(null)
  const [mcpModalOpen, setMcpModalOpen] = useState(false)

  /* 技能 tab 状态 */
  const [skills, setSkills] = useState<Skill[]>([])
  const [defaultSkillDir, setDefaultSkillDir] = useState('')
  const [newSkillDir, setNewSkillDir] = useState('')
  const [skillError, setSkillError] = useState<string | null>(null)

  /* 底部保存状态 */
  const [saveState, setSaveState] = useState('● 已保存')
  const saveTimer = useRef<number | null>(null)

  /* 最新草稿镜像:供录制快捷键等回调写入时基于最新值(避免覆盖期间的其他修改) */
  const draftRef = useRef(initial)
  draftRef.current = draft

  /* 自定义快捷键录制 */
  const recBtnRef = useRef<HTMLButtonElement | null>(null)
  const [recording, setRecording] = useState(false)
  const [recText, setRecText] = useState<string | null>(null)

  /* 工具 tab:MCP 服务器展开集合(服务器名 → 是否展开) */
  const [expandedMCP, setExpandedMCP] = useState<Record<string, boolean>>({})

  /* 打开时同步草稿(仅打开瞬间,不跟随外部 initial 变化,避免保存循环重置输入) */
  useEffect(() => {
    if (open) {
      setDraft(initial)
      setTab('appearance')
      setShowKey(false)
      setCandidates(null)
      setFetchError(null)
      setCustomModel('')
      setMcpStatus(null)
      setMcpDraft(emptyServerDraft())
      setEditingServer(null)
      setMcpError(null)
      setSkills([])
      setSkillError(null)
      setRecording(false)
      setRecText(null)
      setExpandedMCP({})
      setConnState({ text: '— 未测试', ok: null })
      setEmbedState({ text: '— 未测试', ok: null })
      setEmbedShowKey(false)
      setSaveState('● 已保存')
      if (initial.mcpServers.some((s) => s.enabled)) {
        onRefreshMCP().then(setMcpStatus).catch(() => undefined)
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  /* Esc 关闭 */
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onClose])

  /* 卸载时清理保存状态定时器 */
  useEffect(() => {
    return () => {
      if (saveTimer.current !== null) window.clearTimeout(saveTimer.current)
    }
  }, [])

  /* 录制自定义快捷键:在全局 keydown 捕获阶段处理(设置面板打开且录制中才生效)。
   * 注意:此 effect 必须位于上方 `if (!open) return null` 之前,否则 open 切换时
   * hooks 数量变化会让 React 判定顺序违规而卸载整个应用(白屏)。 */
  useEffect(() => {
    if (!open || !recording) return
    const onKey = (e: KeyboardEvent) => {
      e.preventDefault()
      e.stopImmediatePropagation()
      if (e.key === 'Escape') {
        cancelRecord()
        return
      }
      if (!e.code || /^(Control|Alt|Shift|Meta)$/.test(e.key)) return
      const s: ShortcutConfig = { ctrl: e.ctrlKey, alt: e.altKey, shift: e.shiftKey, meta: e.metaKey, code: e.code }
      /* 必须含修饰键:避免纯字母键在任何输入框打字时误触发 */
      if (!s.ctrl && !s.alt && !s.meta) {
        setRecText('需包含 Ctrl / Alt / Cmd 组合键')
        window.setTimeout(() => {
          if (recording) setRecText('按下新快捷键…')
        }, 1200)
        return
      }
      const conflict = shortcutConflict(s)
      if (conflict) {
        setRecText(`与「${conflict}」冲突`)
        window.setTimeout(() => {
          if (recording) setRecText('按下新快捷键…')
        }, 1200)
        return
      }
      /* 基于最新草稿写入,避免覆盖录制期间用户修改的其他设置 */
      const next = { ...draftRef.current, settingsShortcut: s }
      setDraft(next)
      onSave(next)
      markSaving()
      cancelRecord()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, recording])

  if (!open) return null

  /** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
    const next = { ...draft, [k]: v }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  /* 上下文数量控件:auto / 预设值 / 自定义(自定义时显示数字输入框) */
  const ctxMode: string =
    draft.contextLimit === 'auto'
      ? 'auto'
      : CTX_PRESETS.find((p) => p.value === draft.contextLimit)?.key ?? 'custom'
  const setCtxMode = (key: string) => {
    if (key === 'auto') {
      set('contextLimit', 'auto')
    } else {
      const p = CTX_PRESETS.find((x) => x.key === key)
      set('contextLimit', p ? p.value : typeof draft.contextLimit === 'number' ? draft.contextLimit : 131072)
    }
  }

  /** 底部保存状态:保存中… → ● 已保存 */
  const markSaving = () => {
    setSaveState('保存中…')
    if (saveTimer.current !== null) window.clearTimeout(saveTimer.current)
    saveTimer.current = window.setTimeout(() => setSaveState('● 已保存'), 500)
  }

  /* ================= 模型 tab ================= */

  const addModel = (m: string) => {
    const name = m.trim()
    if (!name || draft.models.includes(name)) return
    const models = [...draft.models, name]
    let next: Settings = { ...draft, models }
    if (!draft.defaultModel) next = { ...next, defaultModel: name }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  const removeModel = (m: string) => {
    const models = draft.models.filter((x) => x !== m)
    let next: Settings = { ...draft, models }
    if (draft.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  const setDefault = (m: string) => {
    if (draft.models.includes(m)) set('defaultModel', m)
  }

  const fetchModels = async (asTest = false) => {
    setFetching(true)
    setFetchError(null)
    if (asTest) {
      setTesting(true)
      setConnState({ text: '… 连接中', ok: null })
    }
    try {
      const list = await onFetchModels(draft.apiServer.trim(), draft.apiKey.trim())
      setCandidates(list)
      if (asTest) setConnState({ text: `✓ 连接成功 · ${list.length} 个模型`, ok: true })
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      setFetchError(msg)
      setCandidates(null)
      if (asTest) setConnState({ text: `✕ ${msg}`, ok: false })
    } finally {
      setFetching(false)
      setTesting(false)
      if (asTest) setConnState((s) => (s.ok === null ? { text: '✕ 测试失败', ok: false } : s))
    }
  }

  /* 向量模型(嵌入)连接测试:发一次真实嵌入请求验证 */
  const testEmbedding = async () => {
    setEmbedTesting(true)
    setEmbedState({ text: '… 测试中', ok: null })
    try {
      const res = await onTestEmbedding({
        server: draft.embeddingServer.trim(),
        key: draft.embeddingKey.trim(),
        model: draft.embeddingModel.trim(),
      })
      if (res.ok) setEmbedState({ text: `✓ 连接成功 · 向量维度 ${res.dim}`, ok: true })
      else setEmbedState({ text: `✕ ${res.error}`, ok: false })
    } catch {
      setEmbedState({ text: '✕ 测试失败(请检查配置)', ok: false })
    } finally {
      setEmbedTesting(false)
    }
  }

  /* ================= MCP tab ================= */

  const saveMCPServer = () => {
    const rawName = mcpDraft.name.trim()
    // 名称非必填:留空自动生成(server 名将作为工具名前缀,仅允许字母/数字/下划线/连字符)
    let name = rawName
    if (!name) {
      let n = 1
      while (draft.mcpServers.some((s) => s.name === `mcp-server-${n}`)) n++
      name = `mcp-server-${n}`
    } else if (!/^[a-zA-Z0-9_-]+$/.test(name)) {
      setMcpError('server 名称仅支持字母、数字、下划线、连字符(不能包含中文等字符),或留空自动生成')
      return
    }
    const args = mcpDraft.args.split(',').map((s) => s.trim()).filter(Boolean)
    const server: MCPServer = {
      name,
      type: mcpDraft.type,
      enabled: true,
    }
    if (mcpDraft.type === 'stdio') {
      server.command = mcpDraft.command.trim()
      server.args = args
      const env = parseKV(mcpDraft.env)
      if (Object.keys(env).length) server.env = env
    } else {
      server.url = mcpDraft.url.trim()
      const headers = parseKV(mcpDraft.headers)
      if (Object.keys(headers).length) server.headers = headers
    }
    if (mcpDraft.type === 'stdio' && !server.command) {
      setMcpError('stdio server 需要可执行命令')
      return
    }
    if (mcpDraft.type !== 'stdio' && !server.url) {
      setMcpError('http/sse server 需要 URL')
      return
    }
    const exists = draft.mcpServers.some((s) => s.name === name && name !== editingServer)
    if (exists) {
      setMcpError(`server "${name}" 已存在`)
      return
    }
    let servers: MCPServer[]
    if (editingServer) {
      servers = draft.mcpServers.map((s) => (s.name === editingServer ? server : s))
    } else {
      servers = [...draft.mcpServers, server]
    }
    const next = { ...draft, mcpServers: servers }
    setDraft(next)
    onSave(next)
    markSaving()
    setMcpDraft(emptyServerDraft())
    setEditingServer(null)
    setMcpError(null)
    setMcpModalOpen(false)
  }

  const removeMCPServer = (name: string) => {
    const next = { ...draft, mcpServers: draft.mcpServers.filter((s) => s.name !== name) }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  const toggleMCPServer = (name: string, enabled: boolean) => {
    const next = { ...draft, mcpServers: draft.mcpServers.map((s) => (s.name === name ? { ...s, enabled } : s)) }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  const editMCPServer = (s: MCPServer) => {
    setEditingServer(s.name)
    setMcpError(null)
    setMcpModalOpen(true)
    setMcpDraft({
      name: s.name,
      type: s.type,
      command: s.command || '',
      args: (s.args || []).join(','),
      env: kvToText(s.env),
      url: s.url || '',
      headers: kvToText(s.headers),
    })
    setMcpError(null)
  }

  const refreshMCP = async () => {
    setMcpBusy(true)
    setMcpError(null)
    try {
      const st = await onRefreshMCP()
      setMcpStatus(st)
    } catch (e) {
      setMcpError(e instanceof Error ? e.message : String(e))
    } finally {
      setMcpBusy(false)
    }
  }

  /* ================= 技能 tab ================= */

  const loadSkills = async () => {
    try {
      setSkills(await onListSkills())
      setDefaultSkillDir(await onDefaultSkillDir())
      setSkillError(null)
    } catch (e) {
      setSkillError(e instanceof Error ? e.message : String(e))
    }
  }

  const addSkillDir = async (dir: string) => {
    const d = dir.trim()
    if (!d) return
    if (draft.skillDirs.includes(d)) return
    const next = { ...draft, skillDirs: [...draft.skillDirs, d] }
    setDraft(next)
    onSave(next)
    markSaving()
    setNewSkillDir('')
    await loadSkills()
  }

  const removeSkillDir = async (d: string) => {
    const next = { ...draft, skillDirs: draft.skillDirs.filter((x) => x !== d) }
    setDraft(next)
    onSave(next)
    markSaving()
    await loadSkills()
  }

  const browseSkillDir = async () => {
    const dir = await onBrowseFolder()
    if (dir) await addSkillDir(dir)
  }

  /** 技能启用/停用:写入 disabledSkills 并重扫(Go 端按该列表过滤注入) */
  const toggleSkill = (name: string, on: boolean) => {
    const disabled = on
      ? draft.disabledSkills.filter((x) => x !== name)
      : draft.disabledSkills.includes(name)
        ? draft.disabledSkills
        : [...draft.disabledSkills, name]
    const next = { ...draft, disabledSkills: disabled }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  /* ================= 工具 tab ================= */

  const toggleTool = (name: string, on: boolean) => {
    const disabled = on
      ? draft.disabledTools.filter((x) => x !== name)
      : draft.disabledTools.includes(name)
        ? draft.disabledTools
        : [...draft.disabledTools, name]
    const next = { ...draft, disabledTools: disabled }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  /** 单工具权限覆盖(auto/ask;清除时回退全局) */
  const setToolPerm = (name: string, v: 'auto' | 'ask') => {
    const perms = { ...draft.toolPermissions, [name]: v }
    const next = { ...draft, toolPermissions: perms }
    setDraft(next)
    onSave(next)
    markSaving()
  }

  /* MCP 工具全名列表(已连接 server 的工具) */
  const mcpToolNames: string[] = (mcpStatus || []).flatMap((s) => s.tools.map((t) => t.name))
  const connectedCount = draft.mcpServers.filter((s) => s.enabled && mcpStatus?.some((x) => x.name === s.name && x.status === 'connected')).length

  /* ================= 自定义快捷键 ================= */

  const renderSc = (sc: ShortcutConfig): string => {
    const parts: string[] = []
    if (sc.ctrl) parts.push('Ctrl')
    if (sc.alt) parts.push('Alt')
    if (sc.shift) parts.push('Shift')
    if (sc.meta) parts.push('Cmd')
    parts.push(codeLabel(sc.code))
    return parts.join(' + ')
  }

  const startRecord = () => {
    if (recording) return
    setRecording(true)
    setRecText('按下新快捷键…')
  }

  const cancelRecord = () => {
    setRecording(false)
    setRecText(null)
  }


  /* ================= 渲染 ================= */

  const iconSvg = (paths: React.ReactNode, key: string) => (
    <svg key={key} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
      {paths}
    </svg>
  )

  const sendHint = {
    enter: '回车发送 · Ctrl+回车、Shift+回车 换行',
    ctrl: 'Ctrl+回车 发送 · 回车、Shift+回车 换行',
    shift: 'Shift+回车 发送 · 回车、Ctrl+回车 换行',
  }[draft.sendShortcut]

  return (
    <div className="overlay" onClick={ onClose }>
      <div className="dialog settings-dialog" onClick={ (e) => e.stopPropagation() }>
        <div className="settings-head">
          <span className="settings-title">
            <span className="mono">SETTINGS</span>设置
          </span>
          <button className="icon-btn" aria-label="关闭设置" onClick={ onClose }>
            <CloseIcon />
          </button>
        </div>

        <div className="settings-body">
          <nav className="settings-nav" aria-label="设置页签">
            { SET_TABS.map((t) => (
              <button
                key={ t.key }
                role="tab"
                aria-selected={ tab === t.key }
                className={ `nav-item ${tab === t.key ? 'active' : ''}` }
                onClick={ () => setTab(t.key) }
              >
                { iconSvg(t.icon, t.key) }
                { t.label }
                { t.key === 'mcp' && draft.mcpServers.length > 0 && (
                  <span className="nav-count">{ draft.mcpServers.length }</span>
                ) }
              </button>
            )) }
          </nav>

          <div className="settings-content">
            {/* ===== 基本 ===== */ }
            { tab === 'appearance' && (
              <>
                <div className="section">
                  <div className="section-head">
                    <span className="section-no">01</span>
                    <span className="section-title">外观</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      主题<small>跟随你的使用习惯,即时生效</small>
                    </div>
                    <div className="setting-ctrl">
                      <div className="seg" role="radiogroup" aria-label="主题">
                        <button type="button" className={ draft.theme === 'dark' ? 'on' : '' } onClick={ () => set('theme', 'dark') }>深色</button>
                        <button type="button" className={ draft.theme === 'light' ? 'on' : '' } onClick={ () => set('theme', 'light') }>浅色</button>
                      </div>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      界面字号<small>窗口、侧栏与设置界面</small>
                    </div>
                    <div className="setting-ctrl">
                      <select
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.uiFontSize }
                        onChange={ (e) => set('uiFontSize', Number(e.target.value)) }
                        aria-label="界面字号"
                      >
                        { UI_FONT_OPTIONS.map((n) => (
                          <option key={ n } value={ n }>
                            { n === 13 ? '标准 · 13px' : n === 12 ? '小 · 12px' : n === 14 ? '大 · 14px' : `${n}px` }
                          </option>
                        )) }
                      </select>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      气泡字号<small>仅影响聊天气泡与历史列表</small>
                    </div>
                    <div className="setting-ctrl">
                      <select
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.bubbleFontSize }
                        onChange={ (e) => set('bubbleFontSize', Number(e.target.value)) }
                        aria-label="气泡字号"
                      >
                        { BUBBLE_FONT_OPTIONS.map((n) => (
                          <option key={ n } value={ n }>
                            { n }px
                          </option>
                        )) }
                      </select>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      内容字体<small>气泡正文使用的字体</small>
                    </div>
                    <div className="setting-ctrl">
                      <select
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.fontFamily }
                        onChange={ (e) => set('fontFamily', e.target.value) }
                        aria-label="内容字体"
                      >
                        { FONT_OPTIONS.map((f) => (
                          <option key={ f.key } value={ f.key }>
                            { f.label }
                          </option>
                        )) }
                      </select>
                    </div>
                  </div>
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">02</span>
                    <span className="section-title">对话</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      回复语言<small>注入系统提示词,强制模型使用该语言回复</small>
                    </div>
                    <div className="setting-ctrl">
                      <input
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.language ?? '中文' }
                        onChange={ (e) => set('language', e.target.value.trim() || '中文') }
                        placeholder="中文"
                        aria-label="回复语言"
                      />
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      发送消息快捷键<small className="hint">{ sendHint }</small>
                    </div>
                    <div className="setting-ctrl">
                      <div className="seg" role="radiogroup" aria-label="发送消息快捷键">
                        <button type="button" className={ draft.sendShortcut === 'enter' ? 'on' : '' } onClick={ () => set('sendShortcut', 'enter') }>回车</button>
                        <button type="button" className={ draft.sendShortcut === 'ctrl' ? 'on' : '' } onClick={ () => set('sendShortcut', 'ctrl') }>Ctrl+回车</button>
                        <button type="button" className={ draft.sendShortcut === 'shift' ? 'on' : '' } onClick={ () => set('sendShortcut', 'shift') }>Shift+回车</button>
                      </div>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      历史保留<small>超过上限的会话将自动清理(不可恢复)</small>
                    </div>
                    <div className="setting-ctrl">
                      <select
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.historyLimit }
                        onChange={ (e) => set('historyLimit', Number(e.target.value)) }
                        aria-label="历史保留条数"
                      >
                        { !HISTORY_OPTIONS.some((o) => o.v === draft.historyLimit) && (
                          <option value={ draft.historyLimit }>最近 { draft.historyLimit } 条</option>
                        ) }
                        { HISTORY_OPTIONS.map((o) => (
                          <option key={ o.v } value={ o.v }>
                            { o.label }
                          </option>
                        )) }
                      </select>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      启动时<small>打开新对话或恢复上次的对话</small>
                    </div>
                    <div className="setting-ctrl">
                      <select
                        className="qs-input"
                        style={ { width: 140 } }
                        value={ draft.startMode }
                        onChange={ (e) => set('startMode', e.target.value as 'new' | 'last') }
                        aria-label="启动时打开的对话"
                      >
                        <option value="new">打开新对话</option>
                        <option value="last">恢复上次的对话</option>
                      </select>
                    </div>
                  </div>
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">03</span>
                    <span className="section-title">快捷键</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      自定义快捷键<small>点击右侧按键后按下新组合键 · 触发:打开/关闭设置</small>
                    </div>
                    <div className="setting-ctrl">
                      <button
                        ref={ recBtnRef }
                        type="button"
                        className={ `kbd-rec ${recording ? 'rec' : ''}` }
                        title="点击录制"
                        aria-label="录制自定义快捷键"
                        onClick={ startRecord }
                      >
                        { recording && recText ? (
                          <span className="rec-txt" style={ recText.startsWith('与') ? { color: 'var(--error)' } : undefined }>{ recText }</span>
                        ) : (
                          renderSc(draft.settingsShortcut).split(' + ').map((p, i) =>
                            i ? [<span key={ `h${i}` } className="hint">+</span>, <span key={ p + i } className="kbd">{ p }</span>]
                              : <span key={ p + i } className="kbd">{ p }</span>
                          )
                        ) }
                      </button>
                      <button
                        type="button"
                        className="icon-btn"
                        title="恢复默认(Ctrl+Alt+K)"
                        aria-label="恢复默认快捷键"
                        onClick={ () => { set('settingsShortcut', { ...DEFAULT_SC }); cancelRecord() } }
                      >
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" width="14" height="14">
                          <path d="M3 12a9 9 0 1 0 2.7-6.5M3 4v4h4" />
                        </svg>
                      </button>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">折叠 / 展开侧栏</div>
                    <div className="setting-ctrl">
                      <span className="kbd">Ctrl</span><span className="hint">+</span><span className="kbd">B</span>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">新建会话</div>
                    <div className="setting-ctrl">
                      <span className="kbd">Ctrl</span><span className="hint">+</span><span className="kbd">N</span>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">打开设置</div>
                    <div className="setting-ctrl">
                      <span className="kbd">Ctrl</span><span className="hint">+</span><span className="kbd">,</span>
                    </div>
                  </div>
                </div>
              </>
            ) }

            {/* ===== 模型 ===== */ }
            { tab === 'models' && (
              <>
                <div className="section">
                  <div className="section-head">
                    <span className="section-no">01</span>
                    <span className="section-title">服务配置</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      API 地址<small>兼容 OpenAI 格式的服务端点</small>
                    </div>
                    <div className="setting-ctrl wide">
                      <input
                        className="qs-input"
                        placeholder="https://api.deepseek.com/v1"
                        value={ draft.apiServer }
                        onChange={ (e) => set('apiServer', e.target.value) }
                        spellCheck={ false }
                      />
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      API 密钥<small>仅保存在本机,不随对话上传</small>
                    </div>
                    <div className="setting-ctrl wide">
                      <span className="pass-field" style={ { flex: 1, position: 'relative', display: 'flex', alignItems: 'center', minWidth: 0 } }>
                        <input
                          className="qs-input"
                          style={ { flex: 1, minWidth: 0, paddingRight: 30 } }
                          type={ showKey ? 'text' : 'password' }
                          placeholder="sk-…"
                          value={ draft.apiKey }
                          onChange={ (e) => set('apiKey', e.target.value) }
                          spellCheck={ false }
                        />
                        <button
                          className="icon-btn"
                          style={ { position: 'absolute', right: 2, width: 26, height: 26 } }
                          title={ showKey ? '隐藏密钥' : '显示密钥' }
                          aria-label={ showKey ? '隐藏密钥' : '显示密钥' }
                          onClick={ () => setShowKey((s) => !s) }
                        >
                          { showKey ? <EyeOffIcon /> : <EyeIcon /> }
                        </button>
                      </span>
                      <button
                        className="btn-outline"
                        disabled={ testing || !draft.apiServer.trim() || !draft.apiKey.trim() }
                        onClick={ () => void fetchModels(true) }
                      >
                        { testing ? '测试中…' : '测试连接' }
                      </button>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">连接状态</div>
                    <div className="setting-ctrl">
                      <span
                        className="conn-state"
                        style={ connState.ok === true ? { color: 'var(--success)' } : connState.ok === false ? { color: 'var(--error)' } : undefined }
                      >
                        { connState.text }
                      </span>
                    </div>
                  </div>
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">02</span>
                    <span className="section-title">模型列表</span>
                  </div>
                  <div className="section-desc">新会话默认使用下方「默认对话模型」,可在输入区随时切换。</div>
                  { draft.models.length === 0 ? (
                    <div className="mcp-empty">暂无模型,可添加或从 URL 获取</div>
                  ) : (
                    <div className="model-chips">
                      { draft.models.map((m) => (
                        <span
                          key={ m }
                          className={ `chip ${m === draft.defaultModel ? 'on' : ''}` }
                          title={ m === draft.defaultModel ? '默认对话模型' : '点击设为默认对话模型' }
                          onClick={ () => setDefault(m) }
                          role="button"
                          tabIndex={ 0 }
                          onKeyDown={ (e) => {
                            if (e.target !== e.currentTarget) return
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault()
                              setDefault(m)
                            }
                          } }
                        >
                          { m }
                          <button
                            className="rm-chip"
                            aria-label={ `删除模型 ${m}` }
                            onClick={ (e) => {
                              e.stopPropagation()
                              removeModel(m)
                            } }
                          >
                            <XSmallIcon />
                          </button>
                        </span>
                      )) }
                    </div>
                  ) }
                  <div className="model-add-row" style={ { marginTop: 10, gap: 8 } }>
                    <input
                      className="qs-input grow"
                      placeholder="自定义模型 ID"
                      value={ customModel }
                      onChange={ (e) => setCustomModel(e.target.value) }
                      onKeyDown={ (e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault()
                          addModel(customModel)
                          setCustomModel('')
                        }
                      } }
                      spellCheck={ false }
                    />
                    <button className="btn-outline" disabled={ !customModel.trim() } onClick={ () => { addModel(customModel); setCustomModel('') } }>
                      添加
                    </button>
                    <button className="btn-outline" disabled={ fetching || !draft.apiServer.trim() || !draft.apiKey.trim() } onClick={ () => void fetchModels(false) }>
                      { fetching ? '获取中…' : '从 URL 获取' }
                    </button>
                  </div>
                  <div className="hint" style={ { marginTop: 6 } }>从 { draft.apiServer.trim() || 'API 地址' }/models 拉取可用模型</div>
                  { fetchError && <div className="hint" style={ { color: 'var(--error)', marginTop: 4 } }>{ fetchError }</div> }
                  { candidates && (
                    <div className="candidate-box scroll" style={ { marginTop: 8 } }>
                      { candidates.length === 0 ? (
                        <div className="candidate-empty">未获取到模型</div>
                      ) : (
                        candidates.map((m) => {
                          const added = draft.models.includes(m)
                          return (
                            <button key={ m } className={ `candidate-item ${added ? 'added' : ''}` } onClick={ () => !added && addModel(m) }>
                              <span style={ { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' } }>{ m }</span>
                              <span className="add">{ added ? '✓' : '+' }</span>
                            </button>
                          )
                        })
                      ) }
                    </div>
                  ) }
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">03</span>
                    <span className="section-title">默认模型</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      默认对话模型<small>新会话使用的模型</small>
                    </div>
                    <div className="setting-ctrl">
                      <select className="qs-input" style={ { width: 220 } } value={ draft.defaultModel } onChange={ (e) => setDefault(e.target.value) } aria-label="默认对话模型">
                        { draft.models.length === 0 && <option value="">(暂无模型,请先添加)</option> }
                        { draft.models.map((m) => (
                          <option key={ m } value={ m }>{ m }</option>
                        )) }
                      </select>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      标题生成模型<small>生成对话标题与摘要,建议低成本</small>
                    </div>
                    <div className="setting-ctrl">
                      <select className="qs-input" style={ { width: 220 } } value={ draft.titleModel } onChange={ (e) => set('titleModel', e.target.value) } aria-label="标题生成模型">
                        <option value="">(不生成,用文本截断)</option>
                        { draft.models.map((m) => (
                          <option key={ m } value={ m }>{ m }</option>
                        )) }
                      </select>
                    </div>
                  </div>
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">04</span>
                    <span className="section-title">向量模型(嵌入)</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      接口地址<small>提供 /embeddings 的服务端点;留空继承上方服务配置</small>
                    </div>
                    <div className="setting-ctrl wide">
                      <input
                        className="qs-input"
                        placeholder="https://api.siliconflow.cn/v1"
                        value={ draft.embeddingServer }
                        onChange={ (e) => set('embeddingServer', e.target.value) }
                        spellCheck={ false }
                      />
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      密钥<small>留空继承上方 API 密钥</small>
                    </div>
                    <div className="setting-ctrl wide">
                      <span className="pass-field" style={ { flex: 1, position: 'relative', display: 'flex', alignItems: 'center', minWidth: 0 } }>
                        <input
                          className="qs-input"
                          style={ { flex: 1, minWidth: 0, paddingRight: 30 } }
                          type={ embedShowKey ? 'text' : 'password' }
                          placeholder="sk-…"
                          value={ draft.embeddingKey }
                          onChange={ (e) => set('embeddingKey', e.target.value) }
                          spellCheck={ false }
                        />
                        <button
                          className="icon-btn"
                          style={ { position: 'absolute', right: 2, width: 26, height: 26 } }
                          title={ embedShowKey ? '隐藏密钥' : '显示密钥' }
                          aria-label={ embedShowKey ? '隐藏密钥' : '显示密钥' }
                          onClick={ () => setEmbedShowKey((s) => !s) }
                        >
                          { embedShowKey ? <EyeOffIcon /> : <EyeIcon /> }
                        </button>
                      </span>
                      <button
                        className="btn-outline"
                        disabled={ embedTesting || (!draft.embeddingServer.trim() && !draft.embeddingModel.trim()) }
                        onClick={ () => void testEmbedding() }
                      >
                        { embedTesting ? '测试中…' : '测试连接' }
                      </button>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      模型名<small>如 BAAI/bge-m3、text-embedding-3-small</small>
                    </div>
                    <div className="setting-ctrl wide">
                      <input
                        className="qs-input"
                        placeholder="BAAI/bge-m3"
                        value={ draft.embeddingModel }
                        onChange={ (e) => set('embeddingModel', e.target.value) }
                        spellCheck={ false }
                      />
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">连接状态</div>
                    <div className="setting-ctrl">
                      <span
                        className="conn-state"
                        style={ embedState.ok === true ? { color: 'var(--success)' } : embedState.ok === false ? { color: 'var(--error)' } : undefined }
                      >
                        { embedState.text }
                      </span>
                    </div>
                  </div>
                  <p className="hint" style={ { marginTop: 8 } }>用于应用级记忆的语义检索。注意:DeepSeek 官方接口不提供 /embeddings,请填写支持嵌入的服务(留空的字段自动继承上方服务配置)。</p>
                </div>

                <div className="section">
                  <div className="section-head">
                    <span className="section-no">05</span>
                    <span className="section-title">生成参数</span>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      深度思考<small>新建对话默认的思考模式;对话界面的思考开关只对当前对话生效</small>
                    </div>
                    <label className="switch" title="新对话默认是否开启深度思考">
                      <input type="checkbox" checked={ draft.defaultThinking } onChange={ (e) => set('defaultThinking', e.target.checked) } aria-label="深度思考" />
                      <span></span>
                    </label>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      温度<small>越低越稳定,越高越有创造力</small>
                    </div>
                    <div className="setting-ctrl">
                      <input
                        type="range" min="0" max="200" value={ Math.round(draft.temperature * 100) }
                        onChange={ (e) => set('temperature', Number(e.target.value) / 100) }
                        aria-label="温度"
                      />
                      <span className="slider-val">{ draft.temperature.toFixed(1) }</span>
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      上下文数量<small>auto 按内置模型上下文表自动匹配;也可手动设定 token 上限(如 DeepSeek V4 支持 1M)</small>
                    </div>
                    <div className="setting-ctrl">
                      <select className="qs-input" style={ { width: 150 } } value={ ctxMode } onChange={ (e) => setCtxMode(e.target.value) } aria-label="上下文数量">
                        <option value="auto">自动(按模型)</option>
                        { CTX_PRESETS.map((p) => (
                          <option key={ p.key } value={ p.key }>{ p.label }</option>
                        )) }
                        <option value="custom">自定义…</option>
                      </select>
                      { ctxMode === 'custom' && (
                        <input
                          type="number" min={ 1024 } step={ 1024 }
                          style={ { width: 110 } }
                          value={ typeof draft.contextLimit === 'number' ? draft.contextLimit : 131072 }
                          onChange={ (e) => set('contextLimit', Math.max(1024, Math.round(Number(e.target.value) || 1024))) }
                          aria-label="自定义上下文 token 数"
                        />
                      ) }
                    </div>
                  </div>
                  <div className="setting-row">
                    <div className="setting-label">
                      压缩阈值<small>上下文占比达到该值后触发压缩(功能尚未实现,状态栏占比会警示提示)</small>
                    </div>
                    <div className="setting-ctrl">
                      <input
                        type="range" min="0" max="100" value={ Math.round(draft.compressThreshold) }
                        onChange={ (e) => set('compressThreshold', Number(e.target.value)) }
                        aria-label="压缩阈值"
                      />
                      <span className="slider-val">{ Math.round(draft.compressThreshold) }%</span>
                    </div>
                  </div>
                </div>
              </>
            ) }

            {/* ===== MCP ===== */ }
            { tab === 'mcp' && (
              <div className="set-group">
                <div className="mcp-toolbar">
                  <span className="hint">
                    已连接 <b style={ { color: 'var(--success)' } }>{ connectedCount }</b> / { draft.mcpServers.length } 台服务器 · 配置存于 <span className="mono">settings.json</span>
                  </span>
                  <button className="btn-solid" onClick={ () => { setEditingServer(null); setMcpDraft(emptyServerDraft()); setMcpError(null); setMcpModalOpen(true) } }>
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" width="13" height="13"><path d="M12 5v14M5 12h14" /></svg>
                    创建 MCP 服务器
                  </button>
                  <button className="btn-outline" disabled={ mcpBusy } onClick={ () => void refreshMCP() }>
                    { mcpBusy ? '连接中…' : '刷新连接' }
                  </button>
                </div>

                { mcpError && <div className="hint" style={ { color: 'var(--error)', margin: '0 0 8px' } }>{ mcpError }</div> }

                <div className="mcp-list">
                  { draft.mcpServers.length === 0 && (
                    <div className="mcp-empty">
                      尚未配置 MCP server
                      <br />
                      <button className="btn-outline" onClick={ () => { setEditingServer(null); setMcpDraft(emptyServerDraft()); setMcpError(null); setMcpModalOpen(true) } }>创建第一个</button>
                    </div>
                  ) }
                  { draft.mcpServers.map((s) => {
                    const st = mcpStatus?.find((x) => x.name === s.name)
                    const statusCls = !s.enabled ? 'idle' : st?.status === 'connected' ? 'ok' : st?.status === 'error' ? 'err' : 'idle'
                    const statusTitle = !s.enabled ? '已停用' : st?.status === 'connected' ? `已连接 · ${st.toolCount} 工具` : st?.status === 'error' ? '连接失败' : '未连接'
                    return (
                      <div key={ s.name } className="mcp-row">
                        <span className={ `mcp-status ${statusCls}` } title={ statusTitle }></span>
                        <div className="mcp-main">
                          <span className="mcp-name">
                            { s.name }
                            <span className="mcp-tag">{ s.type }</span>
                          </span>
                          <span className="mcp-sub">{ s.type === 'stdio' ? s.command : s.url }</span>
                        </div>
                        <div className="mcp-ops">
                          <label className="switch" title={ s.enabled ? '点击停用' : '点击启用' }>
                            <input type="checkbox" checked={ s.enabled } onChange={ (e) => toggleMCPServer(s.name, e.target.checked) } aria-label={ `启用 ${s.name}` } />
                            <span></span>
                          </label>
                          <button className="icon-btn" title="编辑" aria-label={ `编辑 ${s.name}` } onClick={ () => editMCPServer(s) }>
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" width="14" height="14"><path d="M17 3.5a2.1 2.1 0 0 1 3 3L8 18.5 3 20l1.5-5L17 3.5Z" /></svg>
                          </button>
                          <button className="icon-btn" style={ { color: 'var(--text-secondary)' } } title="删除" aria-label={ `删除 ${s.name}` } onClick={ () => removeMCPServer(s.name) }>
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" width="14" height="14"><path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2M6.5 7l1 13a1 1 0 0 0 1 .9h7a1 1 0 0 0 1-.9l1-13" /></svg>
                          </button>
                        </div>
                      </div>
                    )
                  }) }
                </div>
                <p className="hint" style={ { marginTop: 10 } }>MCP(Model Context Protocol)让喵喵可以调用外部工具与数据源。新增服务器后,即可在「工具」页签中启用其工具。</p>
              </div>
            ) }

            {/* ===== 技能 ===== */ }
            { tab === 'skills' && (
              <div className="set-group">
                <div className="mcp-toolbar">
                  <span className="hint">技能为可复用的对话能力,按来源分组管理。目录下每个子目录的 <code>SKILL.md</code> 会被扫描。</span>
                  <button className="btn-outline" onClick={ () => defaultSkillDir && onOpenDir(defaultSkillDir) }>
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" width="13" height="13"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" /></svg>
                    打开技能目录
                  </button>
                </div>

                {/* 目录管理 */}
                <div className="skill-dir-row">
                  <input
                    className="qs-input grow"
                    placeholder="技能目录路径"
                    value={ newSkillDir }
                    onChange={ (e) => setNewSkillDir(e.target.value) }
                    onKeyDown={ (e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault()
                        void addSkillDir(newSkillDir)
                      }
                    } }
                    spellCheck={ false }
                  />
                  <button className="btn-outline" onClick={ browseSkillDir }>浏览</button>
                  <button className="btn-outline" disabled={ !newSkillDir.trim() } onClick={ () => void addSkillDir(newSkillDir) }>添加</button>
                  <button className="btn-outline" onClick={ () => void loadSkills() }>扫描</button>
                </div>
                <div className="skill-dirs" style={ { marginTop: 8 } }>
                  { defaultSkillDir && (
                    <div className="agent-item">
                      <span
                        className="agent-desc grow skill-path open"
                        title={ `打开文件夹:${defaultSkillDir}` }
                        role="button"
                        tabIndex={ 0 }
                        onClick={ () => onOpenDir(defaultSkillDir) }
                        onKeyDown={ (e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            onOpenDir(defaultSkillDir)
                          }
                        } }
                      >{ defaultSkillDir }</span>
                      <span className="skill-source-badge default">默认</span>
                    </div>
                  ) }
                  { draft.skillDirs.length === 0 && (
                    <div className="hint" style={ { marginTop: 6 } }>未添加用户技能目录(可选)</div>
                  ) }
                  { draft.skillDirs.map((d) => (
                    <div key={ d } className="agent-item">
                      <span
                        className="agent-desc grow skill-path open"
                        title={ `打开文件夹:${d}` }
                        role="button"
                        tabIndex={ 0 }
                        onClick={ () => onOpenDir(d) }
                        onKeyDown={ (e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            onOpenDir(d)
                          }
                        } }
                      >{ d }</span>
                      <span className="skill-source-badge user">用户</span>
                      <button className="icon-btn" title="移除目录" aria-label={ `移除 ${d}` } onClick={ () => void removeSkillDir(d) }>
                        <XSmallIcon />
                      </button>
                    </div>
                  )) }
                </div>
                { skillError && <div className="hint" style={ { color: 'var(--error)', marginTop: 6 } }>{ skillError }</div> }

                {/* 技能列表(行卡片 + 开关) */}
                { (skills || []).length === 0 ? (
                  <div className="mcp-empty" style={ { marginTop: 12 } }>未扫描到技能</div>
                ) : (
                  <div style={ { marginTop: 14 } }>
                    { skills.map((s) => {
                      const enabled = !draft.disabledSkills.includes(s.name)
                      const sourceLabel = s.source === 'workspace' ? '工作区' : s.source === 'default' ? '内置' : '用户'
                      const icon = s.source === 'workspace'
                        ? <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
                        : <path d="M14 3 5 14h5l-1 7 9-11h-5l1-7Z" />
                      return (
                        <div key={ s.name } className="skill-row">
                          <span className="skill-icon">
                            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">{ icon }</svg>
                          </span>
                          <div className="skill-main">
                            <span className="skill-name">{ s.name }</span>
                            <span className="skill-desc">{ s.description || '(无描述)' }</span>
                          </div>
                          <span className={ `group-tag ${s.source === 'default' ? 'builtin' : ''}` }>{ sourceLabel }</span>
                          <label className="switch" title={ enabled ? '点击停用' : '点击启用' }>
                            <input type="checkbox" checked={ enabled } onChange={ (e) => toggleSkill(s.name, e.target.checked) } aria-label={ `启用技能 ${s.name}` } />
                            <span></span>
                          </label>
                        </div>
                      )
                    }) }
                  </div>
                ) }
              </div>
            ) }

            {/* ===== 工具 ===== */ }
            { tab === 'tools' && (
              <>
                <div className="section-desc" style={ { marginBottom: 8 } }>控制喵喵可以调用的工具,以及每次调用时的授权方式。</div>

                {/* 01 统一审批 */}
                <div className="approval-row">
                  <div className="approval-main">
                    <span className="approval-name">统一审批 <span className="group-tag builtin">全局默认</span></span>
                    <span className="approval-desc">决定工具调用的默认授权方式;下方单个工具可单独覆盖。</span>
                  </div>
                  <div className="seg" role="radiogroup" aria-label="统一审批模式">
                    <button type="button" className={ draft.permissionMode === 'ask' ? 'on' : '' } onClick={ () => set('permissionMode', 'ask') }>询问</button>
                    <button type="button" className={ draft.permissionMode === 'auto' ? 'on' : '' } onClick={ () => set('permissionMode', 'auto') }>自动</button>
                    <button type="button" className={ draft.permissionMode === 'yolo' ? 'on' : '' } onClick={ () => set('permissionMode', 'yolo') }>YOLO</button>
                  </div>
                </div>

                {/* 02 内置工具 */}
                <div className="group-head">
                  <span className="section-no">02</span>
                  <span className="group-title">内置工具</span>
                  <span className="group-note">每个工具可设「自动允许 / 询问」</span>
                </div>
                { BUILTIN_TOOLS.map((t) => {
                  const enabled = !draft.disabledTools.includes(t.name)
                  const perm = draft.toolPermissions[t.name] || 'auto'
                  return (
                    <div key={ t.name } className="tool-row">
                      <span className="tool-icon">
                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
                          <path d="M14.5 6.5a4.2 4.2 0 1 1 3 7.2l-9.5 9.5a2.1 2.1 0 0 1-3-3l9.5-9.5a4.2 4.2 0 0 1 0-4.2Z" />
                        </svg>
                      </span>
                      <div className="tool-main">
                        <span className="tool-name">{ t.name }</span>
                        <span className="tool-desc">{ t.desc }</span>
                      </div>
                      <select
                        className="qs-input perm"
                        value={ t.alwaysAsk ? 'ask' : perm }
                        disabled={ !!t.readOnly || !!t.alwaysAsk }
                        title={ t.readOnly ? '只读工具默认放行' : t.alwaysAsk ? 'yolo 下低危命令放行,高危命令仍需确认;其余模式一律确认' : '自动允许 / 询问' }
                        aria-label={ `${t.name} 权限` }
                        onChange={ (e) => setToolPerm(t.name, e.target.value as 'auto' | 'ask') }
                      >
                        <option value="auto">自动允许</option>
                        <option value="ask">询问</option>
                      </select>
                      <label className="switch" title={ enabled ? '点击停用' : '点击启用' }>
                        <input type="checkbox" checked={ enabled } onChange={ (e) => toggleTool(t.name, e.target.checked) } aria-label={ `启用 ${t.name}` } />
                        <span></span>
                      </label>
                    </div>
                  )
                }) }

                {/* 03 MCP 工具 */}
                <div className="group-head">
                  <span className="section-no">03</span>
                  <span className="group-title">MCP 工具</span>
                  <span className="group-note">仅开关;展开可单独管理其中工具</span>
                </div>
                { !mcpStatus || mcpStatus.length === 0 ? (
                  <div className="hint" style={ { marginTop: 6 } }>暂无已连接的 MCP 服务器(在「MCP」页签配置并连接后出现)</div>
                ) : (
                  mcpStatus.map((server) => {
                    const serverOn = draft.mcpServers.find((s) => s.name === server.name)?.enabled ?? false
                    return (
                      <div key={ server.name } className="mcp-tool-server">
                        <div
                          className={ `mcp-server-head ${expandedMCP[server.name] ? 'open' : ''}` }
                          role="button"
                          tabIndex={ 0 }
                          aria-expanded={ !!expandedMCP[server.name] }
                          onClick={ (e) => {
                            if ((e.target as HTMLElement).closest('label.switch')) return
                            setExpandedMCP((m) => ({ ...m, [server.name]: !m[server.name] }))
                          } }
                          onKeyDown={ (e) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault()
                              setExpandedMCP((m) => ({ ...m, [server.name]: !m[server.name] }))
                            }
                          } }
                        >
                          <svg className="chev" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round"><path d="m9 6 6 6-6 6" /></svg>
                          <span className={ `mcp-status ${server.status === 'connected' ? 'ok' : server.status === 'error' ? 'err' : 'idle'}` }></span>
                          <div className="mcp-main">
                            <span className="mcp-name">
                              { server.name }
                              <span className="mcp-tag">{ server.type }</span>
                            </span>
                            <span className="mcp-sub">{ server.toolCount } 个工具</span>
                          </div>
                          <label className="switch" title={ serverOn ? '点击停用' : '点击启用' }>
                            <input type="checkbox" checked={ serverOn } onChange={ (e) => toggleMCPServer(server.name, e.target.checked) } aria-label={ `启用 ${server.name}` } />
                            <span></span>
                          </label>
                        </div>
                        <div className="mcp-tools">
                          { server.tools.map((tool) => {
                            const enabled = !draft.disabledTools.includes(tool.name)
                            return (
                              <div key={ tool.name } className={ `mcp-tool-item ${enabled ? 'on' : ''}` }>
                                <div className="tool-row-top">
                                  <span className="mcp-tool-dot"></span>
                                  <span className="mcp-tool-name" title={ tool.name }>{ tool.rawName }</span>
                                  <label className="switch" title={ enabled ? '点击停用' : '点击启用' }>
                                    <input type="checkbox" checked={ enabled } onChange={ (e) => toggleTool(tool.name, e.target.checked) } aria-label={ `启用 ${tool.name}` } />
                                    <span></span>
                                  </label>
                                </div>
                                { tool.description && <div className="mcp-tool-desc">{ tool.description }</div> }
                              </div>
                            )
                          }) }
                        </div>
                      </div>
                    )
                  })
                ) }
                { mcpToolNames.length > 0 && (
                  <div className="hint" style={ { marginTop: 8 } }>共 { mcpToolNames.length } 个 MCP 工具(名称与「工具」页签一致,禁用后模型不可见)</div>
                ) }
              </>
            ) }
          </div>
        </div>

        <div className="settings-foot">
          <span className="hint" id="settings-save-state">{ saveState }</span>
        </div>
      </div>

      {/* 创建 / 编辑 MCP 服务器弹窗 */}
      { mcpModalOpen && (
        <div className="overlay" style={ { zIndex: 95 } } onClick={ () => setMcpModalOpen(false) }>
          <div className="dialog mcp-dialog" onClick={ (e) => e.stopPropagation() }>
            <div className="dlg-head">
              <span className="dlg-title">
                <span className="mono">{ editingServer ? 'EDIT MCP' : 'NEW MCP' }</span>
                { editingServer ? '编辑 MCP server' : '创建 MCP server' }
              </span>
              <button className="icon-btn" aria-label="关闭" onClick={ () => setMcpModalOpen(false) }>
                <XSmallIcon />
              </button>
            </div>
            <div className="dlg-body">
              <div className="dlg-section">
                <div className="dlg-label"><span className="section-no">01</span>基础信息</div>
                <label className="dlg-label sub">服务器名称(留空自动生成;仅限字母数字 _ -)</label>
                <input
                  className="qs-input w100"
                  type="text"
                  placeholder="例如:searxng"
                  value={ mcpDraft.name }
                  onChange={ (e) => setMcpDraft({ ...mcpDraft, name: e.target.value }) }
                  spellCheck={ false }
                />
              </div>
              <div className="dlg-section">
                <div className="dlg-label"><span className="section-no">02</span>传输类型</div>
                <div className="transport-group">
                  { (['stdio', 'http', 'sse'] as const).map((t) => (
                    <button key={ t } className={ `chip ${mcpDraft.type === t ? 'on' : ''}` } onClick={ () => setMcpDraft({ ...mcpDraft, type: t }) }>
                      { t }
                    </button>
                  )) }
                </div>
                <div style={ { marginTop: 8 } }>
                  { mcpDraft.type === 'stdio' ? (
                    <>
                      <label className="dlg-label sub">启动命令</label>
                      <input
                        className="qs-input w100 mono"
                        type="text"
                        placeholder="node C:\searxng-mcp\server.js"
                        value={ mcpDraft.command }
                        onChange={ (e) => setMcpDraft({ ...mcpDraft, command: e.target.value }) }
                        spellCheck={ false }
                      />
                      <div style={ { marginTop: 8 } }>
                        <label className="dlg-label sub">启动参数<span className="hint">逗号分隔,可留空</span></label>
                        <input
                          className="qs-input w100 mono"
                          type="text"
                          placeholder="-y,@modelcontextprotocol/server-filesystem"
                          value={ mcpDraft.args }
                          onChange={ (e) => setMcpDraft({ ...mcpDraft, args: e.target.value }) }
                          spellCheck={ false }
                        />
                      </div>
                    </>
                  ) : (
                    <>
                      <label className="dlg-label sub">{ mcpDraft.type === 'http' ? '端点 URL' : 'SSE 端点 URL' }</label>
                      <input
                        className="qs-input w100 mono"
                        type="text"
                        placeholder="https://example.com/mcp"
                        value={ mcpDraft.url }
                        onChange={ (e) => setMcpDraft({ ...mcpDraft, url: e.target.value }) }
                        spellCheck={ false }
                      />
                    </>
                  ) }
                </div>
              </div>
              <div className="dlg-section">
                <details className="adv">
                  <summary>高级选项</summary>
                  <div className="adv-body">
                    { mcpDraft.type === 'stdio' ? (
                      <div>
                        <div className="dlg-label sub">环境变量</div>
                        <textarea
                          className="qs-input w100 mono"
                          rows={ 3 }
                          placeholder="每行 KEY=VALUE"
                          value={ mcpDraft.env }
                          onChange={ (e) => setMcpDraft({ ...mcpDraft, env: e.target.value }) }
                          spellCheck={ false }
                        />
                      </div>
                    ) : (
                      <div>
                        <div className="dlg-label sub">请求头</div>
                        <textarea
                          className="qs-input w100 mono"
                          rows={ 3 }
                          placeholder="每行 KEY=VALUE,如 Authorization=Bearer xxx"
                          value={ mcpDraft.headers }
                          onChange={ (e) => setMcpDraft({ ...mcpDraft, headers: e.target.value }) }
                          spellCheck={ false }
                        />
                      </div>
                    ) }
                  </div>
                </details>
              </div>
              { mcpError && <div className="hint" style={ { color: 'var(--error)', marginBottom: 8 } }>{ mcpError }</div> }
            </div>
            <div className="dlg-foot">
              <button className="btn-ghost" onClick={ () => setMcpModalOpen(false) }>取消</button>
              <button className="btn-solid" onClick={ saveMCPServer }>
                { editingServer ? '保存修改' : '创建并连接' }
              </button>
            </div>
          </div>
        </div>
      ) }
    </div>
  )
}
