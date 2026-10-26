<script setup lang="ts">
import { computed } from 'vue';
import type { ReplyStats } from '../types';
import { formatDuration } from '../utils/duration';

const props = defineProps<{
  stats: ReplyStats;
  /** 全文总字符数(正文 + 思考,用于计算输出速度) */
  totalChars: number;
}>();

const totalCache = computed(() => props.stats.cacheHitTokens + props.stats.cacheMissTokens);
const dtSec = computed(() => props.stats.totalMs / 1000);
</script>

<template>
  <span class="text-[10px] tracking-[0.02em] text-text-secondary select-none whitespace-nowrap overflow-hidden text-ellipsis">
    <span class="text-stat-in font-semibold">↑</span>{{ stats.promptTokens }} tok
    <span class="text-text-secondary"> · </span>
    <span class="text-stat-out font-semibold">↓</span>{{ stats.completionTokens }} tok
    <template v-if="totalCache > 0">
      <span class="text-text-secondary"> · </span>
      <span>缓存 {{ Math.round((stats.cacheHitTokens / totalCache) * 100) }}%</span>
    </template>
    <!-- 速度 = (思考文字 + 正文文字) ÷ 总时长(请求开始到结束,含思考时间) -->
    <template v-if="totalChars > 0 && dtSec > 0">
      <span class="text-text-secondary"> · </span>
      <span>{{ (totalChars / dtSec).toFixed(1) }} t/s</span>
    </template>
    <!-- 回复耗时:从用户发送消息到消息结束 -->
    <span class="text-text-secondary"> · </span>
    <span>耗时 {{ formatDuration(stats.totalMs, true) }}</span>
  </span>
</template>
