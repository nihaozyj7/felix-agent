/**
 * 端到端验证:没有可见内容的思考段 / 正文段不渲染任何界面。
 *
 * 模型的真实行为:推理模型会用 U+200B(零宽空格)占位思考,正文偶尔只回一个空格。
 * 这些字符不是 JS `trim()` 认定的空白,早先只按 trim/length 判空,于是:
 *   - 思考中:一张只有零宽字符的空白思考卡片(填充整块区域、一直挂着);
 *   - 思考结束:正文前/块尾留下一枚没有内容可看的「思考过程」灯泡;
 *   - 正文只有空格:一行空白正文气泡;
 *   - 展开工具详情:「思考过程 · 1 字」的空条目。
 *
 * 场景(一轮回复,两次模型请求):
 *   第 1 轮:思考 \u200b\u200b → 工具调用 read(不存在的文件)
 *   第 2 轮:思考 \u200b → 正文「 」(一个空格)→ stop
 *
 * 断言:
 *   1) 流式期间任意时刻都没有 .round-think(思考卡/灯泡)、.round-body-row /
 *      .final-answer(正文行)、.round-think-preview-row(无正文时的思考摘要行);
 *   2) 结束后同样都没有;工具调用条仍在(本块不是空块);
 *   3) 点开工具条展开详情:时间线里没有思考条目(空思考不列),只有那条工具调用。
 *
 * 隔离手段同其它 e2e 脚本:APPDATA 指到临时目录、模型指向脚本内置的假 OpenAI 服务、
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe;按 mtime 取 build/bin 下最新的 felix*.exe):
 *   wails build
 *   node scripts/e2e-blank-think.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, rm, writeFile, stat } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const bin = path.join(root, 'build', 'bin');
const candidates = ['felix.exe', 'felix-verify.exe', 'felix-verify']
  .map((n) => path.join(bin, n))
  .filter((p) => existsSync(p));
if (!candidates.length) throw new Error(`build/bin 下没有可执行产物:${bin}`);
const exePath = (
  await Promise.all(candidates.map(async (p) => ({ p, t: (await stat(p)).mtimeMs })))
).sort((a, b) => b.t - a.t)[0].p;

const MODEL = 'blank-think-e2e-model';
/** 零宽空格(模型空思考的典型占位) */
const ZW = '\u200b';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  await sleep(2600);
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-input'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '开始干活');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const btn = document.querySelector('button[aria-label="发送消息"]');
  if (!btn) { LOG('no-send-btn'); return; }
  btn.click();

  /* 从点击发送起亮到本轮结束:任何一次 DOM 变化里只要出现过空思考/空正文界面就记下来
   * (流式响应可能不到 1 秒，定时采样会漏掉，必须用 MutationObserver) */
  const seen = { think: 0, bulb: 0, body: 0, final: 0, preview: 0, hits: 0 };
  const hit = () => {
    seen.hits++;
    if (document.querySelector('.round-think')) seen.think++;
    if (document.querySelector('.think-bulb')) seen.bulb++;
    if (document.querySelector('.round-body-row')) seen.body++;
    if (document.querySelector('.final-answer')) seen.final++;
    if (document.querySelector('.round-think-preview-row')) seen.preview++;
  };
  const ob = new MutationObserver(hit);
  ob.observe(document.body, { childList: true, subtree: true, characterData: true });
  hit();

  /* 等待本轮结束:工具条已出现、没有运行中的工具 chip、没有流式光标/执行态行 */
  const busy = () =>
    !!document.querySelector('.round-tool-chip.running') ||
    !!document.querySelector('.stream-cursor') ||
    !!document.querySelector('.round-status') ||
    !!document.querySelector('.round-tools-live');
  let ended = false;
  for (let i = 0; i < 400; i++) {
    await sleep(100);
    if (document.querySelector('.round-tools') && !busy()) {
      await sleep(900);
      if (!busy()) { ended = true; break; }
    }
  }
  ob.disconnect();
  LOG('stream ' + JSON.stringify({ ended }));
  await sleep(300);
  hit();
  LOG('seen ' + JSON.stringify(seen));

  const q = (sel) => document.querySelectorAll(sel).length;
  LOG('after ' + JSON.stringify({
    think: q('.round-think'),
    bulb: q('.think-bulb'),
    bodyRow: q('.round-body-row'),
    final: q('.final-answer'),
    preview: q('.round-think-preview-row'),
    toolsRow: q('.round-tools:not(.process-fold)'),
    chips: q('.round-tool-chip'),
  }));

  /* 展开工具条详情:时间线里不该有空思考条目,工具调用仍在 */
  [...document.querySelectorAll('.round-tools:not(.process-fold)')].forEach((r) => r.click());
  await sleep(900);
  LOG('detail ' + JSON.stringify({
    thinks: document.querySelectorAll('.round-detail .round-think').length,
    steps: document.querySelectorAll('.round-detail .step').length,
  }));
})();`;

/* 注入脚本语法自检:写错一个引号会静默不执行(WindowExecJS 吞掉异常) */
try {
  new Function(injectJS.replace('{PORT}', '1'));
} catch (e) {
  console.error('注入脚本有语法错误:', e.message);
  process.exit(2);
}

const failures = [];
const pageLog = [];

let exe = null;
let api = null;
let appData = '';

try {
  appData = await mkdtemp(path.join(tmpdir(), 'felix-blank-think-'));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });

  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let toolResults = 0;
    try {
      const parsed = JSON.parse(body);
      toolResults = (parsed.messages || []).filter((m) => m.role === 'tool').length;
    } catch {
      /* ignore */
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const delta = (d, finish = null) =>
      res.write(`data: ${JSON.stringify({ choices: [{ delta: d, finish_reason: finish }] })}\n\n`);
    if (toolResults === 0) {
      /* 第 1 轮:空思考(零宽空格)→ 工具调用 */
      delta({ reasoning_content: ZW + ZW });
      delta({
        tool_calls: [
          {
            index: 0,
            id: 'call_blank',
            type: 'function',
            function: { name: 'read', arguments: JSON.stringify({ path: 'not-exist-blank-think.txt' }) },
          },
        ],
      });
      delta({}, 'tool_calls');
    } else {
      /* 第 2 轮:空思考 → 正文只有一个空格 → stop */
      delta({ reasoning_content: ZW });
      delta({ content: ' ' });
      delta({}, 'stop');
    }
    res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 5 } })}\n\n`);
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const apiBase = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${apiBase}/v1`,
        apiKey: 'test-key',
        defaultModel: MODEL,
        models: [MODEL],
        theme: 'dark',
        startMode: 'new',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);
  log(`被测产物: ${exePath}`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim().slice(0, 400)}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: {
      ...process.env,
      APPDATA: appData,
      FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const waitFor = async (pred, what, timeoutMs = 180000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  const streamLine = await waitFor((l) => l.startsWith('stream '), '本轮回复结束');
  const stream = JSON.parse(streamLine.slice('stream '.length));
  if (!stream.ended) failures.push(`本轮回复没有结束: ${streamLine}`);

  const seenLine = await waitFor((l) => l.startsWith('seen '), '流式期间观察结果');
  const seen = JSON.parse(seenLine.slice('seen '.length));
  if (seen.hits < 5) failures.push(`DOM 变化观察次数过少,观察不可靠: ${seenLine}`);
  for (const k of ['think', 'bulb', 'body', 'final', 'preview']) {
    if (seen[k] !== 0) failures.push(`流式期间出现过空思考/空正文界面(${k}=${seen[k]}): ${seenLine}`);
  }

  const afterLine = await waitFor((l) => l.startsWith('after '), '结束后的界面');
  const after = JSON.parse(afterLine.slice('after '.length));
  for (const k of ['think', 'bulb', 'bodyRow', 'final', 'preview']) {
    if (after[k] !== 0) failures.push(`结束后仍显示空思考/空正文(${k}=${after[k]}): ${afterLine}`);
  }
  if (after.toolsRow !== 1) failures.push(`工具调用条应仍在且只有一条,实际 ${after.toolsRow}: ${afterLine}`);
  if (after.chips !== 1) failures.push(`工具调用条里应有 1 个工具名,实际 ${after.chips}: ${afterLine}`);

  const detailLine = await waitFor((l) => l.startsWith('detail '), '展开详情');
  const detail = JSON.parse(detailLine.slice('detail '.length));
  if (detail.thinks !== 0) failures.push(`详情时间线里仍列出空的思考条目(${detail.thinks} 条): ${detailLine}`);
  if (detail.steps < 1) failures.push(`详情时间线里没有工具调用条目: ${detailLine}`);

  sink.close();
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(800);
  }
  if (api) api.close();
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`  (临时数据目录保留以便排查: ${appData})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
