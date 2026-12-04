/**
 * 轮末压缩串行队列的自检脚本(项目没有前端测试框架,这里用 node 直接跑断言)。
 *
 *   cd frontend && npm run test:queue
 *
 * 跑法:用 esbuild 把 src/utils/compactQueue.ts 打成临时 ESM 文件后 import,
 * 于是断言打的是**产品代码本身**(不是脚本里的一份等价实现)。
 *
 * 断言的核心是 2026-12 修掉的那个丢数据 bug:两轮接连结束时若并发写回摘要,
 * 先回来的那次会被覆盖 —— 摘要少一轮而覆盖条数已前移,那轮原文永久丢失。
 */
import { build } from 'esbuild';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, '..');
const outDir = await mkdtemp(path.join(tmpdir(), 'felix-queue-'));
const outFile = path.join(outDir, 'compactQueue.mjs');

const results = [];
const ok = (name, cond, detail = '') => {
  results.push({ name, pass: !!cond, detail });
  console.log(`${cond ? 'PASS' : 'FAIL'}  ${name}${cond ? '' : '  ← ' + detail}`);
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

try {
  await build({
    entryPoints: [path.join(root, 'src/utils/compactQueue.ts')],
    bundle: true,
    format: 'esm',
    outfile: outFile,
    logLevel: 'silent',
  });
  const { createSerialQueue } = await import('file://' + outFile.replace(/\\/g, '/'));

  /* ---------- 用例 1:同一 key 严格串行,不同 key 互不阻塞 ---------- */
  {
    const q = createSerialQueue();
    const log = [];
    const job = (tag, ms) => async () => {
      log.push(`start:${tag}`);
      await sleep(ms);
      log.push(`end:${tag}`);
    };
    q.enqueue('a', job('a1', 40));
    q.enqueue('a', job('a2', 1));
    q.enqueue('b', job('b1', 1));
    await sleep(100);
    ok(
      '同一 key 不交错执行',
      log.indexOf('end:a1') < log.indexOf('start:a2'),
      `实际顺序 ${log.join(' → ')}`
    );
    ok('不同 key 不互相阻塞', log.indexOf('end:b1') < log.indexOf('end:a1'), `实际顺序 ${log.join(' → ')}`);
  }

  /* ---------- 用例 2:复现原 bug 的场景(两轮并发写回) ---------- */
  {
    const q = createSerialQueue();
    /** 对话状态:摘要 + 已覆盖条数(与 App.vue 的 conv.compacted 同构) */
    const conv = { summary: '', count: 0 };
    const written = [];
    /* 模拟 Go 端 CompactRound:有耗时,返回「旧摘要 + 本轮内容」 */
    const compactRound = async (prev, digest) => {
      await sleep(30);
      return prev ? `${prev}\n${digest}` : digest;
    };
    /* 与 App.vue compactRound 里排到队首后执行的那段等价 */
    const runRound = (digest, countNow) =>
      q.enqueue('c1', async () => {
        if (countNow <= conv.count) return;
        const summary = await compactRound(conv.summary, digest);
        conv.summary = summary;
        conv.count = Math.max(conv.count, countNow);
        written.push({ digest, count: countNow, summaryAtWrite: summary });
      });

    /* 第 1 轮 done:历史 2 条;第 2 轮在摘要还没回来时就 done:历史 4 条。
     * 修复前:两次都读到空摘要,后写回的覆盖前者 → 摘要只剩一轮。 */
    const p1 = runRound('第1轮内容', 2);
    await sleep(5);
    const p2 = runRound('第2轮内容', 4);
    await Promise.all([p1, p2]);

    ok('两轮都进入摘要,没有丢内容', conv.summary.includes('第1轮内容') && conv.summary.includes('第2轮内容'), `实际摘要=${JSON.stringify(conv.summary)}`);
    ok('覆盖条数取两轮的最大值(不退回)', conv.count === 4, `实际 count=${conv.count}`);
    ok(
      '第二轮读到的是第一轮写回后的摘要(真串行)',
      written.length === 2 && written[1].summaryAtWrite.includes('第1轮内容'),
      `写回次数=${written.length}`
    );
  }

  /* ---------- 用例 3:已覆盖的轮次不会重复压缩 ---------- */
  {
    const q = createSerialQueue();
    const conv = { summary: 'S0', count: 3 };
    let calls = 0;
    const runRound = (countNow) =>
      q.enqueue('c2', async () => {
        if (countNow <= conv.count) return; // 已被更新进度覆盖
        conv.count = countNow; // 与 App.vue 一致:压缩成功才前移覆盖条数
        calls += 1;
      });
    await runRound(5);
    await runRound(5); // 与上一轮同一条历史(续跑同一气泡)
    ok('同一进度重复排队只压缩一次', calls === 1, `实际调用 ${calls} 次`);
  }

  /* ---------- 用例 4:任务失败不阻断后续排队 ---------- */
  {
    const q = createSerialQueue();
    const log = [];
    q.enqueue('k', async () => {
      throw new Error('摘要模型挂了');
    });
    const next = q.enqueue('k', async () => {
      log.push('next-ran');
    });
    await next;
    ok('前一个任务抛错不影响后续任务执行', log.includes('next-ran'));

    const stillWorks = q.enqueue('k', async () => log.push('third-ran'));
    await stillWorks;
    ok('失败后队列仍可继续使用', log.includes('third-ran'));
  }

  /* ---------- 用例 5:enqueue 自身不向调用方冒泡异常 ---------- */
  {
    const q = createSerialQueue();
    let thrown = null;
    const r = await q.enqueue('x', async () => {
      throw new Error('boom');
    }).catch((e) => (thrown = e));
    ok('enqueue 返回的 promise 不会 reject(压缩失败静默降级)', thrown === null && r === undefined);
  }

  /* ---------- 用例 6:链尾结算后清掉登记,drop 可立即丢弃 ---------- */
  {
    const q = createSerialQueue();
    q.enqueue('m', async () => undefined);
    q.enqueue('n', async () => undefined);
    ok('排队期间 has/size 正确', q.has('m') && q.size() === 2, `has(m)=${q.has('m')} size=${q.size()}`);
    await sleep(10);
    ok('链尾结算后登记被清掉(长会话不涨内存)', q.size() === 0, `实际 size=${q.size()}`);

    const q2 = createSerialQueue();
    let ran = false;
    q2.enqueue('d', async () => {
      await sleep(30);
    });
    q2.drop('d');
    await q2.enqueue('d', async () => {
      ran = true;
    });
    ok('drop 之后新任务不再等旧链', ran === true);
  }
} finally {
  await rm(outDir, { recursive: true, force: true });
}

const failed = results.filter((r) => !r.pass);
console.log(`\n${results.length - failed.length}/${results.length} 通过`);
process.exit(failed.length ? 1 : 0);
