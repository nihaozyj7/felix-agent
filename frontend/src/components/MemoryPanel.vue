/**
 * 记忆面板(顶栏「记忆」按钮):查看与编辑工作区记忆(MEMORY.md)与全局记忆。
 *
 * 记忆每轮全量注入 system prompt,平时由模型侧的 memory 工具维护;本面板给用户
 * 一个直接改同一份文件的门——保存后下一轮对话即生效(宿主每轮重新读盘组装
 * system prompt),不必重启对话或重新加载工作区。
 * 两个 tab 各自保留未保存的草稿,来回切换不丢。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import type { WailsMemoryFile, WailsMemorySnapshot } from '../wails.d';

const props = defineProps<{
  convId: string;
  onClose: () => void;
}>();

type Scope = 'project' | 'global';

const tabs: { scope: Scope; label: string }[] = [
  { scope: 'project', label: '工作区记忆' },
  { scope: 'global', label: '全局记忆' },
];

const snap = ref<WailsMemorySnapshot | null>(null);
const drafts = reactive<Record<Scope, string>>({ project: '', global: '' });
const active = ref<Scope>('project');
const saving = ref(false);
const loadError = ref('');
const error = ref('');
const hint = ref('');

/** 编辑器里的「当前 tab」换成更短的局部变量,模板里少写几层 */
const draft = computed({
  get: () => drafts[active.value],
  set: (v: string) => (drafts[active.value] = v),
});

/** 当前 tab 对应的文件快照(路径/预算/已保存内容) */
const current = computed<WailsMemoryFile | null>(() => (snap.value ? snap.value[active.value] : null));

/** 当前草稿字节数:与后端同一口径(UTF-8 字节),预算按字节算 */
const used = computed(() => new TextEncoder().encode(drafts[active.value]).length);
const budget = computed(() => current.value?.budget ?? 0);
const overBudget = computed(() => budget.value > 0 && used.value > budget.value);
const dirty = computed(() => !!current.value && drafts[active.value] !== current.value.content);

const api = () => window.go?.main?.App;

const load = async () => {
  const a = api();
  if (!a?.GetMemories || !props.convId) {
    loadError.value = '浏览器预览模式读不到记忆,请在桌面应用里使用';
    return;
  }
  loadError.value = '';
  try {
    const s = await a.GetMemories(props.convId);
    snap.value = s;
    drafts.project = s.project.content;
    drafts.global = s.global.content;
  } catch (e) {
    loadError.value = String((e as Error)?.message || e);
  }
};

const switchTab = (scope: Scope) => {
  active.value = scope;
  error.value = '';
  hint.value = '';
};

/** 丢弃草稿,回到该份记忆已保存的内容 */
const restore = () => {
  if (!current.value) return;
  drafts[active.value] = current.value.content;
  error.value = '';
  hint.value = '';
};

const save = async () => {
  const a = api();
  if (!a?.SaveMemory || saving.value || !dirty.value || overBudget.value) return;
  saving.value = true;
  error.value = '';
  hint.value = '';
  try {
    const file = await a.SaveMemory(props.convId, active.value, drafts[active.value]);
    if (snap.value) snap.value[active.value] = file;
    drafts[active.value] = file.content;
    hint.value = '已保存,下一轮对话即生效';
  } catch (e) {
    error.value = String((e as Error)?.message || e);
  } finally {
    saving.value = false;
  }
};

/* Esc 关闭:草稿有改动时按两次才关(第一次只提示),避免手滑丢改动 */
let escArmed = false;
const onKey = (e: KeyboardEvent) => {
  if (e.key !== 'Escape') return;
  if (dirty.value && !escArmed) {
    escArmed = true;
    hint.value = '有未保存的改动:再按一次 Esc 放弃改动并关闭,或先点保存/还原';
    return;
  }
  props.onClose();
};
onMounted(() => {
  void load();
  window.addEventListener('keydown', onKey);
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <div class="fixed inset-0 z-30" @click="onClose" />
  <div
    class="absolute right-0 top-full mt-1 z-40 w-[600px] max-w-[92vw] flex flex-col bg-bg border border-border rounded-lg shadow-[0_8px_28px_rgba(0,0,0,0.4)] overflow-hidden"
    role="dialog"
    aria-label="记忆"
  >
    <div class="flex-none flex items-center gap-1 px-2 py-1.5 border-b border-border">
      <button
        v-for="t in tabs"
        :key="t.scope"
        class="mem-tab"
        :class="t.scope === active ? 'is-active' : ''"
        :aria-pressed="t.scope === active"
        @click="switchTab(t.scope)"
      >
        {{ t.label }}
        <span
          v-if="snap && drafts[t.scope] !== snap[t.scope].content"
          class="ml-1 inline-block w-1.5 h-1.5 rounded-full align-middle"
          style="background: var(--status)"
          title="有未保存的改动"
        ></span>
      </button>
      <div class="flex-1"></div>
      <button
        class="w-6 h-6 rounded flex items-center justify-center text-text-secondary hover:bg-hover-overlay hover:text-text"
        title="关闭"
        aria-label="关闭记忆面板"
        @click="onClose"
      >
        ✕
      </button>
    </div>
    <div v-if="loadError" class="px-3 py-8 text-center text-[13px] text-text-secondary">{{ loadError }}</div>
    <template v-else>
      <div class="flex-none px-3 pt-2 text-[11px] text-text-secondary">
        <span class="truncate" :title="current?.path || ''">{{ current?.path || '—' }}</span>
      </div>
      <div class="px-3 py-2">
        <textarea
          v-model="draft"
          class="mem-area"
          spellcheck="false"
          placeholder="暂无记忆内容:每行一条,模型每一轮对话都会读到它"
          aria-label="记忆内容"
        ></textarea>
      </div>
      <div v-if="error" class="flex-none px-3 py-1.5 text-[11px] text-danger bg-[rgba(255,0,0,0.08)]">{{ error }}</div>
      <div v-else-if="hint" class="flex-none px-3 py-1.5 text-[11px] text-success">{{ hint }}</div>
      <div class="flex-none flex items-center gap-2 px-3 py-2 border-t border-border">
        <span class="text-[11px]" :class="overBudget ? 'text-danger' : 'text-text-secondary'">
          已用 {{ used }} / {{ budget }} 字节{{ overBudget ? '(超出上限,请精简后再保存)' : '' }}
        </span>
        <div class="flex-1"></div>
        <button class="mem-action" :disabled="!dirty || saving" title="丢弃改动,回到已保存的内容" @click="restore">还原</button>
        <button
          class="mem-action is-primary"
          :disabled="!dirty || saving || overBudget"
          title="保存后下一轮对话即生效"
          @click="save"
        >
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </div>
    </template>
  </div>
</template>

<style scoped>
/* tab:与顶栏按钮同款细边框轮廓,选中态用主色描边区分 */
.mem-tab {
  display: inline-flex;
  align-items: center;
  height: 26px;
  padding: 0 10px;
  border-radius: 4px;
  border: 1px solid transparent;
  font-size: 12px;
  color: var(--text-secondary);
  transition: background-color 0.15s, color 0.15s, border-color 0.15s;
}
.mem-tab:hover {
  background: var(--hover-overlay);
  color: var(--text);
}
.mem-tab.is-active {
  background: var(--hover-overlay);
  border-color: var(--border);
  color: var(--text);
}

/* 编辑区:等宽字体便于按行看条目,竖直可滚,不撑破面板 */
.mem-area {
  width: 100%;
  height: 260px;
  resize: vertical;
  padding: 8px 10px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--weak-card, rgba(127, 127, 127, 0.08));
  color: var(--text);
  font-family: ui-monospace, 'Cascadia Code', Consolas, 'Courier New', monospace;
  font-size: 12px;
  line-height: 1.6;
  outline: none;
}
.mem-area:focus {
  border-color: var(--status);
}

.mem-action {
  height: 26px;
  padding: 0 10px;
  border-radius: 4px;
  border: 1px solid var(--border);
  font-size: 12px;
  color: var(--text);
  background: transparent;
  transition: background-color 0.15s, color 0.15s, opacity 0.15s;
}
.mem-action:hover:not(:disabled) {
  background: var(--hover-overlay);
}
.mem-action:disabled {
  opacity: 0.45;
  cursor: default;
}
.mem-action.is-primary:not(:disabled) {
  border-color: var(--status);
  color: var(--status);
}
</style>
