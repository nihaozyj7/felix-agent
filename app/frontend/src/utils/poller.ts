/**
 * 共享轮询器:把「同一间隔的多个订阅」合并成一条 setInterval。
 *
 * 为什么需要:后台任务(useBgTasks)与任务面板(usePlanTasks)都靠 3 秒轮询后端小接口,
 * 各自开表就是两条定时器、两次 IPC。合并后同一 tick 统一发起,且窗口隐藏
 * (最小化 / 切到别的应用 / 被遮挡)时停表 —— 那时没人在看,轮询纯属白烧 CPU 与 IPC。
 * 重新可见时立刻补拉一次,不必等下个间隔。
 */

interface PollGroup {
  /** 当前定时器 id(0 = 已停表) */
  timer: number;
  subs: Set<() => void>;
}

/** 按间隔分组的订阅表(同一间隔共用一条定时器) */
const groups = new Map<number, PollGroup>();
let visibilityHooked = false;

function tick(g: PollGroup): void {
  if (document.hidden) return;
  for (const fn of g.subs) fn();
}

function startTimer(ms: number, g: PollGroup): void {
  if (g.timer) return;
  g.timer = window.setInterval(() => tick(g), ms);
}

function stopTimer(g: PollGroup): void {
  if (!g.timer) return;
  window.clearInterval(g.timer);
  g.timer = 0;
}

/** 窗口可见性变化:隐藏即停表,可见即重启并补拉一次 */
function onVisibilityChange(): void {
  for (const [ms, g] of groups) {
    if (document.hidden) {
      stopTimer(g);
    } else {
      startTimer(ms, g);
      tick(g);
    }
  }
}

/** 后台任务 / 任务面板共用的轮询间隔(ms):同值才会被 poller 合并成同一条定时器,
 *  两处都引用这个常量,别各写一个 3000 字面量。 */
export const POLL_MS = 3000;

/**
 * 订阅一个每 ms 毫秒执行一次的函数,返回退订函数。
 * 最后一个订阅退订时该间隔的定时器被清除,不会留下空转的表。
 */
export function pollEvery(ms: number, fn: () => void): () => void {
  if (!visibilityHooked) {
    visibilityHooked = true;
    document.addEventListener('visibilitychange', onVisibilityChange);
  }
  let g = groups.get(ms);
  if (!g) {
    g = { timer: 0, subs: new Set() };
    groups.set(ms, g);
  }
  g.subs.add(fn);
  startTimer(ms, g);
  return () => {
    const group = groups.get(ms);
    if (!group) return;
    group.subs.delete(fn);
    if (group.subs.size === 0) {
      stopTimer(group);
      groups.delete(ms);
    }
  };
}
