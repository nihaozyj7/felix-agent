<script setup lang="ts">
import { ref, computed } from 'vue';
import type { ProcessState, ProcessStep, ReplyStats, Seg } from '../types';
import { formatDuration } from '../utils/duration';
import { toolLabel } from '../utils/toolNames';
import { StepChevronIcon, ThinkIcon, ToolIcon } from './icons';
import FinalAnswer from './FinalAnswer.vue';
import ProcessStatus from './ProcessStatus.vue';
import ThinkingStep from './ThinkingStep.vue';
import ToolStep from './ToolStep.vue';
import ToolGroup from './ToolGroup.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

/**
 * 单轮回复块:一轮 = 「正文(完整 markdown)+ 行尾【详情】」+ 一条工具调用概览行。
 *
 * 预期形态(概览行把本轮所有工具调用按时间顺序挤在一行,较早的会被挤出左侧):
 *   开始功能 A:打开对话提速。                            【详情】
 *                 读取文件,搜索文本,编辑文件 ⣾    5 个工具调用
 *
 * 点【详情】或概览行 → 在该轮下方内联展开完整过程(思考段 + 工具调用详情)。
 * 展开区用 v-if 挂载、detailSteps 是懒求值的 computed,未展开时不渲染也不构建
 * 任何步骤节点——多轮长对话的气泡渲染压力主要来自这些隐藏步骤。
 */
const props = defineProps<{
  /** 本轮正文段(播放视图:分批播放时文本按播放进度截断) */
  bodySegs: Extract<Seg, { type: 'text' }>[];
  /** 本轮全部段(数据层口径:实时反映工具执行状态,不等播放进度) */
  segs: Seg[];
  /** 本轮仍在进行中(流式) */
  streaming: boolean;
  /** 是本条回复的最后一轮(耗时/速率统计只挂在最后一轮上) */
  isLast: boolean;
  /** 流式已用时长文本(仅最后一轮有意义) */
  elapsed?: string;
  /** 实时输出速率(token/秒;0 = 不显示) */
  tokRate: number;
  /** 本条回复完成后的用量统计(最后一轮展示「耗时 · tok/s」) */
  stats?: ReplyStats;
  onOpenPath: (path: string) => void;
}>();

/** 正文段(一轮通常一段;多段时按段序依次渲染) */
const bodySegs = computed(() => props.bodySegs);
/** 思考段 */
const thinkSegs = computed(() => props.segs.filter((s) => s.type === 'think'));
/** 工具段(不含 show_files:展示附件由气泡尾部统一渲染) */
const toolSegs = computed(() =>
  props.segs.filter((s): s is ToolSeg => s.type === 'tool' && s.tool !== 'show_files')
);
/** 是否有可展开的过程内容 */
const hasDetail = computed(() => thinkSegs.value.length > 0 || toolSegs.value.length > 0);

/** 展开状态(默认收起;收起时不渲染步骤树) */
const open = ref(false);
const toggle = () => {
  if (hasDetail.value) open.value = !open.value;
};

/** 工具条:按调用先后顺序逐条列出工具名(最早在左、最新在右),运行中的那条带转圈。
 * 一行最多占半行宽,更早的会被挤出左侧不显示(点开详情才逐条展开)。 */
const stripItems = computed(() =>
  toolSegs.value.map((s) => ({
    key: s.id,
    name: s.label || toolLabel(s.tool),
    running: s.status === 'running',
  }))
);

/** 没有工具、只有思考时的一行文案(有工具就不需要它) */
const thinkOnlyText = computed(() =>
  toolSegs.value.length === 0 && thinkSegs.value.length > 0 ? `${thinkSegs.value.length} 段思考` : ''
);

/** 概览行是否有内容 */
const showTools = computed(() => stripItems.value.length > 0 || !!thinkOnlyText.value);

/** 失败/被拒绝的工具调用数 */
const failedCount = computed(
  () => toolSegs.value.filter((s) => s.status === 'error' || s.status === 'denied').length
);

/** 概览行右侧 meta */
const metaText = computed(() => {
  if (toolSegs.value.length > 0) {
    return `${toolSegs.value.length} 个工具调用${failedCount.value > 0 ? ` · ${failedCount.value} 个失败` : ''}`;
  }
  return hasDetail.value ? '点击展开' : '';
});

/** 完成后本轮的「耗时 · tok/s」(仅最后一轮) */
const statsText = computed(() => {
  if (props.streaming || !props.isLast) return '';
  const s = props.stats;
  if (!s || s.totalMs <= 0) return '';
  const parts = [formatDuration(s.totalMs)];
  if (s.completionTokens > 0) parts.push(`${(s.completionTokens / (s.totalMs / 1000)).toFixed(1)} tok/s`);
  return parts.join(' · ');
});

/** 正文行右侧文本:流式中报已用时长,完成后报「耗时 · tok/s」 */
const sideText = computed(() => (props.streaming ? (props.elapsed ?? '') : statsText.value));

/* ---------- 本轮进行中的状态行(尚未有正文时显示) ---------- */
/** 本轮最后仍在进行的段 */
const runningSeg = computed<Seg | undefined>(() => {
  const list = props.segs;
  for (let i = list.length - 1; i >= 0; i--) {
    const s = list[i];
    if (s.type === 'tool' ? s.status === 'running' : s.open) return s;
  }
  return undefined;
});

const state = computed<ProcessState>(() => {
  if (props.segs.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'done';
  if (s.type === 'tool') return 'tools';
  if (s.type === 'think') return 'thinking';
  return 'output';
});

/** 工具名序列(调用顺序)与运行中下标 */
const toolNames = computed(() => toolSegs.value.map((s) => s.label || toolLabel(s.tool)));
const runningIdx = computed(() => {
  const r = runningSeg.value;
  if (!r || r.type !== 'tool') return -1;
  return toolSegs.value.findIndex((s) => s.id === r.id);
});

/* ---------- 展开区:本轮完整过程(懒求值:未展开时不会被访问) ---------- */
const detailSteps = computed<ProcessStep[]>(() => {
  const list = props.segs;
  const out: ProcessStep[] = [];
  for (let i = 0; i < list.length; i++) {
    const s = list[i];
    if (s.type === 'think') {
      out.push({
        key: `think-${s.id}`,
        comp: ThinkingStep,
        props: { text: s.text, streaming: s.open, compact: true },
      });
      continue;
    }
    /* 正文已在卡片正文区渲染;展示附件由气泡尾部渲染 */
    if (s.type === 'text') continue;
    if (s.tool === 'show_files') continue;
    /* 相邻工具聚合成一个工具组(展开组内可看每次调用的参数与结果) */
    const group: ToolSeg[] = [s];
    let j = i + 1;
    while (
      j < list.length &&
      list[j].type === 'tool' &&
      (list[j] as ToolSeg).tool !== 'show_files'
    ) {
      group.push(list[j] as ToolSeg);
      j++;
    }
    out.push(
      group.length > 1
        ? { key: `toolgroup-${s.id}`, comp: ToolGroup, props: { segs: group, compact: true } }
        : { key: `tool-${s.id}`, comp: ToolStep, props: { seg: s, compact: true } }
    );
    i = j - 1;
  }
  return out;
});
</script>

<template>
  <div class="round-block">
    <!-- 正文行:完整 markdown 正文 + 行尾【详情】按钮 -->
    <div v-if="bodySegs.length" class="round-body-row">
      <div class="round-body-main">
        <FinalAnswer
          v-for="b in bodySegs"
          :key="b.id"
          :seg="b"
          :pk="`rb-${b.id}`"
          plain
          :on-open-path="onOpenPath"
        />
      </div>
      <div v-if="sideText || hasDetail" class="round-body-side">
        <span v-if="sideText" class="round-stats">{{ sideText }}</span>
        <button
          v-if="hasDetail"
          class="round-detail-btn"
          type="button"
          :aria-expanded="open"
          @click="toggle"
        >
          {{ open ? '收起' : '详情' }}
          <StepChevronIcon class="round-detail-chevron" :class="{ 'is-open': open }" />
        </button>
      </div>
    </div>

    <!-- 工具调用概览行:一行装下本轮(两段正文之间)的全部工具调用,最早在左、最新在右;
         工具条最多占半行宽,更早的被挤出左侧不显示。整行可点开/收起本轮详情。
         本轮还没出正文时改由下面的执行态行承担展示(避免两处重复列工具名)。 -->
    <div
      v-if="showTools && (bodySegs.length > 0 || !streaming)"
      class="round-tools"
      :class="{ open }"
      role="button"
      tabindex="0"
      @click="toggle"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <span class="round-tools-icon"><ToolIcon v-if="toolSegs.length" /><ThinkIcon v-else /></span>
      <span v-if="stripItems.length" class="round-tool-strip">
        <span v-for="t in stripItems" :key="t.key" class="round-tool-chip">
          {{ t.name }}
          <span v-if="t.running" class="proc-spin" />
        </span>
      </span>
      <span v-else class="round-tools-names">{{ thinkOnlyText }}</span>
      <span class="round-tools-meta">
        <span v-if="statsText && !bodySegs.length">{{ statsText }}</span>
        <span v-if="metaText">{{ metaText }}</span>
      </span>
      <StepChevronIcon class="round-tools-chevron" :class="{ 'is-open': open }" />
    </div>

    <!-- 本轮进行中且尚无正文:一行执行态(等待 / 思考中 / 工具执行中) -->
    <div v-if="streaming && !bodySegs.length" class="round-status">
      <ProcessStatus
        :state="state"
        :tools="toolNames"
        :running-idx="runningIdx"
        :tool-calls="toolSegs.length"
        :rounds="thinkSegs.length"
        :failed="failedCount"
        :elapsed="elapsed"
        :tok-rate="tokRate"
        :on-open="hasDetail ? toggle : undefined"
      />
    </div>

    <!-- 展开区:本轮思考过程 + 工具调用详情(未展开时完全不挂载) -->
    <div v-if="open" class="round-detail">
      <div class="process-steps">
        <component v-for="st in detailSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
      </div>
    </div>
  </div>
</template>
