<script setup lang="ts">
import { ref } from 'vue';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';

defineProps<{
  /** 回合数(思考段数) */
  rounds: number;
  /** 工具调用总数 */
  toolCalls: number;
}>();

/** 执行过程折叠块(最终答案开始时把全部中间步骤合并,默认折叠) */
const open = ref(false);
</script>

<template>
  <StepCard class-name="process-collapse" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label>执行过程</template>
    <template #preview>
      共 <b>{{ rounds }}</b> 回合 · <b>{{ toolCalls }}</b> 次工具调用
    </template>
    <template #meta>{{ open ? '点击收起' : '点击展开查看' }}</template>
    <div class="process-steps"><slot /></div>
  </StepCard>
</template>
