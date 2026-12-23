<script setup lang="ts">
/**
 * 提示词编辑面板(设置 → 提示词):
 * 左侧列出可编辑片段(系统提示词 / 内置工具描述),右侧编辑 + 预览 + 重置。
 * 实际读写由 App.vue 封装的 Go 方法完成(覆盖文件在 %AppData%\Felix\prompts\)。
 */
import { computed, nextTick, onMounted, ref } from 'vue';
import type { PromptInfo } from '../types';

const props = defineProps<{
  /** 列出全部片段 */
  onList: () => Promise<PromptInfo[]>;
  /** 保存覆盖 */
  onSave: (key: string, text: string) => Promise<void>;
  /** 重置为出厂默认 */
  onReset: (key: string) => Promise<void>;
  /** 用样例变量渲染预览 */
  onPreview: (key: string, text: string) => Promise<string>;
  /** 把全部片段导出成一份完整文件(便于整份编辑),返回文件路径 */
  onExport: () => Promise<string>;
  /** 在资源管理器打开片段目录 */
  onOpenDir: (path: string) => void;
  /** 提示词文件所在目录(展示用) */
  promptDir: string;
}>();

const items = ref<PromptInfo[]>([]);
const activeKey = ref('');
/**
 * 编辑区文本。**注意:textarea 不绑定 :value / v-model**,改成「半受控」。
 *
 * 原因(v-model 在输入法下会卡死):
 * 1. Vue 的 v-model 用一个 `el.composing` 标记屏蔽组合期 input 事件,该标记
 *    只靠 compositionend 复位。输入法组合被中断(窗口失焦、元素重建、IME 切换)
 *    时 compositionend 可能不派发 → 标记永久停在 true → 之后打字、退格都不再
 *    同步 state,而某次渲染又按 state 回写 DOM,表现就是「删不掉、打不进、中文
 *    还能看着打」。
 * 2. 受控绑定意味着每次 patch 都拿 state 和 el.value 比,发现不一致就把 state
 *    写回 DOM —— 组合中的预编辑文本被覆盖,输入法状态被打断。
 *
 * 所以:渲染期完全不碰 DOM 值(不绑定 value),输入统一用 @input 单向同步 state
 * (不区分组合状态,state 永远等于用户在框里看到的文本),只有「程序主动换内容」
 * 的时机(加载/切换片段/保存/重置)才手动写 DOM,见 syncDom。
 */
const text = ref('');
/** textarea 元素(手动同步 DOM 值用) */
const taRef = ref<HTMLTextAreaElement | null>(null);
/** 输入法组合中:期间不把 DOM 内容写回 state(组合结束由 compositionend 收口) */
let composing = false;
const loading = ref(false);
const loadError = ref('');
const msg = ref<{ ok: boolean; text: string } | null>(null);
const preview = ref('');

const promptItems = computed(() => items.value.filter((i) => i.kind === 'prompt'));
const toolItems = computed(() => items.value.filter((i) => i.kind === 'tool'));
const active = computed(() => items.value.find((i) => i.key === activeKey.value) || null);
const dirty = computed(() => !!active.value && text.value !== active.value.current);
const customizedCount = computed(() => items.value.filter((i) => i.customized).length);

/** 统一取错误文案(Go 侧 error 经 Wails 以字符串 reject) */
import { copyText } from '../utils/clipboard';
import { errText } from '../utils/format';

/** 把程序侧文本写进 textarea(DOM 唯一被程序改动的时机;未挂载时下次渲染前生效) */
const syncDom = async (v: string): Promise<void> => {
  await nextTick();
  const ta = taRef.value;
  if (!ta) return;
  if (ta.value !== v) ta.value = v;
  ta.setSelectionRange(v.length, v.length);
};

/** 切换/加载片段:state 与 DOM 一起换 */
const setText = (v: string): void => {
  text.value = v;
  void syncDom(v);
};

/** 用户输入:单向同步 state(不屏蔽组合输入,保证 state 永远等于框里看到的文本) */
const onInput = (e: Event): void => {
  text.value = (e.target as HTMLTextAreaElement).value;
};
/** 组合结束再收口一次:某些输入法在 compositionend 后才把最终文本写进 value */
const onCompositionEnd = (e: Event): void => {
  text.value = (e.target as HTMLTextAreaElement).value;
};

/** 变量提示项形如「Workspace 当前工作区路径」,取出变量名(即模板里的 .名字) */
const varName = (v: string): string => {
  const i = v.search(/[\s(（]/);
  return (i < 0 ? v : v.slice(0, i)).trim();
};
/** 变量名对应的模板占位符,如 {{.Workspace}} */
const varToken = (v: string): string => '{{.' + varName(v) + '}}';
/** 变量说明部分(去掉变量名后剩下的文字) */
const varDesc = (v: string): string => v.slice(v.indexOf(varName(v)) + varName(v).length).trim();

/**
 * 点击模板变量:默认插入到编辑框光标处(不打断编辑),按住 Ctrl/Shift 点击只复制。
 * 插入时直接改 DOM 值再同步 state——与 syncDom 一样属于「程序主动改内容」,
 * 但不能用 syncDom(它会把光标丢到末尾),这里把光标停在新插入的内容之后。
 */
async function useVar(v: string, copyOnly = false): Promise<void> {
  const token = varToken(v);
  const ta = taRef.value;
  if (!ta || copyOnly) {
    try {
      await copyText(token);
      msg.value = { ok: true, text: '已复制 ' + token };
    } catch {
      msg.value = { ok: false, text: '复制失败,可手动输入 ' + token };
    }
    return;
  }
  const val = ta.value;
  /* 编辑框没有焦点时 selectionStart 不可靠,直接追加到末尾 */
  const focused = document.activeElement === ta;
  const start = focused ? (ta.selectionStart ?? val.length) : val.length;
  const end = focused ? (ta.selectionEnd ?? start) : val.length;
  ta.value = val.slice(0, start) + token + val.slice(end);
  text.value = ta.value;
  const caret = start + token.length;
  ta.focus();
  ta.setSelectionRange(caret, caret);
  msg.value = { ok: true, text: '已插入 ' + token };
}

async function reload() {
  loading.value = true;
  loadError.value = '';
  try {
    const list = await props.onList();
    items.value = list;
    if (!list.some((i) => i.key === activeKey.value)) activeKey.value = list[0]?.key ?? '';
    const a = list.find((i) => i.key === activeKey.value);
    setText(a ? a.current : '');
    preview.value = '';
    pendingSwitch.value = '';
  } catch (e) {
    loadError.value = errText(e);
  } finally {
    loading.value = false;
  }
}

/** 待二次确认的切换目标:有未保存改动时第一次点击只提示,再点同一项才真切换 */
const pendingSwitch = ref('');

function select(key: string) {
  if (key === activeKey.value) return;
  /* 有未保存改动时不用 window.confirm:WebView2 里它是原生模态对话框,
   * 会打断输入法与焦点上下文(关掉后文本框可能退格/空格失灵),改用面板内提示 + 二次点击。 */
  if (dirty.value && pendingSwitch.value !== key) {
    pendingSwitch.value = key;
    msg.value = { ok: false, text: '当前片段有未保存的改动,再点一次该片段将放弃改动并切换' };
    return;
  }
  pendingSwitch.value = '';
  activeKey.value = key;
  const a = items.value.find((i) => i.key === key);
  setText(a ? a.current : '');
  msg.value = null;
  preview.value = '';
}

async function save() {
  if (!active.value) return;
  msg.value = null;
  try {
    await props.onSave(activeKey.value, text.value);
    await reload();
    msg.value = { ok: true, text: '已保存,下一轮对话生效' };
  } catch (e) {
    msg.value = { ok: false, text: errText(e) };
  }
}

async function reset() {
  if (!active.value) return;
  msg.value = null;
  try {
    await props.onReset(activeKey.value);
    await reload();
    msg.value = { ok: true, text: '已恢复出厂默认' };
  } catch (e) {
    msg.value = { ok: false, text: errText(e) };
  }
}

async function doPreview() {
  if (!active.value) return;
  msg.value = null;
  try {
    preview.value = await props.onPreview(activeKey.value, text.value);
  } catch (e) {
    preview.value = '';
    msg.value = { ok: false, text: errText(e) };
  }
}

/** 导出的整份文件路径(导出后可在资源管理器定位) */
const exportedPath = ref('');

/** 把当前生效的全部片段写成一份完整文件,之后可脱离面板整份编辑 */
async function doExport() {
  msg.value = null;
  try {
    exportedPath.value = await props.onExport();
    await reload();
    msg.value = { ok: true, text: '已导出全部片段到同一个文件,可直接用编辑器整份修改' };
  } catch (e) {
    msg.value = { ok: false, text: errText(e) };
  }
}

const query = ref('');
const groups = computed(() => {
  const term = query.value.trim().toLowerCase();
  const matches = (item: PromptInfo) => `${item.title} ${item.key}`.toLowerCase().includes(term);
  return [
    { name: '系统提示词', rows: promptItems.value.filter(matches) },
    { name: '工具描述', rows: toolItems.value.filter(matches) },
  ].filter(group => group.rows.length);
});

onMounted(reload);
</script>

<template>
  <div class="pm-wrap">
    <!-- 左:片段列表 -->
    <aside class="pm-nav">
      <input v-model="query" class="qs-input pm-search" type="search" placeholder="搜索提示词或工具…" aria-label="搜索提示词或工具" />
      <div class="pm-list">
        <section v-for="group in groups" :key="group.name">
          <div class="pm-group">{{ group.name }} <span>{{ group.rows.length }}</span></div>
          <button v-for="it in group.rows" :key="it.key" type="button" class="pm-item"
            :aria-current="it.key === activeKey" :title="it.title" @click="select(it.key)">
            <span class="pm-item-title">{{ it.title }}</span>
            <span v-if="it.customized" class="pm-dot" title="已修改">●</span>
          </button>
        </section>
        <div v-if="query.trim() && !groups.length" class="pm-group">没有匹配的片段</div>
      </div>
      <div v-if="customizedCount" class="pm-count"><span class="pm-dot">●</span> 已修改 {{ customizedCount }} 项</div>
    </aside>
    <!-- 右:编辑器 -->
    <div class="pm-editor">
      <div v-if="loadError" class="hint" style="color: var(--error)">{{ loadError }}</div>
      <template v-else-if="active">
        <div class="pm-head">
          <span class="pm-title">{{ active.title }}</span><span v-if="dirty" class="pm-state">未保存</span>
          <span class="pm-key mono">{{ active.key }}{{ active.customized ? ' · 已修改' : '' }}</span>
        </div>
        <div class="pm-desc">{{ active.desc }}</div>
        <div v-if="active.vars && active.vars.length" class="pm-vars">
          <span class="pm-vars-label">模板变量 · 点击插入</span>
          <button
            v-for="v in active.vars"
            :key="v"
            type="button"
            class="chip pm-var"
            :title="v + '(点击插入到光标处,按住 Ctrl 点击只复制)'"
            @click="useVar(v, $event.ctrlKey || $event.shiftKey)"
          >
            <span class="pm-var-token mono">{{ varToken(v) }}</span>
            <span class="pm-var-desc">{{ varDesc(v) }}</span>
          </button>
        </div>
        <div v-else-if="active.kind === 'tool'" class="pm-vars">
          <span class="pm-vars-label">模板</span>
          <span class="hint">工具描述同样按模板渲染,可用条件判断按模型能力分档。</span>
        </div>

        <textarea
          ref="taRef"
          class="qs-input pm-text mono"
          spellcheck="false"
          :rows="active.kind === 'tool' ? 6 : 14"
          @input="onInput"
          @compositionend="onCompositionEnd"
        />

        <div class="pm-actions">
          <button type="button" class="btn-solid" :disabled="!dirty" @click="save">保存</button>
          <button type="button" class="btn-ghost" @click="doPreview">预览</button>
          <button type="button" class="btn-ghost" :disabled="!active.customized" @click="reset">重置为默认</button>
        </div>
        <span v-if="msg" class="hint" :style="{ color: msg.ok ? 'var(--success, var(--text-secondary))' : 'var(--error)' }">{{ msg.text }}</span>

        <div v-if="preview" class="pm-preview">
          <div class="pm-vars-label">预览(样例变量)</div>
          <pre class="pm-preview-body">{{ preview }}</pre>
        </div>

        <div class="pm-foot">
          <span class="hint" style="flex-basis:100%">
            每段以「# [片段名]」独占一行开始;保存后下一轮对话生效(会让提示词缓存失效一次)。
          </span>
          <button type="button" class="pm-link" @click="doExport">导出整份文件</button>
          <button v-if="promptDir" type="button" class="pm-link" @click="onOpenDir(promptDir)">打开提示词目录</button>
        </div>
      </template>
      <div v-else-if="loading" class="hint">加载中…</div>
      <div v-else class="hint">没有可编辑的片段</div>
    </div>


  </div>
</template>

<style scoped>
.pm-wrap {
  display: grid;
  grid-template-columns: 210px minmax(0, 1fr);
  gap: 14px;
  align-items: stretch;
  height: 100%;
  min-height: 0;
}
.pm-nav {
  background: var(--weak-card);
  border-radius: var(--card-radius);
  padding: 10px;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  grid-template-rows: auto minmax(0, 1fr) auto;
  gap: 10px;
  min-height: 0;
}
.pm-list { min-height: 0; }
.pm-editor { min-height: 0; overflow: hidden; }
.pm-search { width: 100%; font-size: 13px; }
.pm-list { overflow-y: auto; }
.pm-list section + section { margin-top: 16px; }
.pm-group, .pm-count {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  color: var(--text-secondary);
  font-size: 12px;
}
.pm-group { justify-content: space-between; font-weight: 600; margin-bottom: 4px; }
.pm-group span { font-variant-numeric: tabular-nums; font-weight: 400; }
.pm-item {
  position: relative;
  width: 100%;
  min-height: 34px;
  padding: 6px 10px 6px 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 13px;
  border-radius: var(--ctrl-radius);
  color: var(--text);
}
.pm-item:hover { background: var(--hover-overlay); }
.pm-item[aria-current="true"] {
  background: color-mix(in srgb, var(--accent) 14%, transparent);
  font-weight: 600;
}
.pm-item[aria-current="true"]::before {
  content: '';
  position: absolute;
  left: 3px;
  width: 3px;
  height: 16px;
  background: var(--accent);
  border-radius: var(--xs-radius);
}
.pm-item-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pm-dot {
  font-size: 8px;
  color: var(--accent, #4c9aff);
}
.pm-editor {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.pm-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
}
.pm-title {
  font-size: 14px;
  font-weight: 600;
}
.pm-key {
  font-size: 11px;
  color: var(--text-secondary);
}
.pm-desc {
  font-size: 12px;
  color: var(--text-secondary);
  line-height: 1.5;
}
.pm-vars {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.pm-vars-label {
  font-size: 11px;
  color: var(--text-secondary);
}
/* 可点击的模板变量:名字等宽显示,说明淡一点;点一下插到光标处 */
.pm-var {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  cursor: pointer;
  max-width: 100%;
}
.pm-var-token {
  font-size: 11.5px;
  color: var(--text);
}
.pm-var-desc {
  font-size: 10.5px;
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pm-text {
  width: 100%;
  resize: vertical;
  line-height: 1.6;
  font-size: 12.5px;
}
.pm-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.pm-preview {
  /* 预览框是「控件」级容器(与 textarea 同档):--default 底,不是卡片 */
  border-radius: var(--ctrl-radius);
  padding: 8px;
  background: var(--default);
}
.pm-preview-body {
  margin: 6px 0 0;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 12px;
  line-height: 1.55;
  max-height: 220px;
  overflow-y: auto;
}
.pm-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.pm-link {
  /* 说明文字较长时不要把按钮挤成竖排单字 */
  flex: none;
  white-space: nowrap;
  font-size: 12px;
  color: var(--accent, #4c9aff);
}
.pm-head, .pm-actions, .pm-foot { flex-wrap: wrap; }
.pm-head .pm-key { margin-left: auto; overflow-wrap: anywhere; }
.pm-state { font-size: 12px; color: var(--accent); }
.pm-editor { gap: 12px; padding: 6px 4px; }
.pm-title { font-size: 16px; }
.pm-actions .btn-solid { order: 1; margin-left: auto; }
.pm-foot { justify-content: flex-start; gap: 8px 18px; }
.pm-link:hover { text-decoration: underline; }
.pm-editor .pm-text {
  padding: 14px;
  font-size: 13px;
  line-height: 1.7;
  min-height: 0;
  flex: 1 1 auto;
  resize: none;
  overflow-y: auto;
}
.pm-editor .pm-text:focus { outline: 2px solid color-mix(in srgb, var(--accent) 55%, transparent); }
</style>
