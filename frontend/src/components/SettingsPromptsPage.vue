<script setup lang="ts">
/**
 * 设置 →「提示词」子页:提示词片段列表与编辑(PromptsPanel)。
 * 本页只做骨架装配,宿主回调由设置弹层透传。
 */
import type { PromptInfo } from '../types';
import PromptsPanel from './PromptsPanel.vue';

defineProps<{
  /** 列出全部可编辑片段 */
  onList: () => Promise<PromptInfo[]>;
  /** 保存覆盖 */
  onSave: (key: string, text: string) => Promise<void>;
  /** 重置为出厂默认 */
  onReset: (key: string) => Promise<void>;
  /** 样例变量渲染预览 */
  onPreview: (key: string, text: string) => Promise<string>;
  /** 导出整份文件(返回路径) */
  onExport: () => Promise<string>;
  /** 在资源管理器打开片段目录 */
  onOpenDir: (path: string) => void;
  /** 提示词文件所在目录(展示 + 打开) */
  promptDir: string;
}>();
</script>

<template>
  <div class="settings-page">
    <div class="section">
      <PromptsPanel
        :onList="onList"
        :onSave="onSave"
        :onReset="onReset"
        :onPreview="onPreview"
        :onExport="onExport"
        :onOpenDir="onOpenDir"
        :promptDir="promptDir"
      />
    </div>
  </div>
</template>
