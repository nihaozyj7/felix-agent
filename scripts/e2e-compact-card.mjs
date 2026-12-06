/**
 * 端到端验证:自动压缩(阈值触发)在对话流里的「压缩上下文」虚拟工具卡片。
 *
 * 用户的要求:压缩触发时在工具调用栏里出现一个上下文压缩的条目,实时推送压缩过程;
 * 这个条目只是展示,结果不计入模型上下文。
 *
 * 断言:
 *   1) 气泡里出现含「压缩上下文」的工具卡片(不是只在状态栏提一句);
 *   2) 该卡片是终态(完成 / 没有可压缩 / 未完成改用快速摘要),不会永远转圈;
 *   3) 之后发给模型的请求里没有卡片的展示文案(结果不进上下文)。
 *
 * 触发方式:把该模型的输入窗口设成 2048、压缩阈值 20%(阈值线 ≈ 409 token),
 * 固定开销(system prompt + 工具 schema)本身就超过它 —— 每轮请求前都会触发一次压缩。
 * 假模型对压缩调用一律返回空 choices,压缩子 agent 必然失败并走降级路径,
 * 这样卡片终态文案确定、测试不需要模拟完整的 ls/read/write 协议。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   然后补 .exe 后缀
 *   node scripts/e2e-compact-card.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, readdir, readFile, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');
const MODEL = 'compact-card-model';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const app = () => window.go.main.App;

  await sleep(2600);
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-input'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  for (const text of ['第一条:建对话', '第二条:补充需求', '第三条:再补充', '第四条:继续']) {
    desc.set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(300);
    const btn = document.querySelector('button[aria-label="发送消息"]');
    if (!btn) { LOG('no-send-btn'); return; }
    btn.click();
    /* 每轮都会触发一次压缩,留足时间让压缩跑完/降级结束 */
    await sleep(4000);
  }

  /* 展开每个气泡的工具概览行:压缩卡片在「本块过程详情」里,收起态不渲染 */
  for (const row of [...document.querySelectorAll('.round-tools')]) {
    row.click();
    await sleep(150);
  }
  await sleep(400);

  /* 气泡里的压缩卡片:StepCard 的 class-name="tool",标题里是「压缩上下文」 */
  const allTools = [...document.querySelectorAll('.tool')];
  const cards = allTools.filter((el) => el.innerHTML.includes('压缩上下文'));
  LOG('cards ' + JSON.stringify({
    rows: document.querySelectorAll('.round-tools').length,
    toolCount: allTools.length,
    count: cards.length,
    sample: cards.slice(0, 2).map((el) => norm(el.innerText).slice(0, 200)),
    running: cards.filter((el) => /运行中|压缩中/.test(norm(el.innerText))).length,
    finished: cards.filter((el) => /完成|没有可压缩|未完成|失败|已取消/.test(norm(el.innerText))).length,
    pill: norm(document.querySelector('button[aria-label="压缩进度"]')?.innerText || ''),
  }));
})();`;

const failures = [];
const pageLog = [];
/* 注入脚本的语法自检:写错一个引号会静默不执行(WindowExecJS 吞掉异常),
 * 表现就是「等某个日志超时」而不是报错,排查成本很高 */
try {
  new Function(injectJS.replace('{PORT}', '1'));
} catch (e) {
  console.error('注入脚本有语法错误:', e.message);
  process.exit(2);
}
/** 假服务收到的每个请求体(检查卡片文案有没有混进模型上下文) */
const payloads = [];
let exe = null;
let api = null;
let appData = '';

try {
  appData = await mkdtemp(path.join(tmpdir(), 'felix-compact-card-'));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });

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
      /* ignore */
    }
    payloads.push(payload);
    if (payload.stream === false) {
      /* 压缩子 agent / 快速摘要:一律失败(空 choices),卡片应显示降级结论 */
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ choices: [] }));
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: '收到。' }, finish_reason: null }] })}\n\n`);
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
        modelContexts: { [MODEL]: { input: 2048, output: 0 } },
        theme: 'dark',
        startMode: 'new',
        /* 阈值线 = 2048 × 20% ≈ 409 token:固定开销就超过它,每轮必触发压缩 */
        compressThreshold: 20,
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

  const segsLine = await waitFor((l) => l.startsWith('cards '), '压缩卡片');
  const cards = JSON.parse(segsLine.slice('cards '.length));
  if (!(cards.count > 0)) failures.push(`气泡里没有「压缩上下文」卡片: ${segsLine}`);
  if (cards.count > 0 && cards.finished === 0) {
    failures.push(`压缩卡片都没有落终态(还在转圈): ${segsLine}`);
  }

  /* 数据层:落盘的对话里必须有 compact_context 段,且标记为 virtual
     (否则「继续」时会把它当成模型发起的工具调用回传) */
  const convDir = path.join(appData, 'Felix', 'conversations');
  let segTotal = 0;
  let segNotVirtual = 0;
  let segStatuses = new Set();
  for (const f of existsSync(convDir) ? await readdir(convDir) : []) {
    const raw = JSON.parse(await readFile(path.join(convDir, f), 'utf8'));
    for (const m of raw.messages || []) {
      for (const s of m.segments || []) {
        if (s.tool !== 'compact_context') continue;
        segTotal++;
        segStatuses.add(s.status);
        if (s.virtual === false) segNotVirtual++;
      }
    }
  }
  log(`\n落盘的压缩段 ${segTotal} 个,状态 ${[...segStatuses].join(',')}`);
  if (segTotal === 0) failures.push('落盘的对话里没有 compact_context 段(压缩过程没有留痕)');
  if (segNotVirtual > 0) failures.push(`有 ${segNotVirtual} 个压缩段没被标记为虚拟段`);
  if (segTotal > 0 && ![...segStatuses].every((s) => ['done', 'error', 'denied', 'interrupted'].includes(s))) {
    failures.push(`压缩段没有落终态: ${[...segStatuses].join(',')}`);
  }

  /* 卡片只是展示:它的文案不能出现在发给模型的请求里 */
  let leak = '';
  for (const p of payloads) {
    const text = JSON.stringify(p.messages || []);
    if (text.includes('压缩上下文') || text.includes('压缩子 agent 启动')) {
      leak = text.slice(0, 300);
      break;
    }
  }
  if (leak) failures.push(`压缩卡片的展示文案混进了模型上下文: ${leak}`);

  log(`\n假服务收到 ${payloads.length} 个请求`);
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
