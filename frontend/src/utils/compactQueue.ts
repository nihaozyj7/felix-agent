/**
 * 按 key 串行执行的任务队列(目前只有轮末压缩在用,见 App.vue 的 compactRound)。
 *
 * 为什么需要它:轮末压缩的摘要生成是异步的(模型模式最长 45s)。两轮接连结束时,
 * 若两次都基于「对方还没写回的旧摘要」生成,先回来的那次会被后写回的覆盖 ——
 * 结果是摘要少一轮而覆盖条数已前移,那一轮的原文被永久丢弃(静默丢内容)。
 * 排队后每个任务都在上一个任务**完成写回之后**才启动,读到的摘要一定是最新版本。
 *
 * 抽成独立模块是为了可测:前端没有测试框架,这段逻辑靠
 * `scripts/test-compact-queue.mjs` 用 esbuild 打成 js 后直接跑断言。
 */

export interface SerialQueue<K> {
  /**
   * 排队执行 fn。前一个任务(同 key)结算后才启动;fn 抛错只影响自己,
   * 不会阻断后面排队的任务。
   */
  enqueue(key: K, fn: () => Promise<void>): Promise<void>;
  /** 丢弃某 key 的任务链(例如对话已被删除,没必要继续排队) */
  drop(key: K): void;
  /** 某 key 是否还有未结算的任务 */
  has(key: K): boolean;
  /** 当前挂着的 key 数量(调试用) */
  size(): number;
}

export function createSerialQueue<K = string>(): SerialQueue<K> {
  const chains = new Map<K, Promise<void>>();
  return {
    enqueue(key, fn) {
      const prev = chains.get(key) ?? Promise.resolve();
      /* 登记进 chains 的 task 永不 reject(见下面的 catch),所以 prev 一定落在
       * 已完成态,后续任务不会被前一个的失败跳过;fn 的异常也只吞掉自己这一环,
       * 不向调用方冒泡(压缩失败是静默降级)。 */
      const task = prev.then(fn).catch(() => undefined);
      chains.set(key, task);
      /* 链尾结算后清掉登记,避免长会话里 Map 无限增长。
       * 只有在链尾仍是自己时才删:期间有人又排了队,新任务已成为链尾。 */
      void task.then(() => {
        if (chains.get(key) === task) chains.delete(key);
      });
      return task;
    },
    drop(key) {
      chains.delete(key);
    },
    has(key) {
      return chains.has(key);
    },
    size() {
      return chains.size;
    },
  };
}
