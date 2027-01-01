<script setup lang="ts">
/**
 * 设置 →「通用」子页:外观与字体、通知声音、常用快捷键。
 * 字段修改经 `useSettingsChange` 交回设置弹层落盘(本页不持有草稿)。
 */
import { computed, onMounted, ref } from 'vue';
import type { Settings } from '../types';
import SettingsGroup from './SettingsGroup.vue';
import FontPicker from './FontPicker.vue';
import { PERMISSION_MODES, permissionModeInfo } from '../utils/permission';
import { CheckIcon, BellIcon, CodeIcon, MoonIcon, SunIcon } from './icons';
import { SOUND_STYLES, previewSound } from '../utils/notification';
import type { SoundStyle } from '../utils/notification';
import { useSettingsChange, type SettingsCommit } from '../composables/useSettingsChange';

const props = defineProps<{
  draft: Settings;
  onChange: SettingsCommit;
}>();

const { set, setInput } = useSettingsChange(props);

/** 当前权限模式的文案说明(权限三档的口径只在 utils/permission 一处) */
const modeInfo = computed(() => permissionModeInfo(props.draft.permissionMode));

/* ---- 外观选项 ---- */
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
    <SettingsGroup title="外观与字体" :icon="SunIcon">
      <div class="setting-row">
        <div class="setting-label">
          主题<small>切换整个应用的配色</small>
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
          界面字号<small>窗口、侧栏与设置界面</small>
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
          气泡字号<small>仅影响聊天气泡与历史列表</small>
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
          内容字体<small>气泡正文使用的字体</small>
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
    <SettingsGroup title="新对话默认权限" :icon="CheckIcon">
      <div class="setting-row">
        <div class="setting-label">
          权限模式<small>仅影响新建对话。{{ modeInfo.detail }}</small>
        </div>
        <div class="seg" role="radiogroup" aria-label="权限模式">
          <button
            v-for="m in PERMISSION_MODES"
            :key="m.value"
            type="button"
            role="radio"
            :aria-checked="draft.permissionMode === m.value"
            :title="m.detail"
            :class="{ on: draft.permissionMode === m.value }"
            @click="set('permissionMode', m.value)"
          >{{ m.label }}</button>
        </div>
      </div>
      <div class="setting-row">
        <div class="setting-label">
          极危操作<small>格式化磁盘、清空系统目录等不可恢复的操作：「只读」「工作区」下直接拒绝，「YOLO」下需单次确认。命令、网页访问与 MCP 工具没有操作系统隔离，「YOLO」之外一律逐次确认。</small>
        </div>
      </div>
    </SettingsGroup>
    <SettingsGroup title="通知声音" :icon="BellIcon">
      <div class="setting-row">
        <div class="setting-label">
          通知提示音<small>收到授权请求、表单提问或任务完成时播放提示音</small>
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
          提示音响度<small>标准响度为 100%，可在 20% 到 150% 之间调整</small>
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
    <SettingsGroup title="常用快捷键" :icon="CodeIcon">
      <div v-for="item in shortcuts" :key="item.label" class="setting-row shortcut-row">
        <div class="setting-label">{{ item.label }}</div>
        <div class="setting-ctrl">
          <template v-for="(key, i) in item.keys" :key="i">
            <span v-if="i" class="hint">+</span>
            <kbd class="kbd">{{ key }}</kbd>
          </template>
        </div>
      </div>
    </SettingsGroup>
  </div>
</template>
