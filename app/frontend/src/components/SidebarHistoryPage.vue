<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';

// 只延迟未访问的历史页，已挂载的不再卸载，保留焦点、重命名及右键菜单状态。
const props = defineProps<{ eager: boolean; count: number }>();
const page = ref<HTMLElement>();
const loaded = ref(props.eager);
let observer: IntersectionObserver | undefined;
function load() {
  loaded.value = true;
  observer?.disconnect();
}
watch(() => props.eager, (eager) => { if (eager) load(); });
onMounted(() => {
  const el = page.value;
  if (loaded.value || !el) return;
  if (typeof IntersectionObserver === 'undefined') {
    loaded.value = true;
    return;
  }
  observer = new IntersectionObserver(([entry]) => {
    if (entry.isIntersecting) load();
  }, { root: el.closest('nav'), rootMargin: '480px 0px' });
  observer.observe(el);
});
onBeforeUnmount(() => observer?.disconnect());
</script>

<template>
  <!-- 占位高度与 SidebarConvItem 单行标题(13px × 1.4)、py-2 和 mb-1 对应。
       flow-root 阻止页末外边距折叠，滚动条可直接拖到尚未加载的页。 -->
  <div ref="page" class="flow-root" :style="loaded ? undefined : { height: `calc(${count} * (18.2px + 1.25rem))` }">
    <slot v-if="loaded" />
  </div>
</template>
