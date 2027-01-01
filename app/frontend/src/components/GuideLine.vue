<script setup lang="ts">
import AttachmentLink from './AttachmentLink.vue';
import type { GuideNote } from '../types';

/**
 * 引导行(回复进行中投递的纠错消息):左侧「引导」小标 + 正文 + 投递时刻。
 *
 * 默认单行截断(引导常是长长一段,整段铺开会把正文顶走),点一下展开全文。
 * 位置由 MessageItem 按投递时刻插回段序(不再统一挂在气泡末尾),所以这里只管一行的样子。
 */
defineProps<{
  guide: GuideNote;
  /** 展开态(显示全文) */
  open: boolean;
  onToggle: () => void;
}>();
</script>

<template>
  <div class="msg-guides">
    <div
      class="msg-guide"
      :class="{ open }"
      :title="open ? '点击收起' : guide.text"
      role="button"
      tabindex="0"
      @click="onToggle"
      @keydown.enter="onToggle"
    >
      <span class="msg-guide-tag">引导</span>
      <span class="msg-guide-text">{{ guide.text }}</span>
      <AttachmentLink v-if="guide.images?.length || guide.files?.length" class="msg-guide-attach text-status" :images="guide.images" :files="guide.files" />
      <span v-else-if="guide.attachCount" class="msg-guide-attach">【{{ guide.attachCount }}个附件】</span>
      <span class="msg-guide-time">{{ guide.time }}</span>
    </div>
  </div>
</template>
