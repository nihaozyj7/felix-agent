<script setup lang="ts">
import { ref } from 'vue';
import type { Attachment, AttachmentBatch } from '../types';
import HtmlPreview from './HtmlPreview.vue';
import TextPreview from './TextPreview.vue';
import ImagePreview from './ImagePreview.vue';
import { isImageFile, isTextFile } from '../utils/textFiles';

const props = defineProps<{
  batches: AttachmentBatch[];
  onSave: (path: string) => void;
  /** 打开文件所在位置(常驻:交付文件本来就在用户磁盘上,工作区内外都给) */
  onReveal: (path: string) => void;
  onRead: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  /** 用系统默认程序打开(非文本、非网页的交付物:pptx/xlsx/pdf/图片等) */
  onOpen: (path: string) => void;
  onSaveFolder: (group: string, paths: string[]) => void;
}>();

function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

const isHtml = (name: string) => /\.html?$/i.test(name);

/** 文本类文件:可在站内预览(👁 查看) */
const isText = (name: string) => !isHtml(name) && isTextFile(name);

/** 图片:给「🖼 预览」入口(宿主按路径读成大图 data URI,见 App.ImagePreview) */
const isImage = (name: string) => isImageFile(name);

/** 已识别类型(网页/文本/图片):才给「↗ 打开」;未知二进制不在程序里替用户启动 */
const isKnown = (name: string) => isHtml(name) || isTextFile(name) || isImage(name);

/** 该文件在工作区外:后端拒绝另存(不在影子仓库里),此时只隐藏「另存为」 */
const isExternal = (a: Attachment) => !!a.external;

/** 多文件分组默认展示的文件条数,超出部分折叠在「展开其余 N 个文件」里 */
const DEFAULT_VISIBLE = 3;

/** 已展开全部分组的批次索引集合(key = 批次下标) */
const expandedBatches = ref<Set<number>>(new Set());

/** 该批次当前是否展开全部文件 */
const isExpanded = (bi: number) => expandedBatches.value.has(bi);

/** 被折叠的文件数量(为 0 时不显示底部按钮) */
const hiddenCount = (b: AttachmentBatch) => Math.max(0, b.files.length - DEFAULT_VISIBLE);

/** 当前实际渲染的文件列表(默认只显示前 DEFAULT_VISIBLE 个) */
const visibleFiles = (b: AttachmentBatch, bi: number) =>
  isExpanded(bi) ? b.files : b.files.slice(0, DEFAULT_VISIBLE);

/** 切换该批次的展开/收起 */
const toggleExpand = (bi: number) => {
  const next = new Set(expandedBatches.value);
  if (next.has(bi)) next.delete(bi);
  else next.add(bi);
  expandedBatches.value = next;
};

const preview = ref<{ name: string; html?: string; url?: string } | null>(null);
const textPreview = ref<{ name: string; path: string } | null>(null);
/** 图片预览层(经 App.ImagePreview 取大图 data URI) */
const imagePreview = ref<{ name: string; path: string } | null>(null);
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
            <!-- 打开所在位置常驻:任何交付文件本来就在用户磁盘上,定位比另存更常用 -->
            <button class="btn-outline small" @click="onReveal(b.files[0].path)">
              📂 打开所在位置
            </button>
            <!-- 图片交付物:程序内直接看(宿主按路径取 1200px 大图) -->
            <button
              v-if="isImage(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="imagePreview = { name: b.files[0].name, path: b.files[0].path }"
            >
              🖼 预览
            </button>
            <!-- HTML 交付物:源码与预览并存,用户既能读代码也能看运行效果 -->
            <button
              v-if="isHtml(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="textPreview = { name: b.files[0].name, path: b.files[0].path }"
            >
              👁 查看源码
            </button>
            <button
              v-if="isHtml(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="openPreview(b.files[0])"
            >
              ▶ 预览
            </button>
            <button
              v-if="isText(b.files[0].name)"
              class="btn-outline small"
              :disabled="busy"
              @click="textPreview = { name: b.files[0].name, path: b.files[0].path }"
            >
              👁 查看
            </button>
            <!-- 已识别类型(网页/文本/图片)才给「打开」:未知二进制不在程序里替用户启动 -->
            <button
              v-if="isKnown(b.files[0].name)"
              class="btn-outline small"
              @click="onOpen(b.files[0].path)"
            >
              ↗ 打开
            </button>
            <!-- 工作区外文件不在影子仓库里,后端拒绝另存:只给定位(见 SaveAttachment) -->
            <button
              v-if="!isExternal(b.files[0])"
              class="btn-outline small"
              @click="onSave(b.files[0].path)"
            >
              另存为
            </button>
          </div>
        </div>
      </div>
      <!-- 多文件:以文件夹分组卡片展示,提供整体另存为文件夹 -->
      <div v-else class="attach-group-card">
        <div class="attach-group-head">
          <div class="attach-group-head-row">
            <span class="attach-group-title">📁 {{ b.group || '文件' }}</span>
            <div class="attach-group-head-ops">
              <span class="attach-group-count">{{ b.files.length }} 个文件</span>
              <!-- 组内含工作区外文件时不提供整组另存:那些文件跳过了复制,只会得到残缺文件夹 -->
              <button
                v-if="!b.files.some(isExternal)"
                class="btn-outline small"
                @click="onSaveFolder(b.group, b.files.map((f) => f.path))"
              >
                💾 另存为整个文件夹
              </button>
            </div>
          </div>
          <span v-if="b.intro" class="attach-group-intro">{{ b.intro }}</span>
        </div>
        <div class="attach-group-files">
          <div v-for="a in visibleFiles(b, bi)" :key="a.path" class="attach-file-row" :title="a.path">
            <span class="attach-file-name">📄 {{ a.name }}</span>
            <span class="attach-file-size">{{ fmtSize(a.size) }}</span>
            <div class="attach-file-ops">
              <button class="btn-outline small" @click="onReveal(a.path)">
                📂 打开所在位置
              </button>
              <button
                v-if="isImage(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="imagePreview = { name: a.name, path: a.path }"
              >
                🖼 预览
              </button>
              <!-- HTML 交付物:源码与预览并存 -->
              <button
                v-if="isHtml(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="textPreview = { name: a.name, path: a.path }"
              >
                👁 查看源码
              </button>
              <button
                v-if="isHtml(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="openPreview(a)"
              >
                ▶ 预览
              </button>
              <button
                v-if="isText(a.name)"
                class="btn-outline small"
                :disabled="busy"
                @click="textPreview = { name: a.name, path: a.path }"
              >
                👁 查看
              </button>
              <!-- 已识别类型(网页/文本/图片)才给「打开」 -->
              <button
                v-if="isKnown(a.name)"
                class="btn-outline small"
                @click="onOpen(a.path)"
              >
                ↗ 打开
              </button>
              <button v-if="!isExternal(a)" class="btn-outline small" @click="onSave(a.path)">另存为</button>
            </div>
          </div>
        </div>
        <!-- 文件数超过默认展示条数时,底部提供展开/收起(其余文件折叠) -->
        <button
          v-if="hiddenCount(b) > 0"
          class="attach-more"
          :title="isExpanded(bi) ? `收起,只显示前 ${DEFAULT_VISIBLE} 个文件` : '展开其余文件'"
          @click="toggleExpand(bi)"
        >
          <span>{{ isExpanded(bi) ? '收起' : `展开其余 ${hiddenCount(b)} 个文件` }}</span>
          <span class="attach-more-chevron" :class="{ open: isExpanded(bi) }">▸</span>
        </button>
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

  <ImagePreview
    v-if="imagePreview"
    :title="imagePreview.name"
    :path="imagePreview.path"
    :on-close="() => (imagePreview = null)"
  />
</template>
