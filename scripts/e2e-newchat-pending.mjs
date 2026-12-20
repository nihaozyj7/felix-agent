/**
 * 端到端验证:两个「新对话还没成型」相关的回归。
 *
 * ① 待建新会话(启动默认新会话、activeId 为空)里改模型,不能凭空建出一条空对话,
 *    也不能把输入框里的半句话清掉;首条消息发出时才建对话,且用刚选的模型。
 *    旧实现:changeModel 见 activeId 为空就先 makeConv 一条再写 model —— 侧栏多出一条
 *    空对话,同时输入区的 draftKey 由 '' 变成新 id,Composer 切槽把正文清空了。
 *
 * ② 首条回复还没生成完就关窗(点标题栏关闭 → 确认框「仍然关闭」)再打开,该对话不能变空。
 *    旧实现:流式期间不自动写盘(useChatStore 跳过 streaming 的对话),确认「仍然关闭」后
 *    直接 ConfirmQuit 退出 → 磁盘上根本没有快照,重启只剩索引里的一条空对话,
 *    用户消息与已生成的半截回复一起消失。重启后应看到用户消息 + 半截回复 + 中断提示。
 *
 * 隔离:APPDATA 指到临时目录(设置/对话/uistate 全在临时区),模型指到脚本自带的假
 * OpenAI 服务;界面操作经 FELIX_SELFTEST_JS 注入,不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-newchat-pending.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync, copyFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/** wails 在 Windows 上产出的是不带扩展名的 `felix-verify`;直接 spawn 会回落到同名的旧 .exe,
 *  所以先复制成带时间戳的 .exe 再跑 */
function pickExe() {
  const bare = path.join(root, 'build', 'bin', 'felix-verify');
  const withExt = path.join(root, 'build', 'bin', 'felix-verify.exe');
  if (!existsSync(bare)) return withExt;
  const now = path.join(root, 'build', 'bin', `felix-verify-run-${Date.now()}.exe`);
  copyFileSync(bare, now);
  return now;
}
const exePath = pickExe();

const DEFAULT_MODEL = 'slow-model';
const PICKED_MODEL = 'picked-model';
/** 假流:慢速吐字(每 chunk 间隔很久),保证「首条回复还没完成」时我们有时间关窗 */
const STREAM = { gap: 800, chunks: 60 };
const CHUNK = 'abcdefghij';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);
/** 注入脚本打回来的页面日志(node 侧 sink 服务收集) */
const sinkLogs = [];

/** 公共注入脚本片段:轮询等元素、输入框写值(走原生 setter 才能触发 Vue 的 v-model) */
const HELPERS = `
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const setValue = (el, v) => {
    const d = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    d.set.call(el, v);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  };
  const waitFor = async (fn, ms) => {
    const end = Date.now() + ms;
    while (Date.now() < end) {
      const v = fn();
      if (v) return v;
      await sleep(150);
    }
    return null;
  };
`;

/* ---------- 阶段 A:待建新会话里切模型(不建对话、不清正文) ---------- */
const phaseA = `(async () => {
  ${HELPERS}
  await sleep(2500);
  const ta = await waitFor(() => document.querySelector('textarea'), 8000);
  if (!ta) { LOG('A no-textarea'); LOG('done'); return; }
  setValue(ta, 'pending model case');
  await sleep(300);
  const picker = await waitFor(() => document.querySelector('button[aria-label="模型与思考程度"]'), 8000);
  if (!picker) { LOG('A no-picker'); LOG('done'); return; }
  picker.click();
  await sleep(500);
  const items = [...document.querySelectorAll('[role="menuitem"]')];
  const hit = items.find((e) => (e.innerText || '').trim() === '${PICKED_MODEL}');
  if (!hit) { LOG('A no-model-row:' + items.map((e) => (e.innerText || '').trim()).join('|')); LOG('done'); return; }
  hit.click();
  await sleep(900);
  LOG('A text-kept=' + (ta.value === 'pending model case'));
  LOG('A convs=' + document.querySelectorAll('.conv-item').length);
  LOG('A picker=' + ((document.querySelector('button[aria-label="模型与思考程度"]') || {}).innerText || '').split('\\n').join(' '));
  /* 发送:这一刻才该建出对话,且用刚选的模型(假服务侧核对请求的 model) */
  const sb = await waitFor(() => document.querySelector('button[aria-label="发送消息"]'), 5000);
  if (!sb) { LOG('A no-send-button'); LOG('done'); return; }
  sb.click();
  await sleep(1500);
  LOG('A convs-after-send=' + document.querySelectorAll('.conv-item').length);
  LOG('done');
})();`;

/* ---------- 阶段 B:首条回复流式中关窗(走真实的「仍然关闭」确认路径) ---------- */
const phaseB = `(async () => {
  ${HELPERS}
  await sleep(2500);
  const ta = await waitFor(() => document.querySelector('textarea'), 8000);
  if (!ta) { LOG('B no-textarea'); return; }
  setValue(ta, 'streamcase');
  await sleep(250);
  const sb = await waitFor(() => document.querySelector('button[aria-label="发送消息"]'), 5000);
  if (!sb) { LOG('B no-send-button'); return; }
  sb.click();
  const stop = await waitFor(() => document.querySelector('button[aria-label="停止生成"]'), 8000);
  LOG('B streaming=' + !!stop);
  if (!stop) return;
  await sleep(2600); /* 攒下几段正文 */
  LOG('B msgs=' + document.querySelectorAll('[data-mid]').length);
  const closeBtn = [...document.querySelectorAll('button[aria-label="关闭"]')][0];
  if (!closeBtn) { LOG('B no-close-button'); return; }
  closeBtn.click();
  await sleep(1200);
  const confirmBtn = await waitFor(
    () => [...document.querySelectorAll('button')].find((b) => (b.textContent || '').trim() === '仍然关闭'),
    6000
  );
  LOG('B confirm=' + !!confirmBtn);
  if (confirmBtn) confirmBtn.click();
})();`;

/* ---------- 阶段 C:重启后该对话还在,且带着用户消息 + 半截回复 + 中断提示 ---------- */
const phaseC = `(async () => {
  ${HELPERS}
  await sleep(2500);
  const item = await waitFor(
    () => [...document.querySelectorAll('.conv-item')].find((el) => (el.textContent || '').includes('streamcase')),
    8000
  );
  LOG('C conv-item=' + !!item);
  if (item) {
    item.click();
    await sleep(1500);
  }
  const mids = [...document.querySelectorAll('[data-mid]')];
  LOG('C msgs=' + mids.length);
  const userText = mids.length ? (mids[0].textContent || '') : '';
  const replyText = mids.length > 1 ? (mids[mids.length - 1].textContent || '') : '';
  LOG('C user-kept=' + userText.includes('streamcase'));
  LOG('C reply-has-text=' + replyText.includes('${CHUNK}'));
  LOG('C interrupted=' + replyText.includes('本轮回复已中断'));
  LOG('done');
})();`;

/** 起一个假 OpenAI 服务:慢速 SSE 流(记录收到的 model,供阶段 A 核对) */
async function startApi() {
  const models = [];
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    let model = '';
    try {
      model = JSON.parse(body).model || '';
    } catch {
      /* 忽略 */
    }
    if (req.url && req.url.endsWith('/chat/completions')) {
      models.push(model);
      log(`[api] model=${model}`);
      res.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-cache',
        Connection: 'keep-alive',
      });
      const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
      for (let i = 0; i < STREAM.chunks; i++) {
        send({ choices: [{ delta: { content: CHUNK }, finish_reason: null }] });
        await sleep(STREAM.gap);
      }
      send({ choices: [{ delta: {}, finish_reason: 'stop' }] });
      res.write('data: [DONE]\n\n');
      res.end();
      return;
    }
    res.writeHead(404).end();
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  return { srv, models, port: srv.address().port };
}

/** 起一次应用;返回 pageLog(注入脚本打回来的日志)与退出 Promise */
function launch(appData, injectJS) {
  const pageLog = [];
  const exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 200)}`));
  const exited = new Promise((r) => exe.on('exit', () => r(true)));
  return { exe, pageLog, exited };
}

/** 等第 from 条之后的页面日志里出现匹配项(日志打在 node 侧的 sink 服务上,不在子进程 stdout 里) */
async function waitForLog(from, pred, ms) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (sinkLogs.slice(from).some(pred)) return true;
    await sleep(300);
  }
  return false;
}

function kill(run) {
  try {
    spawn('taskkill', ['/PID', String(run.exe.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    /* ignore */
  }
}

const aDir = await mkdtemp(path.join(tmpdir(), 'felix-newchat-pending-'));
const bDir = await mkdtemp(path.join(tmpdir(), 'felix-streamclose-'));
let api = null;

try {
  api = await startApi();
  const baseUrl = `http://127.0.0.1:${api.port}`;
  for (const dir of [aDir, bDir]) {
    await mkdir(path.join(dir, 'Felix'), { recursive: true });
    await writeFile(
      path.join(dir, 'Felix', 'settings.json'),
      JSON.stringify(
        {
          apiServer: `${baseUrl}/v1`,
          apiKey: 'test-key',
          defaultModel: DEFAULT_MODEL,
          models: [DEFAULT_MODEL, PICKED_MODEL],
          theme: 'dark',
          startMode: 'new',
        },
        null,
        2
      )
    );
  }

  /* 页面日志落地端口 */
  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    sinkLogs.push(body);
    log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;
  const inject = (js) => js.split('{PORT}').join(String(port));

  /* ---------- ① 阶段 A ---------- */
  log('--- 阶段 A:待建新会话里切模型 ---');
  let mark = sinkLogs.length;
  const runA = launch(aDir, inject(phaseA));
  await waitForLog(mark, (l) => l.trim() === 'done', 60000);
  await sleep(800);
  kill(runA);
  await sleep(1200);
  const aLog = sinkLogs.slice(mark).join(' | ');
  if (!/A text-kept=true/.test(aLog)) failures.push(`A 切模型后输入框正文应原样保留,实际:${aLog}`);
  if (!/A convs=0/.test(aLog)) failures.push(`A 待建新会话里切模型不该建出对话,实际:${aLog}`);
  if (!/A picker=.*picked-model/.test(aLog)) failures.push(`A 模型下拉应显示 picked-model,实际:${aLog}`);
  if (!/A convs-after-send=1/.test(aLog)) failures.push(`A 发送后才应建出 1 条对话,实际:${aLog}`);
  if (!api.models.length) failures.push('A 假服务没收到任何请求(发送没发生?)');
  if (api.models.includes(DEFAULT_MODEL)) {
    failures.push(`A 待建新会话里选的是 ${PICKED_MODEL},请求却打到了 ${DEFAULT_MODEL}:${JSON.stringify(api.models)}`);
  }
  if (!api.models.includes(PICKED_MODEL)) {
    failures.push(`A 假服务没收到 ${PICKED_MODEL} 的请求:${JSON.stringify(api.models)}`);
  }

  /* ---------- ② 阶段 B:流式中关窗 ---------- */
  log('--- 阶段 B:首条回复未完成时关窗 ---');
  mark = sinkLogs.length;
  const runB = launch(bDir, inject(phaseB));
  await waitForLog(mark, (l) => l.startsWith('B confirm='), 60000);
  await sleep(800);
  const bLog = sinkLogs.slice(mark).join(' | ');
  if (!/B streaming=true/.test(bLog)) failures.push(`B 没进入流式(发消息失败?),实际:${bLog}`);
  if (!/B confirm=true/.test(bLog)) failures.push(`B 点关闭后应弹「仍然关闭」确认框,实际:${bLog}`);
  /* 点「仍然关闭」后应用应自行退出(ConfirmQuit) */
  const exited = await Promise.race([runB.exited, sleep(15000).then(() => false)]);
  if (!exited) {
    failures.push('B 点「仍然关闭」后应用 15s 内没退出');
    kill(runB);
  }
  await sleep(1200);

  /* ---------- ③ 阶段 C:重启后核对 ---------- */
  log('--- 阶段 C:重启后该对话内容还在 ---');
  mark = sinkLogs.length;
  const runC = launch(bDir, inject(phaseC));
  await waitForLog(mark, (l) => l.trim() === 'done', 60000);
  await sleep(600);
  kill(runC);
  await sleep(800);
  const cLog = sinkLogs.slice(mark).join(' | ');
  if (!/C conv-item=true/.test(cLog)) failures.push(`C 重启后侧栏应还有这条对话,实际:${cLog}`);
  if (!/C msgs=2/.test(cLog)) failures.push(`C 重启后该对话应有 2 条消息(用户 + 半截回复),实际:${cLog}`);
  if (!/C user-kept=true/.test(cLog)) failures.push(`C 用户消息丢了,实际:${cLog}`);
  if (!/C reply-has-text=true/.test(cLog)) failures.push(`C 已生成的回复正文丢了,实际:${cLog}`);
  if (!/C interrupted=true/.test(cLog)) failures.push(`C 半截回复应带「本轮回复已中断」提示,实际:${cLog}`);

  sink.close();
} finally {
  if (api) api.srv.close();
  if (!failures.length) {
    await rm(aDir, { recursive: true, force: true }).catch(() => {});
    await rm(bDir, { recursive: true, force: true }).catch(() => {});
  }
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`\n(隔离数据目录保留:${aDir} / ${bDir})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
