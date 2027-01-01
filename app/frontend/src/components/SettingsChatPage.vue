<script setup lang="ts">
/**
 * 设置 →「对话」子页:发送与回复、启动与历史。
 * 字段修改经 `useSettingsChange` 交回设置弹层落盘(本页不持有草稿)。
 */
import { computed } from 'vue';
import type { Settings } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import { ChatBubbleIcon, RestoreIcon } from './icons';
import { useSettingsChange, type SettingsCommit } from '../composables/useSettingsChange';

const props = defineProps<{
  draft: Settings;
  onChange: SettingsCommit;
}>();

const { set, setInput } = useSettingsChange(props);

/** 历史保留条数的可选项(超上限的旧对话自动删除) */
const HISTORY_OPTIONS: { v: number; label: string }[] = [
  { v: 0, label: '不限制' },
  { v: 50, label: '最近 50 条' },
  { v: 100, label: '最近 100 条' },
  { v: 200, label: '最近 200 条' },
  { v: 500, label: '最近 500 条' },
];

const sendHint = computed(
  () =>
    ({
      enter: '回车发送 · Ctrl+回车、Shift+回车 换行',
      ctrl: 'Ctrl+回车 发送 · 回车、Shift+回车 换行',
      shift: 'Shift+回车 发送 · 回车、Ctrl+回车 换行',
    })[props.draft.sendShortcut]
);
</script>

<template>
  <div class="settings-page">
    <SettingsGroup title="发送与回复" :icon="ChatBubbleIcon">
      <div class="setting-row">
        <div class="setting-label">
          发送消息快捷键<small class="hint">{{ sendHint }}</small>
        </div>
        <div class="setting-ctrl">
          <div class="seg" role="radiogroup" aria-label="发送消息快捷键">
            <button type="button" :class="{ on: draft.sendShortcut === 'enter' }" @click="set('sendShortcut', 'enter')">回车</button>
            <button type="button" :class="{ on: draft.sendShortcut === 'ctrl' }" @click="set('sendShortcut', 'ctrl')">Ctrl+回车</button>
            <button type="button" :class="{ on: draft.sendShortcut === 'shift' }" @click="set('sendShortcut', 'shift')">Shift+回车</button>
          </div>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          回复语言<small>在系统提示词中指定模型的回复语言</small>
        </div>
        <div class="setting-ctrl">
          <input
            class="qs-input"
            :value="draft.language ?? '中文'"
            @input="setInput('language', ($event.target as HTMLInputElement).value.trim() || '中文')"
            placeholder="中文"
            aria-label="回复语言"
          />
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          平滑流式输出<small>逐字显示回复，关闭后按句或分批显示</small>
        </div>
        <div class="setting-ctrl">
          <label class="switch" :title="draft.smoothStream ? '点击关闭' : '点击开启'">
            <input
              type="checkbox"
              :checked="draft.smoothStream"
              @change="set('smoothStream', ($event.target as HTMLInputElement).checked)"
              aria-label="平滑流式输出"
            />
            <span></span>
          </label>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="启动与历史" :icon="RestoreIcon">
      <div class="setting-row">
        <div class="setting-label">
          启动时打开<small>打开新对话或恢复上次的对话</small>
        </div>
        <div class="setting-ctrl">
          <select
            class="qs-input"
            :value="draft.startMode"
            @change="set('startMode', ($event.target as HTMLSelectElement).value as 'new' | 'last')"
            aria-label="启动时打开的对话"
          >
            <option value="new">打开新对话</option>
            <option value="last">恢复上次的对话</option>
          </select>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          历史保留<small>超出上限的旧对话会自动删除，无法恢复</small>
        </div>
        <div class="setting-ctrl">
          <select
            class="qs-input"
            :value="draft.historyLimit"
            @change="set('historyLimit', Number(($event.target as HTMLSelectElement).value))"
            aria-label="历史保留条数"
          >
            <option v-if="!HISTORY_OPTIONS.some((o) => o.v === draft.historyLimit)" :value="draft.historyLimit">
              最近 {{ draft.historyLimit }} 条
            </option>
            <option v-for="o in HISTORY_OPTIONS" :key="o.v" :value="o.v">{{ o.label }}</option>
          </select>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          保留空分组<small>删空项目对话后保留折叠的分组，悬停组头可移除</small>
        </div>
        <div class="setting-ctrl">
          <label class="switch" :title="draft.keepEmptyGroups ? '点击关闭' : '点击开启'">
            <input
              type="checkbox"
              :checked="draft.keepEmptyGroups"
              @change="set('keepEmptyGroups', ($event.target as HTMLInputElement).checked)"
              aria-label="保留空分组"
            />
            <span></span>
          </label>
        </div>
      </div>
    </SettingsGroup>
  </div>
</template>
