<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { FolderIcon } from './icons';
import { baseNameOf } from '../utils/workspace';
import FelixPortrait from './FelixPortrait.vue';
import { useMascot } from '../composables/useMascot';

const props = defineProps<{ visible: boolean; convId: string; workspace: string; images: number; files: number; recent: string[] }>();
defineEmits<{ choose: [path?: string] }>();

const project = computed(() => baseNameOf(props.workspace));
const { visible: showMascot } = useMascot();
const scene = computed(() => props.images ? 'search' : props.files ? 'notes' : props.workspace ? 'workspace' : 'welcome');
const caption = computed(() => {
  if (props.images && props.files) return '图片和文件都已添加。想让我对照检查哪些内容？';
  if (props.images) return props.images > 1 ? '想让我对比这几张图，还是逐张分析？' : '图片已添加。想让我重点看哪里？';
  if (props.files) return props.files > 1 ? '想让我对比这些附件，还是合并整理成清单？' : '附件已添加。需要我提取重点，还是整理成清单？';
  return props.workspace ? '工作区已就绪。要不要先看看项目结构？' : '';
});

// 保留按钮的实测宽度，放不下的整项隐藏，也不参与键盘导航。
const recentRow = ref<HTMLElement | null>(null);
const visibleCount = ref(0);
watch([recentRow, () => props.recent], ([row], _, onCleanup) => {
  if (!row) return;
  const items = Array.from(row.children);
  const measure = () => {
    const right = row.getBoundingClientRect().right;
    const overflow = items.findIndex(item => item.getBoundingClientRect().right > right);
    visibleCount.value = overflow < 0 ? items.length : overflow;
  };
  const observer = new ResizeObserver(measure);
  observer.observe(row);
  items.forEach(item => observer.observe(item));
  onCleanup(() => observer.disconnect());
  measure();
}, { flush: 'post' });
</script>

<template>
  <!-- 只有一份输入框，首条消息前后只换布局，不重挂草稿、输入法或拖放监听。 -->
  <div :class="visible ? 'welcome' : 'contents'">
    <div v-if="visible" class="greeting">
      <div class="copy min-w-0">
        <h2 class="truncate font-semibold text-text" :title="workspace || undefined">
          {{ workspace ? project : '今天想做点什么？' }}
        </h2>
        <p class="mt-2 text-[13px] text-text-secondary">
          {{ caption || '直接和我聊聊，或' }}<button v-if="!workspace" type="button" class="workspace-link mx-1.5 whitespace-nowrap" @click="$emit('choose')">
            <FolderIcon class="mr-1 inline-block size-3.5 align-[-0.15em]" aria-hidden="true" />选择工作区
          </button>{{ caption ? '' : '一起处理文件。' }}
        </p>
      </div>
      <FelixPortrait v-if="showMascot" :key="convId" :scene="scene" />
    </div>
    <slot />
    <div v-if="visible && !workspace && recent.length" class="foot text-xs text-text-secondary">
      <div class="flex items-center gap-2">
        <span class="shrink-0 mr-1">最近使用</span>
        <div ref="recentRow" class="flex min-w-0 flex-1 gap-2 overflow-clip">
          <button v-for="(path, i) in recent" :key="path" :class="{ invisible: i >= visibleCount }"
                  class="inline-flex max-w-[min(15em,100%)] shrink-0 items-center gap-1.5 rounded-ctrl bg-weak-card px-2.5 py-1.5 text-text transition-colors hover:bg-active-bg hover:text-link"
                  :title="path" @click="$emit('choose', path)">
            <FolderIcon class="size-3.5 shrink-0 text-text-secondary" />
            <span class="truncate">{{ baseNameOf(path) }}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.welcome {
  container-type: size;
  width: min(740px, 92%);
  margin-inline: auto;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  justify-content: center;
  padding-bottom: min(5vh, max(0px, 100vh - 700px));
}
.greeting {
  display: flex;
  align-items: end;
  justify-content: space-between;
  min-height: 0;
  height: clamp(152px, 32cqh, 226px);
  padding-inline: 14px 3%;
  position: relative;
}
.copy { padding-bottom: clamp(18px, 4cqh, 36px); flex: 1; }
h2 { font-size: clamp(23px, 4cqw, 30px); line-height: 1.35; }
.workspace-link {
  color: var(--link);
  font-weight: 500;
  text-decoration: underline;
  text-underline-offset: 3px;
  text-decoration-color: color-mix(in srgb, currentColor 45%, transparent);
}
.workspace-link:hover { text-decoration-color: currentColor; }
.foot { padding: 16px 14px 0; }
@container (width < 580px) {
  .greeting, .foot { padding-inline: 10px; }
  .welcome :deep(.send-shortcut) { display: none; }
  .copy p { max-width: 20em; }
}
@container (height < 600px) {
  .welcome :deep(textarea) { max-height: 21cqh; }
  .foot { padding-top: 10px; }
}
</style>
