/**
 * 记忆弹层(顶栏「记忆」按钮):查看与编辑工作区记忆(MEMORY.md)与全局记忆。
 *
 * 记忆每轮全量注入 system prompt,平时由模型侧的 memory 工具维护;本层给用户
 * 一个直接改同一份文件的门——保存后下一轮对话即生效(宿主每轮重新读盘组装
 * system prompt),不必重启对话或重新加载工作区。
 * 两个 tab 各自保留未保存的草稿,来回切换不丢。
 * 经 Portal 挂到 body:消息列表的 content-visibility 会改变 fixed 的参照系。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import Portal from './Portal.vue';
import { CloseIcon } from './icons';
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

/* 当前 tab 是否可编辑:没有对话 id(应用刚启动/未选对话)时后端给不出工作区记忆路径 */
const editable = computed(() => !!current.value?.path);

const load = async () => {
  // 三种失败原因分别给话,不再统一报「浏览器预览模式」——
  // 那句提示曾把「前端没有宿主」「exe 缺接口」「没有对话」混成一句,查不出到底哪一步不对。
  if (!window.go) {
    loadError.value = '浏览器预览模式(npm run dev)没有宿主,读不到记忆文件';
    return;
  }
  const a = api();
  if (!a?.GetMemories) {
    loadError.value = '桌面端没有记忆接口(前端与 exe 版本不一致),请完全退出应用后重新打开';
    return;
  }
  loadError.value = '';
  try {
    const s = await a.GetMemories(props.convId || '');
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
  closeArmed = false;
};

/** 丢弃草稿,回到该份记忆已保存的内容 */
const restore = () => {
  if (!current.value) return;
  drafts[active.value] = current.value.content;
  error.value = '';
  hint.value = '';
  closeArmed = false;
};

const save = async () => {
  const a = api();
  if (!a?.SaveMemory || saving.value || !dirty.value || overBudget.value || !editable.value) return;
  saving.value = true;
  error.value = '';
  hint.value = '';
  try {
    const file = await a.SaveMemory(props.convId || '', active.value, drafts[active.value]);
    if (snap.value) snap.value[active.value] = file;
    drafts[active.value] = file.content;
    hint.value = '已保存,下一轮对话即生效';
    closeArmed = false;
  } catch (e) {
    error.value = String((e as Error)?.message || e);
  } finally {
    saving.value = false;
  }
};

/* 关层保护:草稿有改动时按两次才关(第一次只提示),遮罩点击与 Esc 同一口径,避免手滑丢改动 */
let closeArmed = false;
const tryClose = () => {
  if (dirty.value && !closeArmed) {
    closeArmed = true;
    hint.value = '有未保存的改动:再点一次关闭(或按一次 Esc)放弃改动,或先点保存/还原';
    return;
  }
  props.onClose();
};

const onKey = (e: KeyboardEvent) => {
  if (e.key === 'Escape') tryClose();
};
onMounted(() => {
  void load();
  window.addEventListener('keydown', onKey);
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <Portal>
    <div class="overlay" @click="tryClose">
      <div
        class="dialog mem-dialog"
        style="width: min(820px, 92vw); height: min(78vh, 720px)"
        role="dialog"
        aria-label="记忆"
        @click.stop
      >
        <div class="dialog-head">
          <span class="mem-title"><span class="mono">MEMORY</span>记忆</span>
          <div class="mem-tabs" role="tablist" aria-label="记忆范围">
            <button
              v-for="t in tabs"
              :key="t.scope"
              class="mem-tab"
              :class="t.scope === active ? 'is-active' : ''"
              role="tab"
              :aria-selected="t.scope === active"
              @click="switchTab(t.scope)"
            >
              {{ t.label }}
              <span
                v-if="snap && drafts[t.scope] !== snap[t.scope].content"
                class="mem-dot"
                title="有未保存的改动"
              ></span>
            </button>
          </div>
          <button class="icon-btn" title="关闭" aria-label="关闭记忆面板" @click="tryClose">
            <CloseIcon />
          </button>
        </div>
        <div v-if="loadError" class="mem-empty">{{ loadError }}</div>
        <div v-else class="dialog-body">
          <div class="mem-path" :title="current?.path || ''">{{ current?.path || '—' }}</div>
          <div class="mem-edit">
            <textarea
              v-model="draft"
              class="mem-area"
              spellcheck="false"
              :disabled="!editable"
              :placeholder="
                editable
                  ? '暂无记忆内容:每行一条,模型每一轮对话都会读到它'
                  : '当前没有打开的对话,工作区记忆不可读写;切到「全局记忆」仍可编辑'
              "
              aria-label="记忆内容"
            ></textarea>
          </div>
          <div v-if="error" class="mem-note is-error">{{ error }}</div>
          <div v-else-if="hint" class="mem-note is-hint">{{ hint }}</div>
          <div v-else-if="!editable" class="mem-note">当前没有打开的对话,工作区记忆暂不可编辑。</div>
          <div class="mem-foot">
            <span class="mem-budget" :class="overBudget ? 'is-over' : ''">
              已用 {{ used }} / {{ budget }} 字节{{ overBudget ? '(超出上限,请精简后再保存)' : '' }}
            </span>
            <div class="flex-1"></div>
            <button
              class="mem-action"
              :disabled="!editable || !dirty || saving"
              title="丢弃改动,回到已保存的内容"
              @click="restore"
            >
              还原
            </button>
            <button
              class="mem-action is-primary"
              :disabled="!editable || !dirty || saving || overBudget"
              title="保存后下一轮对话即生效"
              @click="save"
            >
              {{ saving ? '保存中…' : '保存' }}
            </button>
          </div>
        </div>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
/* 标题:与设置弹层同款「英文小标 + 中文名」 */
.mem-title {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: 14px;
}
.mem-title .mono {
  font-size: 10px;
  letter-spacing: 0.08em;
  color: var(--status);
}

/* tab:与顶栏按钮同款细边框轮廓,选中态用主色描边区分 */
.mem-tabs {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-left: 14px;
}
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
.mem-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  margin-left: 5px;
  border-radius: 50%;
  vertical-align: middle;
  background: var(--status);
}

/* 路径行:单行省略,弹层变宽后仍不换行挤占编辑区 */
.mem-path {
  flex: none;
  padding: 8px 14px 0;
  font-size: 11px;
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 编辑区:等宽字体便于按行看条目;高度跟随弹层,不再需要手动 resize 拖拽 */
.mem-edit {
  flex: 1;
  min-height: 0;
  display: flex;
  padding: 8px 14px 10px;
}
.mem-area {
  flex: 1;
  width: 100%;
  resize: none;
  padding: 10px 12px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--weak-card, rgba(127, 127, 127, 0.08));
  color: var(--text);
  font-family: ui-monospace, 'Cascadia Code', Consolas, 'Courier New', monospace;
  font-size: 12.5px;
  line-height: 1.7;
  outline: none;
}
.mem-area:focus {
  border-color: var(--status);
}
.mem-area:disabled {
  opacity: 0.6;
  cursor: default;
}

.mem-note {
  flex: none;
  padding: 4px 14px 6px;
  font-size: 11px;
}
.mem-note.is-error {
  color: var(--danger, #e5484d);
}
.mem-note.is-hint {
  color: var(--success, #30a46c);
}

.mem-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 14px;
  border-top: 1px solid var(--border);
}
.mem-budget {
  font-size: 11px;
  color: var(--text-secondary);
}
.mem-budget.is-over {
  color: var(--danger, #e5484d);
}

.mem-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
  color: var(--text-secondary);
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
