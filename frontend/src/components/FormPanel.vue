<script setup lang="ts">
import { reactive, ref, computed, watch, nextTick, onMounted, onUnmounted } from 'vue';
import { BotIcon } from './icons';

/** 条件显示:父题(本表单中更靠前的题)选中 values 里任一值时,该题才出现 */
export interface FormShowIf {
  id: string;
  values: string[];
}

export interface FormQuestion {
  id: string;
  title: string;
  type: 'single' | 'multi' | 'text';
  options?: string[];
  required?: boolean;
  placeholder?: string;
  /** 默认值:文本/单选取该值;多选可用逗号或顿号分隔多个选项 */
  default?: string;
  /** 兼容字段:选择题一律自带「其他…」自由输入行(见 hasOther),模型传什么值都不影响界面 */
  allowOther?: boolean;
  showIf?: FormShowIf;
}

export interface FormAsk {
  callId: string;
  title?: string;
  questions: FormQuestion[];
}

/** 回传给 Go 端的结构化载荷(见 formanswers.go):每题带 id,模型可稳定解析 */
interface AnswerPayload {
  cancelled: boolean;
  answers: {
    id: string;
    title: string;
    type: string;
    required: boolean;
    /** 条件题未显示给用户 */
    skipped?: boolean;
    /** 选中项或输入内容;空数组 = 未填 */
    values: string[];
  }[];
  /** 末尾自由输入的补充说明 */
  note: string;
}

const props = defineProps<{
  form: FormAsk | null;
  /** 自动批准开启时的剩余自动跳过秒数(0 = 不显示倒计时) */
  countdown: number;
  onAnswer: (callId: string, answers: string) => void;
  onCancel: (callId: string, answers: string) => void;
  /** 用户在表单里开始操作(点击选项/输入文字/按键)→ 调用方据此停止自动跳过倒计时 */
  onInteract: (callId: string) => void;
}>();

/** 倒计时展示文本(mm:ss) */
const countdownText = computed(() => {
  const s = Math.max(0, Math.floor(props.countdown || 0));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
});

/** 单选/文本的回答(qid -> 值);多选单独存数组;「其他」单独标记 + 文本 */
const singleValues = reactive<Record<string, string>>({});
const multiValues = reactive<Record<string, string[]>>({});
const otherChecked = reactive<Record<string, boolean>>({});
const otherText = reactive<Record<string, string>>({});
/** 末尾自由输入框(始终提供,用户可补充任何说明) */
const extraText = ref('');
/** 已折叠(标题栏点击收起) */
const collapsed = ref(false);
/** 必填未填的题(qid -> true),提交时标红并抖动 */
const invalid = reactive<Record<string, boolean>>({});
/** 底部一次性提示(必填未填 / 已提交) */
const hint = ref('');
const hintWarn = ref(false);
let hintTimer: number | undefined;
/** 用户是否已在本表单里操作过(首次操作时通知外部停止自动跳过计时) */
let userInteracted = false;
const panelEl = ref<HTMLElement | null>(null);

/** 多选默认值拆分:支持中英文逗号、顿号、分号 */
const splitDefaults = (s: string): string[] =>
  s
    .split(/[,，、;；]/)
    .map((x) => x.trim())
    .filter(Boolean);

/* ============ 答案草稿按「表单实例」(callId)保留 ============
 * 多对话可各自挂着一张待填表单(并发流式),用户切来切去时已填内容必须各自保留:
 * 切到别的对话时 props.form 变 null、切回来又变回原对象,旧实现每次引用变化都无条件
 * 重置,已填答案全部丢失。改为按 callId 存草稿快照,只有 callId 真正变化(换了一张表单)
 * 才重置,并在回到旧表单时回填该实例的草稿。 */
interface FormDraft {
  single: Record<string, string>;
  multi: Record<string, string[]>;
  other: Record<string, boolean>;
  otherText: Record<string, string>;
  extra: string;
  collapsed: boolean;
  userInteracted: boolean;
}
/** callId → 已填草稿(只保留最近 MAX_FORM_DRAFTS 张,长进程里不无限增长) */
const drafts = new Map<string, FormDraft>();
const MAX_FORM_DRAFTS = 16;
/** 当前面板正在展示的表单 callId(空 = 当前没有表单) */
let activeCallId = '';

/** 清空全部回答状态(重置/回填前统一走这里) */
const resetAnswerState = (): void => {
  for (const k of Object.keys(singleValues)) delete singleValues[k];
  for (const k of Object.keys(multiValues)) delete multiValues[k];
  for (const k of Object.keys(otherChecked)) delete otherChecked[k];
  for (const k of Object.keys(otherText)) delete otherText[k];
  for (const k of Object.keys(invalid)) delete invalid[k];
  extraText.value = '';
  hint.value = '';
};

/** 把当前填写内容存为该表单的草稿(切走前调用) */
const saveDraft = (): void => {
  if (!activeCallId) return;
  drafts.set(activeCallId, {
    single: { ...singleValues },
    multi: Object.fromEntries(Object.entries(multiValues).map(([k, v]) => [k, [...v]])),
    other: { ...otherChecked },
    otherText: { ...otherText },
    extra: extraText.value,
    collapsed: collapsed.value,
    userInteracted,
  });
  /* 超出上限时丢掉最久之前的草稿(Map 按插入顺序迭代) */
  while (drafts.size > MAX_FORM_DRAFTS) {
    const oldest = drafts.keys().next().value;
    if (oldest === undefined) break;
    drafts.delete(oldest);
  }
};

/** 回填某张表单的草稿 */
const restoreDraft = (d: FormDraft): void => {
  resetAnswerState();
  for (const [k, v] of Object.entries(d.single)) singleValues[k] = v;
  for (const [k, v] of Object.entries(d.multi)) multiValues[k] = [...v];
  for (const [k, v] of Object.entries(d.other)) otherChecked[k] = v;
  for (const [k, v] of Object.entries(d.otherText)) otherText[k] = v;
  extraText.value = d.extra;
  collapsed.value = d.collapsed;
  userInteracted = d.userInteracted;
};

/** 表单首次出现:按默认值预填(带默认值的项取 default) */
const fillDefaults = (f: FormAsk): void => {
  resetAnswerState();
  collapsed.value = false;
  userInteracted = false;
  for (const q of f.questions) {
    const def = (q.default ?? '').trim();
    if (q.type === 'multi') {
      // 只保留确实存在于 options 里的默认项
      const opts = q.options ?? [];
      multiValues[q.id] = splitDefaults(def).filter((x) => opts.includes(x));
    } else {
      singleValues[q.id] = def;
    }
    otherChecked[q.id] = false;
    otherText[q.id] = '';
  }
};

/* 只在 callId 变化时切换表单状态(props.form 因切对话变成 null/变回原对象不算换表单) */
watch(
  () => props.form?.callId ?? '',
  (callId) => {
    if (callId === activeCallId) return;
    saveDraft();
    activeCallId = callId;
    if (!callId || !props.form) {
      /* 只是切走了:保留填写状态,切回来时由 restoreDraft 恢复 */
      for (const k of Object.keys(invalid)) delete invalid[k];
      hint.value = '';
      return;
    }
    const d = drafts.get(callId);
    if (d) restoreDraft(d);
    else fillDefaults(props.form);
  },
  { immediate: true }
);

/* ---------------- 条件题(showIf) ---------------- */

/** 选择题(single/multi)一律提供「其他…」自由输入:模型给的选项常常不可靠,
 *  用户必须能直接写自己的答案——不取决于模型是否传 allowOther */
const hasOther = (q: FormQuestion): boolean => q.type === 'single' || q.type === 'multi';

/** 某题当前的值(多选返回多值;「其他」勾选时并入自定义文本) */
const valuesOf = (qid: string): string[] => {
  const q = props.form?.questions.find((x) => x.id === qid);
  if (!q) return [];
  const other = (otherText[qid] ?? '').trim();
  if (q.type === 'multi') {
    const arr = [...(multiValues[qid] ?? [])];
    if (hasOther(q) && otherChecked[qid] && other) arr.push(other);
    return arr;
  }
  if (hasOther(q) && otherChecked[qid]) return other ? [other] : [];
  const v = (singleValues[qid] ?? '').trim();
  return v ? [v] : [];
};

/** 该题是否展示(条件不满足则整题隐藏,不计必填、提交时标记 skipped) */
const isVisible = (q: FormQuestion): boolean => {
  if (!q.showIf) return true;
  const vals = valuesOf(q.showIf.id);
  return q.showIf.values.some((v) => vals.includes(v));
};

/** 该题是否已有内容 */
const isAnswered = (q: FormQuestion): boolean => {
  if (q.type === 'multi') {
    return (
      (multiValues[q.id]?.length ?? 0) > 0 ||
      (hasOther(q) && otherChecked[q.id] === true && (otherText[q.id] ?? '').trim() !== '')
    );
  }
  if (q.type === 'text') return (singleValues[q.id] ?? '').trim() !== '';
  if (hasOther(q) && otherChecked[q.id] === true) return (otherText[q.id] ?? '').trim() !== '';
  return (singleValues[q.id] ?? '').trim() !== '';
};

/* ---------------- 选项交互 ---------------- */

const clearInvalid = (q: FormQuestion) => {
  if (invalid[q.id]) delete invalid[q.id];
  if (hint.value) hint.value = '';
};

const pickSingle = (q: FormQuestion, opt: string) => {
  singleValues[q.id] = opt;
  otherChecked[q.id] = false;
  clearInvalid(q);
};

/** 勾选「其他…」:单选清空原选择,多选保持已勾选的普通选项;
 *  勾上后直接把光标放进自由输入框(用户点它就是要自己写答案) */
const pickOther = (q: FormQuestion) => {
  otherChecked[q.id] = otherChecked[q.id] !== true;
  if (q.type === 'single') singleValues[q.id] = '';
  clearInvalid(q);
  if (otherChecked[q.id]) {
    nextTick(() => {
      panelEl.value?.querySelector<HTMLInputElement>(`input[data-other-for="${q.id}"]`)?.focus();
    });
  }
};

const toggleMulti = (qid: string, opt: string) => {
  const arr = multiValues[qid] ?? (multiValues[qid] = []);
  const i = arr.indexOf(opt);
  if (i >= 0) arr.splice(i, 1);
  else arr.push(opt);
  const q = props.form?.questions.find((x) => x.id === qid);
  if (q) clearInvalid(q);
};

/** 清空某题的回答(非必填题的「清除」入口) */
const clearQuestion = (q: FormQuestion) => {
  singleValues[q.id] = '';
  multiValues[q.id] = [];
  otherChecked[q.id] = false;
  otherText[q.id] = '';
  clearInvalid(q);
};

/* ---------------- 进度与提交 ---------------- */

const visibleQuestions = computed<FormQuestion[]>(() => (props.form?.questions ?? []).filter((q) => isVisible(q)));

const stats = computed(() => {
  const qs = visibleQuestions.value;
  const req = qs.filter((q) => q.required);
  const done = req.filter(isAnswered).length;
  const answered = qs.filter(isAnswered).length;
  return { total: qs.length, req: req.length, done, answered };
});

const progressText = computed(() => {
  const s = stats.value;
  const base = s.req ? `必填 ${s.done}/${s.req} 已完成` : '无必填项';
  return `${base} · ${s.total - s.answered} 项待答`;
});

const typeLabel = (t: FormQuestion['type']) => (t === 'single' ? '单选' : t === 'multi' ? '多选' : '文本');

/** A/B/C… 选项序号 */
const optKey = (i: number): string => (i < 26 ? String.fromCharCode(65 + i) : String(i + 1));

/** 题干序号(只对可见题编号) */
const qIndex = (q: FormQuestion): number => visibleQuestions.value.indexOf(q) + 1;

const showHint = (text: string, warn = false) => {
  hint.value = text;
  hintWarn.value = warn;
  if (hintTimer !== undefined) window.clearTimeout(hintTimer);
  hintTimer = window.setTimeout(() => {
    hint.value = '';
  }, 2600);
};

/** 组装结构化回传载荷 */
const buildPayload = (cancelled: boolean): string => {
  const questions = props.form?.questions ?? [];
  const payload: AnswerPayload = {
    cancelled,
    answers: questions.map((q) => {
      const base = { id: q.id, title: q.title, type: q.type, required: !!q.required };
      if (!isVisible(q)) return { ...base, skipped: true, values: [] as string[] };
      return { ...base, values: valuesOf(q.id) };
    }),
    note: extraText.value.trim(),
  };
  return JSON.stringify(payload);
};

const submit = () => {
  if (!props.form) return;
  const miss = visibleQuestions.value.filter((q) => q.required && !isAnswered(q));
  if (miss.length) {
    for (const q of miss) invalid[q.id] = true;
    if (collapsed.value) collapsed.value = false;
    showHint(`还有 ${miss.length} 个必填项没有回答`, true);
    nextTick(() => {
      panelEl.value?.querySelector<HTMLElement>('.ask-q.invalid')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    });
    return;
  }
  const callId = props.form.callId;
  const payload = buildPayload(false);
  /* 已提交:丢弃该表单草稿;先把 activeCallId 归零,避免随后的 form=null 又把草稿存回去 */
  drafts.delete(callId);
  activeCallId = '';
  props.onAnswer(callId, payload);
};

/** 取消:把已填内容一并回传(标记 cancelled),模型据此知道哪些只是「填了但未确认」 */
const cancel = () => {
  if (!props.form) return;
  const callId = props.form.callId;
  const payload = buildPayload(true);
  drafts.delete(callId);
  activeCallId = '';
  props.onCancel(callId, payload);
};

const toggleCollapse = () => {
  collapsed.value = !collapsed.value;
};

/** 用户一旦在面板里操作(点击/输入/按键),通知外部停止该表单的自动跳过计时;
 *  只在首次操作时通知一次,后续输入不重复触发 */
const notifyInteract = () => {
  if (userInteracted || !props.form) return;
  userInteracted = true;
  props.onInteract(props.form.callId);
};

/* 快捷键:Ctrl/⌘ + Enter 提交,Esc 取消(仅在焦点位于面板内时生效) */
const onKeydown = (e: KeyboardEvent) => {
  if (!props.form) return;
  const el = panelEl.value;
  if (!el || !el.contains(document.activeElement)) return;
  if (e.key === 'Escape') {
    e.preventDefault();
    cancel();
  } else if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
    e.preventDefault();
    submit();
  }
};
onMounted(() => window.addEventListener('keydown', onKeydown));
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown);
  if (hintTimer !== undefined) window.clearTimeout(hintTimer);
});
</script>

<template>
  <div
    v-if="form"
    ref="panelEl"
    class="ask-wrap"
    @pointerdown="notifyInteract"
    @keydown="notifyInteract"
    @input="notifyInteract"
  >
    <div class="ask-card" :class="{ collapsed }" role="dialog" aria-label="表单提问">
      <!-- ============ 标题栏:点击收起 / 展开 ============ -->
      <div class="ask-head" @click="toggleCollapse">
        <span class="ask-badge"><BotIcon /></span>
        <div class="ask-head-main">
          <span class="ask-title">{{ form.title || '请补充信息' }}</span>
          <span class="ask-sub">
            <i class="ask-dot" />已暂停生成,等待你的填写
          </span>
        </div>
        <div class="ask-chips">
          <span v-if="collapsed" class="chip">{{ progressText }}</span>
          <span v-if="countdown > 0" class="chip chip-warn">
            自动批准已开启 · {{ countdownText }} 后自动跳过
          </span>
          <button
            class="ask-toggle"
            :aria-expanded="!collapsed ? 'true' : 'false'"
            :title="collapsed ? '展开' : '收起'"
            @click.stop="toggleCollapse"
          >
            <svg width="11" height="11" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.6">
              <path d="M2.5 4.4 6 7.9l3.5-3.5" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>
        </div>
      </div>

      <!-- 折叠态底部进度线 -->
      <div class="ask-bar"><i :style="{ width: `${stats.total ? (stats.answered / stats.total) * 100 : 0}%` }" /></div>

      <!-- ============ 主体:问题列表 ============ -->
      <div class="ask-body">
        <div class="ask-body-inner">
          <div class="ask-questions scroll">
            <div
              v-for="q in form.questions"
              v-show="isVisible(q)"
              :key="q.id"
              class="ask-q"
              :class="{ invalid: invalid[q.id], shake: invalid[q.id] }"
            >
              <div class="q-head">
                <span class="q-num">{{ qIndex(q) }}</span>
                <span class="q-title">{{ q.title }}<span v-if="q.required" class="star">*</span></span>
                <span v-if="q.required" class="tag tag-req">必填</span>
                <span class="tag">{{ typeLabel(q.type) }}</span>
                <span v-if="q.showIf" class="tag">条件</span>
                <button
                  v-if="!q.required && isAnswered(q)"
                  class="q-clear"
                  title="清空此题回答"
                  @click="clearQuestion(q)"
                >
                  清除
                </button>
              </div>

              <!-- 单选 -->
              <div v-if="q.type === 'single'" class="opts">
                <label v-for="(opt, i) in q.options" :key="opt" class="opt">
                  <input
                    type="radio"
                    :name="`ask-${q.id}`"
                    class="sr"
                    :checked="!otherChecked[q.id] && singleValues[q.id] === opt"
                    @change="pickSingle(q, opt)"
                  />
                  <span class="mark" />
                  <span class="okey">{{ optKey(i) }}</span>
                  <span class="olabel">{{ opt }}</span>
                </label>
                <label v-if="hasOther(q)" class="opt">
                  <input
                    type="radio"
                    :name="`ask-${q.id}`"
                    class="sr"
                    :checked="otherChecked[q.id]"
                    @change="pickOther(q)"
                  />
                  <span class="mark" />
                  <span class="okey">{{ optKey((q.options || []).length) }}</span>
                  <span class="olabel olabel-other">其他…</span>
                </label>
              </div>

              <!-- 多选 -->
              <div v-else-if="q.type === 'multi'" class="opts">
                <label v-for="(opt, i) in q.options" :key="opt" class="opt">
                  <input
                    type="checkbox"
                    class="sr"
                    :checked="multiValues[q.id]?.includes(opt)"
                    @change="toggleMulti(q.id, opt)"
                  />
                  <span class="mark mark-box">
                    <svg viewBox="0 0 12 12"><path d="M2.4 6.3 4.8 8.7 9.6 3.5" /></svg>
                  </span>
                  <span class="okey">{{ optKey(i) }}</span>
                  <span class="olabel">{{ opt }}</span>
                </label>
                <label v-if="hasOther(q)" class="opt">
                  <input type="checkbox" class="sr" :checked="otherChecked[q.id]" @change="pickOther(q)" />
                  <span class="mark mark-box">
                    <svg viewBox="0 0 12 12"><path d="M2.4 6.3 4.8 8.7 9.6 3.5" /></svg>
                  </span>
                  <span class="okey">{{ optKey((q.options || []).length) }}</span>
                  <span class="olabel olabel-other">其他…</span>
                </label>
              </div>

              <!-- 「其他」自由输入 -->
              <input
                v-if="hasOther(q) && otherChecked[q.id]"
                v-model="otherText[q.id]"
                :data-other-for="q.id"
                type="text"
                class="ask-text"
                placeholder="填写你自己的答案(不限于上面的选项)"
                @input="clearInvalid(q)"
              />

              <!-- 文本题 -->
              <div v-if="q.type === 'text'" class="field">
                <input
                  v-model="singleValues[q.id]"
                  type="text"
                  class="field-input"
                  :placeholder="q.placeholder || '请填写'"
                  @input="clearInvalid(q)"
                />
                <span class="counter">{{ (singleValues[q.id] || '').length }}</span>
              </div>

              <div v-if="invalid[q.id]" class="q-err">
                {{ q.type === 'text' ? '此项为必填,请填写后再提交' : '此项为必填,请选择后再提交' }}
              </div>
            </div>

            <!-- 末尾自由输入框(始终提供):用户可补充任何没有被题目覆盖的信息 -->
            <div class="ask-q ask-extra-q">
              <div class="q-head">
                <span class="q-title">补充说明</span>
                <span class="tag">可选</span>
              </div>
              <textarea
                v-model="extraText"
                rows="2"
                class="ask-text ask-extra"
                placeholder="可在此补充任何说明或未被问题覆盖的诉求(可选)"
              />
            </div>
          </div>

          <!-- ============ 底部:进度段 + 快捷键 + 取消/提交 ============ -->
          <div class="ask-foot">
            <div class="segs">
              <i
                v-for="q in visibleQuestions"
                :key="`seg-${q.id}`"
                :class="{ req: q.required, filled: isAnswered(q) }"
              />
            </div>
            <span class="foot-count">
              必填 <b>{{ stats.done }}</b>/{{ stats.req }} 已完成
            </span>
            <span v-if="hint" class="foot-hint" :class="{ warn: hintWarn }">{{ hint }}</span>
            <div class="foot-right">
              <span class="kbd-hint"><kbd>Ctrl</kbd>+<kbd>↵</kbd> 提交</span>
              <button class="ask-btn" @click="cancel">取消</button>
              <button class="ask-btn primary" @click="submit">提交</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* ============ 容器 ============ */
.ask-wrap {
  margin: 0 14px 6px;
}
.ask-card {
  position: relative;
  display: flex;
  flex-direction: column;
  border: 1px solid color-mix(in srgb, var(--status) 40%, var(--border));
  border-radius: var(--card-radius);
  background: var(--bg);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.22);
  overflow: hidden;
  animation: ask-slide 0.22s var(--ease-out-soft);
}

/* ============ 标题栏 ============ */
.ask-head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 9px 12px;
  background: var(--weak-card);
  border-bottom: 1px solid var(--border);
  cursor: pointer;
  user-select: none;
  transition: background 0.16s ease, border-color 0.24s ease;
}
.ask-head:hover {
  background: var(--hover-overlay);
}
.ask-card.collapsed .ask-head {
  border-bottom-color: transparent;
}
.ask-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: var(--ctrl-radius);
  color: var(--status);
  background: color-mix(in srgb, var(--status) 16%, transparent);
  border: 1px solid color-mix(in srgb, var(--status) 34%, transparent);
}
.ask-head-main {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  flex: 1;
}
.ask-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text);
  line-height: 1.35;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ask-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--text-secondary);
  line-height: 1.3;
}
.ask-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warning);
  animation: ask-breathe 1.2s ease-in-out infinite;
}
.ask-chips {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
  margin-left: auto;
}
.chip {
  font-size: 10.5px;
  letter-spacing: 0.02em;
  color: var(--text-secondary);
  border: 1px solid var(--border);
  border-radius: 999px;
  padding: 2px 7px;
  background: var(--weak-card);
  white-space: nowrap;
}
.chip-warn {
  color: var(--warning);
  border-color: color-mix(in srgb, var(--warning) 34%, transparent);
  background: color-mix(in srgb, var(--warning) 14%, transparent);
}
.ask-toggle {
  flex: none;
  width: 22px;
  height: 22px;
  display: grid;
  place-items: center;
  border: none;
  border-radius: var(--ctrl-radius);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: background 0.14s ease, color 0.14s ease;
}
.ask-toggle:hover {
  background: var(--hover-overlay-strong);
  color: var(--text);
}
.ask-toggle svg {
  transition: transform 0.3s var(--ease-out-soft);
}
.ask-card.collapsed .ask-toggle svg {
  transform: rotate(-90deg);
}

/* 折叠态底部进度线 */
.ask-bar {
  height: 2px;
  background: color-mix(in srgb, var(--border) 60%, transparent);
  opacity: 0;
  transition: opacity 0.24s ease;
}
.ask-card.collapsed .ask-bar {
  opacity: 1;
}
.ask-bar i {
  display: block;
  height: 100%;
  background: var(--status);
  transition: width 0.34s var(--ease-out-soft);
}

/* ============ 折叠动画:grid-template-rows 0fr ↔ 1fr ============ */
.ask-body {
  display: grid;
  grid-template-rows: 1fr;
  transition: grid-template-rows 0.32s var(--ease-out-soft), opacity 0.2s ease;
}
.ask-card.collapsed .ask-body {
  grid-template-rows: 0fr;
  opacity: 0;
}
.ask-body-inner {
  overflow: hidden;
  min-height: 0;
}

/* ============ 问题列表 ============ */
.ask-questions {
  display: flex;
  flex-direction: column;
  gap: 12px;
  /* 面板悬在输入框上方,高度受限:超出后内部滚动(而不是把输入区挤出视口) */
  max-height: min(46vh, 420px);
  overflow-y: auto;
  padding: 12px;
}
.ask-q {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-bottom: 10px;
  border-bottom: 1px dashed color-mix(in srgb, var(--border) 70%, transparent);
}
.ask-q:last-child {
  border-bottom: none;
  padding-bottom: 0;
}
.q-head {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
}
.q-num {
  flex: none;
  font-size: 12px;
  font-weight: 600;
  color: var(--status);
  font-variant-numeric: tabular-nums;
}
.q-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text);
  line-height: 1.4;
}
.star {
  color: var(--warning);
  margin-left: 2px;
}
.tag {
  font-size: 9.5px;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--text-secondary);
  border: 1px solid var(--border);
  border-radius: var(--xs-radius);
  padding: 0 5px;
  line-height: 1.6;
}
.tag-req {
  color: var(--status);
  border-color: color-mix(in srgb, var(--status) 45%, transparent);
  background: color-mix(in srgb, var(--status) 12%, transparent);
}
.q-clear {
  margin-left: auto;
  border: none;
  background: transparent;
  font-size: 10.5px;
  color: var(--text-secondary);
  cursor: pointer;
  padding: 1px 4px;
  border-radius: var(--xs-radius);
  transition: background 0.14s ease, color 0.14s ease;
}
.q-clear:hover {
  background: var(--hover-overlay);
  color: var(--error);
}

/* ============ 选项 ============ */
.opts {
  border: 1px solid var(--border);
  border-radius: var(--ctrl-radius);
  overflow: hidden;
  background: var(--bg);
}
.opt {
  position: relative;
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 6px 10px;
  cursor: pointer;
  border-top: 1px solid color-mix(in srgb, var(--border) 65%, transparent);
  transition: background 0.13s ease;
}
.opt:first-child {
  border-top: none;
}
.opt:hover {
  background: var(--hover-overlay);
}
.sr {
  position: absolute;
  width: 0;
  height: 0;
  opacity: 0;
  pointer-events: none;
}
/* 自定义单选圆点 */
.mark {
  position: relative;
  flex: none;
  width: 13px;
  height: 13px;
  border-radius: 50%;
  border: 1px solid var(--border);
  background: var(--bg);
  transition: border-color 0.14s ease, background 0.14s ease;
}
.mark::after {
  content: '';
  position: absolute;
  inset: 2.5px;
  border-radius: 50%;
  background: var(--status);
  transform: scale(0);
  transition: transform 0.16s var(--ease-out-soft);
}
.opt:has(input:checked) .mark {
  border-color: var(--status);
}
.opt:has(input:checked) .mark::after {
  transform: scale(1);
}
/* 自定义多选方块 */
.mark-box {
  border-radius: var(--xs-radius);
}
.mark-box::after {
  display: none;
}
.mark-box svg {
  position: absolute;
  inset: 0;
  margin: auto;
  width: 9px;
  height: 9px;
  fill: none;
  stroke: var(--bg);
  stroke-width: 2.2;
  stroke-linecap: round;
  stroke-linejoin: round;
  stroke-dasharray: 16;
  stroke-dashoffset: 16;
  transition: stroke-dashoffset 0.2s ease 0.04s;
}
.opt:has(input:checked) .mark-box {
  background: var(--status);
  border-color: var(--status);
}
.opt:has(input:checked) .mark-box svg {
  stroke-dashoffset: 0;
}
.opt:has(input:checked) {
  background: var(--active-bg);
}
.opt:has(input:focus-visible) .mark {
  outline: 2px solid var(--status);
  outline-offset: 2px;
}
.okey {
  flex: none;
  width: 12px;
  font-size: 10px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}
.opt:has(input:checked) .okey {
  color: var(--status);
}
.olabel {
  font-size: 12px;
  line-height: 1.45;
  color: var(--text);
  word-break: break-word;
}
.olabel-other {
  color: var(--text-secondary);
  font-style: italic;
}

/* ============ 输入 ============ */
.ask-text {
  width: 100%;
  padding: 6px 9px;
  border: 1px solid var(--border);
  border-radius: var(--ctrl-radius);
  background: var(--bg);
  font-size: 12px;
  color: var(--text);
  outline: none;
  transition: border-color 0.14s ease, box-shadow 0.14s ease;
}
.ask-text::placeholder {
  color: var(--text-secondary);
}
.ask-text:focus {
  border-color: var(--status);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--status) 22%, transparent);
}
.ask-extra {
  min-height: 50px;
  line-height: 1.5;
  resize: vertical;
}
.field {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 0 9px;
  border: 1px solid var(--border);
  border-radius: var(--ctrl-radius);
  background: var(--bg);
  transition: border-color 0.14s ease, box-shadow 0.14s ease;
}
.field:focus-within {
  border-color: var(--status);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--status) 22%, transparent);
}
.field-input {
  flex: 1;
  min-width: 0;
  padding: 7px 0;
  border: none;
  background: transparent;
  font-size: 12px;
  color: var(--text);
  outline: none;
}
.field-input::placeholder {
  color: var(--text-secondary);
}
.counter {
  flex: none;
  font-size: 10px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}

/* ============ 校验 ============ */
.q-err {
  font-size: 10.5px;
  color: var(--error);
}
.ask-q.invalid .q-num,
.ask-q.invalid .q-title {
  color: var(--error);
}
.ask-q.invalid .opts,
.ask-q.invalid .field {
  border-color: color-mix(in srgb, var(--error) 60%, var(--border));
}
.ask-q.shake {
  animation: ask-shake 0.4s cubic-bezier(0.36, 0.07, 0.19, 0.97) both;
}

/* ============ 底部 ============ */
.ask-foot {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  padding: 8px 12px;
  border-top: 1px solid var(--border);
  background: var(--weak-card);
}
.segs {
  display: flex;
  gap: 3px;
}
.segs i {
  width: 14px;
  height: 3px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--border) 80%, transparent);
  transition: background 0.2s ease;
}
.segs i.req {
  background: color-mix(in srgb, var(--status) 32%, transparent);
}
.segs i.filled {
  background: var(--status);
}
.foot-count {
  font-size: 10.5px;
  color: var(--text-secondary);
}
.foot-count b {
  color: var(--text);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.foot-hint {
  font-size: 10.5px;
  color: var(--text-secondary);
}
.foot-hint.warn {
  color: var(--warning);
}
.foot-right {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: 8px;
}
.kbd-hint {
  font-size: 9.5px;
  color: var(--text-secondary);
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.kbd-hint kbd {
  font-family: inherit;
  font-size: 9.5px;
  padding: 0 4px;
  border: 1px solid var(--border);
  border-radius: var(--xs-radius);
  background: var(--weak-card);
}
.ask-btn {
  flex: none;
  height: 26px;
  padding: 0 11px;
  border-radius: var(--ctrl-radius);
  border: 1px solid var(--border);
  background: transparent;
  color: var(--text);
  font-size: 12px;
  cursor: pointer;
  transition: background 0.14s ease, border-color 0.14s ease, color 0.14s ease;
}
.ask-btn:hover {
  background: var(--hover-overlay);
  border-color: var(--active-border);
}
.ask-btn.primary {
  border-color: var(--status);
  background: var(--status);
  color: #fff;
}
.ask-btn.primary:hover {
  opacity: 0.9;
  background: var(--status);
}
.ask-extra-q .q-title {
  font-weight: 500;
}

/* ============ 动画 ============ */
@keyframes ask-slide {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
@keyframes ask-breathe {
  0%,
  100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}
@keyframes ask-shake {
  10%,
  90% {
    transform: translateX(-1px);
  }
  20%,
  80% {
    transform: translateX(2px);
  }
  30%,
  50%,
  70% {
    transform: translateX(-4px);
  }
  40%,
  60% {
    transform: translateX(4px);
  }
}

@media (prefers-reduced-motion: reduce) {
  .ask-card,
  .ask-dot,
  .ask-q.shake {
    animation: none !important;
  }
  .ask-body,
  .ask-bar i,
  .ask-toggle svg {
    transition: none !important;
  }
}
</style>
