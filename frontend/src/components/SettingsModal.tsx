import { useEffect, useState } from 'react'
import type { Settings } from '../types'
import { FONT_OPTIONS, FONT_SIZE_DEFAULT, FONT_SIZE_MAX, FONT_SIZE_MIN, FONT_SIZE_OPTIONS } from '../utils/fonts'
import { CloseIcon, EyeIcon, EyeOffIcon, XSmallIcon } from './icons'

interface SettingsModalProps {
  open: boolean
  initial: Settings
  onClose: () => void
  onSave: (data: Settings) => void
  /** 拉取模型列表(包装 Go FetchModels;浏览器模式返回 Promise.reject) */
  onFetchModels: (baseURL: string, apiKey: string) => Promise<string[]>
}

/** 设置页签(后续新增设置分组时在此追加) */
const SET_TABS = [
  { key: 'appearance', label: '基本' },
  { key: 'models', label: '模型' },
] as const
type SetTabKey = (typeof SET_TABS)[number]['key']

export function SettingsModal({ open, initial, onClose, onSave, onFetchModels }: SettingsModalProps) {
  const [draft, setDraft] = useState<Settings>(initial)
  const [tab, setTab] = useState<SetTabKey>('appearance')
  const [showKey, setShowKey] = useState(false)
  const [fetching, setFetching] = useState(false)
  const [candidates, setCandidates] = useState<string[] | null>(null)
  const [fetchError, setFetchError] = useState<string | null>(null)
  const [customModel, setCustomModel] = useState('')

  /* 打开时同步草稿(仅打开瞬间,不跟随外部 initial 变化,避免保存循环重置输入) */
  useEffect(() => {
    if (open) {
      setDraft(initial)
      setTab('appearance')
      setShowKey(false)
      setCandidates(null)
      setFetchError(null)
      setCustomModel('')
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
                    {/* 模型列表区域 */ }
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
                              if (e.target !== e.currentTarget) return // 嵌套删除按钮的按键不冒泡处理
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
                    {/* 下方操作行:自定义输入 + 添加 + 从 URL 获取 */ }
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
          </div>
        </div>
      </div>
    </div>
  )
}
