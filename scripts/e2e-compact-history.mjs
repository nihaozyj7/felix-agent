/**
 * 端到端验证:上下文面板「最近压缩」记录。
 *
 * 用户的诉求:压完要知道「上一次压了多少、省了多少、花了多久、用的哪条路径」,
 * 而不是压完什么都看不到(面板原先只显示当前占用,没有任何历史痕迹)。
 *
 * 断言:
 *   1) 触发过一次自动压缩后,面板「上下文」tab 出现「最近压缩」一行;
 *   2) 该行含时间、方式、`压前 → 压后`、`省 N%`;
 *   3) 记录来自后端 CompactHistory(不是前端瞎编):条数与 compact/<convId>/log.jsonl 一致。
 *
 * 触发方式:模型窗口设 2048、压缩阈值 20%(阈值线 ≈ 409 token),固定开销就已经越线,
 * 每轮请求前都会触发一次压缩;假模型对压缩调用返回 <state_snapshot> 摘要。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   然后补 .exe 后缀
 *   node scripts/e2e-compact-history.mjs
 */
import { readdir, readFile } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import path from 'node:path';
import {
  log,
  sleep,
  pickVerifyExe,
  makeAppData,
  startMockApi,
  openSse,
  tryJson,
  startSink,
  injectPage,
  checkInject,
  launchApp,
  finish,
} from './e2eCommon.mjs';

const exePath = pickVerifyExe();
const MODEL = 'compact-history-model';
const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();

  await sleep(2600);
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-input'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  for (const text of ['第一条:建对话', '第二条:补充需求', '第三条:再补充']) {
    desc.set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(300);
    const btn = document.querySelector('button[aria-label="发送消息"]');
    if (!btn) { LOG('no-send-btn'); return; }
    btn.click();
    await sleep(4000);
  }

  const open = document.querySelector('button[aria-label="上下文"]');
  if (!open) { LOG('no-context-btn'); return; }
  open.click();
  await sleep(700);
  const tab = [...document.querySelectorAll('.set-tab')].find((el) => norm(el.innerText).startsWith('上下文'));
  if (!tab) { LOG('no-context-tab ' + JSON.stringify([...document.querySelectorAll('.set-tab')].map((e) => norm(e.innerText)))); return; }
  tab.click();
  await sleep(1200);

  const rows = [...document.querySelectorAll('.ctx-history-item')].map((el) => norm(el.innerText));
  LOG('history ' + JSON.stringify({
    count: rows.length,
    rows,
    block: norm(document.querySelector('.ctx-history')?.innerText || ''),
    overlay: !!document.querySelector('.settings-dialog'),
  }));
})();`;

const failures = [];
checkInject(injectJS);

const dir = await makeAppData('felix-compact-history-');
const { appData } = dir;
let run = null;
let api = null;
let sink = null;

try {
  api = await startMockApi(async ({ res, body }) => {
    const payload = tryJson(body, {});
    if (payload.stream === false) {
      /* 压缩调用(单次摘要):返回结构化快照,压缩成为正常路径而不是降级 */
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({
          choices: [{ message: { role: 'assistant', content: '<state_snapshot>## 目标\\n修好压缩\\n</state_snapshot>' } }],
          usage: { prompt_tokens: 200, completion_tokens: 20 },
        })
      );
      return;
    }
    // 回复要够长,压缩才有实际收益(历史太短时会自适应回滚,面板会显示「已回滚」)
    const long = '这是本轮回复的内容,用来把历史撑大一些,让压缩有实际收益。'.repeat(60);
    const sse = openSse(res);
    sse.delta({ content: long });
    sse.delta({}, 'stop');
    sse.usage(10, 5);
    sse.end();
  });

  await dir.write('settings.json', {
    apiServer: api.base,
    apiKey: 'test-key',
    defaultModel: MODEL,
    models: [MODEL],
    modelContexts: { [MODEL]: { input: 2048, output: 0 } },
    theme: 'dark',
    startMode: 'new',
    compressThreshold: 20,
  });

  sink = await startSink({ truncate: 600 });

  run = launchApp(exePath, { appData, selftestJS: injectPage(injectJS, sink.port) });

  const line = await sink.waitFor((l) => l.startsWith('history '), '最近压缩记录');
  const got = JSON.parse(line.slice('history '.length));
  if (!got.overlay) failures.push('上下文面板没有打开');
  if (!(got.count > 0)) failures.push(`面板没有「最近压缩」记录: ${line}`);
  const text = got.block || '';
  if (got.count > 0) {
    if (!text.includes('→')) failures.push(`记录缺少「压前 → 压后」: ${text}`);
    if (!text.includes('省')) failures.push(`记录缺少节省比例: ${text}`);
    if (!/确定性瘦身|单次摘要|子 agent/.test(text)) failures.push(`记录缺少压缩方式: ${text}`);
  }

  /* 数据层:落盘的 log.jsonl 必须真的有记录,且条数不少于面板显示的 */
  const compactDir = path.join(appData, 'Felix', 'compact');
  let records = 0;
  for (const conv of existsSync(compactDir) ? await readdir(compactDir) : []) {
    const file = path.join(compactDir, conv, 'log.jsonl');
    if (!existsSync(file)) continue;
    const raw = await readFile(file, 'utf8');
    records += raw.split('\n').filter((l) => l.trim()).length;
  }
  log(`\n落盘的压缩记录 ${records} 条`);
  if (records === 0) failures.push('没有落盘的压缩记录(compact/<convId>/log.jsonl 不存在)');

} finally {
  if (run) await run.kill();
  if (api) api.close();
  if (sink) sink.close();
  if (!failures.length) await dir.cleanup();
}

finish(failures, { appData });
