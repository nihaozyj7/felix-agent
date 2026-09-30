<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import { ThinkIcon } from './icons';
import StepCard from './StepCard.vue';

const props = defineProps<{
  text: string;
  streaming: boolean;
  /** 完成后 meta 显示的分段信息(如「第 1/3 段」;空则显示「已输出」) */
  roundInfo?: string;
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
  /** 是否随流式自动展开(默认 true);false = 始终默认折叠(气泡内「思考」收成一行,点开才看) */
  autoExpand?: boolean;
}>();

/** 单行截断(步骤卡片头部摘要) */
function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n)}…` : s;
}

/* 流式中展开,播完(streaming=false)自动折叠;用户可手动点击头部切换。
 * autoExpand=false 时不随流式变化,始终默认折叠(用户点开才看思考正文)。 */
const open = ref(props.autoExpand === false ? false : props.streaming);
watch(
  () => props.streaming,
  (s) => {
    if (props.autoExpand === false) return;
    open.value = s;
  }
);

const lines = computed(() => props.text.split('\n'));
const bodyRef = ref<HTMLDivElement | null>(null);

/* 流式中内容区自动滚动到底部 */
watch(
  [() => props.text, () => props.streaming],
  () => {
    if (props.streaming && bodyRef.value) {
      bodyRef.value.scrollTop = bodyRef.value.scrollHeight;
    }
  },
  { flush: 'post' }
);
</script>

<template>
  <StepCard class-name="thought" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ThinkIcon /></template>
    <template #label>思考过程</template>
    <template v-if="text" #preview>{{ truncate(text, 30) }}</template>
    <template #meta>
      <span class="dot" :class="streaming ? 'running' : 'done'" />
      {{ streaming ? '思考中…' : roundInfo || '已思考' }}
    </template>
    <div class="thought-text" ref="bodyRef">
      <span v-for="(line, i) in lines" :key="i" class="think-line">
        {{ line }}
        <span v-if="streaming && i === lines.length - 1" class="stream-cursor" />
        <br v-if="i < lines.length - 1" />
      </span>
    </div>
  </StepCard>
</template>
