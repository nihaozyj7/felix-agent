<script setup lang="ts">
/**
 * 设置 →「通用」子页:发送与回复、外观与字体、通知声音、启动与历史、常用快捷键。
 * 字段修改经 `useSettingsChange` 交回设置弹层落盘(本页不持有草稿)。
 */
import { computed, onMounted, ref } from 'vue';
import type { Settings } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import FontPicker from './FontPicker.vue';
import UserAvatarPicker from './UserAvatarPicker.vue';
import { BellIcon, ChatBubbleIcon, CodeIcon, MoonIcon, RestoreIcon, SunIcon } from './icons';
import { SOUND_STYLES, previewSound } from '../utils/notification';
import type { SoundStyle } from '../utils/notification';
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

/* ---- 外观选项 ---- */
const mascotModes = [
  { value: 'dynamic', label: '动态' },
  { value: 'static', label: '静态' },
  { value: 'off', label: '关闭' },
] as const;
const UI_FONT_OPTIONS = [12, 13, 14, 15, 16];
const BUBBLE_FONT_OPTIONS = [13, 14, 15, 16, 17, 18, 20];

/* 系统已安装字体(后端 ListSystemFonts 获取;为空时仅显示「跟随系统」) */
const sysFonts = ref<string[]>([]);
onMounted(() => {
  window.go?.main?.App?.ListSystemFonts?.()
    .then((list) => {
      sysFonts.value = Array.isArray(list) ? list : [];
    })
    .catch(() => {
      sysFonts.value = [];
    });
});

/** 当前所选声音风格的说明(显示在设置项副标题) */
const soundStyleHint = computed(
  () => SOUND_STYLES.find((s) => s.key === props.draft.notifySoundStyle)?.desc ?? '选择通知提示音的音色'
);

/** 试听当前选中的声音(播放「完成」提示音) */
const previewNotifySound = () => previewSound(props.draft.notifySoundStyle, props.draft.notifyVolume);

const shortcuts = computed(() => {
  const sc = props.draft.settingsShortcut;
  const custom = [sc.ctrl && 'Ctrl', sc.alt && 'Alt', sc.shift && 'Shift', sc.meta && 'Meta', sc.code.replace(/^(Key|Digit)/, '')];
  return [
    { label: '新建对话', keys: ['Ctrl', 'N'] },
    { label: '折叠或展开侧栏', keys: ['Ctrl', 'B'] },
    { label: '打开设置', keys: ['Ctrl', ','] },
    { label: '打开或关闭设置', keys: custom.filter(Boolean) },
    { label: '采集性能数据', keys: ['Ctrl', 'Alt', 'P'] },
  ];
});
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
          回复语言<small>通过系统提示词指定</small>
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
    <SettingsGroup title="外观与字体" :icon="SunIcon">
      <div class="setting-row">
        <div class="setting-label">
          主题
        </div>
        <div class="setting-ctrl">
          <div class="seg theme-options" role="radiogroup" aria-label="主题">
            <button type="button" :class="{ on: draft.theme === 'dark' }" @click="set('theme', 'dark')"><MoonIcon />深色</button>
            <button type="button" :class="{ on: draft.theme === 'light' }" @click="set('theme', 'light')"><SunIcon />浅色</button>
          </div>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          Felix 形象<small>{{ draft.mascotMode === 'off' ? '隐藏角色插画，保留工作状态文字。' : draft.mascotMode === 'static' ? '随工作状态切换插画，不播放动画。' : '新对话中可点按打招呼，回复时随工作进度变换动作。' }}</small>
        </div>
        <div class="setting-ctrl">
          <div class="seg" role="group" aria-label="Felix 形象">
            <button v-for="mode in mascotModes" :key="mode.value" type="button"
              :class="{ on: draft.mascotMode === mode.value }" :aria-pressed="draft.mascotMode === mode.value"
              @click="set('mascotMode', mode.value)">{{ mode.label }}</button>
          </div>
        </div>
      </div>
      <UserAvatarPicker :draft="draft" :onChange="onChange" />
      <div class="setting-row">
        <div class="setting-label">
          界面字号
        </div>
        <div class="setting-ctrl">
          <select
            class="qs-input"
            :value="draft.uiFontSize"
            @change="set('uiFontSize', Number(($event.target as HTMLSelectElement).value))"
            aria-label="界面字号"
          >
            <option v-for="n in UI_FONT_OPTIONS" :key="n" :value="n">
              {{ `${n}px` }}
            </option>
          </select>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          气泡字号<small>同时调整历史列表字号</small>
        </div>
        <div class="setting-ctrl">
          <select
            class="qs-input"
            :value="draft.bubbleFontSize"
            @change="set('bubbleFontSize', Number(($event.target as HTMLSelectElement).value))"
            aria-label="气泡字号"
          >
            <option v-for="n in BUBBLE_FONT_OPTIONS" :key="n" :value="n">{{ n }}px</option>
          </select>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          气泡正文字体
        </div>
        <div class="setting-ctrl">
          <FontPicker
            :modelValue="draft.fontFamily"
            :fonts="sysFonts"
            :width="200"
            @update:modelValue="set('fontFamily', $event)"
          />
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="通知声音" :icon="BellIcon">
      <div class="setting-row">
        <div class="setting-label">
          通知提示音<small>授权请求、表单提问和任务完成时播放</small>
        </div>
        <div class="setting-ctrl">
          <label class="switch" :title="draft.notifySound ? '点击关闭' : '点击开启'">
            <input
              type="checkbox"
              :checked="draft.notifySound"
              @change="set('notifySound', ($event.target as HTMLInputElement).checked)"
              aria-label="通知提示音"
            />
            <span></span>
          </label>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          声音风格<small>{{ soundStyleHint }}</small>
        </div>
        <div class="setting-ctrl sound-options">
          <select
            class="qs-input"
            :value="draft.notifySoundStyle"
            @change="set('notifySoundStyle', ($event.target as HTMLSelectElement).value as SoundStyle)"
            aria-label="通知声音风格"
          >
            <option v-for="s in SOUND_STYLES" :key="s.key" :value="s.key">{{ s.label }}</option>
          </select>
          <button class="btn-outline" @click="previewNotifySound">试听</button>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          提示音响度
        </div>
        <div class="setting-ctrl">
          <input
            type="range" min="20" max="150" step="5"
            :value="Math.round(draft.notifyVolume)"
            @input="setInput('notifyVolume', Number(($event.target as HTMLInputElement).value))"
            aria-label="提示音响度"
          />
          <span class="slider-val">{{ Math.round(draft.notifyVolume) }}%</span>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="启动与历史" :icon="RestoreIcon">
      <div class="setting-row">
        <div class="setting-label">
          启动时打开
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

    <SettingsGroup title="常用快捷键" :icon="CodeIcon">
      <div class="shortcut-list">
        <div v-for="item in shortcuts" :key="item.label" class="setting-row shortcut-row">
          <div class="setting-label">{{ item.label }}</div>
          <div class="setting-ctrl">
            <template v-for="(key, i) in item.keys" :key="i">
              <span v-if="i" class="hint">+</span>
              <kbd class="kbd">{{ key }}</kbd>
            </template>
          </div>
        </div>
      </div>
    </SettingsGroup>
  </div>
</template>
