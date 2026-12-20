<script lang="ts">
import { defineComponent, h, ref, type VNodeChild } from 'vue';
import { cleanBlock } from '../utils/chatMarkdown';
import CodeBlock from './CodeBlock.vue';

const Picture = defineComponent({
  props: { src: String, alt: String, title: String },
  setup(p) {
    const loaded = ref('');
    return () => loaded.value === p.src && p.src
      ? h('img', { ...p, referrerpolicy: 'no-referrer' })
      : h('button', { type: 'button', title: p.src, onClick: () => loaded.value = p.src || '' }, `加载图片：${p.alt || p.src}`);
  },
});

export default defineComponent({
  props: { html: { type: String, required: true }, streaming: Boolean, cursorAtEnd: Boolean,
    onOpenPath: Function },
  setup(props) {
    function visit(node: Node): VNodeChild {
      if (!(node instanceof HTMLElement)) return node.textContent;
      const tag = node.localName;
      const attrs: Record<string, unknown> = {};
      if (node.id) attrs['data-anchor'] = node.id;
      if (node.title) attrs.title = node.title;
      if (tag === 'pre') {
        const lang = node.querySelector('code')?.className.match(/^language-(\S+)/)?.[1];
        return h(CodeBlock, { code: node.textContent?.replace(/\n$/, '') || '', lang, streaming: props.streaming });
      }
      if (tag === 'img') {
        const src = node.getAttribute('src') || '';
        const alt = node.getAttribute('alt') || '图片';
        if (/^https?:\/\//i.test(src)) return h(Picture, { src, alt, title: node.title });
        if (/^data:image\/(png|gif|jpeg|webp);base64,/i.test(src)) return h('img', { src, alt });
        return h('button', { type: 'button', onClick: () => src && props.onOpenPath?.(src) }, alt);
      }
      if (tag === 'a') {
        const url = node.getAttribute('href') || '';
        attrs.href = '#';
        attrs.title ||= url;
        attrs.onClick = (e: MouseEvent) => {
          e.preventDefault();
          let path = url;
          try { path = decodeURI(url); } catch { /* 保留原路径 */ }
          if (url.startsWith('#')) {
            const root = (e.currentTarget as Element).closest('.chat-md');
            root?.querySelector(`[data-anchor="${CSS.escape(path.slice(1))}"]`)?.scrollIntoView({ block: 'nearest' });
          } else if (/^(https?:\/\/|mailto:)/i.test(url)) window.runtime?.BrowserOpenURL?.(url);
          else if ((path && !/^[a-z][\w+.-]+:/i.test(path)) || /^[a-z]:[\\/]/i.test(path)) props.onOpenPath?.(path);
        };
      }
      if (tag === 'code') attrs.class = 'inline';
      if (tag === 'ol') attrs.start = (node as HTMLOListElement).start;
      if (tag === 'details') attrs.open = node.hasAttribute('open');
      const align = node.getAttribute('align');
      if (align && /^(left|right|center)$/.test(align)) attrs.style = { textAlign: align };
      let task: boolean | undefined;
      if (tag === 'li') {
        const first = node.firstElementChild?.localName === 'p' ? node.firstElementChild : node;
        const match = first.firstChild?.nodeValue?.match(/^\[([ xX])\]\s/);
        if (match) {
          attrs.class = 'task';
          task = match[1] !== ' ';
          first.firstChild!.nodeValue = first.firstChild!.nodeValue!.slice(3);
        }
      }
      const children = Array.from(node.childNodes, visit);
      if (task !== undefined) children.unshift(h('input', { type: 'checkbox', disabled: true, checked: task }));
      if (tag === 'table') return h('div', { class: 'md-table-wrap' }, [h('table', { class: 'md-table' }, children)]);
      return h(tag, attrs, children);
    }
    return () => {
      const nodes = Array.from(cleanBlock(props.html)!.childNodes, visit);
      if (props.cursorAtEnd) nodes.push(h('span', { class: 'stream-cursor' }));
      return nodes;
    };
  },
});
</script>
