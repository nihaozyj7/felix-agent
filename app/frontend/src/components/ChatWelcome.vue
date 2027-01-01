<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { FolderIcon, RefreshIcon, ThinkIcon } from './icons';
import { baseNameOf } from '../utils/workspace';
import FelixPortrait from './FelixPortrait.vue';
import FelixScene from './FelixScene.vue';
import { useMascot } from '../composables/useMascot';

const props = defineProps<{ visible: boolean; convId: string; workspace: string; images: number; files: number; recent: string[] }>();
defineEmits<{ choose: [path?: string] }>();

const generalTips = [
  '粘贴截图，我可以帮你排查界面问题。',
  '把文件拖到输入框，我可以帮你提取重点和待办事项。',
  '贴上报错信息和操作步骤，我可以帮你定位问题。',
  '比较几个方案时，试试让我按成本、风险和耗时列一张表。',
  '可以让我记住你的偏好，例如「以后用中文写代码注释」。',
  '任务比较复杂？可以让我先列计划，等你确认再动手。',
];
const tips = computed(() => {
  if (props.images && props.files) return [
    '试试让我对照图片和文档，标出不一致的地方。',
    '可以指定以哪个附件为准，再让我列出修改建议。',
  ];
  if (props.images) return [
    '指出画面里的具体位置，比如「右上角的按钮」，能让我更快找到重点。',
    '排查界面问题时，可以补充你原本期待看到的效果。',
  ];
  if (props.files) return [
    '可以让我在每条结论后面标出文件名和原文出处。',
    '只想先看建议？可以告诉我「先分析，不修改文件」。',
    '整理待办时，可以让我把负责人和截止日期也列出来。',
  ];
  return generalTips;
});
const tipIndex = ref(0);
watch([() => props.visible, () => props.convId, tips], () => {
  if (props.visible) tipIndex.value = Math.floor(Math.random() * tips.value.length);
}, { immediate: true });
const project = computed(() => baseNameOf(props.workspace));
const { visible: showMascot } = useMascot();
const attachmentScene = computed(() => props.images ? 'search' : props.files ? 'notes' : null);
const caption = computed(() => {
  if (props.images && props.files) return '图片和文件都已添加。想让我对照检查哪些内容？';
  if (props.images) return props.images > 1 ? '想让我对比这几张图，还是逐张分析？' : '图片已添加。想让我重点看哪里？';
  if (props.files) return props.files > 1 ? '想让我对比这些附件，还是合并整理成清单？' : '附件已添加。需要我提取重点，还是整理成清单？';
  return props.workspace ? '工作区已就绪。要不要先看看项目结构？' : '直接和我聊聊，或选一个工作区一起处理文件。';
});
</script>

<template>
  <!-- 只有一份输入框，首条消息前后只换布局，不重挂草稿、输入法或拖放监听。 -->
  <div :class="visible ? 'welcome' : 'contents'">
    <div v-if="visible" class="greeting">
      <div class="copy min-w-0">
        <h2 class="truncate font-semibold text-text" :title="workspace || undefined">
          {{ workspace ? project : '今天想做点什么？' }}
        </h2>
        <p class="mt-2 text-[13px] text-text-secondary">{{ caption }}</p>
        <button class="workspace-btn mt-4 inline-flex max-w-full items-center gap-2 rounded-ctrl text-[13px] font-medium" :title="workspace || undefined" @click="$emit('choose')">
          <FolderIcon class="size-4" />{{ workspace ? '打开工作区' : '选择工作区' }}
        </button>
      </div>
      <template v-if="showMascot">
        <div v-if="attachmentScene" class="review flex justify-center items-end">
          <FelixScene :scene="attachmentScene" class="h-full aspect-square" />
        </div>
        <FelixPortrait v-else :working="!!workspace" />
      </template>
    </div>
    <slot />
    <div v-if="visible" class="foot text-xs text-text-secondary">
      <div v-if="!workspace && recent.length" class="recent flex items-center gap-2">
        <span class="shrink-0 mr-1">最近使用</span>
        <button v-for="path in recent" :key="path" class="inline-flex min-w-0 items-center gap-1.5 rounded-ctrl bg-weak-card px-2.5 py-1.5 text-text transition-colors hover:bg-active-bg hover:text-link" :title="path" @click="$emit('choose', path)">
          <FolderIcon class="size-3.5 shrink-0 text-text-secondary" />
          <span class="truncate">{{ baseNameOf(path) }}</span>
        </button>
      </div>
      <div class="tip flex items-center gap-2">
        <ThinkIcon class="size-3.5 shrink-0" />
        <span aria-live="polite">{{ tips[tipIndex] }}</span>
        <button class="shrink-0 rounded-xs p-1 hover:text-text hover:bg-hover-overlay" title="换一条提示" aria-label="换一条提示" @click="tipIndex = (tipIndex + 1) % tips.length"><RefreshIcon class="size-3" /></button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.welcome {
  container-type: size;
  width: min(740px, 92%);
  margin-inline: auto;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  justify-content: center;
  padding-bottom: min(5vh, max(0px, 100vh - 700px));
}
.greeting {
  display: flex;
  align-items: end;
  justify-content: space-between;
  min-height: 0;
  height: clamp(152px, 32cqh, 226px);
  padding-inline: 14px 3%;
  position: relative;
}
.review { width: 40%; height: 94%; max-height: 32cqw; }
.copy { padding-bottom: clamp(18px, 4cqh, 36px); flex: 1; }
h2 { font-size: clamp(23px, 4cqw, 30px); line-height: 1.35; }
.workspace-btn {
  background: var(--active-bg);
  color: var(--link);
  padding: 7px 12px;
  transition: background-color .18s;
}
.workspace-btn:hover { background: var(--active-bg-hover); }
.foot { padding: 16px 14px 0; }
.recent { margin-bottom: 14px; }
.tip { min-height: 24px; }
@container (width < 580px) {
  .greeting, .foot { padding-inline: 10px; }
  .welcome :deep(.send-shortcut) { display: none; }
  .copy p { max-width: 20em; }
  .workspace-btn { margin-top: 10px; }
}
@container (height < 600px) {
  .welcome :deep(textarea) { max-height: 21cqh; }
  .foot { padding-top: 10px; }
  .recent { margin-bottom: 6px; }
  .welcome:has(.welcome-tray) .tip { display: none; }
}
</style>
