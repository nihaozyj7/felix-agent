<script setup lang="ts">
import { computed } from 'vue';
import FelixScene from './FelixScene.vue';
import { BotIcon } from './icons';
import { toolLabel, toolArgLabel } from '../utils/toolNames';
import { describePermissionReason } from '../utils/permission';

export interface ToolAsk {
  callId: string;
  tool: string;
  args: string;
  /** 需要确认的原因(后端 tool_ask.permissionReason;空 = 普通确认) */
  reason?: string;
}

const props = defineProps<{
  ask: ToolAsk | null;
  onAnswer: (callId: string, allow: boolean) => void;
}>();

/** 工具授权卡片:显示在输入框上方。危险工具(如执行命令)授权时阻塞调用链,
 * 模型暂停等待用户决定(允许一次 / 拒绝)。
 * 布局:头部(标题)→ 代码块(要执行的内容)→ 左下说明 + 右下审批按钮。 */

/** 审批风险(按后端 permissionReason 解析;空/缺省 = 普通确认) */
const risk = computed(() => describePermissionReason(props.ask?.reason));

/** 解析工具参数 JSON(失败时降级为空对象) */
const parsed = computed<Record<string, unknown>>(() => {
  try {
    return (JSON.parse(props.ask?.args || '{}') as Record<string, unknown>) || {};
  } catch {
    return {};
  }
});

/** 主参数候选:按优先级挑选代码块要展示的那一项(命令类直接给命令,其它工具给主要载荷) */
const SNIPPET_KEYS = ['command', 'content', 'new', 'old', 'url', 'note', 'keyword', 'pattern', 'paths', 'path', 'skill', 'dir', 'task_id'];

const snippetKey = computed(() => {
  const o = parsed.value;
  return SNIPPET_KEYS.find((k) => {
    const v = o[k];
    if (typeof v === 'string') return v.trim() !== '';
    if (Array.isArray(v)) return v.length > 0;
    return v !== undefined && v !== null;
  });
});

/** 参数值 → 可读文本(数组换行拼接,对象 JSON 化) */
const argText = (v: unknown): string => {
  let s: string;
  if (typeof v === 'object' && v !== null) s = JSON.stringify(v, null, 2);
  else s = String(v);
  return s;
};

/** 代码块内容:要执行的内容本身(不做标签污染,保持可复制) */
const snippet = computed(() => {
  const k = snippetKey.value;
  if (k) return argText(parsed.value[k]);
  if (!props.ask) return '';
  if (props.ask.tool === 'loop_delivery') return props.ask.args;
  return JSON.stringify(parsed.value, null, 2);
});

/** 代码块小标题(告诉用户这一块是什么:命令 / 内容 / 网址 …) */
const snippetLabel = computed(() => (snippetKey.value ? toolArgLabel(props.ask?.tool ?? '', snippetKey.value) : '参数'));

/** 非主参数(用途 / 可能后果 / 路径 / 超时 等),放到左下说明区 */
const descRows = computed(() => {
  if (!props.ask) return [];
  const o = parsed.value;
  const rows: { label: string; value: string }[] = [];
  for (const [k, v] of Object.entries(o)) {
    if (k === snippetKey.value) continue;
    if (v === undefined || v === null || v === '') continue;

    let value = argText(v);
    if (typeof v === 'boolean') value = v ? '是' : '否';
    rows.push({ label: toolArgLabel(props.ask.tool, k), value });
  }
  return rows;
});
</script>

<template>
  <div
    v-if="ask"
    class="ask-card edge-bar"
    role="alertdialog"
    aria-label="工具授权请求"
  >
    <!-- 头部:图标徽标 + 标题 + 工具名胶囊 + 等待状态 -->
    <div class="flex items-center gap-2.5">
      <FelixScene scene="ask" class="size-9"><span class="ask-badge"><BotIcon /></span></FelixScene>
      <div class="flex-1 min-w-0 flex flex-col gap-0.5">
        <span class="flex items-center gap-2 text-[13px] font-semibold text-text">
          等待授权
          <span class="ask-tool-chip">{{ toolLabel(ask.tool) }}</span>
        </span>
        <span class="flex items-center gap-1.5 text-[11.5px] text-text-secondary">
          <span class="ask-wait-dot" />已暂停生成，请核对操作内容和风险
        </span>
      </div>
    </div>
    <!-- 风险提示:为什么需要确认、风险在哪里(极高危 / 无隔离 / 越出工作区 …) -->
    <div class="ask-risk" :class="risk.level" role="status">
      <span class="ask-risk-label">{{ risk.label }}</span>
      <span class="ask-risk-detail">{{ risk.detail }}</span>
    </div>
    <!-- 代码块:要执行的内容(命令 / 写入内容等),等宽展示、可横向滚动 -->
    <div class="ask-code-box">
      <div class="ask-code-label">{{ snippetLabel }}</div>
      <pre class="ask-code scroll">{{ snippet }}</pre>
    </div>
    <!-- 底部:左侧说明(用途 / 后果等),右侧审批按钮 -->
    <div class="ask-foot">
      <div class="ask-desc scroll">
        <div v-for="(r, i) in descRows" :key="i" class="ask-desc-row">
          <span class="ask-desc-label">{{ r.label }}</span>
          <span class="ask-desc-value">{{ r.value }}</span>
        </div>
        <div v-if="!descRows.length" class="ask-desc-row">
          <span class="ask-desc-value">允许后本次调用继续执行</span>
        </div>
      </div>
      <div class="ask-actions">
        <button class="btn-outline" @click="onAnswer(ask.callId, false)">拒绝</button>
        <button class="btn-primary" :class="{ 'btn-critical': risk.level === 'critical' }" @click="onAnswer(ask.callId, true)">
          {{ risk.level === 'critical' ? '仍要执行' : '允许一次' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 授权卡片:左侧强调竖条 + 柔和强调色渐变背景,与气泡区视觉区隔 */
.ask-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 14px 6px;
  padding: 10px 12px;
  border: 1px solid color-mix(in srgb, var(--accent) 40%, var(--border));
  border-radius: var(--card-radius);
  /* 左侧强调竖线由 .edge-bar 的伪元素画(不用 border-left:圆角卡片上边框会跟着圆角弯) */
  --edge-color: var(--accent);
  background: linear-gradient(
    to right,
    color-mix(in srgb, var(--accent) 8%, var(--bg)),
    var(--bg) 55%
  );
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.18);
  animation: ask-slide 0.22s ease;
}
/* 图标徽标:强调色底 + 圆角方块 */
.ask-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: var(--ctrl-radius);
  color: var(--text);
  background: color-mix(in srgb, var(--accent) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
}
/* 工具名胶囊 */
.ask-tool-chip {
  padding: 1px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 500;
  color: var(--text);
  background: color-mix(in srgb, var(--accent) 16%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
}
/* 等待呼吸点:与流式光标同源动画 */
.ask-wait-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--warning);
  animation: ask-breathe 1.2s ease-in-out infinite;
}
/* 风险提示条:颜色按等级区分(极高危=错误红、高风险=警告、需确认/信息=强调色) */
.ask-risk {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 5px 9px;
  border-radius: var(--ctrl-radius);
  border: 1px solid color-mix(in srgb, var(--accent) 35%, transparent);
  background: color-mix(in srgb, var(--accent) 10%, transparent);
  font-size: 11px;
  line-height: 1.5;
}
.ask-risk-label {
  flex: none;
  font-weight: 600;
  color: var(--text);
}
.ask-risk-detail {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
}
.ask-risk.high {
  border-color: color-mix(in srgb, var(--warning) 55%, transparent);
  background: color-mix(in srgb, var(--warning) 12%, transparent);
}
.ask-risk.high .ask-risk-label {
  color: var(--warning);
}
.ask-risk.critical {
  border-color: color-mix(in srgb, var(--error) 65%, transparent);
  background: color-mix(in srgb, var(--error) 14%, transparent);
}
.ask-risk.critical .ask-risk-label {
  color: var(--error);
}
.ask-risk.critical .ask-risk-detail {
  color: var(--text);
}
/* 极高危的确认按钮用危险色,与普通授权视觉区分(提高优先级压过 .btn-primary 的强调色) */
.ask-actions .btn-primary.btn-critical {
  border-color: var(--error);
  background-color: var(--error);
  background-image: none;
  color: #fff;
  box-shadow: 0 3px 12px color-mix(in srgb, var(--error) 30%, transparent);
}
.ask-actions .btn-primary.btn-critical:hover {
  filter: brightness(1.06);
  box-shadow: 0 5px 16px color-mix(in srgb, var(--error) 40%, transparent);
}
/* 代码块容器:顶部小标题 + 等宽正文 */
.ask-code-box {
  min-width: 0;
  border: 1px solid var(--border);
  border-radius: var(--ctrl-radius);
  background: var(--weak-card);
  overflow: hidden;
}
.ask-code-label {
  padding: 3px 10px;
  font-size: 10.5px;
  line-height: 1.5;
  color: var(--text-secondary);
  border-bottom: 1px solid var(--border);
}
/* 要执行的内容:等宽字体,最长 220px 内滚动(命令可能很长) */
.ask-code {
  margin: 0;
  padding: 8px 10px;
  max-height: 220px;
  overflow: auto;
  font-family: var(--font-mono, ui-monospace, SFMono-Regular, Consolas, monospace);
  font-size: 11.5px;
  line-height: 1.55;
  color: var(--text);
  white-space: pre-wrap;
  word-break: break-all;
}
/* 底部行:左侧说明自适应、右侧按钮固定 */
.ask-foot {
  display: flex;
  align-items: flex-end;
  gap: 10px;
}
/* 说明区(用途 / 可能后果 / 其他参数):次要色小字,最多 3 行内滚动 */
.ask-desc {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 58px;
  overflow: auto;
  font-size: 11px;
  line-height: 1.45;
}
.ask-desc-row {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}
.ask-desc-label {
  flex: none;
  color: var(--text-secondary);
  white-space: nowrap;
}
.ask-desc-label::after {
  content: '：';
}
.ask-desc-value {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-word;
}
/* 审批按钮组 */
.ask-actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
}
@keyframes ask-slide {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
@keyframes ask-breathe {
  0%, 100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.55);
  }
}
</style>
