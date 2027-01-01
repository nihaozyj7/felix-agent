<script setup lang="ts">
import ViewerShell from './ViewerShell.vue';
import { computed, ref, watch } from 'vue';
import { useFileActions, type ViewerPhoto } from './actions';
import RevealButton from './RevealButton.vue';
import { resolvePhoto, photoPath, loadView } from '../utils/imageView';
const props = defineProps<{
  photos: ViewerPhoto[];
  start: number;
  convId?: string;
}>();
const emit = defineEmits<{ close: [] }>();
const index = ref(props.start);
const photo = computed(() => props.photos[index.value]);
const actions = useFileActions();
const localPath = computed(() => photo.value.local ? photo.value.src :
  /^https?:\/\//i.test(photo.value.src) ? '' : photoPath(photo.value.src));
function resolve(p: ViewerPhoto) {
  if (p.url) return { url: p.url };
  return p.local ? loadView(props.convId || '', p.src) : resolvePhoto(props.convId || '', p.src);
}
const url = ref(''),
  message = ref('');
const image = ref<HTMLImageElement>();
const scale = ref(1),
  x = ref(0),
  y = ref(0);
const size = ref('');
function reset() {
  scale.value = 1;
  x.value = y.value = 0;
}
const nearby = computed(() =>
  props.photos.map((p, i) => ({ ...p, i })).filter((p) => Math.abs(index.value - p.i) <= 3),
);
const thumbs = ref<Record<string, string>>(Object.create(null));
watch(
  nearby,
  async (photos, _, cleanup) => {
    let stale = false;
    cleanup(() => {
      stale = true;
    });
    if (props.photos.length < 2) return;
    await Promise.all(
      photos.map(async (p) => {
        if (thumbs.value[p.src]) return;
        const v = await resolve(p);
        if (!stale) thumbs.value[p.src] = v.url;
      }),
    );
  },
  { immediate: true },
);
watch(
  index,
  async (_, __, cleanup) => {
    reset();
    let stale = false;
    cleanup(() => {
      stale = true;
    });
    size.value = url.value = message.value = '';
    const v = await resolve(photo.value);
    if (!stale) {
      url.value = v.url;
      if (!v.url) message.value = '图片无法打开';
    }
  },
  { immediate: true },
);
function move(d: number) {
  index.value = Math.max(0, Math.min(props.photos.length - 1, index.value + d));
}
function key(e: KeyboardEvent) {
  if (e.key === 'ArrowLeft') move(-1);
  else if (e.key === 'ArrowRight') move(1);
  else return;
  e.preventDefault();
  e.stopImmediatePropagation();
}
function zoom(f: number) {
  scale.value = Math.min(32, Math.max(1, scale.value * f));
  if (scale.value === 1) reset();
}
function actual() {
  const el = image.value;
  if (!el?.naturalWidth || !el.clientWidth || scale.value !== 1) return reset();
  scale.value = el.naturalWidth / el.clientWidth;
  if (el.naturalHeight > el.naturalWidth * 3) y.value = (el.naturalHeight - el.clientHeight) / 2;
}
function drag(e: PointerEvent) {
  if (!(e.target as HTMLElement).hasPointerCapture(e.pointerId)) return;
  x.value += e.movementX;
  y.value += e.movementY;
}
function loaded() {
  const img = image.value!;
  size.value = `${img.naturalWidth} × ${img.naturalHeight}`;
}
async function copy() {
  try {
    const img = image.value!;
    const canvas = document.createElement('canvas');
    canvas.width = img.naturalWidth;
    canvas.height = img.naturalHeight;
    canvas.getContext('2d')!.drawImage(img, 0, 0);
    const blob = await new Promise<Blob>((resolve, reject) =>
      canvas.toBlob((b) => (b ? resolve(b) : reject())),
    );
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })]);
    message.value = '已复制';
  } catch {
    message.value = '无法复制，请打开原图';
  }
}
function open() {
  if (localPath.value) void actions.external(localPath.value);
  else window.runtime?.BrowserOpenURL?.(photo.value.src);
}
</script>
<template>
  <ViewerShell title="图片预览" panel-class="has-height" @shortcut="key" @wheel.prevent="zoom($event.deltaY < 0 ? 1.2 : 1 / 1.2)" @close="emit('close')">
    <template #title>
      {{ index + 1 }} / {{ photos.length }}
      <span v-if="size" class="ml-1.5 font-normal text-text-secondary">{{ size }}</span>
    </template>
    <template #actions>
      <div class="seg pv-zoom">
        <button type="button" title="缩小" aria-label="缩小" @click="zoom(0.8)">−</button>
        <button type="button" class="pv-zoom-val" title="重置缩放" @click="reset">
          {{ Math.round(scale * 100) }}%
        </button>
        <button type="button" title="放大" aria-label="放大" @click="zoom(1.25)">＋</button>
      </div>
      <button type="button" class="btn-outline small" title="按原始像素显示" @click="actual">原尺寸</button>
      <button type="button" class="btn-outline small" @click="copy">复制</button>
      <a
        v-if="url.startsWith('/__felix/img/')"
        class="btn-outline small"
        :href="url"
        download
        referrerpolicy="no-referrer"
        >保存</a
      >
      <button type="button" class="btn-outline small" @click="open">打开原图</button>
    </template>
    <div
      class="relative flex flex-1 min-h-0 overflow-hidden items-center justify-center bg-hover-overlay"
    >
      <div v-if="!url" class="text-[13px] text-text-secondary">{{ message || '加载中…' }}</div>
      <img
        v-else
        ref="image"
        :key="index"
        class="max-w-full max-h-full cursor-grab"
        :src="url"
        :alt="photo.alt"
        draggable="false"
        referrerpolicy="no-referrer"
        :style="{ transform: `translate(${x}px,${y}px) scale(${scale})` }"
        @load="loaded"
        @error="url = ''; message = '图片加载失败'"
        @dblclick="actual"
        @pointerdown="image?.setPointerCapture($event.pointerId)"
        @pointermove="drag"
      />
      <button v-if="index" type="button" class="pv-nav pv-nav-prev" aria-label="上一张" @click="move(-1)">
        ‹
      </button>
      <button
        v-if="index + 1 < photos.length"
        type="button"
        class="pv-nav pv-nav-next"
        aria-label="下一张"
        @click="move(1)"
      >
        ›
      </button>
      <span v-if="message && url" class="pv-toast">{{ message }}</span>
    </div>
    <!-- 底栏与设置弹层标题栏同一语言:bg-sidebar 色块 + border-t 分层 -->
    <div class="pv-foot">
      <RevealButton v-if="localPath" :path="localPath" />
      <span class="pv-caption" :title="photo.alt">{{ photo.alt || '未命名图片' }}</span>
      <div v-if="photos.length > 1" class="pv-thumbs">
        <button
          v-for="p in nearby"
          :key="p.i"
          type="button"
          class="pv-thumb"
          :class="{ 'is-active': p.i === index }"
          :title="p.alt"
          :aria-label="`第 ${p.i + 1} 张`"
          @click="index = p.i"
        >
          <img
            v-if="thumbs[p.src]"
            :src="thumbs[p.src]"
            referrerpolicy="no-referrer"
            :alt="String(p.i + 1)"
          />
        </button>
      </div>
    </div>
  </ViewerShell>
</template>
