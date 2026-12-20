<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue';
import { CloseIcon, ExpandIcon, CollapseIcon } from './icons';
import Portal from './Portal.vue';

/**
 * 图片预览层(轻量 lightbox)。
 *
 * 两个入口共用:
 *   - 交付卡片 / 工具详情:宿主已经把图片登记成 URL(src),直接渲染;
 *   - 只给路径(path):挂载时按路径向宿主要一个长边 ≤1200 的本地图片 URL(App.ImagePreviewURL)。
 *
 * 不用 data URI:页面源是 http://wails.localhost,真实路径不能直接当 src,
 * 而 base64 会把前端状态撑膨(见 localimage.go)。
 *
 * 图片进不了程序内的预览时(格式无法解码、体积超限)落到提示文案 + 「用默认程序打开」,
 * 不让用户对着一个空白弹层。
 */
const props = defineProps<{
  title: string;
  /** 已取到的图片 URL(工具预览:宿主连类型一起判好了) */
  src?: string;
  /** 文件绝对路径:没有 src 时按它现取,也用于「打开所在位置」 */
  path?: string;
  /** 宿主给的可读错误(取图失败原因) */
  error?: string;
  onClose: () => void;
}>();

/** 图片 URL(src 优先,其次现取) */
const url = ref(props.src || '');
const state = ref<'loading' | 'ok' | 'error'>(props.src ? 'ok' : 'loading');
const errText = ref(props.error || '');

onMounted(async () => {
  if (!url.value) {
    const api = window.go?.main?.App?.ImagePreviewURL;
    if (!api || !props.path) {
      state.value = 'error';
      errText.value = errText.value || '当前环境不支持预览图片';
      return;
    }
    try {
      url.value = await api(props.path);
    } catch {
      url.value = '';
    }
    if (!url.value) {
      state.value = 'error';
      errText.value = errText.value || '这张图片无法在程序内预览(格式不支持或体积过大)';
      return;
    }
    state.value = 'ok';
  }
});

/** 用系统默认程序打开(失败时把原因显示在弹层里,不弹系统框) */
const openFailed = ref('');
async function openExternal(): Promise<void> {
  const api = window.go?.main?.App?.OpenExternal;
  if (!api || !props.path) return;
  const err = await api(props.path);
  openFailed.value = err || '';
}

/** 在资源管理器中定位该文件 */
function reveal(): void {
  const api = window.go?.main?.App?.RevealInExplorer;
  if (api && props.path) void api(props.path);
}

const canOpen = computed(() => !!props.path);
/* 全屏预览:仅切弹层尺寸(见 .dialog.preview-dialog.is-full),图片随弹层放大 */
const full = ref(false);

/* Esc:全屏时先退出全屏,再按一次才关闭 */
const onKey = (e: KeyboardEvent) => {
  if (e.key !== 'Escape') return;
  if (full.value) {
    full.value = false;
    return;
  }
  props.onClose();
};
onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="onClose">
      <div class="dialog preview-dialog" :class="{ 'is-full': full }" @click.stop>
        <div class="dialog-head">
          <span class="flex-1 min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-[13px] font-semibold">🖼 {{ title }}</span>
          <div class="flex-none flex items-center gap-1.5">
            <button v-if="canOpen" class="btn-outline small" title="用系统默认程序打开这张图片" @click="openExternal">
              ↗ 打开
            </button>
            <button v-if="canOpen" class="btn-outline small" title="在资源管理器中定位该文件" @click="reveal">
              📂 所在位置
            </button>
            <button
              class="icon-btn"
              :title="full ? '退出全屏' : '全屏预览'"
              :aria-label="full ? '退出全屏' : '全屏预览'"
              @click="full = !full"
            >
              <CollapseIcon v-if="full" />
              <ExpandIcon v-else />
            </button>
            <button class="icon-btn" aria-label="关闭预览" @click="onClose">
              <CloseIcon />
            </button>
          </div>
        </div>
        <div class="dialog-body scroll img-preview-body">
          <div v-if="state === 'loading'" class="py-12 text-center text-[13px] text-text-secondary">加载中…</div>
          <div v-else-if="state === 'error'" class="py-12 text-center text-[13px] text-text-secondary">
            <div>{{ errText }}</div>
            <button v-if="canOpen" class="btn-outline small mt-3" @click="openExternal">↗ 用默认程序打开</button>
          </div>
          <img v-else class="img-preview" :src="url" :alt="title" draggable="false" />
          <div v-if="openFailed" class="text-[11.5px] text-error text-center pb-2">{{ openFailed }}</div>
        </div>
      </div>
    </div>
  </Portal>
</template>
