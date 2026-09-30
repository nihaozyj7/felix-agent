<script setup lang="ts">
import { ref, computed, defineAsyncComponent, onBeforeUnmount, watch } from 'vue';
import type { AttachmentBatch, ChatMessage, ProcessState, ProcessStep, Seg } from '../types';
import { copyText } from '../utils/clipboard';
import { legacyToSegments, segmentsToFullText, segmentsToThink } from '../streamModel';
import { toolLabel } from '../utils/toolNames';
import {
  CheckIcon,
  CopyIcon,
  EditIcon,
  ForkIcon,
  LogoIcon,
  RefreshIcon,
  StepChevronIcon,
  TrashIcon,
  UserIcon,
} from './icons';
import ThinkingStep from './ThinkingStep.vue';
import FinalAnswer from './FinalAnswer.vue';
import RoundOutput from './RoundOutput.vue';
import ProcessStatus from './ProcessStatus.vue';
import ToolStep from './ToolStep.vue';
import ToolGroup from './ToolGroup.vue';
import Attachments from './Attachments.vue';
import ActButton from './ActButton.vue';
import StatsLine from './StatsLine.vue';

/* 过程弹层:懒加载(首次点开才拉取该 chunk),未打开时完全不渲染步骤树 */
const ProcessModal = defineAsyncComponent(() => import('./ProcessModal.vue'));

type ToolSeg = Extract<Seg, { type: 'tool' }>;
type ThinkSeg = Extract<Seg, { type: 'think' }>;

const props = defineProps<{
  convId: string;
  msg: ChatMessage;
  /** 流式回复的渲染播放速率(字符/秒) */
  streamRate: number;
  /** 当前回复的实时输出速率(token/秒,最近一分钟窗口平均;0 = 不显示) */
  tokRate: number;
  onSaveAttachment: (path: string) => void;
  onReadAttachment: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
  onRegenerate: (convId: string, msgId: string) => void;
  onFork: (convId: string, msgId: string) => void;
  onEditMsg: (convId: string, msgId: string, text: string) => void;
  onDeleteMsg: (convId: string, msgId: string) => void;
  onReanswer: (convId: string, msgId: string) => void;
  onOpenPath: (path: string) => void;
}>();

/* 渲染段序列:播放中(streaming)优先用 App 层生成的播放视图 msg.view(截断文本 +
 * 段展开状态);否则用数据 segments(全量);旧数据(text/think/steps)渲染时转换 */
const segs = computed<Seg[]>(() => {
  const msg = props.msg;
  if (msg.view && msg.streaming) return msg.view;
  if (msg.segments && msg.segments.length > 0) return msg.segments;
  return legacyToSegments(msg);
});

/* 思考段(输出块 meta 显示「第 X/N 段」分段信息) */
const thinkSegs = computed(() => segs.value.filter((s) => s.type === 'think'));

/* 最后一段正文(段序判定,不依赖 id——legacy 消息多个正文段共用 text-legacy id):
 * 渲染为最终答案气泡;之前的正文段为「输出」卡片 */
const lastTextIdx = computed(() => {
  let last = -1;
  for (let i = 0; i < segs.value.length; i++) if (segs.value[i].type === 'text') last = i;
  return last;
});
const lastTextSeg = computed(() =>
  lastTextIdx.value >= 0 ? (segs.value[lastTextIdx.value] as Extract<Seg, { type: 'text' }>) : undefined
);

/* 展示附件段(show_files 带附件):平铺在最终答案之后 */
const showSegs = computed(() => segs.value.filter((s) => s.type === 'tool' && s.tool === 'show_files'));

/* ---------- 过程状态行:统计口径 ---------- */
/** 工具段(不含展示附件 show_files) */
const toolSegs = computed(() =>
  segs.value.filter((s): s is ToolSeg => s.type === 'tool' && s.tool !== 'show_files')
);
/** 工具调用总数 */
const toolCount = computed(() => toolSegs.value.length);
/** 失败/被拒绝的工具调用数 */
const failedCount = computed(
  () => toolSegs.value.filter((s) => s.status === 'error' || s.status === 'denied').length
);
/** 思考段数 */
const roundCount = computed(() => thinkSegs.value.length);
/** 状态行里的工具名序列(调用顺序;运行中的那个带转圈) */
const toolNames = computed(() => toolSegs.value.map((s) => s.label || toolLabel(s.tool)));
/** 正在执行的工具下标(-1 = 无) */
const runningToolIdx = computed(() => toolSegs.value.findIndex((s) => s.status === 'running'));

/* 是否已进入「最终答案」阶段:乐观预判——数据层最后一段正文其后没有工具段,
 * 即视为最终答案(正文开口就渲染成最终答案气泡,流式打字可见);若随后 tool_begin 到达,
 * 「其后有工具段」会让本计算自动回退为 false,该正文段转为过程内容(只进过程弹层)。
 * 或消息已完成(非流式)。 */
const finalStarted = computed(() => {
  const msg = props.msg;
  if (!msg.streaming) return true;
  const segs = msg.segments ?? [];
  let lastTextIdx = -1;
  for (let i = segs.length - 1; i >= 0; i--) {
    if (segs[i].type === 'text') {
      lastTextIdx = i;
      break;
    }
  }
  if (lastTextIdx < 0) return false; // 尚无正文段
  for (let i = lastTextIdx + 1; i < segs.length; i++) {
    const s = segs[i];
    // show_files 是最终答案后的展示附件段,不算工具调用回合
    if (s.type === 'tool' && s.tool !== 'show_files') return false;
  }
  return true;
});

/** show_files 无附件段不渲染(与 React 版 renderStep 返回 null 等价) */
const isVisible = (s: Seg) =>
  !(s.type === 'tool' && s.tool === 'show_files' && !(s.attachments && s.attachments.length > 0));

/* ---------- 段渲染列表(React renderStep 的等价物) ---------- */
type StepRender = ProcessStep;

/** 把段序列转成「组件 + props」渲染描述;isFinal 判定正文段是否渲染为最终答案气泡。
 * 相邻的 think + text 合并为一个「输出块」(思考灰色 + 正文);孤立段单独渲染。 */
function buildStepList(list: Seg[], isFinal: (s: Seg) => boolean, compact = false): StepRender[] {
  const out: StepRender[] = [];
  for (let i = 0; i < list.length; i++) {
    const s = list[i];
    if (s.type === 'think') {
      const next = list[i + 1];
      if (next && next.type === 'text') {
        // 思考 + 正文 合并
        if (isFinal(next)) {
          out.push({
            key: `final-${i}`,
            comp: FinalAnswer,
            props: { think: s, seg: next, pk: 'm-final', onOpenPath: props.onOpenPath },
          });
        } else {
          out.push({
            key: `out-${i}`,
            comp: RoundOutput,
            props: { think: s, seg: next, pk: `m${i}`, onOpenPath: props.onOpenPath },
          });
        }
        i++; // 跳过已合并的正文段
      } else {
        out.push({
          key: `think-${i}`,
          comp: ThinkingStep,
          props: { text: s.text, streaming: s.open, roundInfo: roundInfo(s) },
        });
      }
    } else if (s.type === 'text') {
      if (isFinal(s)) {
        out.push({
          key: `final-${i}`,
          comp: FinalAnswer,
          props: { seg: s, pk: 'm-final', onOpenPath: props.onOpenPath },
        });
      } else {
        out.push({
          key: `out-${i}`,
          comp: RoundOutput,
          props: { seg: s, pk: `m${i}`, onOpenPath: props.onOpenPath },
        });
      }
    } else if (s.tool === 'show_files' && s.attachments && s.attachments.length > 0) {
      out.push({
        key: `attach-${i}`,
        comp: Attachments,
        props: {
          batches: attachBatches(s),
          onSave: props.onSaveAttachment,
          onRead: props.onReadAttachment,
          onReadInlineHtml: props.onReadInlineHtml,
          onSaveFolder: props.onSaveFolder,
        },
      });
    } else if (s.type === 'tool') {
      if (s.tool === 'show_files') {
        // show_files 无附件:单独渲染,不参与合并
        out.push({ key: `tool-${i}`, comp: ToolStep, props: { seg: s } });
      } else {
        /* 工具合并为工具组:
         * 普通模式——连续的任意工具段(同回合模型并行的多次调用)合并为一个工具组;
         * 紧凑模式——只聚合同一工具,且中间隔着思考段的同类调用也合并
         * (每轮「思考 + 同类工具」各占一行太啰嗦;思考段收进组内展开区,信息不丢) */
        const group: ToolSeg[] = [s];
        const thinks: ThinkSeg[] = [];
        let j = i + 1;
        while (j < list.length) {
          const ns = list[j];
          if (ns.type === 'tool' && ns.tool !== 'show_files' && (!compact || ns.tool === s.tool)) {
            group.push(ns);
            j++;
            continue;
          }
          // 紧凑模式:跳过中间的思考段,若其后仍是同类工具则一并聚合
          if (compact && ns.type === 'think') {
            const pending: ThinkSeg[] = [];
            let k = j;
            while (k < list.length && list[k].type === 'think') {
              pending.push(list[k] as ThinkSeg);
              k++;
            }
            const nx = list[k];
            if (nx && nx.type === 'tool' && nx.tool === s.tool) {
              thinks.push(...pending);
              j = k;
              continue;
            }
          }
          break;
        }
        if (group.length > 1) {
          out.push({ key: `toolgroup-${i}`, comp: ToolGroup, props: { segs: group, thinks } });
        } else {
          out.push({ key: `tool-${i}`, comp: ToolStep, props: { seg: s } });
        }
        i = j - 1; // 跳过已合并的工具段
      }
    }
  }
  /* 紧凑模式:过程弹层内的步骤统一走时间线行样式 */
  if (compact) for (const r of out) r.props.compact = true;
  return out;
}

/* 最终答案 + 附件:气泡里只渲染这两样(过程细节交给 ② 的过程弹层) */
/** 渲染为最终答案气泡的正文段:已进入最终答案阶段(= 其后没有工具段)才渲染;
 * 中间正文段(其后仍有工具调用)不进气泡,只计入状态行 */
const finalTextSeg = computed(() => (finalStarted.value ? lastTextSeg.value : undefined));
/** 展示附件(show_files 带附件)平铺在最终答案之后 */
const attachSteps = computed(() => buildStepList(showSegs.value.filter(isVisible), () => false));

/* ---------- 轮次折叠:气泡内只渲染「当前轮」,更早的轮次收成一行 ----------
 * agent 回复由多轮工具循环组成(每轮 = 思考 + 正文 + 工具)。气泡里只渲染当前轮
 * (通常是最终答案那一轮),更早的轮次折成一行「已完成 N 步」,点开才挂载步骤树——
 * 于是「下一个回复开始时销毁上一个回复」,气泡内任何时刻只有一份内容 DOM。 */
/** 段所属轮次(Go 端 round=0 因 omitempty 不下发,按 0 处理) */
const roundOf = (s: Seg): number => s.round ?? 0;
/** 是否存在明确轮次信息(旧数据/纯正文回复没有,走旧渲染路径) */
const roundMode = computed(() => segs.value.some((s) => typeof s.round === 'number'));
/** 当前轮 = 最大轮次 */
const curRound = computed(() => segs.value.reduce((m, s) => Math.max(m, roundOf(s)), 0));
/** 早前轮次段(折叠成一行) */
const prevSegs = computed(() => segs.value.filter((s) => roundOf(s) < curRound.value));
/** 折叠行的步骤数(思考 + 工具调用;展示附件不计入) */
const prevCount = computed(
  () => prevSegs.value.filter((s) => s.type !== 'tool' || s.tool !== 'show_files').length
);
/** 折叠行摘要:思考段数 · 工具调用次数 */
const prevSummary = computed(() => {
  const parts: string[] = [];
  const thinks = prevSegs.value.filter((s) => s.type === 'think').length;
  const tools = prevSegs.value.filter((s) => s.type === 'tool' && s.tool !== 'show_files').length;
  if (thinks > 0) parts.push(`思考 ×${thinks}`);
  if (tools > 0) parts.push(`工具 ×${tools}`);
  return parts.join(' · ');
});

/** 某一轮的渲染项:思考(展开可见,头部可收起)+ 工具(相邻聚合为组)+ 正文(卡片内纯 markdown) */
function stepsForRound(round: number): ProcessStep[] {
  const list = segs.value.filter((s) => roundOf(s) === round);
  const out: ProcessStep[] = [];
  for (let i = 0; i < list.length; i++) {
    const s = list[i];
    if (s.type === 'think') {
      out.push({
        key: `think-${s.id}`,
        comp: ThinkingStep,
        props: { text: s.text, streaming: s.open, autoExpand: false, startOpen: true, roundInfo: roundInfo(s) },
      });
      continue;
    }
    if (s.type === 'text') {
      /* 本轮中间正文(其后仍有工具调用):不进气泡,只在过程弹层里可见 */
      if (list.slice(i + 1).some((n) => n.type === 'tool')) continue;
      out.push({
        key: `text-${s.id}`,
        comp: FinalAnswer,
        props: { seg: s, pk: `b-${s.id}`, plain: true, onOpenPath: props.onOpenPath },
      });
      continue;
    }
    /* show_files 展示附件统一由 attachSteps 渲染在卡片末尾(这里跳过,避免重复) */
    if (s.tool === 'show_files') continue;
    /* 工具段:把相邻的工具聚合成一个工具组(与过程弹层同规则) */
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
        ? { key: `toolgroup-${s.id}`, comp: ToolGroup, props: { segs: group } }
        : { key: `tool-${s.id}`, comp: ToolStep, props: { seg: s } }
    );
    i = j - 1;
  }
  return out;
}

/** 当前轮渲染项(气泡里实际渲染的内容) */
const curSteps = computed<ProcessStep[]>(() => stepsForRound(curRound.value));

/* ---------- 轮次切换:上一轮内容在原位淡出收起(避免「内容突然整体消失」) ---------- */
/** 淡出时长(ms;与 tailwind.css 的 round-fade-out 动画一致) */
const FADE_MS = 220;
/** 正在淡出的上一轮步骤(动画结束即清空,不常驻 DOM) */
const fadingSteps = ref<ProcessStep[]>([]);
let fadeTimer: number | undefined;
watch(curRound, (now, prev) => {
  if (prev === undefined || now <= prev) return;
  const old = stepsForRound(prev).map((st) => ({ ...st, key: `fade-${st.key}` }));
  if (old.length === 0) return;
  fadingSteps.value = old;
  if (fadeTimer !== undefined) window.clearTimeout(fadeTimer);
  fadeTimer = window.setTimeout(() => {
    fadingSteps.value = [];
    fadeTimer = undefined;
  }, FADE_MS);
});
onBeforeUnmount(() => {
  if (fadeTimer !== undefined) window.clearTimeout(fadeTimer);
});

/* ---------- 过程状态行:当前动作 ---------- */
/** 段是否仍在进行中(思考/正文正在流式接收,或工具仍在运行) */
const isSegRunning = (s: Seg) => (s.type === 'tool' ? s.status === 'running' : s.open);

/** 仍在进行中的最后一个段(决定状态行显示什么) */
const runningSeg = computed<Seg | undefined>(() => {
  const list = segs.value;
  for (let i = list.length - 1; i >= 0; i--) if (isSegRunning(list[i])) return list[i];
  return undefined;
});

/** 当前动作:等待首个响应 / 思考中 / 工具执行中 / 正文输出中 / 已完成 */
const statusState = computed<ProcessState>(() => {
  if (segs.value.length === 0) return 'waiting';
  const s = runningSeg.value;
  if (!s) return 'done';
  if (s.type === 'tool') return 'tools';
  if (s.type === 'think') return 'thinking';
  return 'output';
});

/** 本次回复是否有过程内容(思考或工具):决定状态行是否可点开过程弹层 */
const hasProcess = computed(() => toolCount.value > 0 || roundCount.value > 0);

/** 状态行是否渲染:只要这条回复正在流式或已有内容就显示——完成后不再消失,
 * 于是纯正文回复(无思考无工具)也能看到「时长 · tok/s」与过程入口。 */
const statusVisible = computed(() => !!props.msg.streaming || segs.value.length > 0);

/** 回复卡片是否有内容区:等待首字时只有头部,不渲染空的正文区 */
const hasBody = computed(() =>
  roundMode.value
    ? curSteps.value.length > 0 || prevSegs.value.length > 0 || attachSteps.value.length > 0
    : !!finalTextSeg.value || attachSteps.value.length > 0
);

/* ---------- 过程弹层:完整过程(思考 / 工具 / 中间正文) ---------- */
/** 过程弹层是否打开 */
const processOpen = ref(false);
/** 过程段:除「最终答案正文段」与展示附件之外的段,按段序(思考 / 工具 / 中间正文) */
const processSegs = computed(() => {
  const finalIdx = finalTextSeg.value ? lastTextIdx.value : -1;
  return segs.value.filter(
    (s, i) => i !== finalIdx && !(s.type === 'tool' && s.tool === 'show_files')
  );
});
/** 过程步骤渲染项(弹层内容;统一紧凑时间线) */
const processSteps = computed(() => buildStepList(processSegs.value, () => false, true));
/** 弹层头部摘要(思考段数 / 工具调用次数) */
const processSummary = computed(() => {
  const parts: string[] = [];
  if (roundCount.value > 0) parts.push(`${roundCount.value} 段思考`);
  if (toolCount.value > 0) parts.push(`${toolCount.value} 次工具调用`);
  return parts.join(' · ');
});
/** 点状态行 → 打开过程弹层 */
const openProcess = () => {
  processOpen.value = true;
};

/** 已用时长(自本次回复进入流式起计,每秒刷新) */
const elapsedMs = ref(0);
let elapsedTimer: number | undefined;
let elapsedStart = 0;
watch(
  () => props.msg.streaming,
  (on) => {
    if (elapsedTimer !== undefined) {
      window.clearInterval(elapsedTimer);
      elapsedTimer = undefined;
    }
    if (!on) return;
    elapsedStart = Date.now();
    elapsedMs.value = 0;
    elapsedTimer = window.setInterval(() => {
      elapsedMs.value = Date.now() - elapsedStart;
    }, 1000);
  },
  { immediate: true }
);
onBeforeUnmount(() => {
  if (elapsedTimer !== undefined) window.clearInterval(elapsedTimer);
});
const elapsedText = computed(() =>
  elapsedMs.value < 1000 ? '' : `${(elapsedMs.value / 1000).toFixed(1)} s`
);

/** 状态行显示的时长:流式期间实时计时;完成后取本次回复总耗时(stats.totalMs) */
const statusElapsed = computed(() => {
  if (props.msg.streaming) return elapsedText.value || undefined;
  const ms = props.msg.stats?.totalMs ?? 0;
  return ms >= 1000 ? `${Math.round(ms / 1000)} s` : undefined;
});

/** 状态行显示的 tok/s:流式期间用 App 层按最近一分钟窗口算出的实时值;
 * 完成后不再沿用全局值(那会串到所有历史气泡),改用本条回复的真实 stats 折算。 */
const statusTokRate = computed(() => {
  if (props.msg.streaming) return props.tokRate;
  const s = props.msg.stats;
  if (!s || s.totalMs <= 0 || s.completionTokens <= 0) return 0;
  return s.completionTokens / (s.totalMs / 1000);
});

const roundInfo = (seg: Extract<Seg, { type: 'think' }>): string | undefined => {
  if (thinkSegs.value.length <= 1) return undefined;
  const idx = thinkSegs.value.findIndex((s) => s.id === seg.id);
  return `第 ${seg.round ?? idx + 1}/${thinkSegs.value.length} 段`;
};

const attachBatches = (seg: ToolSeg): AttachmentBatch[] => [
  {
    group: seg.attachments![0].group || '',
    intro: seg.attachments![0].intro || '',
    files: seg.attachments!,
  },
];

/* ---------- 复制 / 编辑 ---------- */
const copied = ref(false);
const editing = ref(false);
const draft = ref('');

const handleCopy = () => {
  /* 复制全文:正文段(含 --- 分隔);旧消息回退 msg.text */
  copyText(segmentsToFullText(segs.value) || props.msg.text || '')
    .then(() => {
      copied.value = true;
      window.setTimeout(() => (copied.value = false), 1500);
    })
    .catch(() => undefined);
};

const startEdit = () => {
  draft.value = props.msg.text || '';
  editing.value = true;
};
const saveEdit = () => {
  props.onEditMsg(props.convId, props.msg.id, draft.value);
  editing.value = false;
};

const totalChars = computed(() => segmentsToFullText(segs.value).length + segmentsToThink(segs.value).length);
</script>

<template>
  <!-- 用户消息 -->
  <div v-if="msg.role === 'user'" class="group flex flex-row-reverse gap-2.5 max-w-full animate-[msg-in_0.2s_ease]" :id="`msg-${msg.id}`" :data-mid="msg.id">
    <div class="flex-none w-7 h-7 rounded-full flex items-center justify-center mt-0.5 bg-status text-white">
      <UserIcon />
    </div>
    <div class="max-w-[78%] min-w-0 flex flex-col gap-1 items-end">
      <div class="bubble user">{{ msg.text }}</div>
      <div class="flex items-center gap-2 px-1 self-start">
        <span class="text-[10px] tracking-[0.02em] text-text-secondary px-1">{{ msg.time }}</span>
        <div class="flex items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
          <ActButton :title="copied ? '已复制' : '复制'" :on-click="handleCopy">
            <CheckIcon v-if="copied" />
            <CopyIcon v-else />
          </ActButton>
          <ActButton title="删除" danger :on-click="() => onDeleteMsg(convId, msg.id)">
            <TrashIcon />
          </ActButton>
          <ActButton title="重新回答" :on-click="() => onReanswer(convId, msg.id)">
            <RefreshIcon />
          </ActButton>
        </div>
      </div>
    </div>
  </div>

  <!-- AI 消息 -->
  <div v-else class="group flex gap-2.5 max-w-full animate-[msg-in_0.2s_ease]" :id="`msg-${msg.id}`" :data-mid="msg.id">
    <div class="flex-none w-7 h-7 rounded-full flex items-center justify-center mt-0.5 bg-default border border-border text-text-secondary">
      <LogoIcon />
    </div>
    <div class="max-w-[78%] min-w-0 flex flex-col gap-1">
      <!-- 编辑态 -->
      <div v-if="editing" class="bubble ai">
        <textarea
          class="w-full min-h-[60px] resize-y bg-default border border-status rounded-md px-2.5 py-2 text-sm leading-normal text-text outline-none"
          :value="draft"
          @input="draft = ($event.target as HTMLTextAreaElement).value"
          spellcheck="false"
        />
        <div class="flex gap-1.5 mt-1.5 justify-end">
          <button class="btn-ghost" @click="editing = false">取消</button>
          <button class="btn-solid" @click="saveEdit">保存</button>
        </div>
      </div>
      <div v-else class="flex flex-col gap-1.5 min-w-0">
        <!-- 回复卡片:一个 AI 回复 = 一张卡片(头部状态行 + 内容区),不再分成几块散着放 -->
        <div class="ai-reply">
          <div v-if="statusVisible" class="ai-reply-head">
            <ProcessStatus
              :state="statusState"
              :tools="toolNames"
              :running-idx="runningToolIdx"
              :tool-calls="toolCount"
              :rounds="roundCount"
              :failed="failedCount"
              :elapsed="statusElapsed"
              :tok-rate="statusTokRate"
              :on-open="hasProcess ? openProcess : undefined"
            />
          </div>
          <div v-if="hasBody" class="ai-reply-body">
            <!-- 轮次折叠模式(agent 多轮回复):气泡内只渲染当前轮,更早的轮次收成一行,点开在弹层看完整过程 -->
            <template v-if="roundMode">
              <button
                v-if="prevSegs.length"
                class="round-fold"
                title="查看更早步骤的完整过程"
                @click="openProcess"
              >
                <span class="round-fold-icon"><CheckIcon /></span>
                <span class="round-fold-label">已完成 {{ prevCount }} 步</span>
                <span v-if="prevSummary" class="round-fold-summary">{{ prevSummary }}</span>
                <StepChevronIcon class="round-fold-chevron" />
              </button>
              <!-- 上一轮内容在原位淡出收起(轮次切换不再瞬间消失) -->
              <div v-if="fadingSteps.length" class="round-fading">
                <div class="round-fading-inner">
                  <component
                    v-for="st in fadingSteps"
                    :key="st.key"
                    :is="st.comp"
                    v-bind="st.props"
                  />
                </div>
              </div>
              <component v-for="st in curSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
            </template>

            <!-- 旧数据 / 纯正文回复(无轮次信息):答案正文 + 展示附件 -->
            <template v-else>
              <FinalAnswer
                v-if="finalTextSeg"
                :seg="finalTextSeg"
                pk="m-final"
                plain
                :on-open-path="onOpenPath"
              />
            </template>

            <!-- 展示附件(show_files):任何轮次的都平铺在卡片内容末尾,不被折叠隐藏 -->
            <component v-for="st in attachSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
          </div>
        </div>

        <!-- 过程弹层:点头部状态行 / 折叠条打开,完整过程(思考 / 工具 / 中间正文)只在打开时挂载 -->
        <ProcessModal
          v-if="processOpen"
          :steps="processSteps"
          :summary="processSummary"
          :on-close="() => (processOpen = false)"
        />
      </div>
      <div class="flex items-center gap-2 px-1">
        <span class="text-[10px] tracking-[0.02em] text-text-secondary px-1">Bee · {{ msg.time }}</span>
        <div class="flex items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
          <ActButton :title="copied ? '已复制' : '复制'" :on-click="handleCopy">
            <CheckIcon v-if="copied" />
            <CopyIcon v-else />
          </ActButton>
          <ActButton title="重新生成" :on-click="() => onRegenerate(convId, msg.id)">
            <RefreshIcon />
          </ActButton>
          <ActButton title="分叉到新对话" :on-click="() => onFork(convId, msg.id)">
            <ForkIcon />
          </ActButton>
          <ActButton title="编辑" :on-click="startEdit">
            <EditIcon />
          </ActButton>
          <ActButton title="删除" danger :on-click="() => onDeleteMsg(convId, msg.id)">
            <TrashIcon />
          </ActButton>
        </div>
        <div class="flex-1"></div>
        <StatsLine v-if="!msg.streaming && msg.stats" :stats="msg.stats" :total-chars="totalChars" />
      </div>
    </div>
  </div>
</template>
