/**
 * 端到端验证:ask_user 表单的每道选择题都自带「其他…」自由输入行。
 *
 * 为什么需要它:模型给的选项常不可靠,用户必须能直接写自己的答案,所以「其他…」不再由
 * 模型传 allowOther 决定(后端 parseAskForm 强制为 true),前端也按题型判定。这条链是
 * 「后端规范化 → tool_form 事件 → FormPanel 渲染 → 回传文本 → 下一轮请求」,
 * 单测只能覆盖前后两端,必须真跑一遍:假 OpenAI 服务第一轮返回一个 ask_user 工具调用,
 * 页面里对单选/多选各点一次「其他…」并填自定义文本、提交,再断言第二轮请求里
 * 模型收到的工具结果确实带着这两段自由文本。
 *
 * 隔离手段同 e2e-reply-rate.mjs:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS
 * 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build
 *   node scripts/e2e-ask-other.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync, copyFileSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/**
 * 选最新的产物:优先 wails build 的 felix.exe,其次 felix-verify(先复制成 .exe,
 * Windows 上无法直接执行无扩展名文件,spawn 会回落到目录里的旧同名 .exe)。
 * 按 mtime 取最新,避免误跑上一次的旧构建(踩过:跑了半年前的 felix-verify,页面行为对不上)。
 */
function pickExe() {
  const bin = path.join(root, 'build', 'bin');
  const candidates = ['felix.exe', 'felix-verify', 'felix-verify.exe']
    .map((n) => path.join(bin, n))
    .filter((p) => existsSync(p))
    .map((p) => ({ p, t: statSync(p).mtimeMs }))
    .sort((a, b) => b.t - a.t);
  if (!candidates.length) throw new Error(`build/bin 下没有可执行产物:${bin}`);
  const pick = candidates[0].p;
  if (path.extname(pick)) return pick;
  const now = path.join(bin, `felix-verify-run-${Date.now()}.exe`);
  copyFileSync(pick, now);
  return now;
}
const exePath = pickExe();

const MODEL = 'deepseek-flash';
/** 用户自己写的两段答案(单选 / 多选各一段),用来核对回传给模型的内容 */
const CUSTOM_SINGLE = '我自己写的方案';
const CUSTOM_MULTI = '自定义标签';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const card = () => document.querySelector('.ask-card');
  /* 「补充说明」那一块也是 .ask-q,但它不是题目:按 class 排除 */
  const questions = () => [...document.querySelectorAll('.ask-card .ask-q')].filter((q) => !q.classList.contains('ask-extra-q'));
  const optsOf = (q) => [...q.querySelectorAll('.opt')];
  const labelOf = (o) => norm(o.querySelector('.olabel') ? o.querySelector('.olabel').innerText : '');

  /* 点某题的「其他…」行,等自由输入框出现并填内容;返回 OK/失败原因 + 是否自动聚焦 */
  const pickOther = async (q, text) => {
    const row = optsOf(q).find((o) => labelOf(o).indexOf('其他') >= 0);
    if (!row) return 'NOROW';
    row.click();
    await sleep(400);
    const inp = q.querySelector('input[data-other-for]');
    if (!inp) return 'NOINPUT';
    const focused = document.activeElement === inp ? 1 : 0;
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
    setter.call(inp, text);
    inp.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(200);
    return 'OK focused=' + focused;
  };

  await sleep(2500);
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('FAIL no-textarea'); LOG('done'); return; }
  const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set;
  setter.call(ta, '帮我确认一下方案');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const sendBtn = document.querySelector('button[aria-label="发送消息"]');
  if (!sendBtn) { LOG('FAIL no-send'); LOG('done'); return; }
  sendBtn.click();

  /* 等表单面板出现(工具调用到达并被前端渲染) */
  for (let i = 0; i < 200 && !card(); i++) await sleep(300);
  if (!card()) { LOG('FAIL no-form'); LOG('done'); return; }
  await sleep(700);

  const info = questions().map((q) => ({
    title: norm(q.querySelector('.q-title') ? q.querySelector('.q-title').innerText : ''),
    opts: optsOf(q).map(labelOf),
  }));
  LOG('questions=' + JSON.stringify(info));

  const qs = questions();
  LOG('other1 ' + (qs[0] ? await pickOther(qs[0], '${CUSTOM_SINGLE}') : 'NOQ1'));
  LOG('other2 ' + (qs[1] ? await pickOther(qs[1], '${CUSTOM_MULTI}') : 'NOQ2'));

  const submit = card().querySelector('.ask-btn.primary');
  if (!submit) { LOG('FAIL no-submit'); LOG('done'); return; }
  submit.click();
  await sleep(1200);

  for (let i = 0; i < 120; i++) {
    if (!document.querySelector('button[aria-label="停止生成"]')) break;
    await sleep(500);
  }
  await sleep(1500);
  LOG('cardGone=' + (card() ? 0 : 1));
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-askother-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];
/** 每一次 /chat/completions 的请求体(用于核对回传给模型的表单回答) */
const apiBodies = [];

try {
  await mkdir(felixDir, { recursive: true });

  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    apiBodies.push(body);
    let hasToolResult = false;
    try {
      const parsed = JSON.parse(body);
      hasToolResult = (parsed.messages || []).some((m) => m.role === 'tool');
    } catch {
      /* ignore */
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const delta = (d, finish = null) =>
      res.write(`data: ${JSON.stringify({ choices: [{ delta: d, finish_reason: finish }] })}\n\n`);
    if (hasToolResult) {
      delta({ content: '收到你的答案,按它继续。' });
      delta({}, 'stop');
    } else {
      const form = {
        title: '确认方案',
        questions: [
          { id: 'a', title: '选方案', type: 'single', options: ['x', 'y'], required: true },
          { id: 'b', title: '标签', type: 'multi', options: ['p'] },
        ],
      };
      delta({
        tool_calls: [
          { index: 0, id: 'call_ask', type: 'function', function: { name: 'ask_user', arguments: JSON.stringify(form) } },
        ],
      });
      delta({}, 'tool_calls');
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
  log(`使用构建: ${exePath}`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim()}`);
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

  const deadline = Date.now() + 180000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(400);
  await sleep(800);

  const line = (pfx) => (pageLog.find((l) => l.trim().startsWith(pfx)) || '').trim();
  const raw = (pfx) => {
    const s = line(pfx).slice(pfx.length).trim();
    if (!s) return null;
    try {
      return JSON.parse(s);
    } catch {
      return null;
    }
  };

  /* ---------- ① 每道选择题末尾都有「其他…」 ---------- */
  const qs = raw('questions=');
  if (!qs || qs.length < 2) {
    failures.push(`没读到表单题目结构(questions=${line('questions=') || '缺失'})`);
  } else {
    log(`\n题目结构: ${JSON.stringify(qs)}`);
    const single = qs.find((q) => String(q.title).includes('选方案'));
    const multi = qs.find((q) => String(q.title).includes('标签'));
    for (const [name, q, want] of [
      ['单选', single, ['x', 'y']],
      ['多选', multi, ['p']],
    ]) {
      if (!q) {
        failures.push(`表单里没有${name}题`);
        continue;
      }
      const last = q.opts[q.opts.length - 1] || '';
      if (!last.startsWith('其他')) failures.push(`${name}题最后一个选项应是「其他…」,实际「${last}」(全部:${q.opts.join('|')})`);
      if (q.opts.length !== want.length + 1) {
        failures.push(`${name}题选项行数应为 ${want.length + 1}(含「其他…」),实际 ${q.opts.length}:${q.opts.join('|')}`);
      }
    }
  }

  /* ---------- ② 点「其他…」能出现输入框 ---------- */
  for (const k of ['other1 ', 'other2 ']) {
    const v = (line(k) || '缺失').slice(k.length).trim();
    if (!v.startsWith('OK')) failures.push(`${k.trim()} 点「其他…」后应出现自由输入框,实际 ${v}`);
    else if (!v.includes('focused=1')) log(`(提示) ${k.trim()} 未自动聚焦输入框:${v}`);
  }

  /* ---------- ③ 提交后回传给模型的是用户自己写的答案 ---------- */
  const toolBody = apiBodies.find((b) => b.includes('"role":"tool"'));
  if (!toolBody) failures.push('没有第二轮带工具结果的请求(表单提交后引擎没有继续)');
  else {
    const decoded = toolBody.split('\\n').join('\n');
    if (!decoded.includes(CUSTOM_SINGLE)) {
      failures.push(`回传给模型的工具结果里没有单选的自填答案「${CUSTOM_SINGLE}」`);
    }
    if (!decoded.includes(CUSTOM_MULTI)) {
      failures.push(`回传给模型的工具结果里没有多选的自填答案「${CUSTOM_MULTI}」`);
    }
  }
  if (line('cardGone=') !== 'cardGone=1') failures.push('提交后表单面板没有收起');

  api.close();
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
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`\n(隔离数据目录保留在 ${appData},便于排查)`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
