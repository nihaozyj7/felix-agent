/**
 * 端到端验证:状态栏的「总 token / 缓存命中率」把协同 agent 的消耗合并统计。
 *
 * 用户明确要求的口径:这两项是「当前对话烧了多少」,协同 agent 的花费必须算进去;
 * 上下文占比、消息数这类业务指标不合并(每个 agent 有自己的窗口)。
 *
 * 验的是一条单测覆盖不到的链(Go 快照 → 前端合并 → 状态栏渲染):
 *   1) 主对话派单后协同 agent 真的跑起来并产生用量;
 *   2) 状态栏 token 数字 = 主对话 + 协同 agent 之和(不是只算主对话);
 *   3) 缓存命中率的分母/分子都含协同,且 tooltip 里能看见协同那部分;
 *   4) 协同那部分在 tooltip 里单列(输入 20 / 输出 8 / 命中 15),口径可核对。
 *
 * 造数:主对话第二轮 usage 30/9(命中 0),协同第二轮 usage 20/8(命中 15)
 *   → 合并后 输入 50 · 命中 15 · 输出 17 → 总 67 tokens、命中率 30%。
 *   主对话的后续请求(标题生成等)一律不带 usage,保证数字确定。
 *
 * 隔离手段同 e2e-collab-panel.mjs:APPDATA 指到临时目录,模型指向脚本内置的假 OpenAI 服务,
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify.exe
 *   node scripts/e2e-statusbar-collab-usage.mjs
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
const MODEL = 'collab-usage-e2e-model';
const AGENT_NAME = '写手';

/* 主对话与协同 agent 的用量(见文件头说明) */
const MAIN = { prompt: 30, completion: 9 };
const SUB = { prompt: 20, completion: 8, hit: 15 };
const WANT_TOTAL = MAIN.prompt + MAIN.completion + SUB.prompt + SUB.completion; // 67
const WANT_PCT = Math.round((SUB.hit / (MAIN.prompt + SUB.prompt)) * 100); // 30

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  await sleep(2500);

  /* 状态栏里带 title 的那两个条目:命中率 / 累计消耗 */
  const byTitle = (re) => {
    const el = Array.from(document.querySelectorAll('[title]')).find((e) => re.test(e.getAttribute('title') || ''));
    return el ? { title: el.getAttribute('title') || '', text: norm(el.innerText) } : null;
  };

  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-conv: 没有输入框'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '把写文档这件事派给协同 agent');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const sendBtn = document.querySelector('button[aria-label="发送消息"]');
  if (!sendBtn) { LOG('no-conv: 没有发送按钮'); return; }
  sendBtn.click();

  /* 等协同 agent 跑完(派单 + 它自己的两轮) —— 用量事件都到齐后再读状态栏 */
  await sleep(9000);

  LOG('collab-entry ' + (document.querySelector('button[aria-label="协同 agent"]') ? 'yes' : 'no'));
  /* 后端快照自查:协同用量确实按主对话累计下发了(前端合并才对得上) */
  try {
    const ws = await window.go.main.App.RegisteredWorkspaces();
    const convId = Object.keys(ws || {})[0];
    const r = await window.go.main.App.CollabList(convId);
    LOG('list ' + JSON.stringify({ usage: r.usage }));
  } catch (e) {
    LOG('list-err ' + String(e && e.message ? e.message : e));
  }
  const cache = byTitle(/缓存命中率/);
  const tok = byTitle(/模型累计消耗/);
  const ctx = byTitle(/上下文占用/);
  LOG('cache ' + JSON.stringify(cache));
  LOG('tok ' + JSON.stringify(tok));
  LOG('ctx ' + JSON.stringify(ctx));
  LOG('ready');
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const appData = await mkdtemp(path.join(tmpdir(), 'felix-sbcollab-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];
/* 主对话请求计数:第 1 次派单、第 2 次回正文(带 usage);之后(标题生成等)不带 usage */
let mainReqs = 0;

try {
  await mkdir(felixDir, { recursive: true });

  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let parsed = {};
    try {
      parsed = JSON.parse(body);
    } catch {
      /* ignore */
    }
    const msgs = Array.isArray(parsed.messages) ? parsed.messages : [];
    const text = msgs.map((m) => (typeof m.content === 'string' ? m.content : '')).join('\n');
    const isCollab = text.includes('## 你的任务') || text.includes('主对话的引导');
    const hasToolResult = msgs.some((m) => m.role === 'tool');
    const usage = (o) => ({ prompt_tokens: o.prompt, completion_tokens: o.completion, ...(o.hit ? { prompt_cache_hit_tokens: o.hit, prompt_cache_miss_tokens: o.prompt - o.hit } : {}) });

    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const chunk = (o) => res.write(`data: ${JSON.stringify(o)}\n\n`);
    if (isCollab) {
      if (!hasToolResult) {
        chunk({ choices: [{ delta: { tool_calls: [{ index: 0, id: 'call_ls', type: 'function', function: { name: 'ls', arguments: '' } }] } }] });
        chunk({ choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: JSON.stringify({ path: '.' }) } }] } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'tool_calls' }] });
      } else {
        chunk({ choices: [{ delta: { content: '我先列提纲,然后逐章写。', reasoning_content: '' } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
        chunk({ choices: [], usage: usage(SUB) });
      }
    } else {
      mainReqs += 1;
      if (mainReqs === 1) {
        chunk({ choices: [{ delta: { tool_calls: [{ index: 0, id: 'call_spawn', type: 'function', function: { name: 'agent_spawn', arguments: '' } }] } }] });
        chunk({ choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: JSON.stringify({ name: AGENT_NAME, task: '写三章使用文档,放在 docs 目录' }) } }] } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'tool_calls' }] });
      } else if (mainReqs === 2) {
        chunk({ choices: [{ delta: { content: '已安排写手去做,我这边等它的进展。', reasoning_content: '' } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
        chunk({ choices: [], usage: usage(MAIN) });
      } else {
        /* 标题生成等额外请求:不带 usage,避免污染「数字确定」的断言 */
        chunk({ choices: [{ delta: { content: '协同写文档', reasoning_content: '' } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
      }
    }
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
        permissionMode: 'auto',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim()}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;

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

  const waitFor = async (pred, what, timeoutMs = 120000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  if ((await waitFor((l) => l.startsWith('collab-entry ') || l.startsWith('no-conv'), '协同入口')) === 'no-conv: 没有输入框') {
    failures.push('界面没起来:找不到输入框');
  }

  const cacheLine = await waitFor((l) => l.startsWith('cache '), '缓存命中率条目');
  const tokLine = await waitFor((l) => l.startsWith('tok '), 'token 消耗条目');
  const cache = JSON.parse(cacheLine.slice('cache '.length));
  const tok = JSON.parse(tokLine.slice('tok '.length));

  /* 1) 总 token = 主对话 + 协同(单算主对话只有 39) */
  if (!tok) {
    failures.push('状态栏没有 token 消耗条目');
  } else {
    log(`  状态栏 tokens「${tok.text}」title=「${tok.title.replace(/\n/g, ' | ')}」`);
    if (!tok.title.includes('含协同 agent')) failures.push(`token tooltip 没标明含协同 agent: ${tok.title}`);
    if (!tok.title.includes(`协同 agent:输入 ${SUB.prompt} · 输出 ${SUB.completion}`)) {
      failures.push(`token tooltip 没单列协同用量: ${tok.title}`);
    }
    const shown = Number((tok.text.match(/\d[\d,]*/) || [''])[0].replace(/,/g, ''));
    if (shown !== WANT_TOTAL) {
      failures.push(`状态栏 tokens 显示「${tok.text}」,应是主对话+协同=${WANT_TOTAL}(只算主对话是 ${MAIN.prompt + MAIN.completion})`);
    }
  }

  /* 2) 缓存命中率:分子分母都含协同(只算主对话是 0%) */
  if (!cache) {
    failures.push('状态栏没有缓存命中率条目');
  } else {
    log(`  状态栏命中率「${cache.text}」title=「${cache.title.replace(/\n/g, ' | ')}」`);
    if (!cache.text.includes(`${WANT_PCT}%`)) {
      failures.push(`缓存命中率显示「${cache.text}」,合并口径应为 ${WANT_PCT}%(只算主对话是 0%)`);
    }
    if (!cache.title.includes(`协同 agent:命中 ${SUB.hit} / 输入 ${SUB.prompt}`)) {
      failures.push(`命中率 tooltip 没单列协同部分: ${cache.title}`);
    }
  }

  /* 3) 上下文占比**不合并**:它反映主对话当前窗口占了多满,协同 agent 有自己的窗口。
   *    合并了就会看到「30 + 20 = 50」这种没有物理意义的数字。 */
  const ctxLine = await waitFor((l) => l.startsWith('ctx '), '上下文占用条目');
  const ctx = JSON.parse(ctxLine.slice('ctx '.length));
  if (!ctx) {
    failures.push('状态栏没有上下文占用条目');
  } else {
    log(`  状态栏上下文「${ctx.text}」title=「${ctx.title.replace(/\n/g, ' | ')}」`);
    if (ctx.title.includes(`上下文占用 ${MAIN.prompt + SUB.prompt} `)) {
      failures.push(`上下文占比被协同 agent 污染了(title 里出现合并后的输入 ${MAIN.prompt + SUB.prompt}): ${ctx.title}`);
    }
  }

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
