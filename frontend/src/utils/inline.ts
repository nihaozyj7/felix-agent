import { defineComponent, h, Fragment, type PropType, type VNode } from 'vue';

/**
 * 行内 Markdown 渲染:解析 **加粗**、*斜体*、`行内代码`、[链接](url)。
 * 解析顺序:加粗 → 行内代码 → 链接 → 斜体(正则按优先级排列)。
 *
 * 除 markdown 链接外,还识别普通文本中的裸 URL(http/https):
 * 点击用系统浏览器打开。
 *
 * 注:曾经尝试过自动识别文本中的路径(盘符/UNC/unix/相对/文件名)并渲染为
 * 可点击链接,但误判率高(中文文本中的 "/xxx"、版本号、列表符号等),已整体
 * 移除——现在普通文本一律按纯文本渲染,不再识别路径。
 *
 * Vue 版:返回 VNode 数组(原 React 版返回 ReactNode[]),组件中通过
 * `<InlineText>` 包装组件渲染,不要在模板插值中直接使用。
 */
const TOKEN_RE = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\n]+\]\([^)\n]+\)|\*[^*\n]+\*)/g;
const LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)$/;

// 普通文本中的裸 URL
const PLAIN_RE = /(https?:\/\/[^\s<>"')\]},;!?。，；、]*)/g;

/** 单个链接节点:http(s) 用系统浏览器打开,其余路径交给 onOpenPath */
function linkNode(k: string, href: string, label: string, onOpenPath?: (path: string) => void, cls?: string): VNode {
  return h(
    'a',
    {
      key: k,
      href,
      class: cls,
      onClick: (e: MouseEvent) => {
        e.preventDefault();
        if (/^https?:\/\//i.test(href)) {
          window.runtime?.BrowserOpenURL?.(href);
        } else {
          onOpenPath?.(href);
        }
      },
    },
    label
  );
}

export function renderInline(text: string, keyPrefix: string, onOpenPath?: (path: string) => void): VNode[] {
  const parts: VNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;

  TOKEN_RE.lastIndex = 0;
  while ((m = TOKEN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(...renderPlain(text.slice(last, m.index), `${keyPrefix}-x${i}-`, onOpenPath));
    }
    const token = m[0];
    const k = `${keyPrefix}-${i++}`;

    if (token.startsWith('**')) {
      parts.push(h('strong', { key: k }, token.slice(2, -2)));
    } else if (token.startsWith('`')) {
      parts.push(h('code', { key: k, class: 'inline' }, token.slice(1, -1)));
    } else if (token.startsWith('[')) {
      const lm = LINK_RE.exec(token);
      if (lm) {
        const [, label, href] = lm;
        parts.push(linkNode(k, href, label, onOpenPath));
      } else {
        parts.push(h('span', { key: k }, token));
      }
    } else if (token.startsWith('*')) {
      parts.push(h('em', { key: k }, token.slice(1, -1)));
    } else {
      parts.push(h('span', { key: k }, token));
    }
    last = m.index + token.length;
  }
  if (last < text.length) {
    parts.push(...renderPlain(text.slice(last), `${keyPrefix}-y`, onOpenPath));
  }
  return parts;
}

/** 渲染不含 markdown 语法的普通文本:仅识别裸 URL(其余一律纯文本) */
function renderPlain(text: string, keyPrefix: string, onOpenPath?: (p: string) => void): VNode[] {
  const parts: VNode[] = [];
  let last = 0;
  let i = 0;
  let m: RegExpExecArray | null;
  PLAIN_RE.lastIndex = 0;
  while ((m = PLAIN_RE.exec(text)) !== null) {
    if (m.index > last) {
      parts.push(h('span', { key: `${keyPrefix}t${i}` }, text.slice(last, m.index)));
    }
    const token = m[0];
    parts.push(linkNode(`${keyPrefix}p${i++}`, token, token, onOpenPath, 'link'));
    last = m.index + token.length;
  }
  if (last < text.length) {
    parts.push(h('span', { key: `${keyPrefix}z` }, text.slice(last)));
  }
  return parts;
}

/**
 * 行内渲染包装组件:Vue 模板中无法直接插值 VNode 数组,
 * 用它把 renderInline 的结果渲染为无包裹的 Fragment。
 * 用法:<InlineText :text="..." :key-prefix="..." :on-open-path="..."/>
 */
export const InlineText = defineComponent({
  name: 'InlineText',
  props: {
    text: { type: String, default: '' },
    keyPrefix: { type: String, default: 'inline' },
    onOpenPath: { type: Function as PropType<(path: string) => void>, default: undefined },
  },
  setup(props) {
    return () => h(Fragment, renderInline(props.text, props.keyPrefix, props.onOpenPath));
  },
});
