<script setup lang="ts">
/**
 * 输入区附件选择器(应用内自绘)。
 *
 * 为什么不用系统对话框:Windows 的文件对话框不能同时选文件与文件夹——
 * 勾了文件夹就只能选文件夹。附件按钮要求「一个入口、混选、统一过滤」,
 * 只能自己画:这里浏览盘符与目录、任一条目(文件/文件夹)都能选,
 * 确认后把路径数组交回父组件,由宿主 HandleDroppedPaths 按拖放同一套规则分流
 * (图片/视频进附件,其它文件与文件夹只带路径)。
 *
 * 选择交互照资源管理器的习惯来(复选框点起来太慢):
 * - 单击条目 = 选中它(替换原有选择);Ctrl+单击 = 追加/取消;Shift+单击 = 从上一个选中位置连成一片
 * - 双击文件夹 = 进入该目录(单击文件夹只是选中,不会进目录)
 * - 在列表上按住左键拖动 = 框选,与矩形相交的条目全部选中(按住 Ctrl 则在原选择上叠加)
 * - 点列表空白处 = 清空选择
 *
 * 展示:默认宫格(缩略图为主,便于挑图片),可切回列表(文件名长、要批量勾选时更顺)。
 * 缩略图由宿主 App.ReadPickerThumbs 批量给出小图 data URI(见 dirpicker.go),
 * 只对图片扩展名的条目请求,非图片/解码失败的条目回落成格式图标。
 *
 * 打开时的起始目录 = 当前对话的工作区(props.workspace);工作区为空或读不动时回到盘符列表。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { FileIcon, FolderIcon, ListIcon } from './icons';
import Portal from './Portal.vue';
import type { FilePickerEntry, FilePickerThumb } from '../types';

const props = defineProps<{
  /** 起始目录(通常是当前对话工作区;空串 = 从盘符列表开始) */
  workspace?: string;
  /** 点击「添加」:返回选中的全部路径(文件与文件夹混选,顺序按选中先后) */
  onConfirm: (paths: string[]) => void;
  /** 关闭(取消 / Esc / 点遮罩) */
  onClose: () => void;
}>();

const curPath = ref('');
const parent = ref('');
const roots = ref<FilePickerEntry[]>([]);
const entries = ref<FilePickerEntry[]>([]);
const errMsg = ref('');
const loading = ref(false);
const pathInput = ref('');
/** 已选中的路径(按选中先后;跨目录保留) */
const picked = ref<string[]>([]);
const pickedSet = computed(() => new Set(picked.value));
/** Shift 连选的锚点(当前列表里的行号;切换目录/框选后失效) */
const anchorIdx = ref<number | null>(null);
/** 展示形态:grid = 宫格(默认),list = 列表 */
const viewMode = ref<'grid' | 'list'>('grid');
/** 当前目录图片条目的缩略图(路径 → data URI) */
const thumbs = ref<Record<string, string>>({});

/** 只有这些扩展名才值得向后端要缩略图(与 Go 端 isImagePath 的白名单一致) */
const IMAGE_EXT = /\.(png|jpe?g|gif|webp|bmp)$/i;

/** 载入某个目录(空串 = 盘符列表);返回 false 表示完全读不动 */
const load = async (path: string): Promise<boolean> => {
  const app = window.go?.main?.App;
  if (!app?.ListDirPicker) {
    errMsg.value = '桌面端没有目录浏览接口(前端与 exe 版本不一致),请完全退出应用后重新打开';
    entries.value = [];
    return false;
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
    anchorIdx.value = null;
    thumbs.value = {};
    // 一条都读不出来(目录不存在/无权限)= 完全失败,调用方据此回落盘符列表
    return !(res.error && !entries.value.length);
  } catch (e) {
    errMsg.value = e instanceof Error ? e.message : '读取目录失败';
    entries.value = [];
    return false;
  } finally {
    loading.value = false;
  }
};

/** 取当前目录里图片条目的缩略图(批量一次 IPC;切了目录就丢弃迟到的结果) */
const loadThumbs = async () => {
  const app = window.go?.main?.App;
  if (!app?.ReadPickerThumbs) return;
  const dir = curPath.value;
  const paths = entries.value
    .filter((e) => !e.isDir && IMAGE_EXT.test(e.name))
    .map((e) => e.path)
    .slice(0, 200);
  if (!paths.length) return;
  try {
    const list: FilePickerThumb[] = await app.ReadPickerThumbs(paths);
    if (dir !== curPath.value) return; // 已经翻到别的目录了
    const map: Record<string, string> = {};
    for (const t of list || []) map[t.path] = t.dataUri;
    thumbs.value = map;
  } catch {
    // 缩略图失败不影响浏览:条目回落成格式图标
  }
};

/** 打开目录(统一入口:先列目录,再补缩略图) */
const open = async (path: string) => {
  const ok = await load(path);
  if (ok) void loadThumbs();
  return ok;
};

/** 进入文件夹(盘符条目同样按文件夹处理) */
const enter = (e: FilePickerEntry) => {
  if (!e.isDir) return;
  anchorIdx.value = null;
  void open(e.path);
};

/** 上级:盘符根回到盘符列表 */
const goUp = () => void open(parent.value);

/** 路径框回车跳转(支持直接粘贴一个绝对路径) */
const submitPath = () => {
  const p = pathInput.value.trim();
  if (p) void open(p);
};

/** 一个条目被点中(替换 / Ctrl 追加 / Shift 连选),语义同资源管理器 */
const clickRow = (idx: number, e: FilePickerEntry, ev: MouseEvent) => {
  const mod = ev.ctrlKey || ev.metaKey;
  if (ev.shiftKey && anchorIdx.value !== null) {
    const [a, b] = [Math.min(anchorIdx.value, idx), Math.max(anchorIdx.value, idx)];
    const range = entries.value.slice(a, b + 1).map((x) => x.path);
    picked.value = mod ? Array.from(new Set([...picked.value, ...range])) : range;
    return;
  }
  if (mod) {
    picked.value = pickedSet.value.has(e.path)
      ? picked.value.filter((p) => p !== e.path)
      : [...picked.value, e.path];
    anchorIdx.value = idx;
    return;
  }
  picked.value = [e.path];
  anchorIdx.value = idx;
};

/* ---------- 点按与框选 ----------
 * mousedown/mousemove/mouseup 自己判定:按下与松开在同一行且没拖动 = 单击;
 * 拖动超过 4px = 框选。这样框选结束后不会再多触发一次「单击」把选中改掉。 */
const listEl = ref<HTMLElement | null>(null);
/** 框选矩形(视口坐标,position: fixed 渲染,不随列表滚动偏移) */
const box = ref<{ left: number; top: number; width: number; height: number } | null>(null);

interface DownState {
  x: number;
  y: number;
  additive: boolean;
  rowPath: string | null;
  rowIdx: number | null;
}
let down: DownState | null = null;
/** 框选开始时的选择(Ctrl 叠加的基底) */
let dragBase: string[] = [];
/** 上一次单击的条目与时刻(自己判双击,避免与框选抢 click 事件) */
let lastClick = { path: '', at: 0 };

const rowAt = (target: EventTarget | null): HTMLElement | null =>
  target instanceof Element ? (target.closest('.fpk-row') as HTMLElement | null) : null;

const onListDown = (ev: MouseEvent) => {
  if (ev.button !== 0) return;
  const row = rowAt(ev.target);
  const idx = row?.dataset.idx;
  down = {
    x: ev.clientX,
    y: ev.clientY,
    additive: ev.ctrlKey || ev.metaKey,
    rowPath: row?.dataset.path ?? null,
    rowIdx: idx === undefined ? null : Number(idx),
  };
  window.addEventListener('mousemove', onWinMove);
  window.addEventListener('mouseup', onWinUp);
};

const onWinMove = (ev: MouseEvent) => {
  const d = down;
  if (!d) return;
  const dx = ev.clientX - d.x;
  const dy = ev.clientY - d.y;
  if (!box.value) {
    if (Math.hypot(dx, dy) < 4) return; // 还没拖动,当作点按
    dragBase = d.additive ? [...picked.value] : [];
  }
  const left = Math.min(d.x, ev.clientX);
  const top = Math.min(d.y, ev.clientY);
  const right = left + Math.abs(dx);
  const bottom = top + Math.abs(dy);
  box.value = { left, top, width: Math.abs(dx), height: Math.abs(dy) };

  const el = listEl.value;
  if (!el) return;
  const hit: string[] = [];
  el.querySelectorAll<HTMLElement>('.fpk-row').forEach((row) => {
    const r = row.getBoundingClientRect();
    if (r.bottom < top || r.top > bottom || r.right < left || r.left > right) return;
    const p = row.dataset.path;
    if (p) hit.push(p);
  });
  picked.value = Array.from(new Set([...dragBase, ...hit]));
  anchorIdx.value = null;
};

const onWinUp = (ev: MouseEvent) => {
  window.removeEventListener('mousemove', onWinMove);
  window.removeEventListener('mouseup', onWinUp);
  const d = down;
  down = null;
  const wasBox = !!box.value;
  box.value = null;
  if (!d || wasBox) return; // 框选结束:选中已由 onWinMove 定好

  const row = rowAt(ev.target);
  const idx = row?.dataset.idx;
  const sameRow = row != null && row.dataset.path === d.rowPath;
  if (!sameRow) {
    // 按在空白处又松在空白处 = 点空白(清空选择);其余情况(按此行松彼行)不改选择
    if (!d.rowPath && !row && !d.additive) {
      picked.value = [];
      anchorIdx.value = null;
    }
    return;
  }
  const entry = entries.value[Number(idx)];
  if (!entry) return;
  clickRow(Number(idx), entry, ev);
  // 双击文件夹进入目录(两次单击同一行且间隔 <400ms)
  const now = ev.timeStamp || performance.now();
  if (entry.isDir && lastClick.path === entry.path && now - lastClick.at < 400) {
    lastClick = { path: '', at: 0 };
    enter(entry);
    return;
  }
  lastClick = { path: entry.path, at: now };
};

/** 确认:把选中路径交回父组件 */
const confirm = () => {
  if (!picked.value.length) return;
  props.onConfirm([...picked.value]);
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
  if (ev.key === 'Escape') {
    ev.preventDefault();
    ev.stopPropagation();
    props.onClose();
    return;
  }
  // Ctrl+A 全选当前目录条目(资源管理器习惯)
  if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'a') {
    ev.preventDefault();
    ev.stopPropagation();
    picked.value = entries.value.map((e) => e.path);
    anchorIdx.value = null;
  }
};

onMounted(async () => {
  window.addEventListener('keydown', onKeydown, true);
  const start = (props.workspace || '').trim();
  // 默认定位到工作区;工作区为空或读不动时从盘符列表开始
  if (start && (await open(start))) return;
  await open('');
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown, true);
  window.removeEventListener('mousemove', onWinMove);
  window.removeEventListener('mouseup', onWinUp);
});
</script>

<template>
  <Portal>
    <!-- 遮罩:点击关闭(不拦截键盘,由上面的 keydown 处理) -->
    <div class="fpk-mask" @mousedown.self="onClose">
      <div class="fpk-panel" role="dialog" aria-label="选择附件" aria-modal="true">
        <!-- 顶栏:上级 / 路径输入 / 盘符 / 视图切换 -->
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
          <div class="fpk-seg" role="group" aria-label="展示方式">
            <button
              class="fpk-seg-btn"
              :class="{ on: viewMode === 'grid' }"
              title="宫格"
              aria-label="宫格"
              @click="viewMode = 'grid'"
            >
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                <rect x="4" y="4" width="7" height="7" rx="1.5" />
                <rect x="13" y="4" width="7" height="7" rx="1.5" />
                <rect x="4" y="13" width="7" height="7" rx="1.5" />
                <rect x="13" y="13" width="7" height="7" rx="1.5" />
              </svg>
            </button>
            <button
              class="fpk-seg-btn"
              :class="{ on: viewMode === 'list' }"
              title="列表"
              aria-label="列表"
              @click="viewMode = 'list'"
            >
              <ListIcon />
            </button>
          </div>
        </div>

        <!-- 条目:单击选中、Ctrl/Shift 多选、拖动框选、双击文件夹进入 -->
        <div ref="listEl" class="fpk-list" :class="viewMode" @mousedown="onListDown" @dragstart.prevent>
          <div v-if="errMsg" class="fpk-hint warn">{{ errMsg }}</div>
          <div v-else-if="loading" class="fpk-hint">正在读取…</div>
          <div v-else-if="!entries.length" class="fpk-hint">这个目录是空的</div>
          <div
            v-for="(e, i) in entries"
            :key="e.path"
            class="fpk-row"
            :class="{ on: pickedSet.has(e.path) }"
            :data-path="e.path"
            :data-idx="i"
            :title="e.path"
          >
            <!-- 图区:图片显示缩略图,其余显示格式图标 -->
            <div class="fpk-thumb">
              <img v-if="!e.isDir && thumbs[e.path]" :src="thumbs[e.path]" alt="" draggable="false" />
              <FolderIcon v-else-if="e.isDir" class="fpk-ico dir" />
              <FileIcon v-else class="fpk-ico" />
            </div>
            <div class="fpk-info">
              <span class="fpk-text">{{ e.name }}</span>
              <span v-if="!e.isDir" class="fpk-meta">
                {{ formatSize(e.size) }}<template v-if="formatTime(e.modUnix)"> · {{ formatTime(e.modUnix) }}</template>
              </span>
              <span v-else class="fpk-meta">文件夹</span>
            </div>
          </div>
        </div>

        <!-- 框选矩形(fixed:直接用视口坐标,列表滚动也不偏移) -->
        <div
          v-if="box"
          class="fpk-box"
          :style="{ left: box.left + 'px', top: box.top + 'px', width: box.width + 'px', height: box.height + 'px' }"
        ></div>

        <!-- 底栏:已选数量 + 提示 + 取消/添加 -->
        <div class="fpk-foot">
          <span class="fpk-picked" :title="picked.join('\n')">
            已选 {{ picked.length }} 项<template v-if="!picked.length"> · 单击选中,Ctrl/Shift 多选,拖动框选,双击文件夹进入</template>
          </span>
          <button class="fpk-btn" @click="onClose">取消</button>
          <button class="fpk-btn primary" :disabled="!picked.length" @click="confirm">添加</button>
        </div>
      </div>
    </div>
  </Portal>
</template>

<style scoped>
/* 等宽字体:路径、文件名、大小与时间对齐更整齐(系统等宽栈,Windows 首选 Consolas/Cascadia Mono) */
.fpk-mask {
  position: fixed;
  inset: 0;
  z-index: 95;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
  font-family: ui-monospace, 'Cascadia Mono', Consolas, 'Courier New', monospace;
}
.fpk-panel {
  display: flex;
  flex-direction: column;
  width: min(920px, 94vw);
  height: min(660px, 88vh);
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--bg);
  box-shadow: 0 16px 48px rgba(0, 0, 0, 0.45);
  overflow: hidden;
}
.fpk-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 14px;
  border-bottom: 1px solid var(--border);
}
.fpk-icon-btn {
  flex: none;
  width: 30px;
  height: 30px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  cursor: pointer;
}
.fpk-icon-btn:hover {
  background: var(--hover-overlay);
}
.fpk-icon-btn svg {
  width: 15px;
  height: 15px;
}
.fpk-path {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 10px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--sidebar);
  color: var(--text);
  font-family: inherit;
  font-size: 12.5px;
  outline: none;
}
.fpk-path:focus {
  border-color: var(--status);
}
.fpk-drive {
  flex: none;
  height: 30px;
  padding: 0 9px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary);
  font-family: inherit;
  font-size: 12px;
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
/* 视图切换:宫格 / 列表 */
.fpk-seg {
  flex: none;
  display: flex;
  gap: 2px;
  padding: 2px;
  border: 1px solid var(--border);
  border-radius: 6px;
}
.fpk-seg-btn {
  width: 26px;
  height: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
.fpk-seg-btn:hover {
  background: var(--hover-overlay);
  color: var(--text);
}
.fpk-seg-btn.on {
  background: var(--active-bg);
  color: var(--status);
}
.fpk-seg-btn svg {
  width: 14px;
  height: 14px;
}
.fpk-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  /* 拖框选时不选中文本 */
  user-select: none;
}
/* 宫格(默认):卡片按可用宽度自动铺满 */
.fpk-list.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(132px, 1fr));
  gap: 12px;
  padding: 16px;
  align-content: start;
}
/* 列表:一行一个,宽度铺满 */
.fpk-list.list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 10px 12px;
}
.fpk-hint {
  padding: 12px 6px;
  color: var(--text-secondary);
  font-size: 12.5px;
}
/* 宫格里提示文字跨满整行,不要被当成一个格子 */
.grid .fpk-hint {
  grid-column: 1 / -1;
}
.fpk-hint.warn {
  color: var(--status);
}
.fpk-row {
  border-radius: 6px;
  cursor: default;
  min-width: 0;
}
.fpk-row:hover {
  background: var(--hover-overlay);
}
.fpk-row.on {
  background: var(--active-bg);
}
/* 宫格卡片 */
.grid .fpk-row {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--border);
  box-shadow: none;
}
.grid .fpk-row.on {
  border-color: var(--status);
  box-shadow: 0 0 0 1px var(--status) inset;
}
.grid .fpk-thumb {
  height: 88px;
}
.fpk-thumb {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  border-radius: 5px;
  background: color-mix(in srgb, var(--text) 6%, transparent);
}
.fpk-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.fpk-ico {
  flex: none;
  width: 15px;
  height: 15px;
  color: var(--text-secondary);
}
.fpk-ico.dir {
  color: var(--status);
}
.grid .fpk-ico {
  width: 30px;
  height: 30px;
}
.fpk-info {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
/* 列表视图:图区缩到图标大小,信息排一行 */
.list .fpk-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  box-shadow: inset 2px 0 0 transparent;
}
.list .fpk-row.on {
  box-shadow: inset 2px 0 0 var(--status);
}
.list .fpk-thumb {
  width: 26px;
  height: 26px;
  background: transparent;
}
.list .fpk-info {
  flex: 1 1 auto;
  flex-direction: row;
  align-items: center;
  gap: 12px;
}
.fpk-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text);
  font-size: 12.5px;
}
.grid .fpk-text {
  /* 宫格里文件名最多两行(卡片高度才整齐) */
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  white-space: normal;
  word-break: break-all;
  line-height: 1.35;
}
.fpk-meta {
  flex: none;
  color: var(--text-secondary);
  font-size: 11px;
}
.grid .fpk-meta {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.list .fpk-meta {
  width: 150px;
  text-align: right;
}
.fpk-box {
  position: fixed;
  z-index: 96;
  border: 1px solid var(--status);
  background: color-mix(in srgb, var(--status) 14%, transparent);
  pointer-events: none;
}
.fpk-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px 14px;
  border-top: 1px solid var(--border);
}
.fpk-picked {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fpk-btn {
  flex: none;
  height: 30px;
  padding: 0 16px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  font-family: inherit;
  font-size: 12.5px;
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
