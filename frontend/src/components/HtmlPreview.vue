<script setup lang="ts">
import { computed, ref, onBeforeUnmount, onMounted } from 'vue';
import { CloseIcon } from './icons';
import Portal from './Portal.vue';

const props = defineProps<{
  title: string;
  /** 内容模式:直接渲染 HTML 字符串(srcDoc) */
  html?: string;
  /** 地址模式:通过本地 HTTP 服务加载文件地址(相对 css/js 资源可生效) */
  src?: string;
  reload?: () => Promise<string | null>;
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
  function send(kind, text){ parent.postMessage({kind, text}, '*'); }
  function format(v){
    try {
      if (v instanceof Error) return v.stack || v.message;
      return typeof v === 'object' ? JSON.stringify(v) : String(v);
    } catch { return '[无法序列化]'; }
  }
  function log(level, args){
    send('preview-log', ('[' + level + '] ' + args.map(format).join(' ')).slice(0, 8192));
  }
  for (const level of ['log','info','debug','warn','error','table']) {
    const original = console[level].bind(console);
    console[level] = (...args) => { original(...args); log(level, args); };
  }
  window.addEventListener('error', e => log('error', [e.error || e.message, e.lineno]));
  window.addEventListener('unhandledrejection', e => log('error', [e.reason]));
  const data = {};
  let pending = false;
  function changed(){
    if (pending) return;
    pending = true;
    setTimeout(() => {
      pending = false;
      send('preview-data', JSON.stringify(data, null, 2).slice(0, 262144));
    }, 0);
  }
  function install(name){
    let m = data[name] = Object.create(null);
    const store = {
      getItem(k){ return m[String(k)] ?? null; },
      setItem(k,v){ m[String(k)] = String(v); changed(); },
      removeItem(k){ delete m[String(k)]; changed(); },
      clear(){ m = data[name] = Object.create(null); changed(); },
      key(i){ return Object.keys(m)[i] ?? null; },
      get length(){ return Object.keys(m).length; }
    };
    Object.defineProperty(window, name, { value: store, configurable: true });
  }
  install('localStorage');
  install('sessionStorage');
  changed();
})();`;

// 保留 doctype,在首个业务脚本之前安装监听和存储。
function injectStorageShim(html: string): string {
  const shim = '<script>' + STORAGE_SHIM + '</' + 'script>';
  const at = html.match(/^(?:\s|<!--[^]*?-->|<!doctype\b[^>]*>|<html\b[^>]*>|<head\b[^>]*>)*/i)?.[0].length ?? 0;
  return html.slice(0, at) + shim + html.slice(at);
}

const frame = ref<HTMLIFrameElement>();
const revision = ref(0);
const refreshed = ref<string>();
const busy = ref(false);
const panel = ref<'data' | 'console' | null>(null);
const data = ref('');
const logs = ref<string[]>([]);
function receive(e: MessageEvent) {
  if (!frame.value || e.source !== frame.value.contentWindow || typeof e.data?.text !== 'string') return;
  if (e.data.kind === 'preview-data') data.value = e.data.text.slice(0, 262144);
  if (e.data.kind === 'preview-log') {
    logs.value.push(e.data.text.slice(0, 8192));
    if (logs.value.length > 300) logs.value.shift();
  }
}
onMounted(() => window.addEventListener('message', receive));
onBeforeUnmount(() => window.removeEventListener('message', receive));

async function refresh() {
  busy.value = true;
  try {
    if (props.reload) {
      const html = await props.reload();
      if (html === null) return;
      refreshed.value = html;
    }
    logs.value = [];
    data.value = '';
    revision.value++;
  } finally {
    busy.value = false;
  }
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
const doc = computed(() => (props.html !== undefined ? injectStorageShim(refreshed.value ?? props.html) : undefined));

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
      <div class="fixed flex flex-col bg-white rounded-modal preview-shell shadow-xl overflow-hidden" style="top: calc(var(--titlebar-h, 42px) + 20px); right: 20px; bottom: 20px; left: 20px" @click.stop>
        <div class="flex-none flex items-center justify-between gap-2 h-11 px-2 pl-3.5 bg-bg border-b border-border text-sm font-semibold">
          <span class="truncate">{{ title }}</span>
          <div class="flex-1"></div>
          <button class="btn-outline shrink-0" :disabled="busy" title="重新加载并清空内存数据和日志" @click="refresh">刷新</button>
          <button class="btn-outline" :aria-pressed="panel === 'data'" @click="panel = panel === 'data' ? null : 'data'">Data</button>
          <button class="btn-outline shrink-0" :aria-pressed="panel === 'console'" @click="panel = panel === 'console' ? null : 'console'">控制台</button>
          <button class="icon-btn" aria-label="关闭预览" @click="onClose">
            <CloseIcon />
          </button>
        </div>
        <iframe
          ref="frame" :key="revision"
          class="flex-1 min-h-0 w-full border-none bg-white"
          sandbox="allow-scripts allow-modals allow-downloads allow-forms"
          :src="src"
          :srcdoc="src ? undefined : doc"
          title="HTML 预览"
        />
        <section v-if="panel" class="h-1/3 flex flex-col bg-bg text-text border-t border-border text-xs">
          <header class="flex items-center justify-between px-4 py-2 border-b border-border">
            <span>{{ panel === 'data' ? '内存存储 · 刷新或关闭后清空（最多显示 256K 字符）' : '控制台 · 最近 300 条' }}</span>
            <button v-if="panel === 'console'" @click="logs = []">清空日志</button>
          </header>
          <pre :key="panel" class="flex-1 overflow-auto whitespace-pre-wrap break-all p-4 select-text">{{ panel === 'data' ? data : logs.join('\n') || '暂无输出' }}</pre>
        </section>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
.preview-shell {
  outline: 1px solid color-mix(in srgb, var(--accent) 65%, var(--border));
  filter: drop-shadow(0 0 7px color-mix(in srgb, var(--accent) 38%, transparent));
}
.preview-shell button[aria-pressed="true"] {
  color: var(--accent);
  border-color: currentColor;
}
</style>
