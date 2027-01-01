<script setup lang="ts">
import { ref, toRef } from 'vue';
import greeting from '../assets/felix-greeting.webp';
import left from '../assets/felix-greeting-left.webp';
import right from '../assets/felix-greeting-right.webp';
import hand from '../assets/felix-hand.webp';
import eyes from '../assets/felix-gaze.webp';
import blinkEyes from '../assets/felix-blink.webp';
import seat from '../assets/felix-seat.webp';
import seatLeft from '../assets/felix-seat-left.webp';
import seatRight from '../assets/felix-seat-right.webp';
import tail from '../assets/felix-tail.webp';
import sleep from '../assets/felix-sleep.webp';
import FelixScene from './FelixScene.vue';
import { useMascot } from '../composables/useMascot';
import { usePortrait } from '../composables/usePortrait';

const props = defineProps<{ scene: 'welcome' | 'workspace' | 'search' | 'notes' }>();
const emit = defineEmits<{ tip: [] }>();
const root = ref<HTMLElement | null>(null);
const { animated } = useMascot();
const { sleeping, typing, blink, hidden } = usePortrait(root, animated, toRef(props, 'scene'));
const happy = ref(false);
function greet() {
  emit('tip');
  if (animated.value) happy.value = true;
}
</script>

<template>
  <button ref="root" type="button" class="portrait rounded-card" :class="{ animated: animated && !hidden, typing, happy }"
    title="换一条提示" aria-label="和 Felix 打招呼，换一条提示" @mousedown.prevent @click="greet">
    <svg class="honeycomb" aria-hidden="true" viewBox="0 0 300 200" fill="none" stroke="currentColor" stroke-width="1.3">
      <path d="M43 94 26 84V64L43 54 60 64V84Z M26 84 13 92V108L26 116 39 108V92Z M239 85 257 75 275 85V106L257 116 239 106Z M257 116V131L270 139 283 131V116L270 108Z" />
      <path fill="currentColor" stroke="none" d="M70 20l2 7 7 2-7 2-2 7-2-7-7-2 7-2z M231 130l2 6 6 2-6 2-2 6-2-6-6-2 6-2z" />
    </svg>
    <Transition name="pose" :css="animated && !hidden">
      <span v-if="sleeping" key="sleep" class="figure nap" aria-hidden="true">
        <img :src="sleep" alt="" /><span class="zzz">z</span><span class="zzz later">Z</span>
      </span>
      <span v-else :key="scene" class="figure" :class="scene" aria-hidden="true">
        <span class="body">
          <template v-if="scene === 'workspace' || scene === 'welcome'">
            <!-- 耳根和手腕预留重叠，图层共用画布和呼吸支点。 -->
            <img v-if="scene === 'workspace'" :src="tail" class="tail" alt="" />
            <img :src="scene === 'welcome' ? left : seatLeft" class="ear left" alt="" />
            <img :src="scene === 'welcome' ? right : seatRight" class="ear right" alt="" />
            <img :src="scene === 'welcome' ? greeting : seat" alt="" />
            <template v-if="scene === 'welcome'">
              <span v-if="animated" class="eye-window"><img :src="eyes" alt="" class="gaze" /></span>
              <img v-if="animated" :src="blinkEyes" alt="" class="lids" :class="{ closed: blink }" />
              <img :src="hand" alt="" class="hand" />
            </template>
          </template>
          <FelixScene v-else :scene="scene" class="review" />
        </span>
      </span>
    </Transition>
    <span v-if="happy && animated" aria-hidden="true" class="spark" @animationend.self="happy = false">✦</span>
  </button>
</template>

<style scoped>
.portrait {
  position: relative;
  height: 100%;
  max-height: 34cqw;
  width: 40%;
  flex: none;
  user-select: none;
  clip-path: inset(-8% -10% 0);
  background: radial-gradient(ellipse at 50% 80%, var(--active-bg), transparent 73%);
}
.portrait:focus-visible { outline-offset: -2px; }
.honeycomb {
  position: absolute;
  top: 0;
  width: 116%;
  height: 100%;
  left: -8%;
  color: var(--status);
  opacity: .32;
}
.figure, .body { position: absolute; inset: 0; transform-origin: 50% 100%; pointer-events: none; }
.body img {
  position: absolute;
  top: 0;
  height: 134%;
  width: auto;
  max-width: none;
  left: 50%;
  translate: -43% 0;
}
.workspace img { height: 122%; translate: -50% 0; }
/* 只让虹膜在眼眶内移动，眼线、刘海和脸颊不跟着滑。 */
.eye-window {
  position: absolute;
  top: 0;
  left: 50%;
  height: 134%;
  aspect-ratio: 507 / 640;
  translate: -43% 0;
  mask: url('../assets/felix-eye-mask.webp') center / 100% 100%;
}
.eye-window .gaze { inset: 0; height: 100%; translate: none; }
.review { position: absolute; inset: 6% 0 0; width: 100%; height: 94%; background: none; }
.nap img { position: absolute; bottom: -1px; left: 50%; transform: translateX(-50%); width: 100%; height: 90%; object-fit: contain; object-position: center bottom; }
.zzz { position: absolute; top: 24%; left: 82%; font: italic 600 14px/1 monospace; color: var(--link); opacity: 0; }
.lids { opacity: 0; }
.closed { opacity: 1; }
.left { transform-origin: 22% 16%; }
.right { transform-origin: 55% 10%; }
.workspace .left { transform-origin: 16% 23%; }
.workspace .right { transform-origin: 65% 16%; }
.hand { transform-origin: 23.3% 53.8%; }
.tail { transform-origin: 78% 81%; }
.pose-enter-active, .pose-leave-active { transition: transform .31s var(--ease-out-soft), opacity .18s; }
.pose-enter-from, .pose-leave-to { opacity: 0; transform: translateY(9%) scale(.94); }
.pose-enter-active { transition-delay: .11s; }
.animated .figure:not(.nap) { rotate: var(--lean, 0deg); transition-property: rotate, translate, opacity, transform; transition-duration: .5s, .38s, .18s, .31s; }
.animated.typing .figure { translate: 0 2.5%; }
.animated .gaze { transform: translate(var(--look-x, 0%), var(--look-y, 0%)); transition: transform .16s ease-out; }
.animated .body { animation: breathe 5.3s ease-in-out infinite; }
.animated .nap img { transform-origin: 50% 100%; animation: doze 4.5s ease-in-out infinite; }
.animated .zzz { animation: drift 4.5s ease-out infinite; }
.animated .later { animation-delay: 1.35s; font-size: 18px; }
.animated .hand { animation: wave 1.2s ease-in-out .2s; }
.animated .tail { animation: wag 3.8s ease-in-out infinite; }
.animated .ear { animation: listen 12s ease-in-out infinite; }
.animated .right { animation-delay: .16s; --flick: 6deg; }
.animated:is(:hover,:focus-visible) .ear { animation-name: perk; animation-duration: .64s; animation-iteration-count: 1; }
.animated.happy .body { animation: nod .68s ease-in-out; }
.animated.happy .hand { animation: hello .76s ease-in-out; }
.animated.happy .lids { animation: smile .62s; }
.spark { position: absolute; left: 80%; top: 28%; color: var(--warning); font-size: 23px; animation: twinkle .86s both; }
@keyframes twinkle { from { opacity: 0; transform: scale(.2); } 33% { opacity: 1; } to { transform: translate(8px,-30px) rotate(80deg); opacity: 0; } }
@keyframes nod { 25% { transform: scaleY(.94) rotate(-2deg); } 55% { transform: scaleY(1.025) rotate(1deg); } }
@keyframes smile { 12%, 70% { opacity: 1; } }
@keyframes perk { 30% { transform: rotate(var(--flick,-7deg)); } 67% { transform: rotate(1.5deg); } }
@keyframes listen { 0%, 39%, 44%, 100% { transform: none; } 40.5% { transform: rotate(var(--flick,-5deg)); } 42% { transform: rotate(1deg); } }
@keyframes hello { 24%, 73% { transform: rotate(-8deg); } 48% { transform: rotate(6deg); } }
@keyframes wave { 20%, 66% { transform: rotate(-7deg); } 42%, 84% { transform: rotate(6deg); } }
@keyframes wag { 0%, 100% { transform: rotate(-2deg); } 45% { transform: rotate(7deg); } }
@keyframes breathe { 45% { transform: scaleY(.984) rotate(-.7deg); } }
@keyframes doze { 55% { transform: translateX(-50%) scaleY(.967); } }
@keyframes drift { 0% { transform: scale(.55); } 25% { opacity: .8; } 75%, 100% { opacity: 0; transform: translate(14px,-30px) scale(1.25); } }
</style>
