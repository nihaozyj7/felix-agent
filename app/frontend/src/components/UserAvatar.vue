<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue';
import { isAvatarImage, userAvatarKey } from '../utils/userAvatar';
import { UserIcon } from './icons';

const props = defineProps<{ face?: string; perched?: boolean }>();
const current = inject(userAvatarKey, null);
const failed = ref(false);
const face = computed(() => props.face ?? current?.value ?? 'smile');
const photo = computed(() => isAvatarImage(face.value) && !failed.value);
watch(face, () => { failed.value = false; });
</script>

<template>
  <span class="user-face flex-none overflow-hidden flex items-center justify-center"
    :class="perched ? 'perched' : 'size-9 rounded-full'" :data-preset="photo || failed ? undefined : face">
    <img v-if="photo" class="size-full object-cover" :src="face" alt="" draggable="false" @error="failed = true" />
    <UserIcon v-else-if="face === 'smile' || failed" />
    <svg v-else viewBox="0 0 36 36" class="size-full" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
      <g v-if="face === 'cat'">
        <path d="M8 14l1-6 5 3m8 0 5-3 1 6M12 17v2m12-2v2M18 21q-2 5-5 2m5-2q2 5 5 2M6 20l2 .5M30 20l-2 .5M6 24l2-.5m22 .5-2-.5" />
      </g>
      <g v-else-if="face === 'wink'">
        <path d="M12 12v4m13-4-5 3 5 1M12 21q6 9 12-1" stroke-width="2.3" />
        <path d="M6 20l1-2m1 3 1-2m18 2 1-2m1 1 1-2" stroke-width="1.3" stroke="var(--user-cream)" />
      </g>
      <g v-else-if="face === 'cool'">
        <path d="M4 13h28M6 13h10q0 7-5 7t-5-7m14 0h10q0 7-5 7t-5-7" fill="currentColor" />
        <path d="M12 24q7 4 11-1" />
      </g>
      <g v-else-if="face === 'sleep'">
        <path d="M7 17q3 4 7 0m7 0q4 4 7 0m-6-9h5l-5 5h5" />
        <ellipse cx="17.5" cy="24" rx="2" ry="2.5" fill="currentColor" stroke="none" />
      </g>
      <g v-else>
        <path d="M8 13a3 3 0 1 1 4-4m16 4a3 3 0 1 0-4-4M12 16v1m12-1v1" stroke-width="2.5" />
        <ellipse cx="18" cy="23" rx="7.5" ry="6" fill="var(--user-cream)" stroke="none" />
        <path d="M16 21h4l-2 2z" fill="currentColor" />
        <path d="M15 25q3-1 3-2 0 1 3 2" stroke-width="1.4" />
      </g>
    </svg>
  </span>
</template>

<style scoped>
.user-face { background: var(--user-face); color: var(--user-face-ink); }
[data-preset="cat"] { background: var(--user-cat); }
[data-preset="wink"] { background: var(--user-wink); }
[data-preset="cool"] { background: var(--user-cool); }
[data-preset="sleep"] { background: var(--user-sleep); }
[data-preset="bear"] { background: var(--user-bear); }

/* 只让轮廓在气泡上摊开，五官和照片保持等比。 */
.perched {
  width: 40px;
  height: 35px; /* 比气泡上方的留白多 1px，避免缩放时接触面露缝。 */
  clip-path: path('M20 1 C32 1 40 11 40 22 C40 31 36 35 29 35 H11 C4 35 0 31 0 22 C0 11 8 1 20 1 Z');
}
.perched[data-preset] {
  background-image: radial-gradient(ellipse at 30% 10%, color-mix(in srgb, var(--user-cream) 45%, transparent), transparent 55%),
    linear-gradient(transparent 72%, color-mix(in srgb, var(--user-face-ink) 12%, transparent));
}
</style>
