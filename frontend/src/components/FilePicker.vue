<script setup lang="ts">
/**
 * 输入区附件选择器(应用内自绘)。
 *
 * 为什么不用系统对话框:Windows 的文件对话框不能同时选文件与文件夹——
 * 勾了文件夹就只能选文件夹。附件按钮要求「一个入口、混选、统一过滤」,
 * 只能自己画:这里浏览盘符与目录、任一条目(文件/文件夹)都能勾选,
 * 确认后把路径数组交回父组件,由宿主 HandleDroppedPaths 按拖放同一套规则分流
 * (图片/视频进附件,其它文件与文件夹只带路径)。
 *
 * 每次打开默认回到上次停留的目录(模块级记忆,进程内有效),避免每次从盘符点起。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { FileIcon, FolderIcon } from './icons';
import Portal from './Portal.vue';
import type { FilePickerEntry } from '../types';

const props = defineProps<{
  /** 点击「添加」:返回勾选的全部路径(文件与文件夹混选,顺序按勾选先后) */
  onConfirm: (paths: string[]) => void;
  /** 关闭(取消 / Esc / 点遮罩) */
  onClose: () => void;
}>();

/** 上次停留的目录(进程内记忆;空 = 从盘符列表开始) */
let lastDir = '';

const curPath = ref(lastDir);
const parent = ref('');
const roots = ref<FilePickerEntry[]>([]);
const entries = ref<FilePickerEntry[]>([]);
const errMsg = ref('');
const loading = ref(false);
const pathInput = ref(curPath.value);
/** 已勾选的条目(按勾选先后,值只有路径) */
const picked = ref<FilePickerEntry[]>([]);

const pickedSet = computed(() => new Set(picked.value.map((p) => p.path)));
const isPicked = (path: string) => pickedSet.value.has(path);

/** 载入某个目录(空串 = 盘符列表) */
const load = async (path: string) => {
  const app = window.go?.main?.App;
  if (!app?.ListDirPicker) {
    errMsg.value = '桌面端没有目录浏览接口(前端与 exe 版本不一致),请完全退出应用后重新打开';
    entries.value = [];
    return;
  }
  loading.value = true;
  try {
    const res = await app.ListDirPicker(path);
    curPath.value = res.path || '';
    parent.value = res.parent || '';
    roots.value = res.roots || [];
    entries.value = res.entries || [];
    errMsg.value = res.error || '';
    pathInput.value = curPath.value;
    lastDir = curPath.value;
  } catch (e) {
    errMsg.value = e instanceof Error ? e.message : '读取目录失败';
    entries.value = [];
  } finally {
    loading.value = false;
  }
};

/** 勾选 / 取消勾选一个条目(文件与文件夹同规则) */
const toggle = (e: FilePickerEntry) => {
  if (isPicked(e.path)) picked.value = picked.value.filter((p) => p.path !== e.path);
  else picked.value = [...picked.value, e];
};

/** 进入文件夹(盘符条目同样按文件夹处理) */
const enter = (e: FilePickerEntry) => {
  if (e.isDir) void load(e.path);
};

/** 上级:盘符根回到盘符列表 */
const goUp = () => void load(parent.value);

/** 路径框回车跳转(支持直接粘贴一个绝对路径) */
const submitPath = () => {
  const p = pathInput.value.trim();
  if (p) void load(p);
};

/** 确认:把勾选路径交回父组件 */
const confirm = () => {
  if (picked.value.length === 0) return;
  props.onConfirm(picked.value.map((p) => p.path));
  props.onClose();
};

const formatSize = (n: number): string => {
  if (!n) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
};

const pad2 = (n: number) => String(n).padStart(2, '0');
/** 修改时间:同年只显示 月-日 时:分 */
const formatTime = (unix: number): string => {
  if (!unix) return '';
  const d = new Date(unix * 1000);
  const md = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  return d.getFullYear() === new Date().getFullYear() ? `${md} ${hm}` : `${d.getFullYear()}-${md}`;
};

/** Esc 关闭;Composer 的全局 Esc 监听同键位,这里 stopPropagation 免得影响输入框状态 */
const onKeydown = (ev: KeyboardEvent) => {
  if (ev.key !== 'Escape') return;
  ev.preventDefault();
  ev.stopPropagation();
  props.onClose();
};

onMounted(() => {
  window.addEventListener('keydown', onKeydown, true);
  void load(curPath.value);
});
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown, true));
</script>

<template>
  <Portal>
    <!-- 遮罩:点击关闭(不拦截键盘,由上面的 keydown 处理) -->
    <div class="fpk-mask" @mousedown.self="onClose">
      <div class="fpk-panel" role="dialog" aria-label="选择附件" aria-modal="true">
        <!-- 顶栏:上级 / 路径输入 / 盘符 -->
        <div class="fpk-head">
          <button class="fpk-icon-btn" title="上级目录" aria-label="上级目录" @click="goUp">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 19V5M5 12l7-7 7 7" />
            </svg>
          </button>
          <input
            v-model="pathInput"
            class="fpk-path"
            spellcheck="false"
            placeholder="选择磁盘,或直接粘贴一个路径"
            aria-label="当前路径"
            @keydown.enter.prevent="submitPath"
          />
          <button
            v-for="r in roots"
            :key="r.path"
            class="fpk-drive"
            :class="{ on: curPath === r.path }"
            :title="r.path"
            @click="enter(r)"
          >
            {{ r.name }}
          </button>
        </div>

        <!-- 条目列表:文件夹在前,文件夹名可点击进入,复选框两者都能勾 -->
        <div class="fpk-list">
          <div v-if="errMsg" class="fpk-hint warn">{{ errMsg }}</div>
          <div v-else-if="loading" class="fpk-hint">正在读取…</div>
          <div v-else-if="!entries.length" class="fpk-hint">这个目录是空的</div>
          <div
            v-for="e in entries"
            :key="e.path"
            class="fpk-row"
            :class="{ on: isPicked(e.path) }"
          >
            <input
              type="checkbox"
              class="fpk-check"
              :checked="isPicked(e.path)"
              :aria-label="`选择 ${e.name}`"
              @change="toggle(e)"
            />
            <button
              class="fpk-name"
              :class="{ dir: e.isDir }"
              :title="e.path"
              @click="e.isDir ? enter(e) : toggle(e)"
            >
              <FolderIcon v-if="e.isDir" class="fpk-ico dir" />
              <FileIcon v-else class="fpk-ico" />
              <span class="fpk-text">{{ e.name }}</span>
            </button>
            <span class="fpk-meta">{{ e.isDir ? '' : formatSize(e.size) }}</span>
            <span class="fpk-meta fpk-time">{{ formatTime(e.modUnix) }}</span>
          </div>
        </div>

        <!-- 底栏:已选数量 + 取消/添加 -->
        <div class="fpk-foot">
          <span class="fpk-picked" :title="picked.map((p) => p.path).join('\n')">
            已选 {{ picked.length }} 项
          </span>
          <button class="fpk-btn" @click="onClose">取消</button>
          <button class="fpk-btn primary" :disabled="!picked.length" @click="confirm">添加</button>
        </div>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
.fpk-mask {
  position: fixed;
  inset: 0;
  z-index: 95;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
}
.fpk-panel {
  display: flex;
  flex-direction: column;
  width: min(720px, 92vw);
  height: min(520px, 84vh);
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--bg);
  box-shadow: 0 16px 48px rgba(0, 0, 0, 0.45);
  overflow: hidden;
}
.fpk-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 8px;
  border-bottom: 1px solid var(--border);
}
.fpk-icon-btn {
  flex: none;
  width: 24px;
  height: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  color: var(--text);
  cursor: pointer;
}
.fpk-icon-btn:hover {
  background: var(--hover-overlay);
}
.fpk-icon-btn svg {
  width: 13px;
  height: 13px;
}
.fpk-path {
  flex: 1;
  min-width: 0;
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: var(--sidebar);
  color: var(--text);
  font-size: 12px;
  outline: none;
}
.fpk-path:focus {
  border-color: var(--status);
}
.fpk-drive {
  flex: none;
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  color: var(--text-secondary);
  font-size: 11px;
  cursor: pointer;
}
.fpk-drive:hover {
  background: var(--hover-overlay);
  color: var(--text);
}
.fpk-drive.on {
  border-color: var(--status);
  color: var(--status);
}
.fpk-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 4px;
}
.fpk-hint {
  padding: 10px 8px;
  color: var(--text-secondary);
  font-size: 12px;
}
.fpk-hint.warn {
  color: var(--status);
}
.fpk-row {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 6px;
  border-radius: 4px;
}
.fpk-row:hover {
  background: var(--hover-overlay);
}
.fpk-row.on {
  background: var(--active-bg);
}
.fpk-check {
  flex: none;
  width: 13px;
  height: 13px;
  margin: 0;
  cursor: pointer;
  accent-color: var(--status);
}
.fpk-name {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 0;
  border: none;
  background: transparent;
  color: var(--text);
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}
.fpk-name.dir {
  color: var(--text);
  font-weight: 500;
}
.fpk-ico {
  flex: none;
  width: 13px;
  height: 13px;
  color: var(--text-secondary);
}
.fpk-ico.dir {
  color: var(--status);
}
.fpk-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fpk-meta {
  flex: none;
  width: 64px;
  color: var(--text-secondary);
  font-size: 11px;
  text-align: right;
}
.fpk-time {
  width: 88px;
}
.fpk-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px;
  border-top: 1px solid var(--border);
}
.fpk-picked {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  font-size: 11.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fpk-btn {
  flex: none;
  height: 26px;
  padding: 0 12px;
  border: 1px solid var(--border);
  border-radius: 5px;
  background: transparent;
  color: var(--text);
  font-size: 12px;
  cursor: pointer;
}
.fpk-btn:hover {
  background: var(--hover-overlay);
}
.fpk-btn.primary {
  border-color: var(--status);
  color: var(--status);
}
.fpk-btn.primary:disabled {
  border-color: var(--border);
  color: var(--text-secondary);
  cursor: default;
  background: transparent;
}
</style>
