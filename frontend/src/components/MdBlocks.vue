<script setup lang="ts">
import type { Block } from '../types';
import { InlineText } from '../utils/inline';
import { stripToolTokens } from '../utils/toolTokens';
import CodeBlock from './CodeBlock.vue';

/** 内容块渲染(React BlockView 的 Vue 版):md 解析块 + 行内样式 + 代码块。
 * cursorAtEnd 时在最后一行文本末尾追加流式光标;代码块内不插光标。 */
defineProps<{
  block: Block;
  /** key 前缀 */
  pk: string;
  streaming?: boolean;
  /** 是否为最后一个块:流式时在其最后一行文本末尾追加光标 */
  cursorAtEnd?: boolean;
  /** 点击路径/本地链接时打开(气泡路径点击) */
  onOpenPath?: (path: string) => void;
}>();

const isLastQuoteLine = (lines: string[], i: number) => i < lines.length - 1;
</script>

<template>
  <p v-if="block.type === 'p'" class="md-block">
    <InlineText :text="block.text" :key-prefix="pk" :on-open-path="onOpenPath" />
    <span v-if="cursorAtEnd" class="stream-cursor" />
  </p>
  <h1 v-else-if="block.type === 'h1'" class="md-block">
    <InlineText :text="block.text" :key-prefix="pk" :on-open-path="onOpenPath" />
    <span v-if="cursorAtEnd" class="stream-cursor" />
  </h1>
  <h2 v-else-if="block.type === 'h2'" class="md-block">
    <InlineText :text="block.text" :key-prefix="pk" :on-open-path="onOpenPath" />
    <span v-if="cursorAtEnd" class="stream-cursor" />
  </h2>
  <h3 v-else-if="block.type === 'h3'" class="md-block">
    <InlineText :text="block.text" :key-prefix="pk" :on-open-path="onOpenPath" />
    <span v-if="cursorAtEnd" class="stream-cursor" />
  </h3>
  <h4 v-else-if="block.type === 'h4'" class="md-block">
    <InlineText :text="block.text" :key-prefix="pk" :on-open-path="onOpenPath" />
    <span v-if="cursorAtEnd" class="stream-cursor" />
  </h4>
  <hr v-else-if="block.type === 'hr'" class="md-block" />
  <ul v-else-if="block.type === 'ul'" class="md-block">
    <li v-for="(it, li) in block.items" :key="li">
      <InlineText :text="it" :key-prefix="`${pk}-li${li}`" :on-open-path="onOpenPath" />
      <span v-if="cursorAtEnd && li === block.items.length - 1" class="stream-cursor" />
    </li>
  </ul>
  <blockquote v-else-if="block.type === 'quote'" class="md-block">
    <template v-for="(line, qi) in block.text.split('\n')" :key="qi">
      <InlineText :text="line" :key-prefix="`${pk}-q${qi}`" :on-open-path="onOpenPath" />
      <span v-if="cursorAtEnd && qi === block.text.split('\n').length - 1" class="stream-cursor" />
      <br v-if="isLastQuoteLine(block.text.split('\n'), qi)" />
    </template>
  </blockquote>
  <div v-else-if="block.type === 'code'" class="md-block">
    <!-- 代码块内不内联插入工具条(会破坏代码),占位符清理为空白 -->
    <CodeBlock :code="stripToolTokens(block.text)" :lang="block.lang" :streaming="streaming" />
  </div>
  <div v-else-if="block.type === 'table'" class="md-block">
    <!-- 宽表横向滚动:不允许把气泡撑变形(表格最小宽度由单元格内容决定) -->
    <div class="md-table-wrap">
      <table class="md-table">
        <thead>
          <tr>
            <th v-for="(h, hi) in block.headers" :key="hi">
              <InlineText :text="h" :key-prefix="`${pk}-th${hi}`" :on-open-path="onOpenPath" />
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(r, ri) in block.rows" :key="ri">
            <td v-for="(c, ci) in r" :key="ci">
              <InlineText :text="c" :key-prefix="`${pk}-td${ri}-${ci}`" :on-open-path="onOpenPath" />
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>
