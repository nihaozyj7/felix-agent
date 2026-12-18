/**
 * 任务面板轮询(工作区 plan.md)。
 *
 * plan.md 由内置 plan 工具维护(模型通过 plan 工具写入任务清单),「它在不在」代表「当前对话有没有在跑的任务」:
 * 文件存在 → 状态栏出现「任务 done/total」指示器,点开是完整清单;收尾被删除 → 面板消失。
 *
 * 探测方式与后台任务一致:定时轮询后端读文件(读的只是工作区根目录一个小文本文件),
 * 不引入文件系统监听;切对话立刻刷新一次。文件不存在时统一收敛成 null,调用方据此隐藏 UI。
 */
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { WailsPlanSnapshot } from '../wails.d';
import { pollEvery } from '../utils/poller';

/** 轮询间隔:plan.md 由模型在工具循环里改,3 秒足够跟手,又不至于频繁读盘 */
const POLL_MS = 3000;

export function usePlanTasks(convId: () => string) {
  /** 当前对话的任务快照(null = 没有 plan.md,不显示任务面板) */
  const plan = ref<WailsPlanSnapshot | null>(null);

  /** 拉一次快照(浏览器预览模式无 window.go,静默跳过) */
  let reqSeq = 0;

  const refresh = async (): Promise<void> => {
    const api = window.go?.main?.App;
    const id = convId();
    const seq = ++reqSeq;
    if (!api?.ReadPlanTasks || !id) {
      plan.value = null;
      return;
    }
    try {
      const snap = await api.ReadPlanTasks(id);
      if (seq !== reqSeq || id !== convId()) return;
      plan.value = snap?.exists ? snap : null;
    } catch {
      /* 轮询失败不打扰用户:下一轮自愈 */
    }
  };

  /** 轮询走共享 ticker:与后台任务列表同一套(同间隔合并、窗口隐藏时停表) */
  let unsubscribe: (() => void) | undefined;
  onMounted(() => {
    void refresh();
    unsubscribe = pollEvery(POLL_MS, () => void refresh());
  });
  onBeforeUnmount(() => unsubscribe?.());
  watch(convId, () => {
    plan.value = null;
    void refresh();
  });

  return { plan, refresh };
}
