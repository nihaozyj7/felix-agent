<script setup lang="ts">
import { ref, computed } from 'vue';
import type { ProcessState, ProcessStep, Seg } from '../types';
import { toolLabel } from '../utils/toolNames';
import { StepChevronIcon, ToolIcon } from './icons';
import FinalAnswer from './FinalAnswer.vue';
import ProcessStatus from './ProcessStatus.vue';
import ThinkingStep from './ThinkingStep.vue';
import ToolStep from './ToolStep.vue';
import WaveDots from './WaveDots.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

/**
 * 单轮回复块:一轮 = 「正文(完整 markdown)」+ 一条工具调用概览行。
 *
 * 预期形态(概览行把本块所有工具调用按时间顺序挤在一行,更早的会被挤出左侧):
 *   开始功能 A:打开对话提速。
 *                 读取文件,搜索文本,编辑文件 ⣾    5 个工具调用
 *
 * 本块没有工具调用时,概览行整行都不显示(不显示「N 段思考」之类的占位);正文行与
 * 概览行也都不显示耗时/tok/s——实时总耗时由气泡右下角外侧的统一位置承担。
 *
 * 点击工具调用条所在行 → 在该轮下方内联展开完整过程(思考段 + 工具调用详情)。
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
  /** 流式已用时长文本(执行态行用) */
  elapsed?: string;
  /** 实时输出速率(token/秒;0 = 不显示) */
  tokRate: number;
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

/** 概览行只在本块真的有工具调用时出现:没有工具调用就连这一行都不显示 */
const showTools = computed(() => toolSegs.value.length > 0);

/** 失败/被拒绝的工具调用数 */
const failedCount = computed(
  () => toolSegs.value.filter((s) => s.status === 'error' || s.status === 'denied').length
);

/** 概览行右侧 meta(工具调用数 + 失败数;流式中补上已用时长,
 * 因为本轮还没有正文时执行态行不再重复列出工具名,时长信息由这里承担) */
const metaText = computed(() => {
  if (toolSegs.value.length === 0) return '';
  const parts = [`${toolSegs.value.length} 个工具调用`];
  if (failedCount.value > 0) parts.push(`${failedCount.value} 个失败`);
  if (props.streaming && props.elapsed) parts.push(props.elapsed);
  return parts.join(' · ');
});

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

/** 工具调用条尾部的实时执行态(流式中才有),让用户知道模型此刻在等什么:
 *  - thinking:最后活动的段是思考段 → 模型正在思考
 *  - waiting :没有任何段在进行(段都闭合、新段还没到) → 正在等待下一次响应
 *  - null    :工具执行中(工具条自身那条带转圈)或正文正在输出(正文有流式光标),都不需要额外提示 */
const liveState = computed<'thinking' | 'waiting' | null>(() => {
  if (!props.streaming) return null;
  if (props.segs.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'waiting';
  if (s.type === 'think') return 'thinking';
  return null;
});

/** 执行态行(等待 / 思考中 / 工具执行中 / 输出中)是否显示:
 * 本块已有工具调用时一律由工具调用条自己表达执行态(运行中转圈 + 思考中/等待响应徽标),
 * 不再额外占一行;本块已有正文时正文本身就在流式增长,也不需要;
 * 其余情况(还没有任何内容可看)必须给出一行状态,否则气泡内容区会整片空白。 */
const showStatus = computed(() => {
  if (!props.streaming) return false;
  if (showTools.value) return false;
  if (bodySegs.value.length > 0) return false;
  return true;
});

/** 状态行实际用的状态:流式中但没有任何段在进行(上一段已闭合、下一段还没到)时
 * 按「等待响应」展示——直接给 done 会误报「已回复/已思考」,而此刻回复远未结束。 */
const effState = computed<ProcessState>(() =>
  props.streaming && state.value === 'done' ? 'waiting' : state.value
);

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
    /* 工具逐条展示(与上方工具条一一对应,顺序一致):点开某条看它的参数与结果 */
    out.push({ key: `tool-${s.id}`, comp: ToolStep, props: { seg: s, compact: true } });
  }
  return out;
});
</script>

<template>
  <div class="round-block">
    <!-- 正文行:完整 markdown 正文(行尾不再挂耗时/速率统计,实时耗时改在气泡右下角外侧显示) -->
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
    </div>

    <!-- 工具调用概览行:一行装下本块(两段正文之间)的全部工具调用,最早在左、最新在右;
         工具条最多占半行宽,更早的被挤出左侧不显示。整行可点开/收起本块详情。
         只要本块有工具调用就显示——包括「本轮还没有正文」的流式阶段:否则工具行被隐藏、
         执行态行又只在有进行中的段时出现,两者同时缺席时气泡内容区会瞬间变空。
         本块没有工具调用时整行不出现。 -->
    <div
      v-if="showTools"
      class="round-tools"
      :class="{ open }"
      role="button"
      tabindex="0"
      @click="toggle"
      @keydown.enter.prevent="toggle"
      @keydown.space.prevent="toggle"
    >
      <span class="round-tools-icon"><ToolIcon /></span>
      <span class="round-tool-strip">
        <span v-for="t in stripItems" :key="t.key" class="round-tool-chip" :class="{ running: t.running }">
          {{ t.name }}
          <span v-if="t.running" class="proc-spin" />
        </span>
      </span>
      <!-- 实时执行态:思考中 / 等待响应——文案在前,后面跟三球波浪加载动画 -->
      <span v-if="liveState" class="round-tools-live">
        <span class="round-tools-live-text">{{ liveState === 'thinking' ? '思考中' : '等待响应' }}</span>
        <WaveDots />
      </span>
      <span class="round-tools-meta">
        <span v-if="metaText">{{ metaText }}</span>
      </span>
      <StepChevronIcon class="round-tools-chevron" :class="{ 'is-open': open }" />
    </div>

    <!-- 执行态行:等待响应 / 思考中 / 工具执行中 / 输出中(本块没有工具行可承载执行态时) -->
    <div v-if="showStatus" class="round-status">
      <ProcessStatus
        :state="effState"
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
