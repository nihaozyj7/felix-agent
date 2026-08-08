import { useEffect } from 'react';
import { CloseIcon } from './icons';

interface TextPreviewModalProps {
  open: boolean;
  title: string;
  content: string;
  truncated: boolean;
  onClose: () => void;
}

/** 文本文件预览弹出层(气泡内路径点击时展示文本内容) */
export function TextPreviewModal({ open, title, content, truncated, onClose }: TextPreviewModalProps) {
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

  return (
    <div className="overlay" onClick={onClose}>
      <div className="dialog text-preview-dialog" onClick={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <span className="text-preview-title" title={title}>
            {title}
          </span>
          <button className="icon-btn" aria-label="关闭" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <div className="dialog-body">
          {truncated && <div className="set-hint">内容过长,仅展示部分(完整内容可用默认程序打开)</div>}
          <pre className="text-preview-content">{content}</pre>
        </div>
      </div>
    </div>
  );
}
