<script setup lang="ts">
import { isHtml, useFileActions } from './actions';
import ViewerShell from './ViewerShell.vue';
import RevealButton from './RevealButton.vue';
import { computed } from 'vue';
import type { Block } from '../types';
import { markdownToBlocks } from '../utils/markdown';
import { InlineText } from '../utils/inline';
import { isMarkdownFile } from '../utils/textFiles';
import CodeBlock from './CodeBlock.vue';

const props = defineProps<{
  title: string;
  path: string;
  content: string;
  truncated?: boolean;
  onClose: () => void;
}>();

const actions = useFileActions();
function openLink(raw: string) {
  let path = raw;
  try { path = decodeURI(raw); } catch { /* 保留原路径 */ }
  if (!/^(?:[a-z]:|[\\/])/i.test(path)) path = props.path.replace(/[^\\/]+$/, '') + path;
  void actions.preview(path);
}
const isMd = computed(() => isMarkdownFile(props.title));
const blocks = computed(() => isMd.value ? markdownToBlocks(props.content) : null);

/* md 块渲染辅助(供模板 v-if 链使用) */
const quoteLines = (block: Extract<Block, { type: 'quote' }>) => block.text.split('\n');
const isLastQuoteLine = (block: Extract<Block, { type: 'quote' }>, i: number) =>
  i < quoteLines(block).length - 1;
</script>

<template>
  <ViewerShell :title="`📄 ${title}`" @close="onClose">
    <template #actions>
      <button v-if="isHtml(title)" class="btn-outline small" @click="actions.html(path)">预览网页</button>
      <button class="btn-outline small" @click="actions.external(path)">用默认程序打开</button>
      <RevealButton :path="path" />
    </template>
    <div class="dialog-body text-preview-body scroll" style="padding: 0">
      <div v-if="truncated" class="set-hint">内容过长,仅展示部分(完整内容可用默认程序打开)</div>
      <template v-if="isMd && blocks">
        <div class="md-body">
          <template v-for="(b, i) in blocks" :key="i">
            <!-- p / 标题 -->
            <p v-if="b.type === 'p'" class="md-block">
              <InlineText :on-open-path="openLink" :text="b.text" :key-prefix="`md${i}`" />
            </p>
            <h1 v-else-if="b.type === 'h1'" class="md-block">
              <InlineText :on-open-path="openLink" :text="b.text" :key-prefix="`md${i}`" />
            </h1>
            <h2 v-else-if="b.type === 'h2'" class="md-block">
              <InlineText :on-open-path="openLink" :text="b.text" :key-prefix="`md${i}`" />
            </h2>
            <h3 v-else-if="b.type === 'h3'" class="md-block">
              <InlineText :on-open-path="openLink" :text="b.text" :key-prefix="`md${i}`" />
            </h3>
            <h4 v-else-if="b.type === 'h4'" class="md-block">
              <InlineText :on-open-path="openLink" :text="b.text" :key-prefix="`md${i}`" />
            </h4>
            <hr v-else-if="b.type === 'hr'" class="md-block" />
            <ul v-else-if="b.type === 'ul'" class="md-block">
              <li v-for="(it, li) in b.items" :key="li">
                <InlineText :on-open-path="openLink" :text="it" :key-prefix="`md${i}-li${li}`" />
              </li>
            </ul>
            <blockquote v-else-if="b.type === 'quote'" class="md-block">
              <template v-for="(line, qi) in quoteLines(b)" :key="qi">
                <InlineText :on-open-path="openLink" :text="line" :key-prefix="`md${i}-q${qi}`" />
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
                        <InlineText :on-open-path="openLink" :text="h" :key-prefix="`md${i}-th${hi}`" />
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="(r, ri) in b.rows" :key="ri">
                      <td v-for="(c, ci) in r" :key="ci">
                        <InlineText :on-open-path="openLink" :text="c" :key-prefix="`md${i}-td${ri}-${ci}`" />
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
          v-for="(line, i) in content.split('\n').slice(0, 20000)"
          :key="i"
          class="flex items-baseline px-3.5 hover:bg-[var(--bg-soft,rgba(128,128,128,0.06))]"
        >
          <span class="flex-none w-[3.6em] text-right pr-3 mr-3 select-none text-text-secondary" style="border-right: 1px solid var(--border)">{{ i + 1 }}</span>
          <span class="flex-1 min-w-0 whitespace-pre-wrap break-all text-text">{{ line || ' ' }}</span>
        </div>
        <div v-if="content.split('\n').length > 20000" class="px-3.5 py-2.5 text-xs text-text-secondary text-center">
          … 内容过长,仅显示前 20000 行
        </div>
      </div>
    </div>
  </ViewerShell>
</template>
