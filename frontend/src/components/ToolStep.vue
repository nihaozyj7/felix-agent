<script setup lang="ts">
import { ref, computed, watchEffect, onUnmounted } from 'vue';
import type { Seg, ToolFilePreview } from '../types';
import { toolLabel } from '../utils/toolNames';
import { formatDuration } from '../utils/duration';
import { toolArgsSummary } from '../utils/toolArgs';
import { describeToolCall } from '../utils/toolDesc';
import { isImageFile } from '../utils/textFiles';
import { COMPACT_TOOL } from '../streamModel';
import { formatBytes as fmtSize } from '../utils/format';
import { compactRunSeconds } from '../utils/compact';
import { baseNameOf } from '../utils/workspace';
import { ToolIcon } from './icons';
import StepCard from './StepCard.vue';
import { revealFile } from '../fileViewer';
import TextPreview from '../fileViewer/TextPreview.vue';
import ImagePreview from '../fileViewer/ImagePreview.vue';
import Portal from './Portal.vue';

type ToolSeg = Extract<Seg, { type: 'tool' }>;

const props = defineProps<{
  seg: ToolSeg;
  /** 紧凑时间线行(执行过程折叠块内) */
  compact?: boolean;
  /** 对话 id:工具读过/看过的文件要按工作区解析相对路径(见 PreviewConversationFile) */
  convId?: string;
}>();

/** 工具调用用时格式化 */
function fmtDur(s: ToolSeg): string {
  if (typeof s.durMs !== 'number') return '—';
  return formatDuration(s.durMs, true);
}

const name = computed(() => props.seg.label || toolLabel(props.seg.tool));

/* ---------- 运行中计时 ----------
 * 工具跑起来后每秒刷新「运行中 · 12 秒」:长耗时工具(命令、抓网页、压缩)才分得清
 * 是在正常等待还是卡死。终态仍由 durMs 定格「完成 · 1 分 20 秒」,口径一致。
 * 压缩卡片的计时另有进度(「压缩中 3/5 段 · 42s」),共用同一个 nowTick。 */
const isCompact = computed(() => props.seg.tool === COMPACT_TOOL);
const nowTick = ref(Date.now());
let tickTimer: number | null = null;
const stopTick = () => {
  if (tickTimer !== null) {
    window.clearInterval(tickTimer);
    tickTimer = null;
  }
};
watchEffect(() => {
  stopTick();
  if (props.seg.status !== 'running') return;
  nowTick.value = Date.now();
  tickTimer = window.setInterval(() => (nowTick.value = Date.now()), 1000);
});
onUnmounted(stopTick);
/** 运行中已用毫秒(起始时间戳缺失时 null,只能显示老文案「运行中…」) */
const runningMs = computed(() =>
  typeof props.seg.ts === 'number' ? Math.max(0, nowTick.value - props.seg.ts) : null
);
/** 运行中文案:按整秒向下取整,与终态的「完成 · 1 分 20 秒」同一格式 */
const runningText = computed(() => {
  const ms = runningMs.value;
  if (ms === null) return '运行中…';
  return `运行中 · ${formatDuration(Math.floor(ms / 1000) * 1000)}`;
});
const compactSeconds = computed(() =>
  typeof props.seg.ts === 'number'
    ? compactRunSeconds({ startedAt: props.seg.ts, finished: false }, nowTick.value)
    : 0
);
const compactProgressText = computed(() => {
  const p = props.seg.progress;
  if (!p) return '';
  if (p.total > 0) return `${p.done}/${p.total} 段`;
  return p.phase === 'prepare' ? '准备中' : '';
});
/* 默认折叠(展开看参数/结果);运行中保持头部展示状态 */
const open = ref(false);

const stateText = computed(() => {
  if (isCompact.value) {
    if (props.seg.status === 'running') {
      const p = compactProgressText.value;
      return `${p ? `压缩中 ${p} · ` : '压缩中 '}${compactSeconds.value}s`;
    }
    if (props.seg.status === 'denied') return '已拒绝';
    if (props.seg.status === 'interrupted') return '已中断';
    if (props.seg.status === 'error') {
      return (props.seg.error || '').includes('取消') ? '已取消' : `失败 · ${fmtDur(props.seg)}`;
    }
    return `完成 · ${fmtDur(props.seg)}`;
  }
  return props.seg.status === 'running'
    ? runningText.value
    : props.seg.status === 'done'
      ? `完成 · ${fmtDur(props.seg)}`
      : props.seg.status === 'denied'
        ? '已拒绝'
        : props.seg.status === 'interrupted'
          ? '已中断'
          : '失败';
});
const dotClass = computed(
  () =>
    props.seg.status === 'running'
      ? 'running'
      : props.seg.status === 'done'
        ? 'done'
        : props.seg.status === 'denied'
          ? 'denied'
          : 'error'
);
const showArgs = computed(() => !!props.seg.args && props.seg.args !== '{}');
const showResult = computed(() => !!props.seg.result);
const showFiles = computed(() => !!props.seg.attachments && props.seg.attachments.length > 0);

/** 单行参数摘要(点开展开可见完整参数与结果);压缩卡片显示的是实时进度 */
const previewText = computed(() =>
  isCompact.value ? props.seg.progress?.text || undefined : toolArgsSummary(props.seg.args) || undefined
);

/**
 * 头部标题:优先「动作 + 对象」的短句(读取 a.go 文件 / 查看 src 目录),
 * 参数解析不出来时才回落到工具中文名。折叠着的工具条仍是纯工具名,不受影响。
 * 展开区只展示原始参数与结果——标题已经把参数讲清楚了,不再重复一段可读描述。
 */
const titleParts = computed(() => describeToolCall(props.seg.tool, props.seg.args)?.title ?? []);

/** 结果是否被气泡截断(完整输出已落盘,可按 resultPath 取回) */
const resultTruncated = computed(
  () => !!props.seg.resultPath && (props.seg.resultChars || 0) > [...(props.seg.result || '')].length
);

/** 完整输出预览层:内容直接来自后端 ReadTextPreview(复用气泡路径的预览样式) */
const fullPreview = ref<{ path: string; title: string; content: string; truncated: boolean } | null>(null);
const previewBusy = ref(false);

async function openFullResult() {
  const path = props.seg.resultPath;
  if (!path || previewBusy.value) return;
  const go = window.go;
  if (!go?.main?.App?.ReadTextPreview) return;
  previewBusy.value = true;
  try {
    const res = await go.main.App.ReadTextPreview(path);
    if (res.error || typeof res.content !== 'string') return;
    fullPreview.value = {
      path,
      title: baseNameOf(path),
      content: res.content,
      truncated: res.truncated,
    };
  } finally {
    previewBusy.value = false;
  }
}

/* ---------- 工具读过的文件:气泡内的「查看」入口 ----------
 * read / view_image 的参数路径是**相对工作区**的,前端自己打不开:交给宿主解析 + 判定类型
 * (App.PreviewConversationFile)。文本落到 TextPreview、图片落到 ImagePreview,
 * 其余二进制文件用系统默认程序打开——不给入口的只有「路径为空 / 不是读类工具」。 */
const FILE_VIEW_TOOLS = new Set(['read', 'view_image']);

/** 这次调用读的文件路径(原始参数,可能相对工作区);非读类工具返回空串 */
const readPath = computed(() => {
  if (!FILE_VIEW_TOOLS.has(props.seg.tool)) return '';
  try {
    const obj = JSON.parse(props.seg.args || '{}') as { path?: unknown };
    return typeof obj.path === 'string' ? obj.path.trim() : '';
  } catch {
    return '';
  }
});
/** 按扩展名选文案(真正的类型判定由宿主按魔数做) */
const readIsImage = computed(() => isImageFile(readPath.value));
const readBusy = ref(false);
const readError = ref('');
const fileText = ref<{ path: string; title: string; content: string; truncated: boolean } | null>(null);
const fileImage = ref<{ title: string; src: string; path: string } | null>(null);

async function openReadFile() {
  const api = window.go?.main?.App?.PreviewConversationFile;
  if (!api || !readPath.value || readBusy.value) return;
  readBusy.value = true;
  readError.value = '';
  try {
    const res: ToolFilePreview = await api(props.convId || '', readPath.value);
    if (res.error) {
      readError.value = res.error;
      return;
    }
    if (res.kind === 'image' && res.url) {
      fileImage.value = { title: res.title || readPath.value, src: res.url, path: res.path };
      return;
    }
    if (res.kind === 'text') {
      fileText.value = { path: res.path, title: res.title || readPath.value, content: res.content, truncated: res.truncated };
      return;
    }
    // 不可预览的文件只定位，不执行
    const err = res.path ? await revealFile(res.path) : '';
    if (err) readError.value = err;
  } catch (e) {
    readError.value = e instanceof Error ? e.message : '打开失败';
  } finally {
    readBusy.value = false;
  }
}
</script>

<template>
  <StepCard class-name="tool" :compact="compact" :open="open" :on-toggle="() => (open = !open)">
    <template #icon><ToolIcon /></template>
    <template #label>
      <span v-if="titleParts.length" class="tool-title">
        <template v-for="(p, i) in titleParts" :key="i">
          <code v-if="p.code" class="tool-title-arg">{{ p.t }}</code>
          <template v-else>{{ p.t }}</template>
        </template>
      </span>
      <code v-else class="tool-name">{{ name }}</code>
    </template>
    <template v-if="previewText" #preview>{{ previewText }}</template>
    <template #meta>
      <span class="dot status-dot" :class="dotClass" />
      {{ stateText }}
    </template>
    <!-- 读过的文件:整行可点,文本给「查看」、图片给「预览」,其余直接交给默认程序 -->
    <template v-if="readPath">
      <div class="tool-result">
        <div class="mini-label">读取的文件</div>
        <button
          class="read-file"
          :disabled="readBusy"
          :title="`${readPath}(点击${readIsImage ? '预览图片' : '查看文件内容'})`"
          @click="openReadFile"
        >
          <span class="read-file-icon">{{ readIsImage ? '🖼' : '📄' }}</span>
          <span class="read-file-name">{{ readPath }}</span>
          <span class="read-file-act">{{ readBusy ? '打开中…' : readIsImage ? '预览' : '查看' }}</span>
        </button>
        <div v-if="readError" class="read-file-err">{{ readError }}</div>
      </div>
    </template>
    <template v-if="showArgs">
      <div class="tool-params">
        <div class="mini-label">参数</div>
        <pre><code>{{ seg.args }}</code></pre>
      </div>
    </template>
    <template v-if="showResult">
      <div class="tool-result">
        <div class="result-head">
          <div class="mini-label">结果</div>
          <button v-if="resultTruncated" class="result-open" :disabled="previewBusy" @click="openFullResult">
            {{ previewBusy ? '打开中…' : '查看完整输出' }}
          </button>
        </div>
        <pre class="result-text">{{ seg.result }}</pre>
      </div>
    </template>
    <template v-if="showFiles">
      <div class="tool-result">
        <div class="mini-label">附件</div>
        <div class="tool-files">
          <span v-for="a in seg.attachments" :key="a.path" class="tool-file" :title="a.path">
            📎 {{ a.name }} ({{ fmtSize(a.size) }})
          </span>
        </div>
      </div>
    </template>
    <div v-if="!showArgs && !showResult && !showFiles && !readPath" class="tool-empty">
      {{ seg.status === 'running' ? '正在执行…' : '无输入输出' }}
    </div>
  </StepCard>
  <Portal v-if="fullPreview">
    <TextPreview
      :path="fullPreview.path"
      :title="fullPreview.title"
      :content="fullPreview.content"
      :truncated="fullPreview.truncated"
      :onClose="() => (fullPreview = null)"
    />
  </Portal>
  <!-- 读过的文件:文本走文本预览层、图片走图片预览层(都复用各自的弹层样式) -->
  <TextPreview
    v-if="fileText"
    :path="fileText.path"
    :title="fileText.title"
    :content="fileText.content"
    :truncated="fileText.truncated"
    :onClose="() => (fileText = null)"
  />
  <ImagePreview
    v-if="fileImage"
    :title="fileImage.title"
    :src="fileImage.src"
    :path="fileImage.path"
    :on-close="() => (fileImage = null)"
  />
</template>
