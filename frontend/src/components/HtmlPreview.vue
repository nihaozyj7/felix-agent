<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue';
import { CloseIcon } from './icons';
import Portal from './Portal.vue';

const props = defineProps<{
  title: string;
  /** 内容模式:直接渲染 HTML 字符串(srcDoc) */
  html?: string;
  /** 地址模式:通过本地 HTTP 服务加载文件地址(相对 css/js 资源可生效) */
  src?: string;
  onClose: () => void;
}>();

/**
 * 沙箱预览存储垫片:预览 iframe 处于 sandbox(无 allow-same-origin,防预览页
 * 访问 window.go),此时 localStorage/sessionStorage 的访问会抛 SecurityError,
 * 页面脚本(如"保存"按钮)会在此中断、后续代码不再执行。
 * 此垫片用内存实现替换两者,保证脚本不中断;数据仅保留在本次预览会话内,
 * 关闭预览即丢弃(不跨会话持久化)。
 */
const STORAGE_SHIM = `(function(){
  if (window.__felixPreviewShim) return;
  window.__felixPreviewShim = true;
  var m = {};
  var store = {
    getItem: function(k){ return Object.prototype.hasOwnProperty.call(m, k) ? m[k] : null; },
    setItem: function(k, v){ m[String(k)] = String(v); },
    removeItem: function(k){ delete m[String(k)]; },
    clear: function(){ m = {}; },
    key: function(i){ var ks = Object.keys(m); return (i >= 0 && i < ks.length) ? ks[i] : null; },
    get length(){ return Object.keys(m).length; }
  };
  function install(name){
    try { Object.defineProperty(window, name, { value: store, configurable: true, writable: true }); }
    catch(e){ try { window[name] = store; } catch(e2){} }
  }
  install('localStorage');
  install('sessionStorage');
  try { console.info('[预览] localStorage/sessionStorage 为内存垫片,数据仅保留在本次预览内'); } catch(e){}
})();`;

/** 把存储垫片注入 HTML(须在页面业务脚本之前执行)。
 *  1) 完整文档:插到 </head> 前;2) 有 <head> 未闭合:插到 <head> 标签后;
 *  3) 只有 <body>:插到 <body> 标签后;4) 兜底片段:前缀注入。 */
function injectStorageShim(html: string): string {
  const shim = '<script>' + STORAGE_SHIM + '</' + 'script>';
  const headEnd = html.search(/<\/head>/i);
  if (headEnd >= 0) return html.slice(0, headEnd) + shim + html.slice(headEnd);
  const headOpen = html.match(/<head[^>]*>/i);
  if (headOpen && headOpen.index !== undefined) {
    const at = headOpen.index + headOpen[0].length;
    return html.slice(0, at) + shim + html.slice(at);
  }
  const bodyOpen = html.match(/<body[^>]*>/i);
  if (bodyOpen && bodyOpen.index !== undefined) {
    const at = bodyOpen.index + bodyOpen[0].length;
    return html.slice(0, at) + shim + html.slice(at);
  }
  return shim + html;
}

/** HTML 预览弹窗(iframe):HTML 代码块运行、HTML 附件预览共用。
 *  支持两种方式:html(内容)或 src(本地文件地址,相对资源可加载)。
 *  安全:不设 allow-same-origin(避免预览页脚本与宿主同源、访问 window.go
 *  调用全部 Go 方法/窃取配置);资源已由 Go 端内联为自包含文档,
 *  移除后功能不受影响。
 *  沙箱令牌说明:
 *  - allow-scripts:预览页脚本执行;
 *  - allow-modals:alert/confirm 可用;
 *  - allow-downloads:预览内 <a download> 下载可用;
 *  - allow-forms:没有它时沙箱内表单提交被阻止、submit 事件不触发,
 *    页面"保存"按钮(type=submit)会完全无反应;
 *  - html 模式注入内存存储垫片:沙箱(无 allow-same-origin)下访问
 *    localStorage/sessionStorage 会抛 SecurityError 中断脚本,垫片用内存
 *    实现替换,保证保存等流程走完(数据仅保留在本次预览会话内)。 */
const doc = computed(() => (props.html !== undefined ? injectStorageShim(props.html) : undefined));

/* Esc 关闭本预览层(遮罩只有 v-dismiss;焦点在 iframe 里时事件不会冒到 window,
 * 那条路径仍靠遮罩点击或右上角关闭按钮) */
const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <Portal>
    <div class="overlay z-[100]" v-dismiss="onClose">
      <div class="fixed flex flex-col bg-white border border-border rounded-lg shadow-[0_8px_32px_rgba(0,0,0,0.45)] overflow-hidden" style="top: calc(var(--titlebar-h, 42px) + 20px); right: 20px; bottom: 20px; left: 20px" @click.stop>
        <div class="flex-none flex items-center justify-between gap-2 h-11 px-2 pl-3.5 bg-bg border-b border-border text-sm font-semibold">
          <span>{{ title }}</span>
          <div class="flex-1"></div>
          <button class="icon-btn" aria-label="关闭预览" @click="onClose">
            <CloseIcon />
          </button>
        </div>
        <iframe
          class="flex-1 w-full border-none bg-white"
          sandbox="allow-scripts allow-modals allow-downloads allow-forms"
          :src="src"
          :srcdoc="src ? undefined : doc"
          title="HTML 预览"
        />
      </div>
    </div>
  </Portal>
</template>
