<script setup lang="ts">
import { useMascot } from '../composables/useMascot';
import search from '../assets/felix-search.webp';
import notes from '../assets/felix-notes.webp';
import ask from '../assets/felix-ask.webp';
import pack from '../assets/felix-pack.webp';
import done from '../assets/felix-done.webp';

import typing from '../assets/felix-type.webp';
import think from '../assets/felix-think.webp';
import err from '../assets/felix-err.webp';
import team from '../assets/felix-team.webp';

import doneFace from '../assets/avatar-done.webp';
import errFace from '../assets/avatar-err.webp';
import typingFace from '../assets/avatar-type.webp';

const scenes = { search, notes, ask, pack, done, type: typing, think, err, team };
// 紧凑面板的标题行用近景，空状态和大插画保持完整坐姿。
const compactScenes = { ...scenes, done: doneFace, err: errFace, type: typingFace };
defineProps<{ scene: keyof typeof scenes; compact?: boolean }>();
const { visible, animated } = useMascot();
</script>

<template>
  <span v-if="visible" aria-hidden="true" class="scene" :class="[scene, { animated }]">
    <img :key="scene" :src="(compact ? compactScenes : scenes)[scene]" draggable="false" alt="" />
  </span>
  <slot v-else />
</template>

<style scoped>
.scene {
  display: inline-flex;
  justify-content: center;
  align-items: end;
  flex: none;
  position: relative;
  pointer-events: none;
  user-select: none;
  background: radial-gradient(ellipse at 50% 75%, var(--active-bg), transparent 70%);
}
.scene img { width: 100%; height: 100%; object-fit: contain; object-position: center bottom; transform-origin: 50% 100%; }
/* 只在进入场景时做一次小动作，阅读表单、日志时保持安静。 */
@media (prefers-reduced-motion: no-preference) {
  .animated img { animation: settle .42s var(--ease-out-soft); }
  .animated.ask img { animation: tilt .72s ease-in-out; }
  .animated.search::after {
    content: '';
    position: absolute;
    left: 24%; top: 47%; width: 8%; aspect-ratio: 1;
    background: var(--pane);
    clip-path: polygon(50% 0, 62% 38%, 100% 50%, 62% 62%, 50% 100%, 38% 62%, 0 50%, 38% 38%);
    opacity: 0;
    animation: glint .72s ease-in-out .38s;
  }
}
@keyframes glint { 50% { opacity: 1; transform: scale(1.25) rotate(90deg); } }
@keyframes settle { from { transform: scale(.96,.91); opacity: .45; } 65% { transform: scale(1.01); } }
@keyframes tilt { 45% { transform: rotate(-5deg); } }
</style>
