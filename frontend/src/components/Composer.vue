<script setup lang="ts">
import { ref, computed, watch, onMounted } from 'vue';
import { THINKING_LEVELS, type ThinkingLevel } from '../types';
import { AttachIcon, ChevronDownIcon, ContextIcon, NavIcon, SendIcon, StopIcon } from './icons';

/** token 预估:每字折算系数 */
const TOKEN_PER_CHAR = 0.9;

const props = defineProps<{
  model: string;
  modelOptions: string[];
  thinking: ThinkingLevel;
  streaming: boolean;
  /** 最近一次模型返回的上下文 token 数(用于输入框 token 预估) */
  contextTokens: number;
  /** 发送消息快捷键模式:enter=回车 / ctrl=Ctrl+回车 / shift=Shift+回车 */
  sendShortcut: 'enter' | 'ctrl' | 'shift';
  onModelChange: (name: string) => void;
  onThinkingChange: (level: ThinkingLevel) => void;
  onOpenContext: () => void;
  /** 对话导航浮层开关 */
  onToggleNav: () => void;
  onSend: (text: string) => void;
  onStop: () => void;
  onAttach: () => void;
}>();

const text = ref('');
const taRef = ref<HTMLTextAreaElement | null>(null);

const trimmed = computed(() => text.value.trim());
const estTokens = computed(() => props.contextTokens + Math.round(trimmed.value.length * TOKEN_PER_CHAR));

/* 自动增高:上限 228px(10 行),与 CSS max-height 保持一致 */
watch(text, () => {
  const ta = taRef.value;
  if (!ta) return;
  ta.style.height = 'auto';
  ta.style.height = Math.min(ta.scrollHeight, 228) + 'px';
});

/* 打开应用时自动聚焦输入框 */
onMounted(() => {
  taRef.value?.focus();
});

const submit = () => {
  if (!trimmed.value) return;
  props.onSend(trimmed.value);
  text.value = '';
};

/** 按发送快捷键模式判断 Enter 是否触发发送;换行键始终是其余两个修饰键组合 */
const isSendEnter = (e: KeyboardEvent) => {
  const { ctrlKey, shiftKey } = e;
  if (props.sendShortcut === 'ctrl') return ctrlKey && !shiftKey;
  if (props.sendShortcut === 'shift') return !ctrlKey && shiftKey;
  return !ctrlKey && !shiftKey; // enter:裸回车发送
};

const sendHintText = computed(
  () =>
    props.sendShortcut === 'enter'
      ? 'Enter 发送 · Ctrl+Enter / Shift+Enter 换行'
      : props.sendShortcut === 'ctrl'
        ? 'Ctrl+Enter 发送 · Enter / Shift+Enter 换行'
        : 'Shift+Enter 发送 · Enter / Ctrl+Enter 换行'
);

const onKeyDown = (e: KeyboardEvent) => {
  if (e.key === 'Enter' && isSendEnter(e)) {
    e.preventDefault();
    submit();
  }
};
</script>

<template>
  <div class="composer-wrap">
    <div class="composer-tools">
      <span class="model-wrap">
        <select
          class="model-select"
          :value="model"
          @change="onModelChange(($event.target as HTMLSelectElement).value)"
          aria-label="选择模型"
        >
          <option v-if="modelOptions.length === 0" value="" disabled>
            未配置模型,请到设置添加
          </option>
          <option v-for="m in modelOptions" :key="m" :value="m">
            {{ m }}
          </option>
        </select>
        <ChevronDownIcon />
      </span>
      <span class="composer-meta" title="按下回车后,预计会消耗的token数量,不包括工具调用。">
        {{ trimmed.length > 0 ? `${trimmed.length} 字 · ` : '' }}本次预计 {{ estTokens }} token
      </span>
      <div class="spacer"></div>
      <button
        class="clear-ctx-btn"
        title="查看对话记录,点击跳转到对应消息"
        aria-label="对话导航"
        @click="onToggleNav"
      >
        <NavIcon />
        对话导航
      </button>
      <button
        class="clear-ctx-btn"
        title="管理发送给模型的上下文"
        aria-label="上下文管理"
        @click="onOpenContext"
      >
        <ContextIcon />
        上下文管理
      </button>
      <label
        class="thinking-switch"
        title="只对当前对话生效:选择该对话请求模型时的思考强度(是否展示思考内容由回复中是否存在思考过程决定;部分模型仅支持开关,强度档位会折叠为开/关)"
      >
        <select
          class="thinking-select"
          :value="thinking"
          @change="onThinkingChange(($event.target as HTMLSelectElement).value as ThinkingLevel)"
          aria-label="思考强度"
        >
          <option v-for="o in THINKING_LEVELS" :key="o.value" :value="o.value">{{ o.label }}</option>
        </select>
      </label>
    </div>
    <div class="composer">
      <button class="attach-btn" title="附加文件" aria-label="附加文件" @click="onAttach">
        <AttachIcon />
      </button>
      <div class="composer-input-wrap">
        <textarea
          ref="taRef"
          rows="1"
          placeholder="和喵喵聊聊想法,或粘贴一段文字让它帮你润色…"
          :value="text"
          @input="text = ($event.target as HTMLTextAreaElement).value"
          @keydown="onKeyDown"
        />
        <span class="composer-inner-hint" :class="{ hidden: text }">{{ sendHintText }}</span>
      </div>
      <button
        class="send-btn"
        :class="{ stop: streaming }"
        :aria-label="streaming ? '停止生成' : '发送消息'"
        :title="streaming ? '停止生成' : '发送'"
        :disabled="!streaming && !trimmed"
        @click="streaming ? onStop() : submit()"
      >
        <StopIcon v-if="streaming" />
        <SendIcon v-else />
      </button>
    </div>
  </div>
</template>
