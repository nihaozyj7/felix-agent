import { ref, type Ref } from 'vue';
import type { FormAsk } from '../components/FormPanel.vue';

/**
 * 自动批准的表单倒计时(从 App.vue 抽出):
 *
 * 对话开启「自动批准」时,ask_user 表单提问不再无限等待:表单出现即开始 5 分钟倒计时,
 * 到期仍未提交则自动跳过(回空,模型按「未获得回答」继续)。
 * 用户手动提交/取消、流式结束、关闭自动批准都会终止倒计时;
 * 用户在表单里开始操作(点击选项/输入文字/按键)也会立刻终止该表单的倒计时——
 * 人已经在填了就不该再被自动跳过,之后按普通表单无限等待。
 */

export const FORM_AUTO_SKIP_MS = 5 * 60 * 1000;

export interface UseFormAutoSkipOptions {
  /** 当前各对话待填写的表单(判断表单是否仍在前端等待) */
  formAsks: Ref<Record<string, FormAsk>>;
  /** 倒计时到期时回调:由调用方提示并自动跳过(提交空答案) */
  onTimeout: (callId: string) => void;
}

export function useFormAutoSkip(opts: UseFormAutoSkipOptions) {
  /** callId → 剩余秒数(>0 时表单面板显示倒计时) */
  const formCountdowns = ref<Record<string, number>>({});
  /** callId → 自动跳过截止时间戳 */
  const formAutoDeadlines = new Map<string, number>();
  let formCountdownTimer: number | undefined;

  /** 该 callId 的表单是否仍在前端等待填写 */
  const isFormPending = (callId: string): boolean =>
    Object.values(opts.formAsks.value).some((a) => a.callId === callId);

  /** 停止单个表单的自动跳过倒计时(已提交/取消/超时/清理/用户开始操作时调用)。
   *  返回是否真的取消了一个进行中的倒计时(未在计时时为 false,调用方可据此决定要不要提示) */
  const stopFormAutoSkip = (callId: string): boolean => {
    const running = formAutoDeadlines.delete(callId);
    if (formCountdowns.value[callId] !== undefined) {
      const next = { ...formCountdowns.value };
      delete next[callId];
      formCountdowns.value = next;
    }
    if (formAutoDeadlines.size === 0 && formCountdownTimer !== undefined) {
      window.clearInterval(formCountdownTimer);
      formCountdownTimer = undefined;
    }
    return running;
  };

  /** 停止全部倒计时(关闭自动批准时调用,恢复手动填写) */
  const stopAllFormAutoSkips = () => {
    formAutoDeadlines.clear();
    formCountdowns.value = {};
    if (formCountdownTimer !== undefined) {
      window.clearInterval(formCountdownTimer);
      formCountdownTimer = undefined;
    }
  };

  /** 每秒推进倒计时;到期的表单仍待填写 → 自动跳过 */
  const tickFormAutoSkip = () => {
    const now = Date.now();
    const next = { ...formCountdowns.value };
    for (const [callId, deadline] of Array.from(formAutoDeadlines)) {
      const left = Math.max(0, Math.ceil((deadline - now) / 1000));
      if (left <= 0) {
        formAutoDeadlines.delete(callId);
        delete next[callId];
        if (isFormPending(callId)) opts.onTimeout(callId);
      } else {
        next[callId] = left;
      }
    }
    formCountdowns.value = next;
    if (formAutoDeadlines.size === 0 && formCountdownTimer !== undefined) {
      window.clearInterval(formCountdownTimer);
      formCountdownTimer = undefined;
    }
  };

  /** 为某个表单开启自动跳过倒计时(自动批准开启时) */
  const startFormAutoSkip = (callId: string) => {
    if (!callId) return;
    formAutoDeadlines.set(callId, Date.now() + FORM_AUTO_SKIP_MS);
    formCountdowns.value = { ...formCountdowns.value, [callId]: Math.round(FORM_AUTO_SKIP_MS / 1000) };
    if (formCountdownTimer === undefined) {
      formCountdownTimer = window.setInterval(tickFormAutoSkip, 1000);
    }
  };

  return { formCountdowns, isFormPending, stopFormAutoSkip, stopAllFormAutoSkips, startFormAutoSkip };
}
