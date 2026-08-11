import { useEffect, useState } from 'react';
import type { ChatMessage } from '../types';
import { CloseIcon, HistoryIcon, RefreshIcon } from './icons';

interface WorkspaceCommit {
  hash: string;
  short: string;
  message: string;
  when: string;
  files: number;
}

interface RevertSnapshot {
  convId: string;
  title: string;
  summary: string;
  time: string;
  messages: unknown;
}

interface WorkspaceHistoryModalProps {
  open: boolean;
  convId: string;
  onClose: () => void;
  /** 回退成功并携带对话快照时回调(前端据此恢复对话消息) */
  onReverted: (snapshot: RevertSnapshot) => void;
}

/** 工作区版本历史:对话完成自动提交,可回退到任一版本(代码 + 对话) */
export function WorkspaceHistoryModal({ open, convId, onClose, onReverted }: WorkspaceHistoryModalProps) {
  const [commits, setCommits] = useState<WorkspaceCommit[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirmHash, setConfirmHash] = useState<string | null>(null);

  const load = async () => {
    if (!window.go?.main?.App?.ListWorkspaceCommits) {
      setError('浏览器预览模式不支持版本历史');
      return;
    }
    setError(null);
    setBusy(true);
    try {
      const list = await window.go.main.App.ListWorkspaceCommits(convId);
      setCommits(list);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setCommits([]);
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    if (open) {
      setCommits(null);
      setConfirmHash(null);
      void load();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, convId]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const doRevert = async (hash: string) => {
    if (!window.go?.main?.App?.RevertWorkspace) return;
    setBusy(true);
    try {
      const res = await window.go.main.App.RevertWorkspace(convId, hash);
      if (!res.ok) {
        setError(res.error || '回退失败');
        setConfirmHash(null);
        return;
      }
      setConfirmHash(null);
      onClose();
      if (res.snapshot) onReverted(res.snapshot);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setConfirmHash(null);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="overlay" onClick={ onClose }>
      <div className="dialog history-dialog" onClick={ (e) => e.stopPropagation() }>
        <div className="dialog-head">
          <span className="toolask-title">
            <HistoryIcon /> 工作区版本历史
          </span>
          <button className="icon-btn" aria-label="关闭" onClick={ onClose }>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body">
          <div className="model-add-row" style={ { marginBottom: 8 } }>
            <button className="btn-outline" disabled={ busy } onClick={ () => void load() }>
              <RefreshIcon /> 刷新
            </button>
            <span className="set-hint">每次对话完成会自动提交一次(代码 + 对话快照)</span>
          </div>
          { error && <div className="set-hint" style={ { color: 'var(--error)', marginBottom: 8 } }>{ error }</div> }
          { commits === null ? (
            <div className="candidate-empty">{ busy ? '加载中…' : '' }</div>
          ) : commits.length === 0 ? (
            <div className="candidate-empty">暂无提交记录(对话完成后会自动创建)</div>
          ) : (
            <div className="history-list scroll">
              { commits.map((c) => (
                <div key={ c.hash } className="history-item">
                  <div className="history-main">
                    <span className="history-hash">{ c.short }</span>
                    <span className="history-msg">{ c.message }</span>
                    <span className="history-meta">
                      { c.when } · { c.files } 个文件
                    </span>
                  </div>
                  { confirmHash === c.hash ? (
                    <div className="history-confirm">
                      <span className="set-hint">回退将丢失此版本之后的文件改动与对话,确认?</span>
                      <button className="btn-outline small" onClick={ () => setConfirmHash(null) }>取消</button>
                      <button className="btn-danger small" disabled={ busy } onClick={ () => void doRevert(c.hash) }>
                        确认回退
                      </button>
                    </div>
                  ) : (
                    <button className="btn-outline small" onClick={ () => setConfirmHash(c.hash) }>
                      回退到此
                    </button>
                  ) }
                </div>
              )) }
            </div>
          ) }
        </div>
      </div>
    </div>
  );
}

export type { RevertSnapshot };
