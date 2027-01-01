<script setup lang="ts">
import welcome from '../assets/felix-welcome.webp';
import blink from '../assets/felix-blink.webp';
import seat from '../assets/felix-seat.webp';
import tail from '../assets/felix-tail.webp';
import { FolderIcon } from './icons';
import { baseNameOf } from '../utils/workspace';

defineProps<{ workspace: string; recent: string[] }>();
defineEmits<{ choose: [path?: string] }>();

const tips = [
  '直接粘贴截图，让 Felix 帮你分析界面问题。',
  '把文件拖进输入框，让 Felix 帮你提取重点和待办事项。',
  '贴上报错信息和操作步骤，让 Felix 帮你定位问题。',
  '需要比较方案时，可以让 Felix 按成本、风险和耗时列一张表。',
  '你可以让 Felix 记住偏好，比如「以后用中文写代码注释」。',
  '处理复杂任务时，可以让 Felix 先列计划，等你确认再动手。',
];
const tip = tips[Math.floor(Math.random() * tips.length)];
</script>

<template>
  <section class="flex flex-1 flex-col items-center justify-center px-5 py-4 text-center text-[13px] text-text-secondary">
    <div class="felix-welcome-art" :class="{ 'felix-working-art': workspace }" :aria-label="'Felix'">
      <template v-if="workspace">
        <img :src="seat" alt="" draggable="false" class="felix-art-layer" />
        <img :src="tail" alt="" draggable="false" class="felix-art-layer felix-tail" />
      </template>
      <template v-else>
        <img :src="welcome" alt="" draggable="false" class="felix-art-layer" />
        <img :src="blink" alt="" draggable="false" class="felix-art-layer felix-blink" />
      </template>
    </div>
    <h2 class="mt-4 max-w-full break-all text-xl font-semibold text-text" :title="workspace || undefined">
      {{ workspace ? `在 ${baseNameOf(workspace)} 中开始工作` : '今天想做点什么？' }}
    </h2>
    <p v-if="workspace" class="mt-2">告诉 Felix 你想完成什么，或让它先介绍这个项目。</p>
    <template v-else>
      <p class="mt-2">直接开始对话，或选择工作区，让 Felix 帮你处理本地文件。</p>
      <button class="btn-outline mt-5 inline-flex items-center gap-2" @click="$emit('choose')">
        <FolderIcon class="size-4" />选择工作区
      </button>
      <div v-if="recent.length" class="mt-4 flex max-w-full items-center gap-2">
        <span class="shrink-0">最近</span>
        <template v-for="(path, i) in recent" :key="path">
          <span v-if="i" aria-hidden="true">·</span>
          <button class="max-w-36 truncate text-text hover:underline" :title="path" @click="$emit('choose', path)">{{ baseNameOf(path) }}</button>
        </template>
      </div>
    </template>
    <p class="mt-6 max-w-md text-xs leading-relaxed">💡 {{ tip }}</p>
  </section>
</template>

<style scoped>
.felix-welcome-art {
  position: relative;
  height: clamp(80px, 22vh, 184px);
  aspect-ratio: 507 / 640;
  flex-shrink: 0;
  animation: felix-breathe 4s ease-in-out infinite;
}
.felix-art-layer {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  user-select: none;
  pointer-events: none;
}
.felix-blink {
  animation: felix-blink 5s steps(1, end) infinite;
}
.felix-tail {
  transform-origin: 82% 80%;
  animation: felix-tail 3.6s ease-in-out infinite;
}
@keyframes felix-breathe {
  0%, 100% { transform: translateY(0); }
  50% { transform: translateY(-2px); }
}
@keyframes felix-blink {
  0%, 92%, 100% { opacity: 0; }
  94%, 98% { opacity: 1; }
}
@keyframes felix-tail {
  0%, 100% { transform: rotate(0); }
  50% { transform: rotate(4deg); }
}
@media (prefers-reduced-motion: reduce) {
  .felix-welcome-art, .felix-blink, .felix-tail { animation: none; }
  .felix-blink { opacity: 0; }
}
</style>
