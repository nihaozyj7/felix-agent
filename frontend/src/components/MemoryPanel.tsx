import { useEffect, useState } from 'react';
import { CloseIcon, MemoryIcon, RefreshIcon, TrashIcon } from './icons';

/** 记忆条目(与 Go ListMemories 返回一致) */
interface MemoryItem {
  id: string;
  content: string;
  ts: string;
}

/** 询问结果(与 Go QueryMemory 返回一致) */
interface QueryResult {
  answer: string;
  hits: { content: string; similarity: number }[];
  source: string; // "llm" | "empty"
  error: string;
}

interface MemoryPanelProps {
  open: boolean;
  onClose: () => void;
}

/**
 * 应用级记忆面板:储存 / 询问 / 管理。
 * 记忆库位于 %AppData%\nyaachat\memory\memories.jsonl,所有对话共享,
 * 通过向量嵌入做语义检索(设置→模型 中配置向量模型)。
 */
export function MemoryPanel({ open, onClose }: MemoryPanelProps) {
  /* 储存区 */
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [saveMsg, setSaveMsg] = useState<string | null>(null);
  /* 询问区 */
  const [question, setQuestion] = useState('');
  const [querying, setQuerying] = useState(false);
  const [result, setResult] = useState<QueryResult | null>(null);
  /* 列表 */
  const [items, setItems] = useState<MemoryItem[] | null>(null);
  const [listErr, setListErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = async () => {
    if (!window.go?.main?.App?.ListMemories) {
      setListErr('浏览器预览模式不支持记忆库');
      setItems([]);
      return;
    }
    setListErr(null);
    setBusy(true);
    try {
      setItems(await window.go.main.App.ListMemories());
    } catch (e) {
      setListErr(e instanceof Error ? e.message : String(e));
      setItems([]);
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (open) {
      setNote('');
      setQuestion('');
      setResult(null);
      setSaveMsg(null);
      void load();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const save = async () => {
    const text = note.trim();
    if (!text) return;
    if (!window.go?.main?.App?.SaveMemory) {
      setSaveMsg('浏览器预览模式不支持保存记忆');
      return;
    }
    setSaving(true);
    setSaveMsg(null);
    try {
      await window.go.main.App.SaveMemory(text);
      setNote('');
      setSaveMsg('✓ 已存入记忆库');
      void load();
    } catch (e) {
      setSaveMsg(`✕ ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setSaving(false);
    }
  };

  const ask = async () => {
    const q = question.trim();
    if (!q) return;
    if (!window.go?.main?.App?.QueryMemory) {
      setResult({ answer: '', hits: [], source: '', error: '浏览器预览模式不支持询问记忆' });
      return;
    }
    setQuerying(true);
    setResult(null);
    try {
      setResult(await window.go.main.App.QueryMemory(q));
    } catch (e) {
      setResult({ answer: '', hits: [], source: '', error: e instanceof Error ? e.message : String(e) });
    } finally {
      setQuerying(false);
    }
  };

  const del = async (id: string) => {
    if (!window.go?.main?.App?.DeleteMemory) return;
    try {
      await window.go.main.App.DeleteMemory(id);
      void load();
    } catch {
      /* 忽略删除失败,列表保持原样 */
    }
  };

  return (
    <div className="overlay" onClick={ onClose }>
      <div className="dialog memory-dialog" onClick={ (e) => e.stopPropagation() }>
        <div className="dialog-head">
          <span className="toolask-title">
            <MemoryIcon /> 记忆库(应用级)
          </span>
          <button className="icon-btn" aria-label="关闭" onClick={ onClose }>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body">
          {/* ===== 询问 ===== */}
          <div className="section">
            <div className="section-head">
              <span className="section-no">01</span>
              <span className="section-title">询问记忆</span>
            </div>
            <textarea
              className="qs-input w100"
              rows={ 2 }
              placeholder="向记忆库提问,如:用户平时喜欢用什么语言回复?"
              value={ question }
              onChange={ (e) => setQuestion(e.target.value) }
              onKeyDown={ (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); void ask(); } } }
            />
            <div className="model-add-row" style={ { marginTop: 8 } }>
              <button className="btn-primary" disabled={ querying || !question.trim() } onClick={ () => void ask() }>
                { querying ? '检索中…' : '询问' }
              </button>
              <span className="set-hint">语义检索,无需关键词精确匹配;Enter 发送,Shift+Enter 换行</span>
            </div>
            { result && (
              <div className="memory-result" style={ { marginTop: 10 } }>
                { result.error ? (
                  <div className="set-hint" style={ { color: 'var(--error)' } }>{ result.error }</div>
                ) : (
                  <>
                    <div className="memory-answer">{ result.answer }</div>
                    { result.source === 'empty' && (
                      <div className="set-hint">没有检索到相关记忆(可先在下方向记忆库存入内容)</div>
                    ) }
                    { result.hits.length > 0 && (
                      <details className="adv" style={ { marginTop: 6 } }>
                        <summary>命中来源({ result.hits.length })</summary>
                        <div className="adv-body">
                          { result.hits.map((h, i) => (
                            <div key={ i } className="memory-hit">
                              <span className="set-hint">相似度 { h.similarity.toFixed(3) }</span>
                              <div>{ h.content }</div>
                            </div>
                          )) }
                        </div>
                      </details>
                    ) }
                  </>
                ) }
              </div>
            ) }
          </div>

          {/* ===== 储存 ===== */}
          <div className="section">
            <div className="section-head">
              <span className="section-no">02</span>
              <span className="section-title">储存记忆</span>
            </div>
            <textarea
              className="qs-input w100"
              rows={ 2 }
              placeholder="要记住的事实,如:用户偏好简体中文回复"
              value={ note }
              onChange={ (e) => setNote(e.target.value) }
            />
            <div className="model-add-row" style={ { marginTop: 8 } }>
              <button className="btn-outline" disabled={ saving || !note.trim() } onClick={ () => void save() }>
                { saving ? '保存中…' : '储存记忆' }
              </button>
              { saveMsg && <span className="set-hint">{ saveMsg }</span> }
            </div>
          </div>

          {/* ===== 列表 ===== */}
          <div className="section">
            <div className="section-head">
              <span className="section-no">03</span>
              <span className="section-title">全部记忆({ items ? items.length : '' })</span>
            </div>
            <div className="model-add-row" style={ { marginBottom: 8 } }>
              <button className="btn-outline" disabled={ busy } onClick={ () => void load() }>
                <RefreshIcon /> 刷新
              </button>
              <span className="set-hint">存储在 %AppData%\nyaachat\memory\memories.jsonl,所有对话共享</span>
            </div>
            { listErr && <div className="set-hint" style={ { color: 'var(--error)', marginBottom: 8 } }>{ listErr }</div> }
            { items === null ? (
              <div className="candidate-empty">{ busy ? '加载中…' : '' }</div>
            ) : items.length === 0 ? (
              <div className="candidate-empty">记忆库为空</div>
            ) : (
              <div className="history-list scroll">
                { items.map((it) => (
                  <div key={ it.id } className="history-item">
                    <div className="history-main">
                      <span className="history-msg">{ it.content }</span>
                      <span className="history-meta">{ it.ts.replace('T', ' ').replace(/\+.*$/, '') }</span>
                    </div>
                    <button className="icon-btn" title="删除此记忆" aria-label="删除此记忆" onClick={ () => void del(it.id) }>
                      <TrashIcon />
                    </button>
                  </div>
                )) }
              </div>
            ) }
          </div>
        </div>
      </div>
    </div>
  );
}
