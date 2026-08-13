<script setup lang="ts">
import { reactive, computed, watch } from 'vue';
import { BotIcon } from './icons';

export interface FormQuestion {
  id: string;
  title: string;
  type: 'single' | 'multi' | 'text';
  options?: string[];
  required?: boolean;
  placeholder?: string;
}

export interface FormAsk {
  callId: string;
  title?: string;
  questions: FormQuestion[];
}

const props = defineProps<{
  form: FormAsk | null;
  onAnswer: (callId: string, answers: string) => void;
  onCancel: (callId: string) => void;
}>();

/** 单选/输入框的回答(qid -> 值);多选单独存数组 */
const singleValues = reactive<Record<string, string>>({});
const multiValues = reactive<Record<string, string[]>>({});

/* 表单到达时重置回答 */
watch(
  () => props.form,
  (f) => {
    for (const k of Object.keys(singleValues)) delete singleValues[k];
    for (const k of Object.keys(multiValues)) delete multiValues[k];
    if (f) {
      for (const q of f.questions) {
        if (q.type === 'multi') multiValues[q.id] = [];
        else singleValues[q.id] = '';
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
  props.onAnswer(props.form.callId, lines.join('\n'));
};
</script>

<template>
  <div
    v-if="form"
    class="flex items-start gap-2.5 mx-3.5 mb-1.5 px-3 py-2.5 border rounded-lg bg-bg shadow-[0_6px_20px_rgba(0,0,0,0.25)] animate-[toolask-slide_0.22s_ease]"
    style="border-color: color-mix(in srgb, var(--accent) 45%, var(--border))"
    role="dialog"
    aria-label="表单提问"
  >
    <div class="flex-1 min-w-0 flex flex-col gap-2">
      <span class="flex items-center gap-1.5 text-[13px] font-semibold text-text">
        <BotIcon class="text-accent" /> {{ form.title || '请补充信息' }}
      </span>
      <span class="text-[11.5px] text-text-secondary">已暂停生成,等待你的填写</span>
      <div class="flex flex-col gap-2.5 px-2.5 py-2 bg-default border border-border rounded-md max-h-[260px] overflow-y-auto scroll">
        <div v-for="q in form.questions" :key="q.id" class="flex flex-col gap-1">
          <span class="text-[12px] font-medium text-text">
            {{ q.title }}<span v-if="q.required" class="text-status"> *</span>
          </span>
          <!-- 单选 -->
          <div v-if="q.type === 'single'" class="flex flex-col gap-1">
            <label v-for="opt in q.options" :key="opt" class="flex items-center gap-1.5 cursor-pointer">
              <input
                type="radio"
                :name="`ask-${q.id}`"
                :value="opt"
                v-model="singleValues[q.id]"
                class="accent-[var(--status)] cursor-pointer"
              />
              <span class="text-[12px] text-text">{{ opt }}</span>
            </label>
          </div>
          <!-- 多选 -->
          <div v-else-if="q.type === 'multi'" class="flex flex-col gap-1">
            <label v-for="opt in q.options" :key="opt" class="flex items-center gap-1.5 cursor-pointer">
              <input
                type="checkbox"
                :checked="multiValues[q.id]?.includes(opt)"
                @change="toggleMulti(q.id, opt)"
                class="accent-[var(--status)] cursor-pointer"
              />
              <span class="text-[12px] text-text">{{ opt }}</span>
            </label>
          </div>
          <!-- 输入框 -->
          <input
            v-else
            type="text"
            v-model="singleValues[q.id]"
            :placeholder="q.placeholder || ''"
            class="h-7 px-2 bg-default border border-border rounded text-[12px] text-text outline-none focus:border-status"
          />
        </div>
      </div>
    </div>
    <div class="flex-none flex flex-col gap-1.5 pt-0.5">
      <button class="btn-outline" @click="onCancel(form.callId)">取消</button>
      <button class="btn-primary" :disabled="!canSubmit" @click="submit">提交</button>
    </div>
  </div>
</template>
