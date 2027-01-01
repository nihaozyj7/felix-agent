<script setup lang="ts">
/**
 * 设置 →「工具」子页:权限模式(三档)、协同 Agent 上限、内置工具逐个开关、OCR 引擎下载。
 * 字段修改经 `useSettingsChange` 交回设置弹层落盘(本页不持有草稿);
 * OCR 状态轮询只服务本页,随本页挂载/卸载启停。
 * 单工具只可收紧，不能绕开全局限制。
 */
import { type Component, computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { OCRStatus, Settings } from '../types';
import { COLLAB_MAX_AGENTS_CEILING } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import { CheckIcon, FolderIcon, ForkIcon, ImageIcon, SparkIcon, ToolIcon } from './icons';
import { shellToolName, toolLabel } from '../utils/toolNames';
import { PERMISSION_MODES, permissionModeInfo } from '../utils/permission';
import { useSettingsChange, type SettingsCommit } from '../composables/useSettingsChange';

const props = defineProps<{
  draft: Settings;
  onChange: SettingsCommit;
}>();

const { set, setInput } = useSettingsChange(props);

/** 当前权限模式的文案说明(权限三档的口径只在 utils/permission 一处) */
const modeInfo = computed(() => permissionModeInfo(props.draft.permissionMode));

/* ---- 内置工具清单(设置界面开关用) ---- */
/* 命令执行工具的实时工具名 = 本机 shell 名(pwsh/powershell/cmd/sh):禁用
 * 开关按工具名存,写死旧名 run_command 会导致设置对它不生效 */
interface ToolSetting {
  name: string;
  desc: string;
}

interface ToolGroup {
  title: string;
  icon: Component;
  tools: ToolSetting[];
  includeOcr?: boolean;
}

const toolGroups = computed<ToolGroup[]>(() => [
  {
    title: '文件与检索', icon: FolderIcon,
    tools: [
      { name: 'ls', desc: '列出目录内容，支持递归、文件名、路径和类型过滤和分页' },
      { name: 'read', desc: '分段读取文本文件，支持指定行号和超长行续读' },
      { name: 'grep', desc: '搜索纯文本或正则表达式，支持上下文、文件过滤和命中统计' },
      { name: 'write', desc: '创建或整体覆盖文件，工作区外写入需确认' },
      { name: 'edit', desc: '按原文精确替换，支持同文件批量编辑，工作区外修改需确认' },
      { name: 'show_files', desc: '展示交付文件，支持预览、打开、另存和定位' },
    ],
  },
  {
    title: '命令与后台任务', icon: ToolIcon,
    tools: [
      { name: shellToolName(), desc: '执行命令，可在后台运行。无操作系统隔离：「只读」「工作区」下逐次确认，「YOLO」下直接执行，极危命令仅在 YOLO 下单次确认' },
      { name: 'background', desc: '读取输出、等待或终止后台任务，仅终止任务需要确认' },
    ],
  },
  {
    title: '记忆与技能', icon: SparkIcon,
    tools: [
      { name: 'memory', desc: '读写工作区或全局的长期记忆' },
      { name: 'use_skill', desc: '加载技能正文' },
    ],
  },
  {
    title: '网页与图片', icon: ImageIcon,
    tools: [
      { name: 'web_fetch', desc: '抓取网页并转为 Markdown，必要时用浏览器渲染' },
      { name: 'view_image', desc: '查看图片内容，当前模型不支持图片时由读图模型代看' },
    ],
    includeOcr: true,
  },
]);

/** 最大协同 agent 数的滑杆刻度:0(关闭)~满档,每档一个刻度 */
const COLLAB_MAX_AGENT_TICKS = Array.from({ length: COLLAB_MAX_AGENTS_CEILING + 1 }, (_, i) => i);

/** 滑杆回显值:夹在 0~满档之间,旧数据超档时滑杆与读数都不跑偏 */
const collabMaxClamped = computed(() => {
  const n = Math.floor(Number(props.draft.collabMaxAgents) || 0);
  return Math.min(COLLAB_MAX_AGENTS_CEILING, Math.max(0, n));
});

/* ---- 工具开关 ---- */

const askable = computed(() => new Set(['write', 'edit', 'background', 'memory', 'web_fetch', shellToolName()]));
const setAsk = (name: string, checked: boolean) => {
  const next = { ...props.draft.toolPermissions };
  if (checked) next[name] = 'ask';
  else delete next[name];
  set('toolPermissions', next);
};

const toggleTool = (name: string, on: boolean) => {
  const disabled = on
    ? props.draft.disabledTools.filter((x) => x !== name)
    : props.draft.disabledTools.includes(name)
      ? props.draft.disabledTools
      : [...props.draft.disabledTools, name];
  void props.onChange({ ...props.draft, disabledTools: disabled }, 'now');
};

/* ---- OCR 工具(默认关闭;启用后按需下载推理引擎与模型,下载中轮询进度) ---- */
const ocrStatus = ref<OCRStatus | null>(null);
let ocrPollTimer: number | null = null;

const refreshOcrStatus = async (): Promise<void> => {
  const app = window.go?.main?.App;
  if (!app?.OCRStatus) return;
  try {
    ocrStatus.value = await app.OCRStatus();
  } catch {
    /* 状态查询失败不打断设置界面,下一次轮询再试 */
  }
};
const startOcrPoll = (): void => {
  if (ocrPollTimer !== null) return;
  void refreshOcrStatus();
  ocrPollTimer = window.setInterval(() => {
    if (ocrStatus.value?.downloading) void refreshOcrStatus();
  }, 500);
};
const stopOcrPoll = (): void => {
  if (ocrPollTimer !== null) {
    window.clearInterval(ocrPollTimer);
    ocrPollTimer = null;
  }
};
onMounted(startOcrPoll);
onBeforeUnmount(stopOcrPoll);

const startOcrDownload = async (): Promise<void> => {
  const app = window.go?.main?.App;
  if (!app?.OCRDownload) return;
  try {
    await app.OCRDownload();
  } catch (e) {
    /* 下载错误通过 OCRStatus.error 展示 */
    void e;
  }
  await refreshOcrStatus();
};

const toggleOcr = (on: boolean): void => {
  void props.onChange({ ...props.draft, ocrEnabled: on }, 'now');
  if (on) {
    void refreshOcrStatus().then(() => {
      if (!ocrStatus.value?.installed && !ocrStatus.value?.downloading) void startOcrDownload();
    });
  }
};
</script>

<template>
  <div class="settings-page">
    <SettingsGroup title="权限模式" :icon="CheckIcon">
      <div class="setting-row">
        <div class="setting-label">
          默认权限<small>{{ modeInfo.detail }}</small>
        </div>
        <div class="seg" role="radiogroup" aria-label="权限模式">
          <button
            v-for="m in PERMISSION_MODES"
            :key="m.value"
            type="button"
            :title="m.detail"
            :class="{ on: draft.permissionMode === m.value }"
            @click="set('permissionMode', m.value)"
          >{{ m.label }}</button>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          极危操作<small>格式化磁盘、清空系统目录等不可恢复的操作：「只读」「工作区」下直接拒绝，「YOLO」下需单次确认。命令、网页访问与 MCP 工具没有操作系统隔离，「YOLO」之外一律逐次确认。</small>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="协同 Agent" :icon="ForkIcon">
      <div class="setting-row">
        <div class="setting-label">
          最大协同 Agent 数<small>含出错待重试的 Agent。每个对话默认 5 个，设为 0 关闭派单</small>
        </div>
        <div class="setting-ctrl">
          <div class="slider-scale">
            <input
              type="range"
              min="0"
              :max="COLLAB_MAX_AGENTS_CEILING"
              step="1"
              :value="collabMaxClamped"
              :aria-valuetext="collabMaxClamped === 0 ? '关闭' : `${collabMaxClamped} 个`"
              aria-label="最大协同 agent 数"
              @input="setInput('collabMaxAgents', Number(($event.target as HTMLInputElement).value))"
            />
            <div class="slider-ticks" aria-hidden="true">
              <span
                v-for="n in COLLAB_MAX_AGENT_TICKS"
                :key="n"
                :style="{ left: `calc(9px + ${n / COLLAB_MAX_AGENTS_CEILING} * (100% - 18px))` }"
                :class="{ on: n <= collabMaxClamped }"
              >{{ n === 0 ? '关闭' : n }}</span>
            </div>
          </div>
          <span class="slider-val slider-val-wide">{{ collabMaxClamped === 0 ? '关闭' : `${collabMaxClamped} 个` }}</span>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup v-for="group in toolGroups" :key="group.title" :title="group.title" :icon="group.icon">
      <div v-for="t in group.tools" :key="t.name" class="tool-row">
        <div class="tool-main">
          <span class="tool-label">
            {{ toolLabel(t.name) }}
            <code v-if="toolLabel(t.name) !== t.name">{{ t.name }}</code>
          </span>
          <span class="tool-desc">{{ t.desc }}</span>
        </div>
        <label v-if="askable.has(t.name)" class="flex items-center gap-1 text-xs text-text-secondary whitespace-nowrap" title="只收紧权限，取消后跟随全局模式">
          <input type="checkbox" :checked="draft.toolPermissions[t.name] === 'ask'" @change="setAsk(t.name, ($event.target as HTMLInputElement).checked)" />
          {{ t.name === 'background' ? '终止时询问' : '始终询问' }}
        </label>
        <label class="switch" :title="!draft.disabledTools.includes(t.name) ? '点击停用' : '点击启用'">
          <input type="checkbox" :checked="!draft.disabledTools.includes(t.name)" @change="toggleTool(t.name, ($event.target as HTMLInputElement).checked)" :aria-label="`启用 ${t.name}`" />
          <span></span>
        </label>
      </div>
      <!-- OCR 工具:默认关闭;启用需下载推理引擎与模型(软件默认不打包) -->
      <div v-if="group.includeOcr" class="tool-row">
        <div class="tool-main">
          <span class="tool-label">
            {{ toolLabel('ocr') }}
            <code v-if="toolLabel('ocr') !== 'ocr'">ocr</code>
            <span class="group-tag builtin">默认关闭</span>
          </span>
          <span class="tool-desc">识别图片文字并返回文本与坐标，首次使用需下载引擎与模型</span>
          <span v-if="ocrStatus?.downloading" class="tool-desc">正在下载 OCR 引擎与模型… {{ Math.round(ocrStatus.progress || 0) }}%</span>
          <span v-else-if="ocrStatus?.error" class="tool-desc" style="color: var(--error)">{{ ocrStatus.error }}</span>
          <span v-else-if="ocrStatus?.installed" class="tool-desc">推理引擎与模型已就绪</span>
        </div>
        <button
          type="button"
          class="btn-outline small"
          :disabled="ocrStatus?.downloading"
          @click="startOcrDownload"
        >
          {{ ocrStatus?.downloading ? '下载中…' : ocrStatus?.installed ? '重新下载' : '下载引擎与模型' }}
        </button>
        <label class="switch" :title="draft.ocrEnabled ? '点击关闭 OCR 工具' : '点击启用 OCR 工具'">
          <input type="checkbox" :checked="draft.ocrEnabled" @change="toggleOcr(($event.target as HTMLInputElement).checked)" aria-label="启用 ocr" />
          <span></span>
        </label>
      </div>
    </SettingsGroup>
  </div>
</template>
