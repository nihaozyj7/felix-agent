<script setup lang="ts">
import { ref } from 'vue';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';

defineProps<{
  /** 回合数(思考段数) */
  rounds: number;
  /** 工具调用总数 */
  toolCalls: number;
  /** 工具循环进行中:头部改为「当前步骤 + 已用时长」,隐藏展开提示 */
  running?: boolean;
  /** 当前正在执行的一步描述(流式期间) */
  current?: string;
  /** 已用时长文本(流式期间) */
  elapsed?: string;
  /** 仅摘要模式:不渲染步骤内容,也不可展开(头部只留一行统计) */
  stepsHidden?: boolean;
}>();

/** 执行过程折叠块(最终答案开始时把全部中间步骤合并,默认折叠) */
const open = ref(false);
</script>

<template>
  <StepCard
    class-name="process-collapse"
    :open="open"
    :on-toggle="stepsHidden ? () => {} : () => (open = !open)"
    :no-toggle="stepsHidden"
  >
    <template #icon><ToolIcon /></template>
    <template #label>{{ running ? '执行中' : '执行过程' }}</template>
    <template #preview>
      <template v-if="running">{{ current || '正在执行…' }}</template>
      <template v-else>共 <b>{{ rounds }}</b> 回合 · <b>{{ toolCalls }}</b> 次工具调用</template>
    </template>
    <template #meta>
      <template v-if="running">
        <span class="dot running" />
        <span v-if="elapsed">{{ elapsed }}</span>
      </template>
      <template v-else-if="!stepsHidden">{{ open ? '点击收起' : '点击展开查看' }}</template>
    </template>
    <div v-if="!stepsHidden" class="process-steps"><slot /></div>
  </StepCard>
</template>
