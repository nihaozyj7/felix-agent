import { CloseIcon } from './icons';

interface HtmlPreviewProps {
  title: string;
  /** 内容模式:直接渲染 HTML 字符串(srcDoc) */
  html?: string;
  /** 地址模式:通过本地 HTTP 服务加载文件地址(相对 css/js 资源可生效) */
  src?: string;
  onClose: () => void;
}

/** HTML 预览弹窗(iframe):HTML 代码块运行、HTML 附件预览共用。
 *  支持两种方式:html(内容)或 src(本地文件地址,相对资源可加载)。
 *  sandbox 带 allow-same-origin:预览的是用户自己工作区的文件,
 *  让依赖脚本渲染的页面(如扫雷)能正常加载相对 css/js 并执行。 */
export function HtmlPreview({ title, html, src, onClose }: HtmlPreviewProps) {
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
          sandbox="allow-scripts allow-modals allow-same-origin"
          {...(src ? { src } : { srcDoc: html || '' })}
          title="HTML 预览"
        />
      </div>
    </div>
  );
}
