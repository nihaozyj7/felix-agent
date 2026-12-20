<script setup lang="ts">
import { computed, reactive, shallowRef, watch } from 'vue';
import type { Photo } from '../utils/chatMarkdown';
import { resolvePhoto, photoPath, type ConvImageView } from '../utils/imageView';
const props = defineProps<{ photos: Photo[]; convId?: string; pending?: boolean }>();
const emit = defineEmits<{ open: [index: number]; path: [path: string] }>();
type Tile = ConvImageView & Photo & { failed: boolean; attempt: number };
const tiles = shallowRef<Tile[]>([]);
function resolve(t: Tile) {
  const result = resolvePhoto(props.convId || '', t.src, !!t.attempt);
  const apply = (v: ConvImageView) => Object.assign(t, v, { failed: !v.url });
  if (result instanceof Promise) result.then(apply);
  else apply(result);
}
watch(
  () => props.photos.slice(0, 6),
  (photos) => {
    tiles.value = photos.map((p, i) => {
      const old = tiles.value[i];
      if (old?.src === p.src && old.alt === p.alt) return old;
      const t = reactive({ ...p, failed: false, url: '', w: 0, h: 0, attempt: 0 });
      resolve(t);
      return t;
    });
  },
  { immediate: true },
);
function retry(t: Tile) {
  t.attempt++;
  t.failed = false;
  resolve(t);
}
function loaded(t: Tile, e: Event) {
  const img = e.target as HTMLImageElement;
  if (!t.w) {
    t.w = img.naturalWidth;
    t.h = img.naturalHeight;
  }
}
// 以 560 为设计宽度，按行分配等高图片；比较不同断行的裁切和留白。
const layout = computed(() => {
  const a = tiles.value;
  const ratios = a.map((t) => (t.h ? t.w / t.h : 1));
  const waiting = props.pending || a.some((t) => !t.failed && !t.w);
  if (a.length === 1 && !waiting && a[0].w) {
    const long = ratios[0] < 0.33;
    const w = Math.min(a[0].w, 520, long ? 520 : 360 * ratios[0]);
    return {
      style: { width: `${w}px`, aspectRatio: `${w}/${Math.min(360, w / ratios[0])}`, maxHeight: '45vh' },
      cells: [{ objectFit: long ? 'cover' : 'contain' } as const],
      long,
    };
  }
  const n = a.length;
  const choices = waiting
    ? [[Math.min(3, n), ...(n > 3 ? [n - 3] : [])]]
    : n === 2
      ? [[2], [1, 1]]
      : n === 3
        ? [[3], [1, 2], [2, 1]]
        : n === 4
          ? [
              [2, 2],
              [1, 3],
              [3, 1],
            ]
          : n === 5
            ? [
                [2, 3],
                [3, 2],
              ]
            : n === 6
              ? [[3, 3]]
              : [[1]];
  function score(rows: number[], height: number) {
    let cost = 0,
      offset = 0;
    const cells = rows.flatMap((count, row) => {
      const widths = ratios
        .slice(offset, offset + count)
        .map((r) => (waiting ? 1 : Math.max(0.65, Math.min(2, r))));
      const sum = widths.reduce((s, w) => s + w, 0);
      let left = 0;
      return widths.map((w) => {
        const share = w / sum;
        const ratio = ratios[offset++];
        const fit = (share * 560) / height;
        const loss = 1 - Math.min(fit / ratio, ratio / fit);
        cost += loss + Math.max(0, 0.23 - share) * 4;
        const style = {
          left: `calc(${left * 100}% + ${left ? 2 : 0}px)`,
          top: `calc(${(row * 100) / rows.length}% + ${row ? 2 : 0}px)`,
          width: `calc(${share * 100}% - ${(left ? 2 : 0) + (left + share < 0.999 ? 2 : 0)}px)`,
          height: `calc(${100 / rows.length}% - ${rows.length > 1 ? 2 : 0}px)`,
          objectFit: loss > 0.23 ? ('contain' as const) : ('cover' as const),
        };
        left += share;
        return style;
      });
    });
    return { cost, cells, long: false, style: { aspectRatio: `560/${height * rows.length}` } };
  }

  return choices
    .map((rows) => {
      const height = waiting
        ? 160
        : rows.length === 2
          ? 205
          : Math.max(150, Math.min(350, 560 / ratios.reduce((s, r) => s + r, 0)));
      return score(rows, height);
    })
    .sort((a, b) => a.cost - b.cost)[0];
});
</script>
<template>
  <div class="album relative overflow-hidden rounded-card" :style="layout.style">
    <div
      v-for="(t, i) in tiles"
      :key="i + ':' + t.src"
      class="absolute inset-0 grid place-items-center overflow-hidden bg-hover-overlay rounded-xs"
      :style="layout.cells[i]"
    >
      <div v-if="t.failed" class="text-xs text-center">
        <button @click="retry(t)">加载失败 · 重试</button>
        <button v-if="!/^https?:/i.test(t.src)" class="block mx-auto" @click="emit('path', photoPath(t.src))">
          打开文件
        </button>
      </div>
      <button
        v-else
        class="absolute inset-0 cursor-zoom-in"
        :aria-label="t.alt || '查看图片'"
        @click="emit('open', i)"
      >
        <img
          v-if="t.url"
          :key="t.attempt"
          :src="t.url"
          :alt="t.alt"
          :width="t.w || undefined"
          :height="t.h || undefined"
          loading="lazy"
          referrerpolicy="no-referrer"
          class="size-full"
          :style="{ objectFit: layout.cells[i].objectFit, objectPosition: layout.long ? 'top' : 'center' }"
          @load="loaded(t, $event)"
          @error="t.failed = true"
        />
        <span v-if="layout.long" class="absolute inset-x-0 bottom-0 bg-bg/80 py-2 text-xs">查看完整长图</span>
      </button>
      <button
        v-if="i === 5 && photos.length > 6"
        class="absolute inset-0 bg-bg/70 text-xl"
        @click="emit('open', 5)"
      >
        +{{ photos.length - 6 }}
      </button>
    </div>
  </div>
</template>
<style scoped>
.album {
  width: 560px;
  max-width: 100%;
  margin: 10px 0;
}
.album button img {
  border-radius: var(--xs-radius);
}
</style>
