import { ref } from 'vue';

/* 瞬态 UI 状态(从 App.vue 外提):toast、文本预览层、exe 二次确认、关闭二次确认。
 *
 * 这四者的共同点是与业务无关、只由事件或用户操作驱动、随时可丢弃:
 * 集中在一处后 App.vue 只留业务状态,模板也用显式方法代替 `xxx = null` 的直接赋值,
 * 谁在什么时候关掉弹层一目了然。
 */

/** 预览层内容:标题(文件名)+ 正文 + 是否被截断 */
type PreviewView = { path: string; title: string; content: string; truncated: boolean };

export interface UseUiDialogsOptions {
  /** 用户确认「仍然关闭」后、通知宿主退出前调用(宿主一退出进程就没了,写入必须在这之前完成) */
  beforeQuit?: () => Promise<void> | void;
}

export function useUiDialogs(opts: UseUiDialogsOptions = {}) {
  /** 全局提示条文案(null 表示不显示;下一次 toast 直接覆盖) */
  const toast = ref<string | null>(null);
  /** toast 的自增序号:同文案再弹一次(如连点两次「已移出排队」)时文案没变,
   * 单看 toast 的 watch 不会触发 —— 递增这个序号当「又弹了一次」的信号 */
  const toastSeq = ref(0);
  /** 气泡路径点击的文本预览层 */
  const textPreview = ref<PreviewView | null>(null);
  /** 待确认执行的 exe 路径(exe 打开前必须二次确认) */
  const exeConfirmPath = ref<string | null>(null);
  /** 宿主拦下关闭时的确认框载荷(streams = 正在生成回复的对话数,bgTasks = 运行中的后台任务数) */
  const closeConfirm = ref<{ streams: number; bgTasks: number } | null>(null);

  /** 弹一条提示:先写文案再递增序号(两者在同一 tick 内更新,
   *  Toast 监听序号,读到的一定是这次的新文案) */
  const toastMsg = (msg: string): void => {
    toast.value = msg;
    toastSeq.value += 1;
  };

  const showTextPreview = (path: string, title: string, content: string, truncated: boolean): void => {
    textPreview.value = { path, title, content, truncated };
  };
  const closeTextPreview = (): void => {
    textPreview.value = null;
  };

  const askExeConfirm = (path: string): void => {
    exeConfirmPath.value = path;
  };
  const closeExeConfirm = (): void => {
    exeConfirmPath.value = null;
  };

  /** 宿主推来「有任务在跑,确认关闭」时弹确认框 */
  const showCloseConfirm = (ev: { streams?: number; bgTasks?: number }): void => {
    closeConfirm.value = { streams: ev.streams ?? 0, bgTasks: ev.bgTasks ?? 0 };
  };
  const closeCloseConfirm = (): void => {
    closeConfirm.value = null;
  };
  /** 确认「仍然关闭」:先跑宿主的退出前落盘,再通知宿主放行(宿主随即退出应用)。
   *  落盘失败也必须放行——用户已经明确要关,不能因为写盘出错就关不掉。 */
  const confirmCloseAnyway = async (): Promise<void> => {
    closeConfirm.value = null;
    try {
      await opts.beforeQuit?.();
    } catch {
      /* ignore */
    }
    void window.go?.main?.App?.ConfirmQuit?.();
  };

  return {
    toast,
    toastSeq,
    textPreview,
    exeConfirmPath,
    closeConfirm,
    toastMsg,
    showTextPreview,
    closeTextPreview,
    askExeConfirm,
    closeExeConfirm,
    showCloseConfirm,
    closeCloseConfirm,
    confirmCloseAnyway,
  };
}
