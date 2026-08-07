import { CloseIcon } from './icons';

interface HtmlPreviewProps {
  title: string;
  html: string;
  onClose: () => void;
}

/** HTML 预览弹窗(iframe + sandbox):HTML 代码块运行、HTML 附件预览共用 */
export function HtmlPreview({ title, html, onClose }: HtmlPreviewProps) {
  return (
    <div className="overlay html-preview-overlay" onClick={onClose}>
      <div className="html-preview" onClick={(e) => e.stopPropagation()}>
        <div className="html-preview-head">
          <span>{title}</span>
          <div className="spacer"></div>
          <button className="icon-btn" aria-label="关闭预览" onClick={onClose}>
            <CloseIcon />
          </button>
        </div>
        <iframe
          className="html-preview-frame"
          sandbox="allow-scripts allow-modals"
          srcDoc={html}
          title="HTML 预览"
        />
      </div>
    </div>
  );
}
