/**
 * 端到端验证:回复流式中进程被强杀(崩溃 / OOM / taskkill)后,这一轮不丢。
 *
 * 旧实现:流式期间不自动写盘(useChatStore.persist 跳过带 streaming 气泡的对话),
 * 收尾靠「streaming=false」的变更 / pagehide / beforeQuit 兜底;但进程被强杀时
 * 三者都不会发生 —— 磁盘上还是本轮开始前的快照,用户刚发的消息与整段回复
 * (实际跑过几十分钟工具循环)一起消失,重开就像这轮对话没发生过。
 *
 * 现在:useChatStore 在流式期间挂周期检查点(STREAM_CHECKPOINT_MS,首个 1s、其后 5s),
 * 把流式中的对话也落盘;重启时 App 的 chatRestored 修复把 streaming 气泡收成
 * 「本轮回复已中断」并给出「继续」。
 *
 * 隔离:APPDATA 指到临时目录,模型指到脚本自带的假 OpenAI 服务;
 * 界面操作经 FELIX_SELFTEST_JS 注入(kill 走 taskkill /F,不给任何收尾机会)。
 *
 * 用法(需要先构建 exe):
 *   wails build
 *   node scripts/e2e-kill-recovery.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm, copyFile } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

/** 直接拿 delivery 产物 build/bin/felix.exe,复制成带时间戳的独立 exe(避免被别的进程占用) */
async function pickExe() {
  const src = process.env.FELIX_E2E_EXE || path.join(root, 'build', 'bin', 'felix.exe');
  if (!existsSync(src)) throw new Error(`找不到 ${src},先跑 wails build`);
  const dst = path.join(root, 'build', 'bin', `felix-killtest-${Date.now()}.exe`);
  await copyFile(src, dst);
  return dst;
}

const MODEL = 'slow-model';
/** 假流:慢速吐字。跑够久,保证检查点至少落过两次,再强杀 */
const STREAM = { gap: 400, chunks: 400 };
const CHUNK = 'killcheckpoint';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);
const sinkLogs = [];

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

/* ---------- 阶段 A:发消息 → 等流式跑一会儿(检查点已落盘)→ 打日志让 node 强杀 ---------- */
const phaseA = `(async () => {
  ${HELPERS}
  await sleep(2500);
  const ta = await waitFor(() => document.querySelector('textarea'), 8000);
  if (!ta) { LOG('A no-textarea'); return; }
  setValue(ta, 'killcase');
  await sleep(250);
  const sb = await waitFor(() => document.querySelector('button[aria-label="发送消息"]'), 5000);
  if (!sb) { LOG('A no-send-button'); return; }
  sb.click();
  const stop = await waitFor(() => document.querySelector('button[aria-label="停止生成"]'), 8000);
  LOG('A streaming=' + !!stop);
  if (!stop) return;
  /* 首个检查点在 1s,其后每 5s:等 7.5s 保证至少落过两次 */
  await sleep(7500);
  const mids = [...document.querySelectorAll('[data-mid]')];
  LOG('A msgs=' + mids.length);
  LOG('A killed-now');
})();`;

/* ---------- 阶段 B:重启后该对话还在,带用户消息 + 半截回复 + 中断提示 + 继续按钮 ---------- */
const phaseB = `(async () => {
  ${HELPERS}
  await sleep(2500);
  const item = await waitFor(
    () => [...document.querySelectorAll('.conv-item')].find((el) => (el.textContent || '').includes('killcase')),
    8000
  );
  LOG('B conv-item=' + !!item);
  if (item) {
    item.click();
    await sleep(1800);
  }
  const mids = [...document.querySelectorAll('[data-mid]')];
  LOG('B msgs=' + mids.length);
  const userText = mids.length ? (mids[0].textContent || '') : '';
  const replyText = mids.length > 1 ? (mids[mids.length - 1].textContent || '') : '';
  LOG('B user-kept=' + userText.includes('killcase'));
  LOG('B reply-has-text=' + replyText.includes('${CHUNK}'));
  LOG('B interrupted=' + replyText.includes('本轮回复已中断'));
  LOG('B continue-btn=' + replyText.includes('继续'));
  LOG('done');
})();`;

async function startApi() {
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const c of req) body += c;
    if (req.url && req.url.endsWith('/chat/completions')) {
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
  return { srv, port: srv.address().port };
}

function launch(appData, injectJS) {
  const exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 200)}`));
  const exited = new Promise((r) => exe.on('exit', () => r(true)));
  return { exe, exited };
}

async function waitForLog(from, pred, ms) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (sinkLogs.slice(from).some(pred)) return true;
    await sleep(300);
  }
  return false;
}

/** 强杀整棵进程树:不给 beforeQuit / pagehide 任何机会(模拟崩溃/OOM/任务管理器结束进程) */
async function hardKill(run) {
  try {
    spawn('taskkill', ['/PID', String(run.exe.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    /* ignore */
  }
  await Promise.race([run.exited, sleep(8000)]);
}

const exePath = await pickExe();
const appData = await mkdtemp(path.join(tmpdir(), 'felix-killrecovery-'));
let api = null;

try {
  api = await startApi();
  await mkdir(path.join(appData, 'Felix'), { recursive: true });
  await writeFile(
    path.join(appData, 'Felix', 'settings.json'),
    JSON.stringify(
      {
        apiServer: `http://127.0.0.1:${api.port}/v1`,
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

  /* ---------- 阶段 A:流式中强杀 ---------- */
  log('--- 阶段 A:流式中强杀进程 ---');
  let mark = sinkLogs.length;
  const runA = launch(appData, inject(phaseA));
  await waitForLog(mark, (l) => l.trim() === 'A killed-now', 90000);
  const aLog = sinkLogs.slice(mark).join(' | ');
  if (!/A streaming=true/.test(aLog)) failures.push(`A 没进入流式(发消息失败?),实际:${aLog}`);
  await hardKill(runA);
  await sleep(1200);

  /* ---------- 阶段 B:重启后核对 ---------- */
  log('--- 阶段 B:重启后核对本轮内容 ---');
  mark = sinkLogs.length;
  const runB = launch(appData, inject(phaseB));
  await waitForLog(mark, (l) => l.trim() === 'done', 90000);
  await sleep(600);
  await hardKill(runB);
  const bLog = sinkLogs.slice(mark).join(' | ');
  if (!/B conv-item=true/.test(bLog)) failures.push(`B 重启后侧栏应还有这条对话,实际:${bLog}`);
  if (!/B msgs=2/.test(bLog)) failures.push(`B 重启后应有 2 条消息(用户 + 半截回复),实际:${bLog}`);
  if (!/B user-kept=true/.test(bLog)) failures.push(`B 用户消息被强杀弄丢了,实际:${bLog}`);
  if (!/B reply-has-text=true/.test(bLog)) failures.push(`B 已生成的回复正文丢了,实际:${bLog}`);
  if (!/B interrupted=true/.test(bLog)) failures.push(`B 半截回复应带「本轮回复已中断」提示,实际:${bLog}`);
  if (!/B continue-btn=true/.test(bLog)) failures.push(`B 应给出「继续」入口,实际:${bLog}`);

  sink.close();
} finally {
  if (api) api.srv.close();
  if (!failures.length) {
    await rm(appData, { recursive: true, force: true }).catch(() => {});
    await rm(exePath, { force: true }).catch(() => {});
  }
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`\n(隔离数据目录保留:${appData})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
