<script setup lang="ts">
import { computed, inject, ref, watch } from 'vue';
import { isAvatarImage, userAvatarKey } from '../utils/userAvatar';
import { UserIcon } from './icons';

const props = defineProps<{ face?: string }>();
const current = inject(userAvatarKey, null);
const failed = ref(false);
const face = computed(() => props.face ?? current?.value ?? 'smile');
watch(face, () => { failed.value = false; });
</script>

<template>
  <span class="user-face flex-none size-9 rounded-full overflow-hidden flex items-center justify-center">
    <img v-if="isAvatarImage(face) && !failed" class="size-full object-cover" :src="face" alt="" draggable="false" @error="failed = true" />
    <UserIcon v-else-if="face === 'smile' || failed" />
    <svg v-else viewBox="0 0 36 36" class="size-full" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
      <g v-if="face === 'cat'">
        <circle cx="18" cy="18" r="18" fill="var(--user-cat)" stroke="none" />
        <path d="M8 14l1-6 5 3m8 0 5-3 1 6M12 17v2m12-2v2M18 21q-2 5-5 2m5-2q2 5 5 2M6 20l2 .5M30 20l-2 .5M6 24l2-.5m22 .5-2-.5" />
      </g>
      <g v-else-if="face === 'wink'">
        <circle cx="18" cy="18" r="18" fill="var(--user-wink)" stroke="none" />
        <path d="M12 12v4m13-4-5 3 5 1M12 21q6 9 12-1" stroke-width="2.3" />
        <path d="M6 20l1-2m1 3 1-2m18 2 1-2m1 1 1-2" stroke-width="1.3" stroke="var(--user-cream)" />
      </g>
      <g v-else-if="face === 'cool'">
        <circle cx="18" cy="18" r="18" fill="var(--user-cool)" stroke="none" />
        <path d="M4 13h28M6 13h10q0 7-5 7t-5-7m14 0h10q0 7-5 7t-5-7" fill="currentColor" />
        <path d="M12 24q7 4 11-1" />
      </g>
      <g v-else-if="face === 'sleep'">
        <circle cx="18" cy="18" r="18" fill="var(--user-sleep)" stroke="none" />
        <path d="M7 17q3 4 7 0m7 0q4 4 7 0m-6-9h5l-5 5h5" />
        <ellipse cx="17.5" cy="24" rx="2" ry="2.5" fill="currentColor" stroke="none" />
      </g>
      <g v-else>
        <circle cx="18" cy="18" r="18" fill="var(--user-bear)" stroke="none" />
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
</style>
