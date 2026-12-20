<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import type { Photo } from '../utils/chatMarkdown';
import { resolvePhoto, photoPath } from '../utils/imageView';
const props = defineProps<{
  photos: Photo[];
  start: number;
  convId?: string;
  onOriginal: (path: string) => void;
}>();
const emit = defineEmits<{ close: [] }>();
const index = ref(props.start);
const photo = computed(() => props.photos[index.value]);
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
    await Promise.all(
      photos.map(async (p) => {
        if (thumbs.value[p.src]) return;
        const v = await resolvePhoto(props.convId || '', p.src);
        if (!stale) thumbs.value[p.src] = v.url;
      }),
    );
  },
  { immediate: true },
);
watch(
  () => photo.value.src,
  async (_, __, cleanup) => {
    reset();
    let stale = false;
    cleanup(() => {
      stale = true;
    });
    size.value = url.value = message.value = '';
    const v = await resolvePhoto(props.convId || '', photo.value.src);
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
  if (e.key === 'Escape') emit('close');
  else if (e.key === 'ArrowLeft') move(-1);
  else if (e.key === 'ArrowRight') move(1);
  else return;
  e.preventDefault();
  e.stopImmediatePropagation();
}
onMounted(() => window.addEventListener('keydown', key, true));
onUnmounted(() => window.removeEventListener('keydown', key, true));
function zoom(f: number) {
  scale.value = Math.min(32, Math.max(1, scale.value * f));
  if (scale.value === 1) reset();
}
function actual() {
  const el = image.value;
  if (!el || scale.value !== 1) return reset();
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
  const src = photo.value.src;
  if (/^https?:/i.test(src)) window.runtime?.BrowserOpenURL?.(src);
  else props.onOriginal(photoPath(src));
}
</script>
<template>
  <Teleport to="body">
    <div
      class="overlay"
      v-dismiss="() => emit('close')"
      @wheel.prevent="zoom($event.deltaY < 0 ? 1.2 : 1 / 1.2)"
    >
      <section class="dialog preview-dialog is-full flex flex-col" role="dialog" aria-label="图片预览">
        <div class="dialog-head">
          <span>{{ index + 1 }} / {{ photos.length }}　{{ size }}</span>
          <div class="flex items-center gap-3">
            <button @click="zoom(0.8)">−</button><button @click="reset">{{ Math.round(scale * 100) }}%</button
            ><button @click="zoom(1.25)">＋</button> <button @click="actual">原尺寸</button
            ><button @click="copy">复制</button>
            <a v-if="url.startsWith('/__felix/img/')" :href="url" download referrerpolicy="no-referrer"
              >保存</a
            >
            <button @click="open">打开原图</button><button aria-label="关闭" @click="emit('close')">✕</button>
          </div>
        </div>
        <div
          class="relative flex flex-1 min-h-0 overflow-hidden items-center justify-center bg-hover-overlay"
        >
          <img
            v-if="url"
            ref="image"
            class="max-w-full max-h-full cursor-grab"
            :src="url"
            :alt="photo.alt"
            draggable="false"
            referrerpolicy="no-referrer"
            :style="{ transform: `translate(${x}px,${y}px) scale(${scale})` }"
            @load="loaded"
            @error="message = '加载失败'"
            @dblclick="actual"
            @pointerdown="image?.setPointerCapture($event.pointerId)"
            @pointermove="drag"
          />
          <button v-if="index" class="absolute left-3 btn-ghost" @click="move(-1)">‹</button>
          <button v-if="index + 1 < photos.length" class="absolute right-3 btn-ghost" @click="move(1)">
            ›
          </button>
          <span v-if="message" class="absolute bottom-3 bg-bg p-2 rounded-ctrl">{{ message }}</span>
        </div>
        <div class="text-center truncate">{{ photo.alt }}</div>
        <div v-if="photos.length > 1" class="flex justify-center gap-2 p-2">
          <button
            v-for="p in nearby"
            :key="p.i"
            :class="{ 'opacity-50': p.i !== index }"
            @click="index = p.i"
          >
            <img
              v-if="thumbs[p.src]"
              class="size-12 object-cover rounded-xs"
              :src="thumbs[p.src]"
              referrerpolicy="no-referrer"
              :alt="String(p.i + 1)"
            />
          </button>
        </div>
      </section>
    </div>
  </Teleport>
</template>
