<script setup lang="ts">
/**
 * 设置 →「工具」子页:统一审批、协同 Agent 上限、内置工具逐个开关与权限、OCR 引擎下载。
 * 字段修改经 `useSettingsChange` 交回设置弹层落盘(本页不持有草稿);
 * OCR 状态轮询只服务本页,随本页挂载/卸载启停。
 */
import { type Component, computed, onBeforeUnmount, onMounted, ref } from 'vue';
import type { OCRStatus, Settings } from '../types';
import { COLLAB_MAX_AGENTS_CEILING } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import { CheckIcon, FolderIcon, ForkIcon, ImageIcon, SparkIcon, ToolIcon } from './icons';
import { shellToolName, toolLabel } from '../utils/toolNames';
import { useSettingsChange, type SettingsCommit } from '../composables/useSettingsChange';

const props = defineProps<{
  draft: Settings;
  onChange: SettingsCommit;
}>();

const { set, setInput } = useSettingsChange(props);

/* ---- 内置工具清单(设置界面开关用;readOnly 只影响权限下拉是否可用) ---- */
/* 命令执行工具的实时工具名 = 本机 shell 名(pwsh/powershell/cmd/sh):权限与禁用
 * 开关都按工具名存,写死旧名 run_command 会导致设置对它不生效 */
interface ToolSetting {
  name: string;
  desc: string;
  readOnly?: boolean;
  alwaysAsk?: boolean;
  alwaysAuto?: boolean;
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
      { name: 'ls', desc: '列出目录内容，支持递归、文件名、路径和类型过滤和分页', readOnly: true },
      { name: 'read', desc: '分段读取文本文件，支持指定行号和超长行续读', readOnly: true },
      { name: 'grep', desc: '搜索纯文本或正则表达式，支持上下文、文件过滤和命中统计', readOnly: true },
      { name: 'write', desc: '创建或整体覆盖文件，工作区外写入需确认' },
      { name: 'edit', desc: '按原文精确替换，支持同文件批量编辑，工作区外修改需确认' },
      { name: 'show_files', desc: '展示交付文件，支持预览、打开、另存和定位', readOnly: true },
    ],
  },
  {
    title: '命令与后台任务', icon: ToolIcon,
    tools: [
      { name: shellToolName(), desc: '执行命令，可在后台运行。极危命令由本地黑名单拒绝，其余不再逐次确认', alwaysAuto: true },
      { name: 'background', desc: '读取输出、等待或终止后台任务，仅终止任务需要确认' },
    ],
  },
  {
    title: '记忆与技能', icon: SparkIcon,
    tools: [
      { name: 'memory', desc: '读写工作区或全局的长期记忆' },
      { name: 'use_skill', desc: '加载技能正文', readOnly: true },
    ],
  },
  {
    title: '网页与图片', icon: ImageIcon,
    tools: [
      { name: 'web_fetch', desc: '抓取网页并转为 Markdown，必要时用浏览器渲染', readOnly: true },
      { name: 'view_image', desc: '查看图片内容，当前模型不支持图片时由读图模型代看', readOnly: true },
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

/* ---- 工具开关与权限覆盖 ---- */

const toggleTool = (name: string, on: boolean) => {
  const disabled = on
    ? props.draft.disabledTools.filter((x) => x !== name)
    : props.draft.disabledTools.includes(name)
      ? props.draft.disabledTools
      : [...props.draft.disabledTools, name];
  void props.onChange({ ...props.draft, disabledTools: disabled }, 'now');
};

/** 单工具权限覆盖(auto/ask;清除时回退全局) */
const setToolPerm = (name: string, v: 'auto' | 'ask') => {
  const perms = { ...props.draft.toolPermissions, [name]: v };
  void props.onChange({ ...props.draft, toolPermissions: perms }, 'now');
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
    <SettingsGroup title="工具审批" :icon="CheckIcon">
      <div class="setting-row">
        <div class="setting-label">统一审批<small>设置默认授权方式，部分工具可在下方单独调整</small></div>
        <div class="seg" role="radiogroup" aria-label="统一审批模式">
          <button type="button" title="询问:每次工具调用都先确认" :class="{ on: draft.permissionMode === 'ask' }" @click="set('permissionMode', 'ask')">询问</button>
          <button type="button" title="自动:写操作在工作区内直接执行" :class="{ on: draft.permissionMode === 'auto' }" @click="set('permissionMode', 'auto')">自动</button>
          <button type="button" :class="{ on: draft.permissionMode === 'yolo' }" @click="set('permissionMode', 'yolo')">YOLO</button>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">自动批准模式<small>新对话默认开启输入区的「自动批准」，不影响已有对话</small></div>
        <label class="switch" :title="draft.autoApproveDefault ? '点击关闭' : '点击开启'">
          <input
            type="checkbox"
            :checked="draft.autoApproveDefault"
            @change="set('autoApproveDefault', ($event.target as HTMLInputElement).checked)"
            aria-label="自动批准模式"
          />
          <span></span>
        </label>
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
        <select
          class="qs-input perm"
          :value="t.alwaysAuto ? 'auto' : t.alwaysAsk ? 'ask' : draft.toolPermissions[t.name] || 'auto'"
          :disabled="!!t.readOnly || !!t.alwaysAsk || !!t.alwaysAuto"
          :title="t.readOnly ? '只读工具默认放行' : t.alwaysAuto ? '该工具不再逐次确认(极危命令由本地黑名单直接拒绝),此设置不生效' : t.alwaysAsk ? 'yolo 下低危命令放行,高危命令仍需确认;其余模式一律确认' : '自动允许 / 询问'"
          :aria-label="`${t.name} 权限`"
          @change="setToolPerm(t.name, ($event.target as HTMLSelectElement).value as 'auto' | 'ask')"
        >
          <option value="auto">自动允许</option>
          <option value="ask">询问</option>
        </select>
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
