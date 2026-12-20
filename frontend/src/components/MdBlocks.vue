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

/** 正文里写的本地图片路径(相对对话工作区或绝对路径):
 *  点按钮后向宿主换一个本地图片 URL(App.ConversationImageURL,见 localimage.go)再显示。
 *  src 不能直接当 <img src>:页面源是 http://wails.localhost,WebView2 拒绝 file://,
 *  相对路径也没有基准;data URI 同样不走(会把 base64 撑进前端状态与上下文)。
 *  换不到 URL(不是图片/读不到)就回落到原来的「用默认程序打开」。 */
const LocalImage = defineComponent({
  props: { convId: String, path: String, alt: String, title: String, onOpenPath: Function },
  setup(p) {
    const url = ref('');
    async function load() {
      const api = window.go?.main?.App?.ConversationImageURL;
      let got = '';
      if (api) {
        try { got = (await api(p.convId || '', p.path || '')) || ''; } catch { /* 回落默认程序 */ }
      }
      if (got) url.value = got;
      else p.onOpenPath?.(p.path || '');
    }
    return () => url.value
      ? h('img', { src: url.value, alt: p.alt, title: p.title, referrerpolicy: 'no-referrer' })
      : h('button', { type: 'button', title: p.path, onClick: load }, `加载图片：${p.alt || p.path}`);
  },
});

export default defineComponent({
  props: { html: { type: String, required: true }, streaming: Boolean, cursorAtEnd: Boolean,
    /** 对话 id:本地图片路径按它解析工作区(见 ConversationImageURL) */
    convId: String,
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
        // data URI 一律不渲染:气泡内容会被回灌进上下文,base64 无意义且膨胀(见 localimage.go)
        if (/^data:/i.test(src)) return h('span', { title: '不支持内嵌 data URI 图片' }, alt);
        return h(LocalImage, { convId: props.convId, path: src, alt, title: node.title, onOpenPath: props.onOpenPath });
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
