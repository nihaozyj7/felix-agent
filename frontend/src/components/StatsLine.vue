<script setup lang="ts">
import { computed } from 'vue';
import type { ReplyStats } from '../types';
import { formatDuration } from '../utils/duration';

const props = defineProps<{
  stats: ReplyStats;
  /** 全文总字符数(正文 + 思考,用于计算输出速度) */
  totalChars: number;
}>();

const dtSec = computed(() => props.stats.totalMs / 1000);
</script>

<template>
  <!-- 气泡下方的完成统计:只留输出速度与耗时。
   * 上下行 token 与缓存命中率已移除(气泡操作区空间紧张,且底部状态栏已有同类信息),
   * 数据仍由后端提供,需要时可在状态栏查看。 -->
  <span class="text-[10px] tracking-[0.02em] text-text-secondary select-none whitespace-nowrap overflow-hidden text-ellipsis">
    <!-- 速度 = (思考文字 + 正文文字) ÷ 总时长(请求开始到结束,含思考时间) -->
    <template v-if="totalChars > 0 && dtSec > 0">
      <span>{{ (totalChars / dtSec).toFixed(1) }} t/s</span>
      <span class="text-text-secondary"> · </span>
    </template>
    <!-- 回复耗时:从用户发送消息到消息结束 -->
    <span>耗时 {{ formatDuration(stats.totalMs, true) }}</span>
  </span>
</template>
