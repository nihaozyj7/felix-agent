<script setup lang="ts">
import { computed } from 'vue';
import type { ProcessState } from '../types';
import { fmtTokRate } from '../utils/speed';
import { BodyIcon, StepChevronIcon, ThinkIcon, ToolIcon } from './icons';
import felixThink from '../assets/felix-think.webp';
import felixType from '../assets/felix-type.webp';

/**
 * 过程状态行:气泡内唯一的执行态指示(取代原先的「执行过程」/「思考过程」折叠块)。
 * 只显示「现在在干嘛」——思考中 / 工具名序列 + 计数 + 时长 / 正文输出中 / 完成统计;
 * 详细内容(思考正文、工具参数与结果、中间正文)不在这里渲染。
 * 右侧 meta 统一展示「时长 + 最近一分钟平均速率」(格式与气泡右下角共用 fmtTokRate);完成后仍保留(纯正文回复也能看到速率)。
 */
const props = defineProps<{
  /** 当前动作:等待首个响应 / 思考中 / 工具执行中 / 正文输出中 / 已完成 */
  state: ProcessState;
  /** 工具名序列(调用顺序;运行中的那个带下划线) */
  tools: string[];
  /** 正在执行的工具在 tools 中的下标(-1 = 无) */
  runningIdx: number;
  /** 工具调用总数 */
  toolCalls: number;
  /** 思考段数 */
  rounds: number;
  /** 失败/被拒绝的工具调用数 */
  failed: number;
  /** 已用时长文本(如「58 s」;无则不显示) */
  elapsed?: string;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0/缺省 = 不显示) */
  tokRate?: number;
  /** 点击打开过程弹层(无过程内容时不传:状态行不可点) */
  onOpen?: () => void;
}>();

/* 工具名过多时只展示最近几个,前面用「…」占位,避免状态行被撑长 */
const MAX_TOOLS = 6;
const shownTools = computed(() => {
  const list = props.tools;
  if (list.length <= MAX_TOOLS) return list.map((name, i) => ({ name, i }));
  const start = list.length - (MAX_TOOLS - 1);
  return [
    { name: '…', i: -1 },
    ...list.slice(start).map((name, k) => ({ name, i: start + k })),
  ];
});

/** 完成态摘要:有工具调用时报次数(顺带失败数),其次报思考段数,纯正文回复报「已回复」 */
const doneText = computed(() => {
  if (props.toolCalls > 0) {
    return `${props.toolCalls} 次工具调用${props.failed > 0 ? ` · ${props.failed} 个失败` : ''}`;
  }
  if (props.rounds > 0) return props.rounds > 1 ? `${props.rounds} 段思考` : '已思考';
  return '已回复';
});

/** 完成态图标:工具调用用工具图标,思考用灯泡,纯正文用正文图标 */
const doneIcon = computed(() =>
  props.toolCalls > 0 ? ToolIcon : props.rounds > 0 ? ThinkIcon : BodyIcon
);

/** 完成态右侧提示:时长 + 展开入口(时长可能缺失) */
const doneMeta = computed(() => {
  const parts: string[] = [];
  if (props.elapsed) parts.push(props.elapsed);
  if (props.onOpen) parts.push('点击展开查看');
  return parts.join(' · ');
});

/** 最近一分钟平均输出速率:>0 才显示(格式与气泡右下角共用 fmtTokRate:整数 + t/s) */
const rateText = computed(() => fmtTokRate(props.tokRate || 0));

/** 运行态的小 Felix:等待/思考 → 托腮思考图;工具/输出 → 敲键盘图。
 *  完成态不显示(状态行本就只在流式阶段渲染)。 */
const felixArt = computed(() => {
  switch (props.state) {
    case 'waiting':
    case 'thinking':
      return felixThink;
    case 'tools':
    case 'output':
      return felixType;
    default:
      return '';
  }
});
</script>

<template>
  <div
    class="proc-status"
    :class="[state, { clickable: !!onOpen }]"
    :role="onOpen ? 'button' : undefined"
    :tabindex="onOpen ? 0 : undefined"
    @click="onOpen && onOpen()"
    @keydown.enter.prevent="onOpen && onOpen()"
    @keydown.space.prevent="onOpen && onOpen()"
  >
    <img v-if="felixArt" :src="felixArt" alt="" class="proc-status-felix" draggable="false" aria-hidden="true" />
    <!-- 等待首个响应(尚无任何段):只留文案(主色 + 扫光,见 .proc-status-waiting)。
         状态行里的加载图形(三点跳动 / 转圈)已全部去掉,执行态只由文字自己表达 -->
    <template v-if="state === 'waiting'">
      <span class="proc-status-text proc-status-waiting">正在等待回复</span>
      <span v-if="rateText" class="proc-status-meta">
        <span class="proc-status-rate">{{ rateText }}</span>
      </span>
    </template>

    <!-- 思考中:图标 + 文案(不带加载图形) -->
    <template v-else-if="state === 'thinking'">
      <span class="proc-status-icon"><ThinkIcon /></span>
      <span class="proc-status-text">思考中</span>
      <span class="proc-status-meta">
        <span v-if="elapsed">{{ elapsed }}</span>
        <span v-if="rateText" class="proc-status-rate">{{ rateText }}</span>
      </span>
    </template>

    <!-- 工具循环:工具名序列(执行中的那个带下划线高亮)+ 调用次数 + 已用时长 -->
    <template v-else-if="state === 'tools'">
      <span class="proc-status-icon"><ToolIcon /></span>
      <span class="proc-status-tools">
        <span v-for="t in shownTools" :key="t.i" class="proc-status-tool" :class="{ running: t.i === runningIdx }">
          <code class="tool-name">{{ t.name }}</code>
        </span>
      </span>
      <span class="proc-status-meta">
        {{ toolCalls }} 个工具调用<template v-if="elapsed"> · {{ elapsed }}</template>
        <span v-if="rateText" class="proc-status-rate">{{ rateText }}</span>
      </span>
    </template>

    <!-- 正文输出中:状态文案 + 时长 + 实时速率 -->
    <template v-else-if="state === 'output'">
      <span class="proc-status-icon"><BodyIcon /></span>
      <span class="proc-status-text">输出中</span>
      <span class="proc-status-meta">
        <span v-if="elapsed">{{ elapsed }}</span>
        <span v-if="rateText" class="proc-status-rate">{{ rateText }}</span>
      </span>
    </template>

    <!-- 已完成:一行统计 -->
    <template v-else>
      <span class="proc-status-icon"><component :is="doneIcon" /></span>
      <span class="proc-status-text">{{ doneText }}</span>
      <span class="proc-status-meta">
        <template v-if="doneMeta">{{ doneMeta }}</template>
        <span v-if="rateText" class="proc-status-rate">{{ rateText }}</span>
      </span>
    </template>

    <!-- 可点开过程弹层时,行尾给一个指向右侧的箭头 -->
    <StepChevronIcon v-if="onOpen" class="proc-status-chevron" />
  </div>
</template>
