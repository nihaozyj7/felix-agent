<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watchEffect } from 'vue';
import { type SettingsSubPageProps, useSettingsChange } from '../composables/useSettingsChange';
import { avatarPresets, isAvatarImage } from '../utils/userAvatar';
import UserAvatar from './UserAvatar.vue';

const props = defineProps<SettingsSubPageProps>();
const { set } = useSettingsChange(props);
const input = ref<HTMLInputElement>();
const canvas = ref<HTMLCanvasElement>();
const image = shallowRef<ImageBitmap>();
const size = 144;
const zoom = ref(1);
const x = ref(0);
const y = ref(0);
const error = ref('');
let request = 0;

function cancel() {
  request++;
  image.value?.close();
  image.value = undefined;
  error.value = '';
}
onBeforeUnmount(cancel);

function choose(id: string) {
  cancel();
  set('userAvatar', id);
}
function saveImage(data: string) {
  cancel();
  const userAvatar = data ? 'custom' : props.draft.userAvatar === 'custom' ? 'smile' : props.draft.userAvatar;
  void props.onChange({ ...props.draft, userAvatar, avatarImage: data }, 'now');
}

async function load() {
  const file = input.value?.files?.[0];
  if (!file) return;
  input.value!.value = '';
  cancel();
  const id = request;
  if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type) || file.size > 10 * 1024 * 1024) {
    error.value = '请选择不超过 10 MB 的 PNG、JPG 或 WebP 图片。';
    return;
  }
  try {
    const bitmap = await createImageBitmap(file);
    if (id !== request) { bitmap.close(); return; }
    zoom.value = 1;
    x.value = y.value = 0;
    image.value = bitmap;
  } catch {
    if (id === request) error.value = '无法读取这张图片，请换一张试试。';
  }
}

// 裁剪窗口和输出共用一张画布。缩放以当前选区中心为锚，平移范围不能露出空边。
const scale = computed(() => image.value ? size / Math.min(image.value.width, image.value.height) * zoom.value : 1);
const clamp = (v: number, range: number) => Math.min(range, Math.max(-range, v));
function move(dx: number, dy: number, factor = 1) {
  const img = image.value;
  if (!img) return;
  x.value = clamp(x.value * factor + dx, Math.max(0, (img.width * scale.value - size) / 2));
  y.value = clamp(y.value * factor + dy, Math.max(0, (img.height * scale.value - size) / 2));
}
function resize(event: Event) {
  const prev = zoom.value;
  zoom.value = Number((event.target as HTMLInputElement).value);
  move(0, 0, zoom.value / prev);
}
watchEffect(() => {
  const img = image.value;
  const ctx = canvas.value?.getContext('2d');
  if (!img || !ctx) return;
  const w = img.width * scale.value, h = img.height * scale.value;
  ctx.clearRect(0, 0, size, size);
  ctx.imageSmoothingQuality = 'high';
  ctx.drawImage(img, (size - w) / 2 + x.value, (size - h) / 2 + y.value, w, h);
});
let pointerX = 0, pointerY = 0;
function begin(e: PointerEvent) {
  if (e.button !== 0 || !e.isPrimary) return;
  canvas.value?.setPointerCapture(e.pointerId);
  pointerX = e.clientX;
  pointerY = e.clientY;
}
function drag(e: PointerEvent) {
  if (!canvas.value?.hasPointerCapture(e.pointerId)) return;
  move(e.clientX - pointerX, e.clientY - pointerY);
  pointerX = e.clientX;
  pointerY = e.clientY;
}
function apply() {
  const data = canvas.value?.toDataURL('image/webp', 0.9);
  if (isAvatarImage(data)) saveImage(data);
  else error.value = '图片处理失败，请换一张试试。';
}
</script>

<template>
  <div class="setting-row flex-wrap">
    <div class="setting-label">用户头像<small>所有对话共用，仅保存在本机。</small></div>
    <div class="flex items-center gap-2 flex-wrap" role="group" aria-label="用户头像">
      <button v-for="preset in avatarPresets" :key="preset.id" type="button" class="choice rounded-full"
        :title="preset.name" :aria-label="preset.name" :aria-pressed="draft.userAvatar === preset.id"
        @click="choose(preset.id)"><UserAvatar :face="preset.id" /></button>
      <button v-if="draft.avatarImage" type="button" class="choice rounded-full" title="使用自定义头像"
        aria-label="使用自定义头像" :aria-pressed="draft.userAvatar === 'custom'" @click="choose('custom')">
        <UserAvatar :face="draft.avatarImage" />
      </button>
      <input ref="input" type="file" hidden accept="image/png,image/jpeg,image/webp" @change="load" />
      <button type="button" class="btn-outline ml-1" title="PNG、JPG 或 WebP，最大 10 MB" @click="input?.click()">
        {{ draft.avatarImage ? '更换图片' : '自定义' }}
      </button>
      <button v-if="draft.avatarImage" type="button" class="btn-ghost" title="移除自定义头像" @click="saveImage('')">移除</button>
    </div>
  </div>
  <div v-if="image" class="flex items-center justify-center gap-6 p-4 bg-weak-card rounded-card">
    <canvas ref="canvas" :width="size" :height="size" tabindex="0" aria-label="拖动图片或按方向键调整头像位置"
      class="rounded-full touch-none cursor-grab active:cursor-grabbing" @pointerdown="begin" @pointermove="drag"
      @keydown.left.prevent="move(-3, 0)" @keydown.right.prevent="move(3, 0)"
      @keydown.up.prevent="move(0, -3)" @keydown.down.prevent="move(0, 3)" />
    <div class="flex flex-col gap-3">
      <div class="setting-label">调整头像<small>拖动图片或按方向键调整位置</small></div>
      <label class="flex items-center gap-2 text-xs">缩放
        <input type="range" min="1" max="4" step="0.01" :value="zoom" @input="resize" />
        <span class="slider-val">{{ Math.round(zoom * 100) }}%</span>
      </label>
      <div class="flex gap-2">
        <button type="button" class="btn-solid" @click="apply">使用头像</button>
        <button type="button" class="btn-outline" @click="cancel">取消</button>
      </div>
    </div>
  </div>
  <p v-if="error" role="alert" class="text-error text-xs">{{ error }}</p>
</template>

<style scoped>
.choice { cursor: pointer; outline-offset: 2px; }
.choice:hover { outline: 1px solid var(--text-secondary); }
.choice[aria-pressed="true"] { outline: 2px solid var(--status); }
canvas { background: var(--user-face); }
</style>
