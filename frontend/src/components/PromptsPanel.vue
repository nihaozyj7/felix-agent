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
const errText = (e: unknown): string => {
  if (typeof e === 'string') return e;
  const m = (e as Error)?.message;
  return m ? m : String(e);
};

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

onMounted(reload);
</script>

<template>
  <div class="pm-wrap">
    <!-- 左:片段列表 -->
    <div class="pm-list">
      <div class="pm-group">系统提示词</div>
      <button
        v-for="it in promptItems"
        :key="it.key"
        type="button"
        class="pm-item"
        :class="{ on: it.key === activeKey }"
        @click="select(it.key)"
      >
        <span class="pm-item-title">{{ it.title }}</span>
        <span v-if="it.customized" class="pm-dot" title="已修改">●</span>
      </button>
      <div class="pm-group">工具描述</div>
      <button
        v-for="it in toolItems"
        :key="it.key"
        type="button"
        class="pm-item"
        :class="{ on: it.key === activeKey }"
        @click="select(it.key)"
      >
        <span class="pm-item-title">{{ it.title }}</span>
        <span v-if="it.customized" class="pm-dot" title="已修改">●</span>
      </button>
    </div>

    <!-- 右:编辑器 -->
    <div class="pm-editor">
      <div v-if="loadError" class="hint" style="color: var(--error)">{{ loadError }}</div>
      <template v-else-if="active">
        <div class="pm-head">
          <span class="pm-title">{{ active.title }}</span>
          <span class="pm-key mono">{{ active.key }}{{ active.customized ? ' · 已修改' : '' }}</span>
        </div>
        <div class="pm-desc">{{ active.desc }}</div>
        <div v-if="active.vars && active.vars.length" class="pm-vars">
          <span class="pm-vars-label">模板变量</span>
          <span v-for="v in active.vars" :key="v" class="chip">{{ v }}</span>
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
          <button type="button" class="btn-ghost" @click="doExport">导出整份文件</button>
          <span v-if="msg" class="hint" :style="{ color: msg.ok ? 'var(--success, var(--text-secondary))' : 'var(--error)' }">{{ msg.text }}</span>
        </div>

        <div v-if="preview" class="pm-preview">
          <div class="pm-vars-label">预览(样例变量)</div>
          <pre class="pm-preview-body">{{ preview }}</pre>
        </div>

        <div class="pm-foot">
          <span class="hint">
            全部提示词都在 prompts\default.md 一个文件里(这里只展示单段);保存后下一轮对话生效,
            内容参与 system prompt 稳定前缀,改动会让已有的提示词缓存失效一次。
          </span>
          <button v-if="promptDir" type="button" class="pm-link" @click="onOpenDir(promptDir)">打开提示词目录</button>
        </div>
      </template>
      <div v-else-if="loading" class="hint">加载中…</div>
      <div v-else class="hint">没有可编辑的片段</div>
    </div>

    <div v-if="customizedCount > 0" class="pm-count">已修改 {{ customizedCount }} 项</div>
  </div>
</template>

<style scoped>
.pm-wrap {
  display: grid;
  grid-template-columns: 210px minmax(0, 1fr);
  gap: 14px;
  position: relative;
}
.pm-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 460px;
  overflow-y: auto;
  border-right: 1px solid var(--border);
  padding-right: 8px;
}
.pm-group {
  font-size: 11px;
  letter-spacing: 0.06em;
  color: var(--text-secondary);
  margin: 10px 0 4px;
  text-transform: uppercase;
}
.pm-group:first-child {
  margin-top: 0;
}
.pm-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 6px 8px;
  border-radius: 6px;
  font-size: 12.5px;
  color: var(--text-secondary);
  text-align: left;
  transition: background 0.15s, color 0.15s;
}
.pm-item:hover {
  background: var(--hover-overlay);
  color: var(--text);
}
.pm-item.on {
  background: var(--hover-overlay);
  color: var(--text);
  font-weight: 600;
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
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 8px;
  background: var(--bg-secondary, transparent);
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
  font-size: 12px;
  color: var(--accent, #4c9aff);
}
.pm-count {
  position: absolute;
  right: 0;
  top: -18px;
  font-size: 11px;
  color: var(--text-secondary);
}
</style>
