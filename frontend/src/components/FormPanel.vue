<script setup lang="ts">
import { reactive, ref, computed, watch } from 'vue';
import { BotIcon } from './icons';

export interface FormQuestion {
  id: string;
  title: string;
  type: 'single' | 'multi' | 'text';
  options?: string[];
  required?: boolean;
  placeholder?: string;
  /** 默认值:文本/单选取该值;多选可用逗号或顿号分隔多个选项 */
  default?: string;
}

export interface FormAsk {
  callId: string;
  title?: string;
  questions: FormQuestion[];
}

const props = defineProps<{
  form: FormAsk | null;
  /** 自动批准开启时的剩余自动跳过秒数(0 = 不显示倒计时) */
  countdown: number;
  onAnswer: (callId: string, answers: string) => void;
  onCancel: (callId: string) => void;
}>();

/** 倒计时展示文本(mm:ss) */
const countdownText = computed(() => {
  const s = Math.max(0, Math.floor(props.countdown || 0));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
});

/** 单选/输入框的回答(qid -> 值);多选单独存数组 */
const singleValues = reactive<Record<string, string>>({});
const multiValues = reactive<Record<string, string[]>>({});
/** 末尾自由输入框(始终提供,用户可补充任何说明) */
const extraText = ref('');

/** 多选默认值拆分:支持中英文逗号、顿号、分号 */
const splitDefaults = (s: string): string[] =>
  s
    .split(/[,，、;；]/)
    .map((x) => x.trim())
    .filter(Boolean);

/* 表单到达时重置回答(带默认值的项预填 default) */
watch(
  () => props.form,
  (f) => {
    for (const k of Object.keys(singleValues)) delete singleValues[k];
    for (const k of Object.keys(multiValues)) delete multiValues[k];
    extraText.value = '';
    if (f) {
      for (const q of f.questions) {
        const def = (q.default ?? '').trim();
        if (q.type === 'multi') {
          // 只保留确实存在于 options 里的默认项
          const opts = q.options ?? [];
          multiValues[q.id] = splitDefaults(def).filter((x) => opts.includes(x));
        } else {
          singleValues[q.id] = def;
        }
      }
    }
  },
  { immediate: true }
);

const toggleMulti = (qid: string, opt: string) => {
  const arr = multiValues[qid];
  if (!arr) return;
  const i = arr.indexOf(opt);
  if (i >= 0) arr.splice(i, 1);
  else arr.push(opt);
};

/** 必填问题总数与已填数,用于底部进度提示 */
const requiredStats = computed(() => {
  if (!props.form) return { total: 0, done: 0 };
  const req = props.form.questions.filter((q) => q.required);
  const done = req.filter((q) => {
    if (q.type === 'multi') return multiValues[q.id]?.length > 0;
    return (singleValues[q.id] ?? '').trim() !== '';
  }).length;
  return { total: req.length, done };
});

const canSubmit = computed(() => {
  if (!props.form) return false;
  return props.form.questions.every((q) => {
    if (!q.required) return true;
    if (q.type === 'multi') return multiValues[q.id]?.length > 0;
    return (singleValues[q.id] ?? '').trim() !== '';
  });
});

const submit = () => {
  if (!props.form || !canSubmit.value) return;
  const lines = props.form.questions.map((q) => {
    if (q.type === 'multi') {
      const arr = multiValues[q.id] ?? [];
      return `${q.title}：${arr.length ? arr.join('、') : '(未选择)'}`;
    }
    const s = singleValues[q.id] ?? '';
    return `${q.title}：${s.trim() || '(未填写)'}`;
  });
  const extra = extraText.value.trim();
  if (extra) lines.push(`补充说明：${extra}`);
  props.onAnswer(props.form.callId, lines.join('\n'));
};
</script>

<template>
  <div
    v-if="form"
    class="ask-card"
    role="dialog"
    aria-label="表单提问"
  >
    <!-- 头部:图标徽标 + 标题 + 等待状态 -->
    <div class="flex items-center gap-2.5">
      <span class="ask-badge"><BotIcon /></span>
      <div class="flex-1 min-w-0 flex flex-col gap-0.5">
        <span class="text-[13px] font-semibold text-text truncate">{{ form.title || '请补充信息' }}</span>
        <span class="flex items-center gap-1.5 text-[11.5px] text-text-secondary">
          <span class="ask-wait-dot" />已暂停生成,等待你的填写
        </span>
        <span v-if="countdown > 0" class="self-start ask-countdown">
          自动批准已开启 · {{ countdownText }} 后自动跳过
        </span>
      </div>
    </div>
    <!-- 问题列表 -->
    <div class="ask-questions scroll">
      <div v-for="q in form.questions" :key="q.id" class="ask-q">
        <span class="text-[12px] font-medium text-text leading-snug">
          {{ q.title }}<span v-if="q.required" class="text-status"> *</span>
        </span>
        <!-- 单选 -->
        <div v-if="q.type === 'single'" class="flex flex-col gap-1">
          <label v-for="opt in q.options" :key="opt" class="ask-opt">
            <input
              type="radio"
              :name="`ask-${q.id}`"
              :value="opt"
              v-model="singleValues[q.id]"
              class="ask-input"
            />
            <span class="text-[12px] text-text leading-snug">{{ opt }}</span>
          </label>
        </div>
        <!-- 多选 -->
        <div v-else-if="q.type === 'multi'" class="flex flex-col gap-1">
          <label v-for="opt in q.options" :key="opt" class="ask-opt">
            <input
              type="checkbox"
              :checked="multiValues[q.id]?.includes(opt)"
              @change="toggleMulti(q.id, opt)"
              class="ask-input"
            />
            <span class="text-[12px] text-text leading-snug">{{ opt }}</span>
          </label>
        </div>
        <!-- 输入框 -->
        <input
          v-else
          type="text"
          v-model="singleValues[q.id]"
          :placeholder="q.placeholder || ''"
          class="ask-text"
        />
      </div>
      <!-- 末尾自由输入框(始终提供):用户可补充任何没有被题目覆盖的信息 -->
      <div class="ask-q">
        <span class="text-[12px] font-medium text-text leading-snug">补充说明</span>
        <textarea
          v-model="extraText"
          rows="2"
          placeholder="可在此补充任何说明或未被问题覆盖的诉求(可选)"
          class="ask-text ask-extra"
        />
      </div>
    </div>
    <!-- 操作行:必填进度 + 取消/提交 -->
    <div class="flex items-center justify-between gap-2">
      <span class="text-[11px] text-text-secondary">
        <template v-if="requiredStats.total">必填 {{ requiredStats.done }}/{{ requiredStats.total }}</template>
        <template v-else>完成后提交即可继续</template>
      </span>
      <div class="flex items-center gap-2">
        <button class="btn-outline" @click="onCancel(form.callId)">取消</button>
        <button class="btn-primary" :disabled="!canSubmit" @click="submit">提交</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 表单卡片:与授权卡片同源(左侧强调竖条 + 柔和强调色渐变),保持视觉语言一致 */
.ask-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 14px 6px;
  padding: 10px 12px;
  border: 1px solid color-mix(in srgb, var(--accent) 40%, var(--border));
  border-left: 3px solid var(--accent);
  border-radius: 10px;
  background: linear-gradient(
    to right,
    color-mix(in srgb, var(--accent) 8%, var(--bg)),
    var(--bg) 55%
  );
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.18);
  animation: ask-slide 0.22s ease;
}
/* 图标徽标 */
.ask-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 8px;
  color: var(--text);
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
}
/* 等待呼吸点:与流式光标同源动画 */
.ask-wait-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warning);
  animation: ask-breathe 1.2s ease-in-out infinite;
}
/* 自动跳过倒计时胶囊:警示色,提示剩余时间 */
.ask-countdown {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 14%, transparent);
  border: 1px solid color-mix(in srgb, var(--warning) 30%, transparent);
}
/* 问题列表容器 */
.ask-questions {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 10px;
  border: 1px solid var(--border);
  border-radius: 7px;
  background: var(--weak-card);
  max-height: 260px;
  overflow-y: auto;
}
/* 单个问题块 */
.ask-q {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
/* 选项行:整行可点的浅色胶囊,悬停/选中高亮 */
.ask-opt {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 9px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: var(--bg);
  cursor: pointer;
  transition: background 0.12s ease, border-color 0.12s ease;
}
.ask-opt:hover {
  background: var(--hover-overlay);
  border-color: color-mix(in srgb, var(--accent) 35%, var(--border));
}
.ask-opt:has(input:checked) {
  border-color: color-mix(in srgb, var(--accent) 60%, var(--border));
  background: var(--active-bg);
}
/* 单选/多选控件:强调色着色 + 稍大更易点 */
.ask-input {
  flex: none;
  width: 14px;
  height: 14px;
  accent-color: var(--status);
  cursor: pointer;
}
/* 文本输入 */
.ask-text {
  height: 28px;
  padding: 0 9px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--bg);
  font-size: 12px;
  color: var(--text);
  outline: none;
  transition: border-color 0.12s ease;
}
.ask-text::placeholder {
  color: var(--text-secondary);
}
.ask-text:focus {
  border-color: var(--status);
}
/* 末尾自由输入框:多行、可纵向拉伸 */
.ask-extra {
  height: auto;
  min-height: 52px;
  padding: 6px 9px;
  line-height: 1.5;
  resize: vertical;
}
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
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}
</style>
