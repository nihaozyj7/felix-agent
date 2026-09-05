<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { ChatMessage, Seg } from '../types';
import { splitTurns, msgText, isInContext, estimateMsgTokens, estimateCarriedTokens, fmtTokensShort, type ContextTurn } from '../utils/contextCanvas';
import { CloseIcon } from './icons';
import ToolStep from './ToolStep.vue';

const props = defineProps<{
  open: boolean;
  messages: ChatMessage[];
  /** 模型上下文 token 上限(0 = 未知,隐藏占比条) */
  ctxLimit: number;
  /** 压缩阈值(%):占比条上的警示刻度线 */
  compressThreshold: number;
  onClose: () => void;
  onToggleMsg: (msgId: string, inContext: boolean) => void;
  onSetAll: (inContext: boolean) => void;
  onToggleTool: (msgId: string, segId: string, carry: boolean) => void;
  onTextOnly: () => void;
}>();

/* 回合切分:user + 其后 AI 为一个画布单元(与后端 splitMessageTurns 口径一致) */
const turns = computed(() => splitTurns(props.messages));

/* 回合 token 估算:user + AI 正文合计 */
const turnTokens = (t: ContextTurn): number =>
  (t.user ? estimateMsgTokens(t.user) : 0) + (t.ai ? estimateMsgTokens(t.ai) : 0);

const carried = computed(() => props.messages.filter(isInContext).length);

/* ---------- 顶部 token 占比条 ---------- */

/** 已携带 token 估算 */
const carriedTokens = computed(() => estimateCarriedTokens(props.messages));
/** 全部消息 token 估算(携带 + 未携带,用于条的灰色段) */
const totalTokens = computed(() => props.messages.reduce((s, m) => s + estimateMsgTokens(m), 0));
/** 已携带占比(相对上下文上限,%;上限未知时为 0) */
const carryPct = computed(() => (props.ctxLimit > 0 ? Math.min(100, (carriedTokens.value / props.ctxLimit) * 100) : 0));
/** 未携带消息在条中的宽度(相对上限;与携带段合计可能不足 100%) */
const uncarriedPct = computed(() =>
  props.ctxLimit > 0 ? Math.min(100 - carryPct.value, ((totalTokens.value - carriedTokens.value) / props.ctxLimit) * 100) : 0
);
/** 占比是否达到/超过压缩阈值(警示色) */
const overThreshold = computed(() => props.ctxLimit > 0 && carryPct.value >= props.compressThreshold);
/** 阈值刻度线位置(%);阈值非法时不显示 */
const thresholdPct = computed(() =>
  props.ctxLimit > 0 && props.compressThreshold > 0 && props.compressThreshold < 100 ? props.compressThreshold : null
);

/* ---------- AI 回复逐轮展开:按段模型的 round 字段分组 ---------- */

/** 单轮内的段(保持原始顺序) */
interface CanvasRound {
  round: number;
  segs: Seg[];
}
/** AI 消息的逐轮视图(无 segments 的旧数据回退为单文本轮) */
interface AiRounds {
  rounds: CanvasRound[];
  /** 老数据兜底:纯文本全文 */
  fallbackText: string;
  toolCount: number;
}

const roundCache = new Map<string, AiRounds>();
function aiRounds(m: ChatMessage): AiRounds {
  const hit = roundCache.get(m.id);
  if (hit) return hit;
  let out: AiRounds;
  const segs = m.segments || [];
  if (segs.length === 0) {
    out = { rounds: [], fallbackText: msgText(m), toolCount: 0 };
  } else {
    const rounds: CanvasRound[] = [];
    for (const s of segs) {
      const r = typeof s.round === 'number' ? s.round : 0;
      let bucket = rounds.find((b) => b.round === r);
      if (!bucket) {
        bucket = { round: r, segs: [] };
        rounds.push(bucket);
      }
      bucket.segs.push(s);
    }
    out = {
      rounds,
      fallbackText: '',
      toolCount: segs.filter((s) => s.type === 'tool').length,
    };
  }
  roundCache.set(m.id, out);
  return out;
}

/* 折叠状态:每条 AI 消息一个「默认全收起」的展开集合(key = 消息id:段id) */
const expanded = ref(new Set<string>());
const toggleExpand = (key: string) => {
  const next = new Set(expanded.value);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  expanded.value = next;
};

/** 正文/思考段的一行预览 */
function segPreview(s: Extract<Seg, { type: 'text' | 'think' }>): string {
  const oneLine = s.text.replace(/\s+/g, ' ').trim();
  return oneLine.length > 140 ? oneLine.slice(0, 140) + '…' : oneLine;
}

/* Esc 关闭(组件由外层 v-if 控制、仅在打开时创建,immediate 确保监听注册) */
watch(
  () => props.open,
  (open) => {
    if (!open) return;
    expanded.value = new Set();
    roundCache.clear();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') props.onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  },
  { immediate: true }
);
</script>

<template>
  <div v-if="open" class="overlay" @click="onClose">
    <div class="dialog ctx-canvas" @click.stop>
      <div class="dialog-head">
        <span>上下文画布</span>
        <span class="ctx-carried-hint">携带 {{ carried }}/{{ messages.length }} 条</span>
        <button class="icon-btn" aria-label="关闭" @click="onClose">
          <CloseIcon />
        </button>
      </div>
      <!-- token 占比条 -->
      <div v-if="ctxLimit > 0" class="ctx-token-bar-row">
        <span class="ctx-token-label">
          已携带 ≈{{ fmtTokensShort(carriedTokens) }} / {{ fmtTokensShort(ctxLimit) }} tokens
          <template v-if="overThreshold">(已达压缩阈值)</template>
        </span>
        <div class="ctx-token-bar" :class="{ over: overThreshold }">
          <div class="ctx-token-carried" :style="{ width: carryPct + '%' }" />
          <div class="ctx-token-uncarried" :style="{ width: uncarriedPct + '%' }" />
          <div v-if="thresholdPct !== null" class="ctx-token-threshold" :style="{ left: thresholdPct + '%' }" />
        </div>
      </div>
      <div class="dialog-body ctx-canvas-body">
        <div v-if="turns.length === 0" class="ctx-empty">暂无消息</div>
        <div v-for="t in turns" :key="t.key" class="ctx-turn-card">
          <div class="ctx-turn-head">
            <span class="ctx-turn-title">回合</span>
            <span class="ctx-turn-tokens">≈{{ fmtTokensShort(turnTokens(t)) }} tokens</span>
          </div>
          <!-- 用户消息行 -->
          <label v-if="t.user" class="ctx-msg-row">
            <input
              type="checkbox"
              class="flex-none accent-[var(--status)] cursor-pointer"
              :checked="t.user.inContext !== false"
              @change="onToggleMsg(t.user.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="ctx-role ctx-role-user">你</span>
            <span class="ctx-msg-text">{{ msgText(t.user).replace(/\s+/g, ' ') || '(空)' }}</span>
          </label>
          <!-- AI 回复:逐轮展开 -->
          <div v-if="t.ai" class="ctx-ai-block">
            <label class="ctx-msg-row">
              <input
                type="checkbox"
                class="flex-none accent-[var(--status)] cursor-pointer"
                :checked="t.ai.inContext !== false"
                @change="onToggleMsg(t.ai.id, ($event.target as HTMLInputElement).checked)"
              />
              <span class="ctx-role ctx-role-ai">AI</span>
              <span class="ctx-msg-text">
                {{
                  (() => {
                    const r = aiRounds(t.ai!);
                    return r.fallbackText ? (r.fallbackText.replace(/\s+/g, ' ').slice(0, 160) || '(空)') : `共 ${r.rounds.length} 轮 · 工具调用 ${r.toolCount} 次`;
                  })()
                }}
              </span>
            </label>
            <!-- 老数据(无段模型):纯文本,无轮结构 -->
            <div v-if="aiRounds(t.ai).fallbackText" class="ctx-rounds" />
            <template v-else>
              <div v-for="r in aiRounds(t.ai).rounds" :key="r.round" class="ctx-round">
                <div class="ctx-round-label">第 {{ r.round + 1 }} 轮</div>
                <template v-for="s in r.segs" :key="s.id">
                  <!-- 思考段:折叠,不随上下文发送 -->
                  <div v-if="s.type === 'think'" class="ctx-seg ctx-seg-think">
                    <button class="ctx-seg-head" @click="toggleExpand(t.ai!.id + ':' + s.id)">
                      <span class="ctx-seg-chevron">{{ expanded.has(t.ai!.id + ':' + s.id) ? '▾' : '▸' }}</span>
                      <span class="ctx-seg-kind">思考</span>
                      <span class="ctx-seg-preview">{{ segPreview(s) || '(空)' }}</span>
                      <span class="ctx-seg-tag">不发送</span>
                    </button>
                    <pre v-if="expanded.has(t.ai!.id + ':' + s.id)" class="ctx-seg-body">{{ s.text }}</pre>
                  </div>
                  <!-- 正文段:折叠,携带勾选随整条 AI 消息 -->
                  <div v-else-if="s.type === 'text'" class="ctx-seg ctx-seg-text">
                    <button class="ctx-seg-head" @click="toggleExpand(t.ai!.id + ':' + s.id)">
                      <span class="ctx-seg-chevron">{{ expanded.has(t.ai!.id + ':' + s.id) ? '▾' : '▸' }}</span>
                      <span class="ctx-seg-kind">正文</span>
                      <span class="ctx-seg-preview">{{ segPreview(s) || '(空)' }}</span>
                    </button>
                    <pre v-if="expanded.has(t.ai!.id + ':' + s.id)" class="ctx-seg-body">{{ s.text }}</pre>
                  </div>
                  <!-- 工具段:复用气泡内工具条(状态/参数/结果/附件),勾选可跨请求携带 -->
                  <div v-else class="ctx-seg ctx-seg-tool">
                    <ToolStep :seg="s" />
                    <label class="ctx-tool-hint ctx-tool-carry">
                      <input
                        type="checkbox"
                        class="flex-none accent-[var(--status)] cursor-pointer"
                        :checked="s.inContext === true"
                        :disabled="t.ai!.inContext === false"
                        @change="onToggleTool(t.ai!.id, s.id, ($event.target as HTMLInputElement).checked)"
                      />
                      {{
                        s.inContext === true
                          ? '已勾选跨请求携带(压缩时不裁剪)'
                          : '工具往返仅当次请求参与推理,默认不跨请求携带'
                      }}
                    </label>
                  </div>
                </template>
              </div>
            </template>
          </div>
        </div>
      </div>
      <div class="flex-none flex items-center gap-2 px-4 py-3 border-t border-border">
        <button class="btn-outline" @click="onSetAll(true)">全部携带</button>
        <button class="btn-outline" @click="onTextOnly()">仅正文携带</button>
        <button class="btn-outline" @click="onSetAll(false)">清空上下文</button>
        <button class="btn-solid ml-auto" @click="onClose">完成</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 近全屏画布弹窗 */
.ctx-canvas {
  width: min(1100px, 94vw);
  height: 86vh;
  max-height: 86vh;
}
.ctx-carried-hint {
  margin-left: auto;
  margin-right: 8px;
  font-size: 12px;
  font-weight: normal;
  color: var(--text-secondary);
}
.ctx-canvas-body {
  overflow-y: auto;
  padding: 16px;
  gap: 12px;
}
.ctx-empty {
  padding: 24px;
  text-align: center;
  font-size: 12px;
  color: var(--text-secondary);
}
.ctx-turn-card {
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--bg);
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.ctx-turn-head {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 11px;
  color: var(--text-secondary);
}
.ctx-turn-tokens {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}
.ctx-msg-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
  cursor: pointer;
  font-size: 12px;
  padding: 2px 0;
}
.ctx-role {
  flex: none;
  width: 30px;
  text-align: center;
  font-size: 10px;
  line-height: 18px;
  border-radius: 3px;
}
.ctx-role-user {
  color: #fff;
  background: var(--status);
}
.ctx-role-ai {
  color: var(--text-secondary);
  background: var(--default);
  border: 1px solid var(--border);
}
.ctx-msg-text {
  flex: 1;
  min-width: 0;
  color: var(--text);
  line-height: 1.5;
  word-break: break-word;
}

/* ---- token 占比条 ---- */
.ctx-token-bar-row {
  flex: none;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--border);
}
.ctx-token-label {
  flex: none;
  font-size: 11px;
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.ctx-token-bar {
  position: relative;
  flex: 1;
  height: 8px;
  border-radius: 4px;
  background: var(--default);
  overflow: hidden;
  display: flex;
}
.ctx-token-carried {
  height: 100%;
  background: var(--status);
  transition: width 0.2s;
}
.ctx-token-uncarried {
  height: 100%;
  background: var(--scrollbar-thumb, #555);
  opacity: 0.45;
  transition: width 0.2s;
}
.ctx-token-bar.over .ctx-token-carried {
  background: var(--warning);
}
.ctx-token-threshold {
  position: absolute;
  top: -2px;
  bottom: -2px;
  width: 2px;
  background: var(--warning);
}

/* ---- 逐轮展开 ---- */
.ctx-ai-block {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ctx-rounds:empty {
  display: none;
}
.ctx-round {
  margin-left: 38px;
  border-left: 2px solid var(--border);
  padding-left: 10px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ctx-round-label {
  font-size: 10px;
  color: var(--text-secondary);
}
.ctx-seg {
  border: 1px solid var(--border);
  border-radius: 4px;
  background: var(--default);
  overflow: hidden;
}
.ctx-seg-tool {
  background: transparent;
  border: none;
}
.ctx-tool-hint {
  font-size: 10px;
  color: var(--text-secondary);
  padding: 0 2px 2px;
}
.ctx-tool-carry {
  display: flex;
  align-items: center;
  gap: 5px;
  cursor: pointer;
  padding: 2px 4px 4px;
}
.ctx-tool-carry input:disabled {
  cursor: not-allowed;
}
.ctx-seg-head {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 4px 8px;
  font-size: 12px;
  color: var(--text);
  background: none;
  border: none;
  cursor: pointer;
  text-align: left;
}
.ctx-seg-head:hover {
  background: var(--hover-overlay);
}
.ctx-seg-chevron {
  flex: none;
  color: var(--text-secondary);
  font-size: 10px;
}
.ctx-seg-kind {
  flex: none;
  font-size: 10px;
  padding: 1px 5px;
  border-radius: 3px;
  color: var(--text-secondary);
  border: 1px solid var(--border);
}
.ctx-seg-think .ctx-seg-kind {
  opacity: 0.75;
}
.ctx-seg-preview {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: var(--text-secondary);
}
.ctx-seg-tag {
  flex: none;
  font-size: 10px;
  color: var(--warning);
  border: 1px dashed var(--warning);
  border-radius: 3px;
  padding: 0 4px;
}
.ctx-seg-body {
  margin: 0;
  padding: 6px 10px;
  border-top: 1px solid var(--border);
  max-height: 220px;
  overflow-y: auto;
  font-size: 11px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--text);
  font-family: inherit;
}
</style>
