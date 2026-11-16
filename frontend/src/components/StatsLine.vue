<script setup lang="ts">
import { computed } from 'vue';
import type { ReplyStats } from '../types';
import { formatDuration } from '../utils/duration';

const props = defineProps<{
  /** 用量统计。中断/报错的气泡没有完成事件带来的用量,为 undefined(只显示耗时) */
  stats?: ReplyStats;
  /** 全文总字符数(正文 + 思考,用于计算输出速度) */
  totalChars: number;
  /** 气泡累计执行耗时(ms):同一气泡被「继续」过时是各段之和(见 replyElapsedMs) */
  elapsedMs: number;
}>();

/** 耗时口径:累计值优先(中断定格后也有值),缺失时退回本次请求的 totalMs */
const ms = computed(() => (props.elapsedMs > 0 ? props.elapsedMs : props.stats?.totalMs ?? 0));
const dtSec = computed(() => ms.value / 1000);
</script>

<template>
  <!-- 气泡下方的完成统计:只留输出速度与耗时。
   * 上下行 token 与缓存命中率已移除(气泡操作区空间紧张,且底部状态栏已有同类信息),
   * 数据仍由后端提供,需要时可在状态栏查看。 -->
  <span class="text-[10px] tracking-[0.02em] text-text-secondary select-none whitespace-nowrap overflow-hidden text-ellipsis">
    <!-- 速度 = (思考文字 + 正文文字) ÷ 累计耗时(含思考与被中断的等待时间) -->
    <template v-if="totalChars > 0 && dtSec > 0">
      <span>{{ (totalChars / dtSec).toFixed(1) }} t/s</span>
      <span class="text-text-secondary"> · </span>
    </template>
    <!-- 回复耗时:从用户发送消息到消息结束(中断的回复定格在中断时刻) -->
    <span>耗时 {{ formatDuration(ms, true) }}</span>
  </span>
</template>
