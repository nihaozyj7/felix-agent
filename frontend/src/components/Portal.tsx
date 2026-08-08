import { createPortal } from 'react-dom';
import type { ReactNode } from 'react';

/**
 * 渲染到 document.body 的 portal。
 *
 * 消息列表的 .msg 启用了 content-visibility(auto)做虚拟滚动,它会隐式施加
 * contain 约束,使内部 position: fixed 弹层的参照系从视口变成消息容器——
 * 表现为弹层跟着页面滚动。弹窗/预览层统一经此组件挂到 body 下,固定定位
 * 恢复正常,同时保留虚拟滚动收益。
 */
export function Portal({ children }: { children: ReactNode }) {
  return createPortal(children, document.body);
}
