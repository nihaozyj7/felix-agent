import { useEffect } from 'react';
import type { ChatMessage } from '../types';
import { segmentsToText } from '../streamModel';
import { CloseIcon } from './icons';

interface ContextManagerModalProps {
  open: boolean;
  messages: ChatMessage[];
  onClose: () => void;
  onToggleMsg: (msgId: string, inContext: boolean) => void;
  onSetAll: (inContext: boolean) => void;
}

function preview(m: ChatMessage): string {
  const raw = m.role === 'user' ? m.text || '' : segmentsToText(m.segments) || m.text || '';
  const oneLine = raw.replace(/\s+/g, ' ');
  return oneLine.length > 60 ? oneLine.slice(0, 60) + '…' : oneLine;
}

export function ContextManagerModal({ open, messages, onClose, onToggleMsg, onSetAll }: ContextManagerModalProps) {
  /* Esc 关闭 */
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const carried = messages.filter((m) => m.inContext !== false).length;

  return (
    <div className="overlay" onClick={onClose}>
      <div className="dialog ctx-dialog" onClick={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <span>上下文管理</span>
          <button className="icon-btn" aria-label="关闭" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body">
          <div className="set-hint">
            勾选的消息将随下一次发送携带给模型;未勾选的不参与上下文。当前携带 {carried}/{messages.length} 条。
          </div>
          <div className="ctx-list scroll">
            {messages.length === 0 ? (
              <div className="candidate-empty">暂无消息</div>
            ) : (
              messages.map((m) => {
                const checked = m.inContext !== false;
                return (
                  <label key={m.id} className="ctx-item">
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={(e) => onToggleMsg(m.id, e.target.checked)}
                    />
                    <span className={`ctx-role ${m.role === 'user' ? 'me' : 'ai'}`}>{m.role === 'user' ? '你' : 'AI'}</span>
                    <span className="ctx-text">{preview(m) || '(空)'}</span>
                  </label>
                );
              })
            )}
          </div>
        </div>
        <div className="dialog-foot">
          <button className="btn-outline" onClick={() => onSetAll(true)}>
            全部携带
          </button>
          <button className="btn-outline" onClick={() => onSetAll(false)}>
            清空上下文
          </button>
          <button className="btn-solid" onClick={onClose}>
            完成
          </button>
        </div>
      </div>
    </div>
  );
}
