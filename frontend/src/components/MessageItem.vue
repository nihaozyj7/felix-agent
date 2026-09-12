<script setup lang="ts">
import { ref, computed, onBeforeUnmount, watch } from 'vue';
import type { AttachmentBatch, ChatMessage, Seg, ToolDisplayMode } from '../types';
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
  TrashIcon,
  UserIcon,
} from './icons';
import ThinkingStep from './ThinkingStep.vue';
import FinalAnswer from './FinalAnswer.vue';
import RoundOutput from './RoundOutput.vue';
import ProcessCollapse from './ProcessCollapse.vue';
import ToolStep from './ToolStep.vue';
import ToolGroup from './ToolGroup.vue';
import Attachments from './Attachments.vue';
import ActButton from './ActButton.vue';
import StatsLine from './StatsLine.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;
type ThinkSeg = Extract<Seg, { type: 'think' }>;

const props = defineProps<{
  convId: string;
  msg: ChatMessage;
  /** 流式回复的渲染播放速率(字符/秒) */
  streamRate: number;
  /** 工具调用展示档位(详细卡片 / 紧凑时间线 / 仅摘要) */
  toolDisplay: ToolDisplayMode;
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

/* 最终答案回合的思考段:最后一段正文前紧邻的 think 段(与最终答案合并渲染) */
const finalThinkSeg = computed(() => {
  const idx = lastTextIdx.value;
  if (idx <= 0) return undefined;
  const prev = segs.value[idx - 1];
  return prev && prev.type === 'think' ? (prev as Extract<Seg, { type: 'think' }>) : undefined;
});

/* 中间步骤:除最后一段正文与其前紧邻的思考段外的所有段(保持段序);展示附件段 */
const midSegs = computed(() => {
  const idx = lastTextIdx.value;
  if (idx < 0) return segs.value;
  const exclude = new Set<number>([idx]);
  const prev = segs.value[idx - 1];
  if (prev && prev.type === 'think') exclude.add(idx - 1);
  return segs.value.filter((_, i) => !exclude.has(i));
});
const showSegs = computed(() => midSegs.value.filter((s) => s.type === 'tool' && s.tool === 'show_files'));
const midStepSegs = computed(() => midSegs.value.filter((s) => !(s.type === 'tool' && s.tool === 'show_files')));

/* 工具调用总数(含 show_files,统计口径与演示一致) */
const toolCount = computed(() => segs.value.filter((s) => s.type === 'tool').length);

/* 是否已进入「最终答案」阶段:乐观预判——数据层最后一段正文其后没有工具段,
 * 即视为最终答案(正文开口就收起前面的执行过程);若随后 tool_begin 到达,
 * 「其后有工具段」会让本计算自动回退为 false,前面的执行过程再展开。
 * 或消息已完成(非流式)。进入后,全部中间步骤合并为一个「执行过程」折叠块。 */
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
type StepRender = { key: string; comp: unknown; props: Record<string, unknown> };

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
  /* 紧凑模式:执行过程折叠块内的步骤统一走时间线行样式 */
  if (compact) for (const r of out) r.props.compact = true;
  return out;
}

/* 进入最终答案阶段且有中间步骤 → 折叠块(midStepSegs)+ 最终答案 + 附件平铺;
 * 否则按段序全量渲染(flat;最后一段正文若已开始播放则标为 final) */
/* ---------- 显示档位(设置面板「工具调用显示」,纯前端偏好) ---------- */
/** 步骤是否走紧凑时间线行(「详细卡片」档关闭) */
const compactSteps = computed(() => props.toolDisplay !== 'detailed');
/** 「仅摘要」档:过程区不渲染步骤内容,只留一行统计 */
const stepsHidden = computed(() => props.toolDisplay === 'summary');

const midSteps = computed(() => buildStepList(midStepSegs.value, () => false, compactSteps.value));
const showSteps = computed(() => buildStepList(showSegs.value.filter(isVisible), () => false));
const flatSteps = computed(() =>
  buildStepList(segs.value, (s) => s === lastTextSeg.value && finalStarted.value)
);
/** 「仅摘要」档下平铺区的兜底:只渲染最终答案(无正文时保持原样,避免整条回复空白) */
const flatStepsForDisplay = computed(() => {
  if (!stepsHidden.value || !lastTextSeg.value) return flatSteps.value;
  return buildStepList([lastTextSeg.value], () => true);
});
const inProcessCollapse = computed(() => finalStarted.value && midStepSegs.value.length > 0);

/* ---------- 工具循环进行中:过程收敛为「进度行」 ---------- */
/** 段是否仍在进行中(思考/正文正在流式接收,或工具仍在运行) */
const isSegRunning = (s: Seg) => (s.type === 'tool' ? s.status === 'running' : s.open);

/** 进度行模式:流式进行中 + 已出现工具调用 + 尚未进入最终答案。
 * 此时不逐张铺开步骤卡片,只保留一行摘要(当前步 + 步数 + 已用时长),点开才看已完成步骤。 */
const progressMode = computed(() => {
  // 「详细卡片」档:保持原有「过程全程平铺」的观感,不做收纳
  if (props.toolDisplay === 'detailed') return false;
  if (!props.msg.streaming || finalStarted.value) return false;
  return segs.value.some((s) => s.type === 'tool' && s.tool !== 'show_files');
});

/** 进度行模式下的段拆分:已完成 → 折叠块内;进行中 → 进度行下方平铺;展示附件 → 平铺 */
const progressSplit = computed(() => {
  const done: Seg[] = [];
  const pending: Seg[] = [];
  const attach: Seg[] = [];
  for (const s of segs.value) {
    if (s.type === 'tool' && s.tool === 'show_files') {
      if (s.attachments && s.attachments.length > 0) attach.push(s);
      continue;
    }
    (isSegRunning(s) ? pending : done).push(s);
  }
  return { done, pending, attach };
});
const doneSteps = computed(() => buildStepList(progressSplit.value.done, () => false, compactSteps.value));
const pendingSteps = computed(() =>
  buildStepList(progressSplit.value.pending, () => false, compactSteps.value)
);
const progressAttachSteps = computed(() => buildStepList(progressSplit.value.attach, () => false));

/** 进度行摘要:当前正在执行的一步 */
const currentStepText = computed(() => {
  const pending = progressSplit.value.pending;
  const last = pending[pending.length - 1];
  if (!last) return '';
  if (last.type === 'tool') return `正在${last.label || toolLabel(last.tool)}`;
  if (last.type === 'think') return '正在思考';
  return '正在输出';
});

/** 进度行已用时长(自本次回复进入流式起计,每秒刷新) */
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
  <div v-if="msg.role === 'user'" class="group flex flex-row-reverse gap-2.5 max-w-full [content-visibility:auto] [contain-intrinsic-size:auto_120px] animate-[msg-in_0.2s_ease]" :id="`msg-${msg.id}`">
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
  <div v-else class="group flex gap-2.5 max-w-full [content-visibility:auto] [contain-intrinsic-size:auto_120px] animate-[msg-in_0.2s_ease]" :id="`msg-${msg.id}`">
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
        <!-- 空状态:流式已开始但尚未收到任何段(思考/正文/工具)时,显示呼吸小球标识正在等待 -->
        <div v-if="msg.streaming && segs.length === 0" class="bubble ai flex items-center gap-2.5">
          <span class="wait-dot" />
          <span class="text-[13px] text-text-secondary">正在等待回复…</span>
        </div>
        <!-- 段序列渲染:思考段 → 思考卡片;正文段 → 中间「正文内容」卡片 / 最后一段「最终答案」气泡;
         * 工具段 → 工具步骤卡片/附件。顺序由段序列保证(数据驱动),工具位置即段序,不依赖文本锚点。
         * 播放中 segments 来自 msg.view(App 层播放视图:已截断文本/段展开状态)。
         * 最终答案开始输出后:全部中间步骤合并为一个「执行过程」折叠块(默认折叠),
         * 展示附件平铺在最终答案之后(参考 tool-call-reply-demo 的 process-collapse)。 -->
        <!-- 工具循环进行中:已完成步骤收进「执行过程」折叠条,气泡内只留进度行 + 当前执行的一步 -->
        <template v-if="progressMode">
          <ProcessCollapse
            :rounds="thinkSegs.length"
            :tool-calls="toolCount"
            running
            :current="currentStepText"
            :elapsed="elapsedText"
            :steps-hidden="stepsHidden"
          >
            <component v-for="st in doneSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
          </ProcessCollapse>
          <template v-if="!stepsHidden">
            <component v-for="st in pendingSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
            <component
              v-for="st in progressAttachSteps"
              :key="st.key"
              :is="st.comp"
              v-bind="st.props"
            />
          </template>
        </template>
        <template v-else-if="inProcessCollapse">
          <ProcessCollapse
            :rounds="thinkSegs.length"
            :tool-calls="toolCount"
            :steps-hidden="stepsHidden"
          >
            <component v-for="st in midSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
          </ProcessCollapse>
          <!-- 最后一段正文 → 最终答案气泡(折叠块之后,附件平铺之前) -->
          <FinalAnswer
            v-if="lastTextSeg"
            :think="finalThinkSeg"
            :seg="lastTextSeg"
            pk="m-final"
            :on-open-path="onOpenPath"
          />
          <component v-for="st in showSteps" :key="st.key" :is="st.comp" v-bind="st.props" />
        </template>
        <template v-else>
          <component
            v-for="st in flatStepsForDisplay"
            :key="st.key"
            :is="st.comp"
            v-bind="st.props"
          />
        </template>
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
