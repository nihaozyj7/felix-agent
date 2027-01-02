<script setup lang="ts">
import { type SettingsSubPageProps, useSettingsChange } from '../composables/useSettingsChange';
import { avatarPresets } from '../utils/userAvatar';
import UserAvatar from './UserAvatar.vue';

const props = defineProps<SettingsSubPageProps>();
const { set } = useSettingsChange(props);
</script>

<template>
  <div class="setting-row flex-wrap">
    <div class="setting-label">用户头像<small>所有对话共用，仅保存在本机。</small></div>
    <div class="flex items-center gap-2 flex-wrap" role="group" aria-label="用户头像">
      <button v-for="preset in avatarPresets" :key="preset.id" type="button" class="choice rounded-full"
        :title="preset.name" :aria-label="preset.name" :aria-pressed="draft.userAvatar === preset.id"
        @click="set('userAvatar', preset.id)"><UserAvatar :face="preset.id" /></button>
    </div>
  </div>
</template>

<style scoped>
.choice { cursor: pointer; outline-offset: 2px; }
.choice:hover { outline: 1px solid var(--text-secondary); }
.choice[aria-pressed="true"] { outline: 2px solid var(--status); }
</style>
