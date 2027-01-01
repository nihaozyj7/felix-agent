/**
 * 后台任务轮询(命令工具 background:true 启动的长驻进程)。
 *
 * 从 ChatPane 里提出来放到 App 层:后台任务是「对话此刻在跑什么」的状态信息,
 * 归状态栏展示(ChatPane 顶栏只放当前对话的操作按钮)。列表只有一份,
 * 状态栏的指示器与弹出的任务列表共用同一份数据,避免各自轮询。
 * 结束任务走宿主 KillBackgroundTask,与模型调用 background(action=kill) 同一套终止口径。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import type { WailsBgTask } from '../wails.d';
import { POLL_MS, pollEvery } from '../utils/poller';
import { errText } from '../utils/format';

export function useBgTasks(convId: () => string) {
  const tasks = ref<WailsBgTask[]>([]);
  /** 正在结束的任务 id(空串 = 无进行中的结束请求) */
  const busyId = ref('');
  /** 上一次结束失败的提示(空串 = 无) */
  const error = ref('');

  /** 运行中的任务数(状态栏徽标) */
  const runningCount = computed(() => tasks.value.filter((t) => t.running).length);

  /** 拉一次当前对话的后台任务快照(浏览器预览模式无 window.go,静默跳过) */
  let reqSeq = 0;

  const refresh = async (): Promise<void> => {
    const api = window.go?.main?.App;
    const id = convId();
    const seq = ++reqSeq;
    if (!api?.ListBackgroundTasks || !id) {
      tasks.value = [];
      return;
    }
    try {
      const list = await api.ListBackgroundTasks(id);
      if (seq !== reqSeq || id !== convId()) return;
      tasks.value = list;
    } catch {
      /* 轮询失败不打扰用户:下一轮自愈 */
    }
  };

  /** 结束一个后台任务,随后刷新列表 */
  const kill = async (taskId: string): Promise<void> => {
    const api = window.go?.main?.App;
    const id = convId();
    if (!api?.KillBackgroundTask || !id || busyId.value) return;
    busyId.value = taskId;
    error.value = '';
    try {
      await api.KillBackgroundTask(id, taskId);
    } catch (e) {
      error.value = errText(e);
    } finally {
      busyId.value = '';
      await refresh();
    }
  };

  /* 常驻轮询:3 秒一次(数据量极小),切对话时立刻刷新一次。
   * 定时器走共享 ticker:与任务面板同间隔合并成一条,窗口隐藏时停表。 */
  let unsubscribe: (() => void) | undefined;
  onMounted(() => {
    void refresh();
    unsubscribe = pollEvery(POLL_MS, () => void refresh());
  });
  onBeforeUnmount(() => unsubscribe?.());
  watch(convId, () => {
    tasks.value = [];
    void refresh();
  });

  return { tasks, runningCount, busyId, error, refresh, kill };
}
