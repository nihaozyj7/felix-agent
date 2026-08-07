import { useEffect, useState } from 'react'
import type { MCPServer, MCPStatus, Settings, Skill } from '../types'
import { FONT_OPTIONS, FONT_SIZE_DEFAULT, FONT_SIZE_MAX, FONT_SIZE_MIN, FONT_SIZE_OPTIONS } from '../utils/fonts'
import { CloseIcon, EyeIcon, EyeOffIcon, XSmallIcon } from './icons'

interface SettingsModalProps {
  open: boolean
  initial: Settings
  onClose: () => void
  onSave: (data: Settings) => void
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>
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

/** 设置页签 */
const SET_TABS = [
  { key: 'appearance', label: '基本' },
  { key: 'models', label: '模型' },
  { key: 'mcp', label: 'MCP' },
  { key: 'skills', label: '技能' },
  { key: 'tools', label: '工具' },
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

/* ---- 内置工具清单(设置界面开关用) ---- */
const BUILTIN_TOOLS: { name: string; desc: string }[] = [
  { name: 'list_dir', desc: '列出目录内容' },
  { name: 'read_file', desc: '读取文件内容' },
  { name: 'write_file', desc: '写入文件(整文件覆盖,限工作区内)' },
  { name: 'replace_in_file', desc: '文件中精确替换文本片段' },
  { name: 'grep', desc: '递归搜索文本' },
  { name: 'remember', desc: '记入工作区记忆(MEMORY.md)' },
  { name: 'forget', desc: '删除工作区记忆条目' },
  { name: 'use_skill', desc: '加载技能(Skill)正文' },
  { name: 'show_files', desc: '展示文件为附件(可另存)' },
  { name: 'run_command', desc: '执行命令行命令(需确认)' },
];

export function SettingsModal({ open, initial, onClose, onSave, onFetchModels, onRefreshMCP, onListSkills, onDefaultSkillDir, onBrowseFolder, onOpenDir }: SettingsModalProps) {
  const [draft, setDraft] = useState<Settings>(initial)
  const [tab, setTab] = useState<SetTabKey>('appearance')
  const [showKey, setShowKey] = useState(false)
  const [fetching, setFetching] = useState(false)
  const [candidates, setCandidates] = useState<string[] | null>(null)
  const [fetchError, setFetchError] = useState<string | null>(null)
  const [customModel, setCustomModel] = useState('')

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

  if (!open) return null

  /** 更新草稿并立即持久化(设置项变更即生效,无需保存按钮) */
  const set = <K extends keyof Settings>(k: K, v: Settings[K]) => {
    const next = { ...draft, [k]: v }
    setDraft(next)
    onSave(next)
  }

  const addModel = (m: string) => {
    const name = m.trim()
    if (!name || draft.models.includes(name)) return
    const models = [...draft.models, name]
    let next: Settings = { ...draft, models }
    if (!draft.defaultModel) next = { ...next, defaultModel: name }
    setDraft(next)
    onSave(next)
  }

  const removeModel = (m: string) => {
    const models = draft.models.filter((x) => x !== m)
    let next: Settings = { ...draft, models }
    if (draft.defaultModel === m) next = { ...next, defaultModel: models.length ? models[0] : '' }
    setDraft(next)
    onSave(next)
  }

  const setDefault = (m: string) => {
    if (draft.models.includes(m)) set('defaultModel', m)
  }

  const fetchModels = async () => {
    setFetching(true)
    setFetchError(null)
    try {
      const list = await onFetchModels(draft.apiServer.trim(), draft.apiKey.trim())
      setCandidates(list)
    } catch (e) {
      setFetchError(e instanceof Error ? e.message : String(e))
      setCandidates(null)
    } finally {
      setFetching(false)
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
    setMcpDraft(emptyServerDraft())
    setEditingServer(null)
    setMcpError(null)
    setMcpModalOpen(false)
  }

  const removeMCPServer = (name: string) => {
    const next = { ...draft, mcpServers: draft.mcpServers.filter((s) => s.name !== name) }
    setDraft(next)
    onSave(next)
  }

  const toggleMCPServer = (name: string, enabled: boolean) => {
    const next = { ...draft, mcpServers: draft.mcpServers.map((s) => (s.name === name ? { ...s, enabled } : s)) }
    setDraft(next)
    onSave(next)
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
    setNewSkillDir('')
    await loadSkills()
  }

  const removeSkillDir = async (d: string) => {
    const next = { ...draft, skillDirs: draft.skillDirs.filter((x) => x !== d) }
    setDraft(next)
    onSave(next)
    await loadSkills()
  }

  const browseSkillDir = async () => {
    const dir = await onBrowseFolder()
    if (dir) await addSkillDir(dir)
  }

  /* ================= 工具开关 tab ================= */

  const toggleTool = (name: string, on: boolean) => {
    const disabled = on
      ? draft.disabledTools.filter((x) => x !== name)
      : draft.disabledTools.includes(name)
        ? draft.disabledTools
        : [...draft.disabledTools, name]
    const next = { ...draft, disabledTools: disabled }
    setDraft(next)
    onSave(next)
  }

  /* MCP 工具全名列表(已连接 server 的工具) */
  const mcpToolNames: string[] = (mcpStatus || []).flatMap((s) => s.tools.map((t) => t.name))

  return (
    <div className="overlay" onClick={ onClose }>
      <div className="dialog settings-dialog" onClick={ (e) => e.stopPropagation() }>
        <div className="dialog-head">
          <span>设置</span>
          <button className="icon-btn" aria-label="关闭设置" onClick={ onClose }>
            <CloseIcon />
          </button>
        </div>

        <div className="dialog-body">
          <div className="set-tabs" role="tablist" aria-label="设置分类">
            { SET_TABS.map((t) => (
              <button
                key={ t.key }
                role="tab"
                aria-selected={ tab === t.key }
                className={ `set-tab ${tab === t.key ? 'active' : ''}` }
                onClick={ () => setTab(t.key) }
              >
                { t.label }
              </button>
            )) }
          </div>
          <div className="set-tab-content">
            {/* ===== 基本 ===== */ }
            { tab === 'appearance' && (
              <div className="set-group">
                <div className="set-group-title">基本</div>
                <div className="set-row">
                  <label>主题</label>
                  <select
                    className="qs-input grow"
                    value={ draft.theme }
                    onChange={ (e) => set('theme', e.target.value as 'dark' | 'light') }
                    aria-label="主题"
                  >
                    <option value="dark">深色</option>
                    <option value="light">浅色</option>
                  </select>
                </div>
                <div className="set-row">
                  <label>字号</label>
                  <select
                    className="qs-input grow"
                    value={ draft.fontSize }
                    onChange={ (e) => set('fontSize', Number(e.target.value)) }
                    aria-label="字体大小"
                  >
                    { FONT_SIZE_OPTIONS.map((n) => (
                      <option key={ n } value={ n }>
                        { n }px
                      </option>
                    )) }
                  </select>
                  <span className="set-hint" style={ { marginTop: 0 } }>
                    { FONT_SIZE_MIN }–{ FONT_SIZE_MAX }px(默认 { FONT_SIZE_DEFAULT }px)
                  </span>
                </div>
                <div className="set-row">
                  <label>字体</label>
                  <select
                    className="qs-input grow"
                    value={ draft.fontFamily }
                    onChange={ (e) => set('fontFamily', e.target.value) }
                    aria-label="字体"
                  >
                    { FONT_OPTIONS.map((f) => (
                      <option key={ f.key } value={ f.key }>
                        { f.label }
                      </option>
                    )) }
                  </select>
                </div>
                <div className="set-row">
                  <label>启动时</label>
                  <select
                    className="qs-input grow"
                    value={ draft.startMode }
                    onChange={ (e) => set('startMode', e.target.value as 'new' | 'last') }
                    aria-label="启动时打开的对话"
                  >
                    <option value="new">打开新对话</option>
                    <option value="last">恢复上次的对话</option>
                  </select>
                </div>
              </div>
            ) }

            {/* ===== 模型服务 ===== */ }
            { tab === 'models' && (
              <div className="set-group">
                <div className="set-group-title">模型服务(OpenAI 兼容)</div>
                <div className="set-row">
                  <label>API 地址</label>
                  <input
                    className="qs-input grow"
                    placeholder="https://api.deepseek.com/v1"
                    value={ draft.apiServer }
                    onChange={ (e) => set('apiServer', e.target.value) }
                    spellCheck={ false }
                  />
                </div>
                <div className="set-row">
                  <label>API 密钥</label>
                  <div className="field-wrap grow">
                    <input
                      className="qs-input"
                      type={ showKey ? 'text' : 'password' }
                      placeholder="sk-…"
                      value={ draft.apiKey }
                      onChange={ (e) => set('apiKey', e.target.value) }
                      spellCheck={ false }
                    />
                    <button
                      className="field-eye"
                      title={ showKey ? '隐藏密钥' : '显示密钥' }
                      aria-label={ showKey ? '隐藏密钥' : '显示密钥' }
                      onClick={ () => setShowKey((s) => !s) }
                    >
                      { showKey ? <EyeOffIcon /> : <EyeIcon /> }
                    </button>
                  </div>
                </div>
                <div className="set-row" style={ { alignItems: 'flex-start' } }>
                  <label>模型列表</label>
                  <div className="grow">
                    <div className="model-list-box scroll">
                      { draft.models.length === 0 ? (
                        <div className="candidate-empty">暂无模型,可添加或从 URL 获取</div>
                      ) : (
                        draft.models.map((m) => (
                          <span
                            key={ m }
                            className={ `model-tag ${m === draft.defaultModel ? 'is-default' : ''}` }
                            title={ m === draft.defaultModel ? '默认模型' : '点击设为默认' }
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
                              className="rm"
                              aria-label={ `删除模型 ${m}` }
                              onClick={ (e) => {
                                e.stopPropagation()
                                removeModel(m)
                              } }
                            >
                              <XSmallIcon />
                            </button>
                          </span>
                        ))
                      ) }
                    </div>
                    <div className="model-add-row">
                      <input
                        className="qs-input"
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
                      <button
                        className="btn-outline"
                        disabled={ !customModel.trim() }
                        onClick={ () => {
                          addModel(customModel)
                          setCustomModel('')
                        } }
                      >
                        添加
                      </button>
                      <button
                        className="btn-outline"
                        disabled={ fetching || !draft.apiServer.trim() || !draft.apiKey.trim() }
                        onClick={ fetchModels }
                      >
                        { fetching ? '获取中…' : '从 URL 获取' }
                      </button>
                    </div>
                    <div className="set-hint">从 { draft.apiServer.trim() || 'API 地址' }/models 拉取可用模型</div>
                    { fetchError && <div className="set-hint" style={ { color: 'var(--error)' } }>{ fetchError }</div> }
                    { candidates && (
                      <div className="candidate-box scroll">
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
                </div>
                <div className="set-row">
                  <label>默认模型</label>
                  <select
                    className="qs-input grow"
                    value={ draft.defaultModel }
                    onChange={ (e) => setDefault(e.target.value) }
                    aria-label="默认模型"
                  >
                    { draft.models.length === 0 && <option value="">(暂无模型,请先添加)</option> }
                    { draft.models.map((m) => (
                      <option key={ m } value={ m }>
                        { m }
                      </option>
                    )) }
                  </select>
                </div>
                <div className="set-row">
                  <label>标题模型</label>
                  <select
                    className="qs-input grow"
                    value={ draft.titleModel }
                    onChange={ (e) => set('titleModel', e.target.value) }
                    aria-label="标题生成模型"
                  >
                    <option value="">(不生成,用文本截断)</option>
                    { draft.models.map((m) => (
                      <option key={ m } value={ m }>
                        { m }
                      </option>
                    )) }
                  </select>
                </div>
                <div className="set-hint">用于生成对话标题与摘要,建议选择低成本模型(如 deepseek-chat)</div>
              </div>
            ) }

            {/* ===== MCP ===== */ }
            { tab === 'mcp' && (
              <div className="set-group">
                <div className="set-group-title">MCP 服务器</div>
                <div className="set-hint">
                  接入外部能力(工具):stdio 启动本地子进程,http/sse 连接远程地址。已连接的 server
                  工具会以 <code>mcp__&lt;server&gt;__&lt;tool&gt;</code> 暴露给模型。启用即授权其全部工具。
                </div>

                {/* 操作栏:创建 / 刷新连接 */}
                <div className="skill-dir-row" style={ { justifyContent: 'flex-end' } }>
                  <button className="btn-outline" onClick={ () => {
                    setEditingServer(null)
                    setMcpDraft(emptyServerDraft())
                    setMcpError(null)
                    setMcpModalOpen(true)
                  } }>
                    创建
                  </button>
                  <button className="btn-outline" disabled={ mcpBusy } onClick={ refreshMCP }>
                    { mcpBusy ? '连接中…' : '刷新连接' }
                  </button>
                </div>

                {/* server 列表 */}
                <div className="agent-list scroll">
                  { draft.mcpServers.length === 0 && (
                    <div className="candidate-empty">尚未配置 MCP server,点击右上「创建」添加</div>
                  ) }
                  { draft.mcpServers.map((s) => {
                    const st = mcpStatus?.find((x) => x.name === s.name)
                    return (
                      <div key={ s.name } className="agent-item">
                        <div className="agent-item-main">
                          <span className="agent-name">
                            { s.name }
                            <span className="mcp-badge">{ s.type }</span>
                            { s.enabled && st && (
                              <span className={ `mcp-state ${st.status}` }>
                                { st.status === 'connected' ? `已连接 · ${st.toolCount} 工具` : st.status === 'error' ? '连接失败' : '连接中' }
                              </span>
                            ) }
                          </span>
                          <span className="agent-desc">
                            { s.type === 'stdio' ? s.command : s.url }
                          </span>
                        </div>
                        <div className="agent-item-ops">
                          <label className="switch" title="启用/停用">
                            <input type="checkbox" checked={ s.enabled } onChange={ (e) => toggleMCPServer(s.name, e.target.checked) } />
                            <span></span>
                          </label>
                          <button className="icon-btn" title="编辑" aria-label={ `编辑 ${s.name}` } onClick={ () => editMCPServer(s) }>
                            <span className="btn-text">编辑</span>
                          </button>
                          <button className="icon-btn" title="删除" aria-label={ `删除 ${s.name}` } onClick={ () => removeMCPServer(s.name) }>
                            <XSmallIcon />
                          </button>
                        </div>
                        { st?.status === 'error' && st.error && (
                          <div className="agent-item-err">{ st.error }</div>
                        ) }
                      </div>
                    )
                  }) }
                </div>

                {/* 添加/编辑 server 弹窗 */}
                { mcpModalOpen && (
                  <div className="overlay" onClick={ () => setMcpModalOpen(false) }>
                    <div className="dialog" onClick={ (e) => e.stopPropagation() }>
                      <div className="dialog-head">
                        <span>{ editingServer ? '编辑 MCP server' : '创建 MCP server' }</span>
                        <button className="icon-btn" aria-label="关闭" onClick={ () => setMcpModalOpen(false) }>
                          <XSmallIcon />
                        </button>
                      </div>
                      <div className="dialog-body">
                        <div className="mcp-form">
                          <div className="set-row">
                            <label>名称</label>
                            <input
                              className="qs-input grow"
                              placeholder="留空自动生成;仅限字母数字_-"
                              value={ mcpDraft.name }
                              onChange={ (e) => setMcpDraft({ ...mcpDraft, name: e.target.value }) }
                              spellCheck={ false }
                            />
                            <label className="mcp-type-label">类型</label>
                            <select
                              className="qs-input mcp-type"
                              value={ mcpDraft.type }
                              onChange={ (e) => setMcpDraft({ ...mcpDraft, type: e.target.value as 'stdio' | 'http' | 'sse' }) }
                              aria-label="传输类型"
                            >
                              <option value="stdio">stdio</option>
                              <option value="http">http</option>
                              <option value="sse">sse</option>
                            </select>
                          </div>
                          { mcpDraft.type === 'stdio' ? (
                            <>
                              <div className="set-row">
                                <label>命令</label>
                                <input
                                  className="qs-input grow"
                                  placeholder="如 npx"
                                  value={ mcpDraft.command }
                                  onChange={ (e) => setMcpDraft({ ...mcpDraft, command: e.target.value }) }
                                  spellCheck={ false }
                                />
                              </div>
                              <div className="set-row">
                                <label>参数</label>
                                <input
                                  className="qs-input grow"
                                  placeholder="逗号分隔,如 -y,@modelcontextprotocol/server-filesystem"
                                  value={ mcpDraft.args }
                                  onChange={ (e) => setMcpDraft({ ...mcpDraft, args: e.target.value }) }
                                  spellCheck={ false }
                                />
                              </div>
                              <div className="set-row">
                                <label>环境变量</label>
                                <textarea
                                  className="qs-input grow"
                                  rows={ 2 }
                                  placeholder="每行 KEY=VALUE"
                                  value={ mcpDraft.env }
                                  onChange={ (e) => setMcpDraft({ ...mcpDraft, env: e.target.value }) }
                                  spellCheck={ false }
                                />
                              </div>
                            </>
                          ) : (
                            <>
                              <div className="set-row">
                                <label>URL</label>
                                <input
                                  className="qs-input grow"
                                  placeholder="https://…"
                                  value={ mcpDraft.url }
                                  onChange={ (e) => setMcpDraft({ ...mcpDraft, url: e.target.value }) }
                                  spellCheck={ false }
                                />
                              </div>
                              <div className="set-row">
                                <label>请求头</label>
                                <textarea
                                  className="qs-input grow"
                                  rows={ 2 }
                                  placeholder="每行 KEY=VALUE,如 Authorization=Bearer xxx"
                                  value={ mcpDraft.headers }
                                  onChange={ (e) => setMcpDraft({ ...mcpDraft, headers: e.target.value }) }
                                  spellCheck={ false }
                                />
                              </div>
                            </>
                          ) }
                          { mcpError && <div className="set-hint" style={ { color: 'var(--error)' } }>{ mcpError }</div> }
                          <div className="model-add-row">
                            <button className="btn-solid" onClick={ saveMCPServer }>
                              { editingServer ? '保存修改' : '创建' }
                            </button>
                            <button className="btn-outline" onClick={ () => setMcpModalOpen(false) }>取消</button>
                          </div>
                        </div>
                      </div>
                    </div>
                  </div>
                ) }
              </div>
            ) }

            {/* ===== 技能 ===== */ }
            { tab === 'skills' && (
              <div className="set-group">
                <div className="set-group-title">技能(Skill)</div>
                <div className="set-hint">
                  技能目录下每个子目录内的 <code>SKILL.md</code> 会被扫描(需 frontmatter:
                  name / description)。应用只提供加载机制,技能由你自行提供。
                  <br />
                  同名技能按优先级加载:<b>工作区 skills</b> &gt; <b>用户目录</b> &gt; <b>默认目录</b>(优先级高的覆盖低的)。
                </div>
                {/* 目录管理:输入 + 浏览/添加/扫描 右对齐 */}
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
                  <button className="btn-outline" disabled={ !newSkillDir.trim() } onClick={ () => void addSkillDir(newSkillDir) }>
                    添加
                  </button>
                  <button className="btn-outline" onClick={ () => void loadSkills() }>扫描</button>
                </div>
                {/* 目录列表:默认目录固定显示 + 用户目录;点击路径可在资源管理器中打开 */}
                <div className="skill-dirs">
                  <div className="agent-item">
                    <span
                      className="agent-desc grow skill-path open"
                      title={ `打开文件夹:${defaultSkillDir}` }
                      role="button"
                      tabIndex={ 0 }
                      onClick={ () => defaultSkillDir && onOpenDir(defaultSkillDir) }
                      onKeyDown={ (e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          defaultSkillDir && onOpenDir(defaultSkillDir)
                        }
                      } }
                    >{ defaultSkillDir }</span>
                    <span className="skill-source-badge default">默认</span>
                  </div>
                  { draft.skillDirs.length === 0 && (
                    <div className="candidate-empty">未添加用户技能目录(可选)</div>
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
                { skillError && <div className="set-hint" style={ { color: 'var(--error)' } }>{ skillError }</div> }
                {/* 扫描结果 */}
                <div className="agent-list scroll">
                  { (skills || []).length === 0 ? (
                    <div className="candidate-empty">未扫描到技能</div>
                  ) : (
                    skills.map((s) => (
                      <div key={ s.name } className="agent-item">
                        <div className="agent-item-main">
                          <span className="agent-name">{ s.name }</span>
                          <span className="agent-desc">{ s.description || '(无描述)' }</span>
                        </div>
                        <span className={ `skill-source-badge ${s.source || 'user'}` }>
                          { s.source === 'workspace' ? '工作区' : s.source === 'default' ? '默认' : '用户' }
                        </span>
                        <span className="agent-item-ops skill-path" title={ s.path }>{ s.path }</span>
                      </div>
                    ))
                  ) }
                </div>
              </div>
            ) }

            {/* ===== 工具 ===== */ }
            { tab === 'tools' && (
              <div className="set-group">
                <div className="set-group-title">工具</div>
                <div className="set-hint">
                  对话自身即 agent,可调用工具完成任务。在这里配置工具权限与启用的工具;
                  禁用后模型不会看到该工具。
                </div>
                <div className="set-row">
                  <label>工具权限</label>
                  <select
                    className="qs-input grow"
                    value={ draft.permissionMode }
                    onChange={ (e) => set('permissionMode', e.target.value as 'auto' | 'ask' | 'yolo') }
                    aria-label="工具权限模式"
                  >
                    <option value="auto">auto · 自动执行(写操作限工作区内)</option>
                    <option value="ask">ask · 每次写操作前询问</option>
                    <option value="yolo">yolo · 全部直接执行</option>
                  </select>
                </div>

                {/* 工具开关:内置 + MCP 共用同一个滚动容器(避免嵌套滚动不流畅) */}
                <div className="tool-list">
                  { BUILTIN_TOOLS.map((t) => {
                    const enabled = !draft.disabledTools.includes(t.name)
                    return (
                      <div key={ t.name } className="agent-item">
                        <div className="agent-item-main">
                          <span className="agent-name">{ t.name }</span>
                          <span className="agent-desc">{ t.desc }</span>
                        </div>
                        <label className="switch" title={ enabled ? '点击禁用' : '点击启用' }>
                          <input type="checkbox" checked={ enabled } onChange={ (e) => toggleTool(t.name, e.target.checked) } />
                          <span></span>
                        </label>
                      </div>
                    )
                  }) }
                  { mcpToolNames.length > 0 && (
                    <>
                      <div className="tool-list-sep">MCP 工具({ mcpToolNames.length })</div>
                      { mcpToolNames.map((name) => {
                        const enabled = !draft.disabledTools.includes(name)
                        return (
                          <div key={ name } className="agent-item">
                            <div className="agent-item-main">
                              <span className="agent-name mcp-tool-name">{ name }</span>
                            </div>
                            <label className="switch" title={ enabled ? '点击禁用' : '点击启用' }>
                              <input type="checkbox" checked={ enabled } onChange={ (e) => toggleTool(name, e.target.checked) } />
                              <span></span>
                            </label>
                          </div>
                        )
                      }) }
                    </>
                  ) }
                </div>
                { mcpToolNames.length === 0 && (
                  <div className="set-hint" style={ { marginTop: 6 } }>暂无已连接的 MCP 工具(在 MCP 页签配置并连接后出现)</div>
                ) }
              </div>
            ) }
          </div>
        </div>
      </div>
    </div>
  )
}
