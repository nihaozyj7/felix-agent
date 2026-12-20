<script setup lang="ts">
import { useImageThumbs } from '../composables/useImageThumbs';
import { copyText } from '../utils/clipboard';
import { computed, inject, nextTick, ref } from 'vue';
import type { Attachment, AttachmentBatch } from '../types';
import HtmlPreview from './HtmlPreview.vue';
import TextPreview from './TextPreview.vue';
import ImagePreview from './ImagePreview.vue';
import { isImageFile, isTextFile } from '../utils/textFiles';
import { formatBytes as fmtSize } from '../utils/format';
import { useFileExists } from '../composables/useFileExists';

const props = defineProps<{
  batches: AttachmentBatch[];
  onSave: (path: string) => void;
  /** 打开文件所在位置(常驻:交付文件本来就在用户磁盘上,工作区内外都给) */
  onReveal: (path: string) => void;
  onRead: (path: string) => Promise<string | null>;
  onReadInlineHtml: (path: string) => Promise<string | null>;
  /** 用系统默认程序打开(保留可执行文件确认) */
  onOpen: (path: string) => void;
  onSaveFolder: (group: string, paths: string[]) => void;
}>();

const isHtml = (name: string) => /\.html?$/i.test(name);

/** 文本类文件:可在站内预览(👁 查看) */
const isText = (name: string) => !isHtml(name) && isTextFile(name);

/** 图片:给「🖼 预览」入口(宿主按路径读成大图 data URI,见 App.ImagePreview) */
const isImage = (name: string) => isImageFile(name);

/** 已识别类型(网页/文本/图片):才给「↗ 打开」;未知二进制不在程序里替用户启动 */
const isKnown = (name: string) => isHtml(name) || isTextFile(name) || isImage(name);

/** 该文件在工作区外:后端拒绝另存(不在影子仓库里),此时只隐藏「另存为」 */
const isExternal = (a: Attachment) => !!a.external;

/** 渲染时探测附件是否还在磁盘上(历史附件可能已被用户删掉/挪走),已删除的打删除线 */
const attachPaths = computed(() => props.batches.flatMap((b) => b.files.map((f) => f.path)));
const { isMissing } = useFileExists(attachPaths);

/** 条目悬停提示:已删除的文件在路径后补一句说明 */
const fileTitle = (a: Attachment) => (isMissing(a.path) ? `${a.path}(文件已删除)` : a.path);

/** 多文件分组默认展示的文件条数,超出部分折叠在「展开其余 N 个文件」里 */
const DEFAULT_VISIBLE = 4;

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

const preview = ref<{ name: string; html: string; file: Attachment } | null>(null);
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
      preview.value = { name: a.name, html, file: a };
    }
  } finally {
    busy.value = false;
  }
};
const reference = inject<(path: string) => Promise<string[]>>('referenceDelivery');
const groups = computed(() => props.batches.map(visibleFiles));
const thumbs = useImageThumbs(computed(() => groups.value.flat().filter(a => isImage(a.name))));
const selected = ref<Attachment>();
const menu = ref<HTMLElement>();
const ext = (name: string) => name.match(/\.([a-z0-9]{1,5})$/i)?.[1].toUpperCase() || 'FILE';
function activate(a: Attachment) {
  if (isImage(a.name)) imagePreview.value = a;
  else if (isHtml(a.name)) void openPreview(a);
  else if (isText(a.name)) textPreview.value = a;
  else props.onReveal(a.path);
}
async function showActions(e: MouseEvent, a: Attachment) {
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
  selected.value = a;
  await nextTick();
  const el = menu.value;
  if (!el) return;
  el.showPopover();
  const mouse = e.type === 'contextmenu';
  const x = mouse ? e.clientX : rect.right - el.offsetWidth;
  const y = mouse ? e.clientY : rect.bottom;
  el.style.left = `${Math.max(4, Math.min(x, innerWidth - el.offsetWidth - 4))}px`;
  el.style.top = `${Math.max(4, Math.min(y, innerHeight - el.offsetHeight - 4))}px`;
  el.querySelector('button')?.focus({ preventScroll: true });
}
</script>

<template>
  <div class="msg-attachments">
    <section v-for="(b, bi) in batches" :key="bi" class="attach-group-card">
      <div v-if="b.files.length > 1" class="attach-group-head">
        <div class="attach-group-head-row">
          <span class="attach-group-title">{{ b.group || '交付文件' }}</span>
          <span class="attach-group-count">{{ b.files.length }} 个文件</span>
          <button v-if="!b.files.some(isExternal)" class="btn-outline small" title="另存为整个文件夹"
            @click="onSaveFolder(b.group, b.files.map(f => f.path))">全部另存</button>
        </div>
        <span v-if="b.intro" class="attach-group-intro">{{ b.intro }}</span>
      </div>
      <div v-else-if="b.intro" class="attach-single-intro">{{ b.intro }}</div>
      <div class="delivery-grid">
        <div v-for="a in groups[bi]" :key="a.path" class="delivery-item"
          :class="{ photo: isImage(a.name), missing: isMissing(a.path) }"
          @contextmenu.prevent.stop="showActions($event, a)">
          <button class="delivery-main" :title="fileTitle(a)" :disabled="busy && isHtml(a.name)" @click="activate(a)">
            <span v-if="isImage(a.name)" class="delivery-art">
              <img v-if="thumbs[a.path]" :src="thumbs[a.path]" alt="" />
              <span v-else>{{ thumbs[a.path] === '' ? '暂无缩略图' : '加载中…' }}</span>
            </span>
            <span class="delivery-meta">
              <b v-if="!isImage(a.name)" :data-kind="ext(a.name)">{{ ext(a.name) }}</b>
              <span class="min-w-0">
                <span class="block truncate">{{ a.name }}</span>
                <small>{{ isMissing(a.path) ? '文件已删除' : `${fmtSize(a.size)} · ${isKnown(a.name) ? '预览' : '打开所在位置'}` }}</small>
              </span>
            </span>
          </button>
          <div class="delivery-tools">
            <button v-if="reference" title="引用到输入框" @click="reference(a.path)">＋</button>
            <button title="更多操作" @click.stop="showActions($event, a)">···</button>
          </div>
        </div>
      </div>
      <button v-if="hiddenCount(b)" class="attach-more" @click="toggleExpand(bi)">
        {{ isExpanded(bi) ? '收起' : `展开其余 ${hiddenCount(b)} 个文件` }}
      </button>
    </section>
  </div>
  <div ref="menu" popover="auto" class="delivery-menu" @click="menu?.hidePopover()">
    <template v-if="selected">
      <button v-if="isKnown(selected.name)" @click="activate(selected)">预览</button>
      <button v-if="isHtml(selected.name)" @click="textPreview = selected">查看源码</button>
      <button v-if="reference" @click="reference(selected.path)">引用到输入框</button>
      <button v-if="isKnown(selected.name)" @click="onOpen(selected.path)">用默认程序打开</button>
      <button @click="onReveal(selected.path)">打开所在位置</button>
      <button @click="copyText(selected.path)">复制路径</button>
      <button v-if="!isExternal(selected)" @click="onSave(selected.path)">另存为</button>
    </template>
  </div>
  <HtmlPreview
    v-if="preview"
    :title="`HTML 预览 · ${preview.name}`"
    :html="preview.html"
    :reload="() => props.onReadInlineHtml(preview!.file.path)"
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
