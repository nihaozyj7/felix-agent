<script setup lang="ts">
import greeting from '../assets/felix-greeting.webp';
import hand from '../assets/felix-hand.webp';
import blink from '../assets/felix-blink.webp';
import seat from '../assets/felix-seat.webp';
import tail from '../assets/felix-tail.webp';
import { useMascot } from '../composables/useMascot';

defineProps<{ working: boolean }>();
const { animated } = useMascot();
</script>

<template>
  <div class="portrait" :class="{ working, animated }" aria-hidden="true">
    <svg class="honeycomb" viewBox="0 0 300 200" fill="none" stroke="currentColor" stroke-width="1.3">
      <path d="M43 94 26 84V64L43 54 60 64V84Z M26 84 13 92V108L26 116 39 108V92Z M239 85 257 75 275 85V106L257 116 239 106Z M257 116V131L270 139 283 131V116L270 108Z" />
      <path fill="currentColor" stroke="none" d="M70 20l2 7 7 2-7 2-2 7-2-7-7-2 7-2z M231 130l2 6 6 2-6 2-2 6-2-6-6-2 6-2z" />
    </svg>
    <div :key="String(working)" class="figure">
      <template v-if="working">
        <img :src="tail" alt="" class="tail" />
        <img :src="seat" alt="" />
      </template>
      <template v-else>
        <img :src="greeting" alt="" />
        <img v-if="animated" :src="blink" alt="" class="eyes" />
        <img :src="hand" alt="" class="hand" />
      </template>
    </div>
  </div>
</template>

<style scoped>
.portrait {
  position: relative;
  height: 100%;
  max-height: 34cqw;
  width: 40%;
  user-select: none;
  clip-path: inset(-8% -10% 0);
  background: radial-gradient(ellipse at 50% 80%, var(--active-bg), transparent 73%);
}
.honeycomb {
  position: absolute;
  width: 116%;
  height: 100%;
  left: -8%;
  color: var(--status);
  opacity: .32;
}
/* 以输入框上边沿为支点。身体下半部藏在框后，呼吸时手腕与眼睛跟随同一个坐标系。 */
.figure {
  height: 100%;
  width: 100%;
  position: relative;
  transition: rotate .45s var(--ease-out-soft);
  transform-origin: 50% 100%;
  animation: breathe 5.3s ease-in-out infinite;
}
.figure img {
  position: absolute;
  height: 134%;
  width: auto;
  max-width: none;
  left: 50%;
  translate: -43% 0;
  pointer-events: none;
}
.working .figure img { height: 122%; translate: -50% 0; }
.eyes { opacity: 0; animation: blink 11s steps(1) infinite; }
.hand { transform-origin: 23.3% 53.8%; animation: wave 1.2s ease-in-out .2s; }
.portrait.animated:hover .figure { rotate: 2deg; }
.portrait:not(.animated) .figure, .portrait:not(.animated) .figure img { animation: none; transition: none; }
.tail { transform-origin: 78% 81%; animation: wag 3.8s ease-in-out infinite; }
@keyframes wave {
  0%, 100% { transform: none; }
  20%, 66% { transform: rotate(-7deg); }
  42%, 84% { transform: rotate(6deg); }
}
@keyframes wag { 0%, 100% { transform: rotate(-2deg); } 45% { transform: rotate(7deg); } }
@keyframes breathe { 0%, 100% { transform: none; } 45% { transform: scaleY(.984) rotate(-.7deg); } }
@keyframes blink { 22%, 63%, 66% { opacity: 1; } 23.4%, 64.3%, 67.1% { opacity: 0; } }
@media (prefers-reduced-motion: reduce) {
  .portrait .figure, .portrait .figure img { animation: none; }
  .portrait.animated:hover .figure { rotate: none; }
}
</style>
