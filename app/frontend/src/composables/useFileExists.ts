/**
 * 交付附件(show_files 卡片)的存在性探测。
 *
 * 附件路径是历史记录,文件本身可能早已被用户挪走或删除:卡片挂载时批量 stat 一次,
 * 已不存在的文件在界面上打删除线。结果按 path 缓存在模块级(跨消息实例共享),
 * 窗口重新获得焦点时重探当前登记的路径 —— 用户去资源管理器删掉文件再切回来能立刻看到。
 * 探测失败 / 纯浏览器预览模式(无宿主能力)一律按「存在」处理,不误标删除。
 */
import { onScopeDispose, ref, watch, type Ref } from 'vue';

/** path → 是否存在;没有条目表示「还没探到」,按存在处理 */
const cache = new Map<string, boolean>();
/** 探测结果有变化时自增,驱动读它的组件重渲染 */
const version = ref(0);
/** 各组件登记的路径引用计数:窗口回到前台时只重探这些 */
const tracked = new Map<string, number>();
let focusBound = false;
let focusTimer: number | undefined;

/** 批量探测一批路径,把结果写回缓存 */
async function probe(paths: string[]): Promise<void> {
  const api = window.go?.main?.App?.PathsExist;
  if (!api || paths.length === 0) return;
  let res: boolean[];
  try {
    res = await api(paths);
  } catch {
    return; // 探测失败保持原值
  }
  let changed = false;
  paths.forEach((p, i) => {
    const exists = res[i] !== false;
    if (cache.get(p) !== exists) {
      cache.set(p, exists);
      changed = true;
    }
  });
  if (changed) version.value++;
}

/** 窗口回到前台:重探所有登记中的路径(focus 可能连发,防抖一下) */
function refreshTracked(): void {
  if (focusTimer !== undefined) window.clearTimeout(focusTimer);
  focusTimer = window.setTimeout(() => {
    focusTimer = undefined;
    void probe([...tracked.keys()]);
  }, 200);
}

function hold(path: string): void {
  tracked.set(path, (tracked.get(path) ?? 0) + 1);
  if (!focusBound) {
    focusBound = true;
    window.addEventListener('focus', refreshTracked);
  }
}

function release(path: string): void {
  const n = (tracked.get(path) ?? 1) - 1;
  if (n > 0) tracked.set(path, n);
  else tracked.delete(path);
}

/**
 * 登记 paths 并探测其存在性(变化时自动重探、卸载时自动注销)。
 * 返回 isMissing(path):true 表示该文件已不存在。
 */
export function useFileExists(paths: Ref<string[]>) {
  const held = new Set<string>();
  watch(
    paths,
    (next) => {
      const set = new Set(next);
      for (const p of held) {
        if (!set.has(p)) {
          release(p);
          held.delete(p);
        }
      }
      for (const p of set) {
        if (!held.has(p)) {
          hold(p);
          held.add(p);
        }
      }
      void probe([...set]);
    },
    { immediate: true }
  );
  onScopeDispose(() => {
    for (const p of held) release(p);
    held.clear();
  });
  return {
    isMissing: (path: string): boolean => {
      void version.value; // 建立响应式依赖:探测结果变化时用到它的地方会重渲染
      return cache.get(path) === false;
    },
  };
}
