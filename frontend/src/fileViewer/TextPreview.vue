<script setup lang="ts">
import RevealButton from './RevealButton.vue';
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue';
import type { Block } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { InlineText } from '../utils/inline';
import { isMarkdownFile } from '../utils/textFiles';
import { CloseIcon, ExpandIcon, CollapseIcon } from '../components/icons';
import CodeBlock from '../components/CodeBlock.vue';
import Portal from '../components/Portal.vue';

const props = defineProps<{
  title: string;
  /** 附件场景:文件路径 + 读取回调(异步读取内容) */
  path?: string;
  onRead?: (path: string) => Promise<string | null>;
  /** 气泡路径场景:内容已由后端 ReadTextPreview 读好,直接渲染(不再异步读取) */
  content?: string;
  /** content 模式下内容是否被截断(Go 端仅返回前 1MB) */
  truncated?: boolean;
  onClose: () => void;
}>();

/** 单个 markdown 块渲染(md 解析 + 行内样式 + 代码块);pk 为 key 前缀 */
const state = ref<{ status: 'loading' } | { status: 'error' } | { status: 'ok'; content: string }>(
  props.content !== undefined ? { status: 'ok', content: props.content } : { status: 'loading' }
);
/* onRead 由父组件每次渲染重建,用 ref 避免触发重复读取 */
const readRef = ref(props.onRead);
readRef.value = props.onRead;

let cancelled = false;
watch(
  () => [props.path, props.content] as const,
  ([path, content]) => {
    if (content !== undefined) return; // 已有内容,直接渲染
    cancelled = false;
    state.value = { status: 'loading' };
    readRef.value?.(path || '')
      .then((got) => {
        if (cancelled) return;
        state.value = got === null || got === undefined ? { status: 'error' } : { status: 'ok', content: got };
      })
      .catch(() => {
        if (!cancelled) state.value = { status: 'error' };
      });
  },
  { immediate: true }
);
onBeforeUnmount(() => {
  cancelled = true;
});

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

const isMd = computed(() => isMarkdownFile(props.title));
/* 全屏预览:仅切弹层尺寸(见 .dialog.preview-dialog.is-full),内容不动 */
const full = ref(false);
const blocks = computed(() =>
  state.value.status === 'ok' && isMd.value ? markdownToBlocks(state.value.content) : null
);

/* md 块渲染辅助(供模板 v-if 链使用) */
const quoteLines = (block: Extract<Block, { type: 'quote' }>) => block.text.split('\n');
const isLastQuoteLine = (block: Extract<Block, { type: 'quote' }>, i: number) =>
  i < quoteLines(block).length - 1;
</script>

<template>
  <Portal>
    <div class="overlay" v-dismiss="onClose">
      <div class="dialog preview-dialog" :class="{ 'is-full': full }" @click.stop>
        <div class="dialog-head">
          <span class="flex-1 min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-[13px] font-semibold">📄 {{ title }}</span>
          <div class="flex-1"></div>
          <RevealButton v-if="path" :path="path" />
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
        <div class="dialog-body text-preview-body scroll" style="padding: 0">
          <div v-if="truncated" class="set-hint">内容过长,仅展示部分(完整内容可用默认程序打开)</div>
          <div v-if="state.status === 'loading'" class="px-5 py-12 text-center text-[13px] text-text-secondary">加载中…</div>
          <div v-else-if="state.status === 'error'" class="px-5 py-12 text-center text-[13px] text-text-secondary">无法读取该文件</div>
          <template v-else-if="state.status === 'ok'">
            <template v-if="isMd && blocks">
              <div class="md-body">
                <template v-for="(b, i) in blocks" :key="i">
                  <!-- p / 标题 -->
                  <p v-if="b.type === 'p'" class="md-block">
                    <InlineText :text="b.text" :key-prefix="`md${i}`" />
                  </p>
                  <h1 v-else-if="b.type === 'h1'" class="md-block">
                    <InlineText :text="b.text" :key-prefix="`md${i}`" />
                  </h1>
                  <h2 v-else-if="b.type === 'h2'" class="md-block">
                    <InlineText :text="b.text" :key-prefix="`md${i}`" />
                  </h2>
                  <h3 v-else-if="b.type === 'h3'" class="md-block">
                    <InlineText :text="b.text" :key-prefix="`md${i}`" />
                  </h3>
                  <h4 v-else-if="b.type === 'h4'" class="md-block">
                    <InlineText :text="b.text" :key-prefix="`md${i}`" />
                  </h4>
                  <hr v-else-if="b.type === 'hr'" class="md-block" />
                  <ul v-else-if="b.type === 'ul'" class="md-block">
                    <li v-for="(it, li) in b.items" :key="li">
                      <InlineText :text="it" :key-prefix="`md${i}-li${li}`" />
                    </li>
                  </ul>
                  <blockquote v-else-if="b.type === 'quote'" class="md-block">
                    <template v-for="(line, qi) in quoteLines(b)" :key="qi">
                      <InlineText :text="line" :key-prefix="`md${i}-q${qi}`" />
                      <br v-if="isLastQuoteLine(b, qi)" />
                    </template>
                  </blockquote>
                  <CodeBlock v-else-if="b.type === 'code'" :code="b.text" :lang="b.lang" :expandable="false" />
                  <div v-else-if="b.type === 'table'" class="md-block">
                    <div class="md-table-wrap">
                      <table class="md-table">
                        <thead>
                          <tr>
                            <th v-for="(h, hi) in b.headers" :key="hi">
                              <InlineText :text="h" :key-prefix="`md${i}-th${hi}`" />
                            </th>
                          </tr>
                        </thead>
                        <tbody>
                          <tr v-for="(r, ri) in b.rows" :key="ri">
                            <td v-for="(c, ci) in r" :key="ci">
                              <InlineText :text="c" :key-prefix="`md${i}-td${ri}-${ci}`" />
                            </td>
                          </tr>
                        </tbody>
                      </table>
                    </div>
                  </div>
                </template>
              </div>
            </template>
            <div v-else class="font-mono text-[12.5px] leading-normal py-2">
              <div
                v-for="(line, i) in state.content.split('\n').slice(0, 20000)"
                :key="i"
                class="flex items-baseline px-3.5 hover:bg-[var(--bg-soft,rgba(128,128,128,0.06))]"
              >
                <span class="flex-none w-[3.6em] text-right pr-3 mr-3 select-none text-text-secondary" style="border-right: 1px solid var(--border)">{{ i + 1 }}</span>
                <span class="flex-1 min-w-0 whitespace-pre-wrap break-all text-text">{{ line || ' ' }}</span>
              </div>
              <div v-if="state.content.split('\n').length > 20000" class="px-3.5 py-2.5 text-xs text-text-secondary text-center">
                … 内容过长,仅显示前 20000 行
              </div>
            </div>
          </template>
        </div>
      </div>
    </div>
  </Portal>
</template>
