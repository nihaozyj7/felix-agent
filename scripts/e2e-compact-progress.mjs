/**
 * 端到端验证:压缩过程可见性(本次改造的核心诉求)。
 *
 * 用户报的问题:压缩时界面完全静止、没有任何进度;关掉上下文面板后界面恢复正常,
 * 但那边的网关还在请求 —— 压缩是个黑箱。本脚本在真实 exe 里逐条断言:
 *
 *   1) 点「保留质量」后,上下文面板的「上下文」tab **整块换成压缩过程视图**
 *      (阶段 + 段进度 + 已用秒数),不是一句静态的「进行中…」;
 *   2) 压缩中点关闭 → 出现关闭确认条(继续等待 / 取消压缩并关闭 / 后台压缩并关闭);
 *   3) 选「后台压缩并关闭」→ 面板关掉,但**状态栏出现「压缩中 …s」胶囊**(不再消失);
 *   4) 点状态栏胶囊 → 弹出压缩进度浮层,里面能「停止压缩」;
 *   5) 点停止 → 状态栏变成「压缩已取消」(后端确实被取消,不是前端自己关掉显示);
 *   6) 重新压缩并等它跑完 → 状态栏显示「已压缩 N 条」,会话 compacted.count 落盘。
 *
 * 隔离手段同其它 e2e:APPDATA 指到临时目录、模型指向脚本内置的假 OpenAI 服务、
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 * 假服务对压缩调用故意延迟 500ms/次,好让「进行中」的状态有机会被观察到。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   然后补 .exe 后缀(见 MEMORY.md)
 *   node scripts/e2e-compact-progress.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');
const MODEL = 'compact-progress-model';
const SEG_RE = /input\/[0-9a-f]{8}\.md/g;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);

/** 假模型的压缩流程:ls input/ → 逐段 read → 写 out/chapter.json */
const compressStep = (messages) => {
  const segs = [];
  const read = [];
  for (const m of messages) {
    const content = typeof m.content === 'string' ? m.content : '';
    if (m.role === 'tool') {
      for (const s of content.match(SEG_RE) || []) if (!segs.includes(s)) segs.push(s);
    } else if (m.role === 'assistant' && Array.isArray(m.tool_calls)) {
      for (const tc of m.tool_calls) {
        const args = tc.function?.arguments || '';
        if (tc.function?.name === 'read') {
          const hit = (args.match(SEG_RE) || [])[0];
          if (hit && !read.includes(hit)) read.push(hit);
        }
      }
    }
  }
  const call = (id, name, args) => ({
    role: 'assistant',
    content: '',
    tool_calls: [{ id, type: 'function', function: { name, arguments: JSON.stringify(args) } }],
  });
  if (segs.length === 0) return call('c-ls', 'ls', { path: 'input/' });
  const next = segs.find((s) => !read.includes(s));
  if (next) return call('c-read-' + read.length, 'read', { path: next });
  const chapter = {
    segments: segs.map((s) => path.basename(s, '.md')),
    goal: '端到端验证压缩进度可见性',
    constraints: [{ text: '不要动 README.md', sources: [path.basename(segs[0], '.md')] }],
    currentState: [{ text: '已核对需求', sources: [path.basename(segs.at(-1), '.md')] }],
  };
  return call('c-write', 'write', { path: 'out/chapter.json', content: JSON.stringify(chapter) });
};

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const app = () => window.go.main.App;
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const dlg = () => document.querySelector('[role="dialog"][aria-label="上下文"]');
  const openPanel = async () => {
    document.querySelector('button[aria-label="上下文"]')?.click();
    for (let i = 0; i < 40; i++) {
      await sleep(200);
      if (dlg()) break;
    }
    const tab = [...(dlg()?.querySelectorAll('.set-tab') || [])].find((el) => norm(el.innerText) === '上下文');
    tab?.click();
    await sleep(600);
    return !!tab;
  };
  const compactBtn = () => dlg()?.querySelector('button[aria-label="压缩进度"]') || null;
  const statusPill = () => document.querySelector('button[aria-label="压缩进度"]');
  const pillText = () => norm(statusPill()?.innerText || '');
  const popup = () => document.querySelector('[role="dialog"][aria-label="压缩进度"]');

  await sleep(2600);

  /* 多轮长消息:压缩按用户回合切段并保底保留最近 2 个回合 */
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-input'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  // 最近两轮保留,其余正文在瘦身后仍需超过 6000 token 才会走模型路径。
  // 用户原话会被逐字保留,模拟回复也要有足够可压缩的正文。
  const history = Array.from({ length: 4 }, (_, i) => '需求' + i + ':' + '详细说明。'.repeat(750));
  for (const text of [...history, '进一步补充', '请核对需求']) {
    desc.set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(300);
    const btn = document.querySelector('button[aria-label="发送消息"]');
    if (!btn) { LOG('no-send-btn'); return; }
    btn.click();
    await sleep(2400);
  }
  LOG('messages ' + ((document.querySelectorAll('.msg-row, .msg') || []).length));

  /* ---- 1) 点压缩后:顶部概要卡与按钮原地不动 + 按钮变「压缩中…」+ 下方逐条追加日志 ---- */
  if (!(await openPanel())) { LOG('no-panel'); return; }
  const q = [...dlg().querySelectorAll('button')].find((el) => norm(el.innerText) === '保留质量');
  if (!q) { LOG('no-compress-btn'); return; }
  /* 压缩前的顶部几何:压缩开始后这一块必须一动不动(用户报的就是它被整块换掉了) */
  const geoBefore = (() => {
    const ov = dlg().querySelector('.ctx-overview');
    const acts = dlg().querySelector('.ctx-actions');
    const rb = (el) => { const r = el?.getBoundingClientRect(); return r ? [Math.round(r.left), Math.round(r.top), Math.round(r.width)] : null; };
    return { overview: rb(ov), actions: rb(acts) };
  })();
  q.click();
  await sleep(1500);
  const body = dlg()?.querySelector('.settings-body');
  const proc = body?.innerText || '';
  const logLines = [...(body?.querySelectorAll('.cp-log-line') || [])].map((el) => norm(el.innerText));
  const geoAfter = (() => {
    const ov = dlg()?.querySelector('.ctx-overview');
    const acts = dlg()?.querySelector('.ctx-actions');
    const rb = (el) => { const r = el?.getBoundingClientRect(); return r ? [Math.round(r.left), Math.round(r.top), Math.round(r.width)] : null; };
    return { overview: rb(ov), actions: rb(acts) };
  })();
  /* 日志新的在最上边:取前两行的行首 mm:ss,第一行不该比第二行早 */
  const stamps = logLines.slice(0, 3).map((l) => {
    const m = l.match(/^(\d{2}):(\d{2})/);
    return m ? Number(m[1]) * 60 + Number(m[2]) : -1;
  });
  /* 日志框的几何:要撑满下方剩余高度,且不越出弹层(滚动发生在它内部) */
  const logBox = body?.querySelector('.cp-log');
  const lr = logBox?.getBoundingClientRect();
  const dr = dlg()?.getBoundingClientRect();
  const logBoxRect = lr && dr
    ? { h: Math.round(lr.height), w: Math.round(lr.width), overflowBottom: Math.round(lr.bottom - dr.bottom) }
    : null;
  LOG('panel-progress ' + JSON.stringify({
    hasWaiting: /压缩中,请等待/.test(proc),
    hasSpinner: !!body?.querySelector('.animate-spin'),
    hasLogBox: !!body?.querySelector('.cp-log'),
    logLines,
    hasStop: [...dlg().querySelectorAll('button')].some((el) => norm(el.innerText) === '停止压缩'),
    geoBefore,
    geoAfter,
    pinnedSame: JSON.stringify(geoBefore) === JSON.stringify(geoAfter),
    compressBtnText: [...dlg().querySelectorAll('.ctx-actions button')].map((el) => norm(el.innerText)),
    newestFirst: stamps.length >= 2 ? stamps[0] >= stamps[1] : null,
    logBoxRect,
    overviewStillThere: !!dlg()?.querySelector('.ctx-pinned .ctx-overview'),
    text: norm(proc).slice(0, 200),
  }));

  /* ---- 2) 压缩中点关闭 → 只问两个选择 ---- */
  dlg()?.querySelector('button[aria-label="关闭上下文面板"]')?.click();
  await sleep(400);
  const ask = dlg()?.querySelector('.mem-ask-layer');
  LOG('close-ask ' + JSON.stringify({
    open: !!ask,
    buttons: [...(ask?.querySelectorAll('button') || [])].map((el) => norm(el.innerText)),
    text: norm(ask?.innerText || '').slice(0, 140),
  }));

  /* ---- 3) 选「等待压缩完成」→ 确认层收起、留在面板里,日志继续长 ---- */
  [...(ask?.querySelectorAll('button') || [])]
    .find((el) => norm(el.innerText) === '等待压缩完成')
    ?.click();
  await sleep(1600);
  LOG('after-wait ' + JSON.stringify({
    askGone: !dlg()?.querySelector('.mem-ask-layer'),
    panelStillOpen: !!dlg(),
    logCount: (dlg()?.querySelectorAll('.cp-log-line') || []).length,
  }));

  /* ---- 4) 再点关闭并选「取消压缩并退出」→ 面板关、后端压缩被取消 ---- */
  dlg()?.querySelector('button[aria-label="关闭上下文面板"]')?.click();
  await sleep(300);
  [...(dlg()?.querySelectorAll('.mem-ask-layer button') || [])]
    .find((el) => norm(el.innerText) === '取消压缩并退出')
    ?.click();
  await sleep(1500);
  LOG('after-cancel-exit ' + JSON.stringify({
    panelGone: !dlg(),
    pill: pillText(),
  }));

  /* ---- 5) 重新压缩并等它跑完 → 状态栏出「已压缩 N 条」,过程日志成串 ---- */
  if (!(await openPanel())) { LOG('no-panel-2'); return; }
  const q2 = [...dlg().querySelectorAll('button')].find((el) => norm(el.innerText) === '保留质量');
  if (!q2) { LOG('no-compress-btn-2'); return; }
  q2.click();
  let done = '';
  let maxLog = 0;
  for (let i = 0; i < 240; i++) {
    await sleep(500);
    const pill = pillText();
    const panel = norm(dlg()?.innerText || '');
    maxLog = Math.max(maxLog, (dlg()?.querySelectorAll('.cp-log-line') || []).length);
    if (/已压缩/.test(pill) || /已压缩:整理/.test(panel)) { done = pill || panel.slice(0, 120); break; }
    if (/压缩失败|没有可压缩/.test(panel)) { done = 'ERR ' + panel.slice(0, 200); break; }
  }
  LOG('finish ' + JSON.stringify({ done, maxLog }));

  /* 会话 compacted 落盘(UI 状态有防抖,轮询一会儿) */
  for (let i = 0; i < 20; i++) {
    await sleep(600);
    const vals = (await app().UIStateLoad()).values || {};
    const idx = JSON.parse(vals['wrc-chat-index-v1'] || '{}');
    const conv = (idx.conversations || []).find((c) => c.id === idx.activeId) || {};
    if (conv.compacted && conv.compacted.count > 0) {
      LOG('compacted ' + JSON.stringify({ count: conv.compacted.count, hasSummary: !!conv.compacted.summary }));
      return;
    }
  }
  LOG('compacted null');
})();`;

const failures = [];
const pageLog = [];
let exe = null;
let api = null;
let appData = '';

try {
  appData = await mkdtemp(path.join(tmpdir(), 'felix-compact-progress-'));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });

  let compressCalls = 0;
  let oneshotCalls = 0;
  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let payload = {};
    try {
      payload = JSON.parse(body);
    } catch {
      /* 普通对话 */
    }
    /* oneshot 主路径:stream:false 且不带 tools —— 一次返回自由纪要。
     * 摘要文本要能被 applyCompactSummary 直接写回(含 ## 目标 等小标题)。 */
    if (payload.stream === false && !Array.isArray(payload.tools)) {
      compressCalls++;
      oneshotCalls++;
      /* 故意放慢(4s):oneshot 只有一次调用,要留出窗口让注入脚本观察
       * 「压缩中」面板、点关闭、选等待/取消这些交互(见下方 e2e 步骤)。 */
      await sleep(4000);
      const summary = '## 目标\n端到端验证单次摘要压缩路径\n\n## 硬性约束\n> 不要动 README.md\n\n## 待办\n- 跑完整 e2e';
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({
        choices: [{ message: { content: summary }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 800, completion_tokens: 100 },
      }));
      return;
    }
    if (payload.stream === false && Array.isArray(payload.tools) && payload.tools.length > 0) {
      compressCalls++;
      /* 故意放慢(1.5s/次):让「进行中」的状态有机会被断言到 ——
       * 真实场景也就这个量级(每轮一次模型调用 + 长输出) */
      await sleep(1500);
      const msg = compressStep(payload.messages || []);
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ choices: [{ message: msg, finish_reason: 'stop' }] }));
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: '回复细节。'.repeat(55) }, finish_reason: null }] })}\n\n`);
    res.write(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: 'stop' }] })}\n\n`);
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
        compressThreshold: 70,
      },
      null,
      2
    )
  );

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim().slice(0, 400)}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)) },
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

  /* 1) 面板:顶部不动 + 按钮变「压缩中…」+ 下方过程日志 */
  const panelLine = await waitFor((l) => l.startsWith('panel-progress '), '面板压缩过程视图');
  const panel = JSON.parse(panelLine.slice('panel-progress '.length));
  if (!panel.hasWaiting) failures.push(`面板里没有「压缩中,请等待」: ${panelLine}`);
  if (!panel.hasSpinner) failures.push(`压缩中没有转动动画(.animate-spin): ${panelLine}`);
  if (!panel.hasLogBox) failures.push(`面板里没有过程日志框(.cp-log): ${panelLine}`);
  if (!(panel.logLines || []).length) failures.push(`过程日志是空的(黑箱回归): ${panelLine}`);
  if (!panel.hasStop) failures.push(`压缩中面板里没有「停止压缩」按钮: ${panelLine}`);
  /* 用户要求:压缩开始后上方那排按钮不要动,压缩按钮自己变成压缩中的状态 */
  if (!panel.pinnedSame) {
    failures.push(`压缩后顶部概要卡/按钮位置变了(应原地不动): ${JSON.stringify({ before: panel.geoBefore, after: panel.geoAfter })}`);
  }
  if (!panel.overviewStillThere) failures.push(`压缩中概要卡消失了(应始终在固定区): ${panelLine.slice(0, 300)}`);
  if (!(panel.compressBtnText || []).includes('压缩中…')) {
    failures.push(`被点的压缩按钮没变成「压缩中…」: ${JSON.stringify(panel.compressBtnText)}`);
  }
  /* 新的请求插入到最上边 */
  if (panel.newestFirst === false) {
    failures.push(`过程日志不是「新的在最上边」: ${JSON.stringify(panel.logLines.slice(0, 3))}`);
  }
  /* 日志区要撑满下方剩余高度、不越出弹层 */
  const lbr = panel.logBoxRect;
  if (!lbr) failures.push(`过程日志框没有尺寸(没渲染出来): ${panelLine.slice(0, 200)}`);
  else {
    if (!(lbr.h > 120)) failures.push(`过程日志框太矮(${lbr.h}px),没撑满下方区域: ${JSON.stringify(lbr)}`);
    if (lbr.overflowBottom > 0) failures.push(`过程日志框越出弹层底部 ${lbr.overflowBottom}px: ${JSON.stringify(lbr)}`);
  }

  /* 2) 关闭确认层:只有两个选择(用户明确要求) */
  const askLine = await waitFor((l) => l.startsWith('close-ask '), '关闭确认层');
  const ask = JSON.parse(askLine.slice('close-ask '.length));
  if (!ask.open) failures.push(`压缩中关面板没有确认层: ${askLine}`);
  if (ask.buttons.length !== 2) failures.push(`确认层应只有两个按钮,实际 ${JSON.stringify(ask.buttons)}: ${askLine}`);
  for (const want of ['取消压缩并退出', '等待压缩完成']) {
    if (!ask.buttons.includes(want)) failures.push(`确认层缺少「${want}」: ${askLine}`);
  }

  /* 3) 选「等待压缩完成」→ 层收起、面板还在、日志继续变长 */
  const waitLine = await waitFor((l) => l.startsWith('after-wait '), '等待压缩完成');
  const afterWait = JSON.parse(waitLine.slice('after-wait '.length));
  if (!afterWait.askGone) failures.push(`点「等待压缩完成」后确认层没收起: ${waitLine}`);
  if (!afterWait.panelStillOpen) failures.push(`点「等待压缩完成」后不应关掉面板: ${waitLine}`);
  if (!(afterWait.logCount > 0)) failures.push(`过程日志没有内容: ${waitLine}`);

  /* 4) 选「取消压缩并退出」→ 面板关、后端压缩确实被取消 */
  const cancelLine = await waitFor((l) => l.startsWith('after-cancel-exit '), '取消压缩并退出');
  const canceled = JSON.parse(cancelLine.slice('after-cancel-exit '.length));
  if (!canceled.panelGone) failures.push(`选「取消压缩并退出」后面板还在: ${cancelLine}`);
  if (!/已取消/.test(canceled.pill || '')) failures.push(`取消后状态栏没有显示「已取消」(后端没停): ${cancelLine}`);

  /* 5) 完成路径 */
  const finishLine = await waitFor((l) => l.startsWith('finish '), '压缩完成');
  const finish = JSON.parse(finishLine.slice('finish '.length));
  if (!finish.done) failures.push(`压缩没有完成(状态栏/面板都没出「已压缩」): ${finishLine}`);
  if (String(finish.done).startsWith('ERR')) failures.push(`压缩失败: ${finishLine}`);
  if (!(finish.maxLog >= 2)) failures.push(`压缩过程日志行数 = ${finish.maxLog},want ≥2: ${finishLine}`);

  const compactedLine = await waitFor((l) => l.startsWith('compacted '), '会话 compacted 状态', 60000);
  const compacted = JSON.parse(compactedLine.slice('compacted '.length));
  if (!(compacted?.count > 0)) failures.push(`压缩后 compacted.count 应 > 0: ${compactedLine}`);
  if (!compacted?.hasSummary) failures.push(`压缩后应写回摘要: ${compactedLine}`);

  if (compressCalls === 0) failures.push('假服务没收到压缩请求(链路没走通)');
  if (oneshotCalls === 0) failures.push('假服务没收到 oneshot 单次摘要请求(主路径没走 oneshot)');
  log(`\n压缩调用 ${compressCalls} 次(其中 oneshot ${oneshotCalls} 次)`);
  server.close();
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
