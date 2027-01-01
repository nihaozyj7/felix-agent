<script lang="ts">
import { defineComponent, h, ref, watch, type VNodeChild } from 'vue';
import { cleanBlock } from '../utils/chatMarkdown';
import { messageLinks } from '../utils/messageLinks';
import { useFileActions } from './actions';
import CodeBlock from './CodeBlock.vue';

function imageClick(open: () => void) {
  return {
    role: 'button', tabindex: 0, class: 'cursor-zoom-in',
    onClick(e: MouseEvent) { e.preventDefault(); e.stopPropagation(); open(); },
    onKeydown(e: KeyboardEvent) {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); e.stopPropagation(); open(); }
    },
  };
}

/** 网络图片(http/https):挂载即加载(referrerpolicy=no-referrer,不给对方带来源);
 *  加载失败才退成按钮,点一下用系统浏览器打开原图。 */
const Picture = defineComponent({
  props: { src: String, alt: String, title: String },
  setup(p) {
    const actions = useFileActions();
    const failed = ref(false);
    watch(() => p.src, () => { failed.value = false; });
    return () => (failed.value || !p.src)
      ? h('button', { type: 'button', title: p.src, onClick: () => window.runtime?.BrowserOpenURL?.(p.src || '') }, `图片加载失败：${p.alt || p.src}`)
      : h('img', { ...imageClick(() => actions.album([{ src: p.src!, alt: p.alt || '' }], 0)), src: p.src, alt: p.alt, title: p.title, referrerpolicy: 'no-referrer', onError: () => { failed.value = true; } });
  },
});

import { EMPTY_VIEW, viewCache, viewKey, rememberView, loadView, type ConvImageView } from '../utils/imageView';

/** 正文里写的本地图片路径(相对对话工作区或绝对路径):挂载即向宿主换一个本地图片 URL
 *  (App.ConversationImageView,见 localimage.go)并显示,不等点击;换不到(不是图片/读不到)才退成
 *  按钮,点击进入统一文件查看器。
 *  src 不能直接当 <img src>:页面源是 http://wails.localhost,WebView2 拒绝 file://,
 *  相对路径也没有基准;data URI 同样不走(会把 base64 撑进前端状态与上下文)。
 *  尺寸:宿主顺带回了出图后的宽高,用 width/height 属性(配合 CSS max-width:100%)先把版面
 *  占住——图字节到达、解码完成都不再改变消息高度,虚拟滚动不会因高度跳变重算窗口。 */
const LocalImage = defineComponent({
  props: { convId: String, path: String, alt: String, title: String, onOpenPath: Function },
  setup(p) {
    const view = ref<ConvImageView>(EMPTY_VIEW);
    const failed = ref(false);
    let seq = 0;
    async function load() {
      const my = ++seq;
      const key = viewKey(p.convId || '', p.path || '');
      const hit = viewCache.get(key);
      if (hit) {
        rememberView(key, hit);
        view.value = hit; // 命中缓存则本次渲染就出图(重挂不闪占位)
        failed.value = !hit.url;
        return;
      }
      view.value = EMPTY_VIEW;
      failed.value = false;
      const got = await loadView(p.convId || '', p.path || '');
      if (my !== seq) return; // 期间 path 又变了,丢弃过期结果
      view.value = got;
      failed.value = !got.url;
    }
    watch(() => [p.convId, p.path], () => void load(), { immediate: true });
    return () => {
      const v = view.value;
      if (v.url) {
        return h('img', {
          ...imageClick(() => p.onOpenPath?.(p.path)),
          src: v.url, alt: p.alt, title: p.title,
          width: v.w || undefined, height: v.h || undefined,
          style: v.w && v.h ? { aspectRatio: `${v.w} / ${v.h}` } : undefined,
          referrerpolicy: 'no-referrer',
          onError: () => {
            viewCache.delete(viewKey(p.convId || '', p.path || ''));
            view.value = EMPTY_VIEW;
            failed.value = true;
          },
        });
      }
      return failed.value
        ? h('button', { type: 'button', title: p.path, onClick: () => p.onOpenPath?.(p.path || '') }, `图片打不开：${p.alt || p.path}`)
        : h('span', { title: p.path }, `图片加载中：${p.alt || p.path}`);
    };
  },
});

export default defineComponent({
  props: { html: { type: String, required: true }, streaming: Boolean, cursorAtEnd: Boolean,
    /** 对话 id:本地图片路径按它解析工作区(见 ConversationImageURL) */
    convId: String },
  setup(props) {
    const actions = useFileActions();
    const resolved = ref(new Map<string, string>());
    function local(url: string) {
      if (!url || /^(?:#|https?:\/\/|mailto:)/i.test(url)) return '';
      try { return decodeURIComponent(url); } catch { return url; }
    }
    // 先显示普通文本，批量校验完成后才挂载本地链接。丢弃上一块或上一对话的迟到结果。
    watch(() => [props.html, props.convId, props.streaming] as const, ([html, id, streaming], _, cleanup) => {
      resolved.value = new Map();
      const app = window.go?.main.App;
      if (!app?.ResolveMessagePaths) return;
      const root = cleanBlock(html)!;
      const paths = new Set<string>();
      for (const a of root.querySelectorAll('a')) {
        const path = local(a.getAttribute('href') || '');
        if (path) paths.add(path);
      }
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        if (n.parentElement?.closest('a,button,pre')) continue;
        for (const { target } of messageLinks(n.textContent || '', !!n.parentElement?.closest('code'))) {
          if (local(target)) paths.add(target);
        }
      }
      if (!paths.size) return;
      let stale = false;
      const timer = setTimeout(async () => {
        try {
          const found = await app.ResolveMessagePaths(id || '', [...paths]);
          if (!stale) resolved.value = new Map(Object.entries(found));
        } catch { /* 宿主不可用时保留纯文本 */ }
      }, streaming ? 180 : 0);
      cleanup(() => { stale = true; clearTimeout(timer); });
    }, { immediate: true });
    function openLink(e: MouseEvent, url: string, encoded: boolean) {
      e.preventDefault();
      if (/^(https?:\/\/|mailto:)/i.test(url)) return window.runtime?.BrowserOpenURL?.(url);
      if (url.startsWith('#')) {
        const root = (e.currentTarget as Element).closest('.chat-md');
        root?.querySelector(`[data-anchor="${CSS.escape(local(url.slice(1)))}"]`)?.scrollIntoView({ block: 'nearest' });
        return;
      }
      const path = resolved.value.get(encoded ? local(url) : url);
      if (path) void actions.preview(path);
    }
    function visit(node: Node, seq: { n: number }): VNodeChild {
      if (!(node instanceof HTMLElement)) {
        const text = node.textContent || '';
        if (node.nodeType !== Node.TEXT_NODE || node.parentElement?.closest('a,button,pre')) return text;
        const links = messageLinks(text, !!node.parentElement?.closest('code'));
        if (!links.length) return text;
        const parts: VNodeChild[] = [];
        let end = 0;
        for (const { start, label, target } of links) {
          if (local(target) && !resolved.value.has(target)) continue;
          parts.push(text.slice(end, start), h('a', { href: '#', title: target,
            onClick: (e: MouseEvent) => openLink(e, target, false) }, label));
          end = start + label.length;
        }
        return [...parts, text.slice(end)];
      }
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
        if (/^https?:\/\//i.test(src)) return h(Picture, { key: 'pic:' + seq.n++ + ':' + src, src, alt, title: node.title });
        // data URI 一律不渲染:气泡内容会被回灌进上下文,base64 无意义且膨胀(见 localimage.go)
        if (/^data:/i.test(src)) return h('span', { title: '不支持内嵌 data URI 图片' }, alt);
        // Markdown 渲染会把路径里的非 ASCII 做 percent 编码(中文目录/文件名),宿主拿编码后的路径找不到文件
        let localPath = src;
        try { localPath = decodeURI(src); } catch { /* 保留原路径 */ }
        // key 里带上是第几个图片节点:路径相同(或宿主删掉 src 后变成空串)时不能撞 key,
        // 撞了 Vue 会把几个 LocalImage 互相 patch/重挂,表现为整块气泡反复闪烁。
        return h(LocalImage, { key: 'img:' + seq.n++ + ':' + localPath, convId: props.convId, path: localPath, alt, title: node.title, onOpenPath: actions.preview });
      }
      if (tag === 'a') {
        const url = node.getAttribute('href') || '';
        if (!url || (local(url) && !resolved.value.has(local(url)))) return Array.from(node.childNodes, c => visit(c, seq));
        attrs.href = '#';
        attrs.title ||= url;
        attrs.onClick = (e: MouseEvent) => openLink(e, url, true);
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
      const children = Array.from(node.childNodes, (c) => visit(c, seq));
      if (task !== undefined) children.unshift(h('input', { type: 'checkbox', disabled: true, checked: task }));
      if (tag === 'table') return h('div', { class: 'md-table-wrap' }, [h('table', { class: 'md-table' }, children)]);
      return h(tag, attrs, children);
    }
    return () => {
      const seq = { n: 0 };
      const nodes = Array.from(cleanBlock(props.html)!.childNodes, (c) => visit(c, seq));
      if (props.cursorAtEnd) nodes.push(h('span', { class: 'stream-cursor' }));
      return nodes;
    };
  },
});
</script>
