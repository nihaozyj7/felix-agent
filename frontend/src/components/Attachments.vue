<script setup lang="ts">
import { ref } from 'vue';
import type { Attachment, AttachmentBatch } from '../types';
import HtmlPreview from './HtmlPreview.vue';
import TextPreview from './TextPreview.vue';
import { isTextFile } from '../utils/textFiles';

const props = defineProps<{
  batches: AttachmentBatch[];
  onSave: (path: string) => void;
  onRead: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  onSaveFolder: (group: string, paths: string[]) => void;
}>();

function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

const isHtml = (name: string) => /\.html?$/i.test(name);

const preview = ref<{ name: string; html?: string; url?: string } | null>(null);
const textPreview = ref<{ name: string; path: string } | null>(null);
const busy = ref(false);

const openPreview = async (a: Attachment) => {
  if (busy.value) return;
  busy.value = true;
  try {
    // HTML 附件统一走内联预览(Go 端把相对 css/js/图片内联为自包含文档);
    // 失败时不再回退 ReadAttachment(避免两条读取链路并存,保留最优一条)
    const html = await props.onReadInlineHtml(a.path);
    if (html !== null) {
      preview.value = { name: a.name, html };
    }
  } finally {
    busy.value = false;
  }
};
</script>

<template>
  <div class="msg-attachments">
    <div v-for="(b, bi) in batches" :key="bi">
      <!-- 单文件:只展示这一个文件本身,不提供文件夹形式的展示/整文件夹另存 -->
      <div v-if="b.files.length === 1" class="attach-group-card attach-single">
        <div v-if="b.intro" class="attach-single-intro">{{ b.intro }}</div>
        <div class="attach-file-row" :title="b.files[0].path">
          <span class="attach-file-name">📄 {{ b.files[0].name }}</span>
          <span class="attach-file-size">{{ fmtSize(b.files[0].size) }}</span>
          <div class="attach-file-ops">
            <button
              v-if="isHtml(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="openPreview(b.files[0])"
            >
              运行并预览
            </button>
            <button
              v-if="!isHtml(b.files[0].name) && isTextFile(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="textPreview = { name: b.files[0].name, path: b.files[0].path }"
            >
              预览
            </button>
            <button class="btn-outline small" @click="onSave(b.files[0].path)">另存为</button>
          </div>
        </div>
      </div>
      <!-- 多文件:以文件夹分组卡片展示,提供整体另存为文件夹 -->
      <div v-else class="attach-group-card">
        <div class="attach-group-head">
          <span class="attach-group-title">📁 {{ b.group || '文件' }}</span>
          <span v-if="b.intro" class="attach-group-intro">{{ b.intro }}</span>
        </div>
        <div class="attach-group-files">
          <div v-for="a in b.files" :key="a.path" class="attach-file-row" :title="a.path">
            <span class="attach-file-name">📄 {{ a.name }}</span>
            <span class="attach-file-size">{{ fmtSize(a.size) }}</span>
            <div class="attach-file-ops">
              <button
                v-if="isHtml(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="openPreview(a)"
              >
                运行并预览
              </button>
              <button
                v-if="!isHtml(a.name) && isTextFile(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="textPreview = { name: a.name, path: a.path }"
              >
                预览
              </button>
              <button class="btn-outline small" @click="onSave(a.path)">另存为</button>
            </div>
          </div>
        </div>
        <div class="attach-group-foot">
          <div class="spacer"></div>
          <span class="attach-group-count">{{ b.files.length }} 个文件</span>
          <button class="btn-outline small" @click="onSaveFolder(b.group, b.files.map((f) => f.path))">
            💾 另存为整个文件夹
          </button>
        </div>
      </div>
    </div>
  </div>

  <HtmlPreview
    v-if="preview"
    :title="`HTML 预览 · ${preview.name}`"
    :html="preview.html"
    :on-close="() => (preview = null)"
  />
  <TextPreview
    v-if="textPreview"
    :title="textPreview.name"
    :path="textPreview.path"
    :on-read="onRead"
    :on-close="() => (textPreview = null)"
  />
</template>
