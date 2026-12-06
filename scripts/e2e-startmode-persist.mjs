/**
 * 端到端验证:设置里的「启动时」选项能真正持久化。
 *
 * 为什么需要它:StartMode 曾只在 Go Settings 结构体里缺席——JSON 反序列化静默丢弃
 * 该键,于是用户改成「恢复上次的对话」后只要有任何一次保存(改别的设置/关窗口),
 * 落盘的 settings.json 就没有 startMode,下次启动又变回「打开新对话」。
 * 所以本脚本必须真的重启一次进程来核对,单进程内读内存看不出问题。
 *
 * 隔离:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件
 * 进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify  然后改名为 felix-verify.exe
 *   node scripts/e2e-startmode-persist.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];

/** 打开设置弹层并返回「启动时」下拉框所在文档的通用步骤 */
const openSettingsStep = `
  const openSettings = async () => {
    const b = document.querySelector('button[aria-label="设置"]');
    if (!b) { LOG('找不到设置按钮'); return false; }
    b.click();
    await sleep(700);
    return true;
  };
  const startSel = () => document.querySelector('select[aria-label="启动时打开的对话"]');
`;

/** 阶段 1:界面上把「启动时」改成 last,并确认后端 GetConfig 已返回 last */
const phase1JS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'p1 ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  ${openSettingsStep}
  await sleep(2500);
  if (!(await openSettings())) return;
  const sel = startSel();
  if (!sel) { LOG('找不到「启动时」下拉框'); return; }
  LOG('初始 ui=' + sel.value);
  sel.value = 'last';
  sel.dispatchEvent(new Event('change', { bubbles: true }));
  await sleep(1500);
  const cfg = await window.go.main.App.GetConfig();
  LOG('cfg=' + cfg.startMode + ' ui=' + (startSel() || {}).value);
  LOG('done');
})();`;

/** 阶段 2(重启后):下拉框与后端都应是 last */
const phase2JS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'p2 ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  ${openSettingsStep}
  await sleep(2500);
  if (!(await openSettings())) return;
  const sel = startSel();
  if (!sel) { LOG('找不到「启动时」下拉框'); return; }
  const cfg = await window.go.main.App.GetConfig();
  LOG('cfg=' + cfg.startMode + ' ui=' + sel.value);
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-startmode-'));
const felixDir = path.join(appData, 'Felix');
const pageLog = [];
let server = null;

async function runPhase(tag, injectJS) {
  const exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(server.port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => console.log(`[${tag} stderr] ${String(d).slice(0, 300)}`));
  const deadline = Date.now() + 90000;
  while (Date.now() < deadline && !pageLog.some((l) => l.startsWith(`${tag} `) && l.includes('done'))) await sleep(400);
  await sleep(800);
  try {
    spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    /* ignore */
  }
  await sleep(1200);
}

try {
  await mkdir(felixDir, { recursive: true });
  const settingsPath = path.join(felixDir, 'settings.json');
  await writeFile(
    settingsPath,
    JSON.stringify(
      { apiServer: 'http://127.0.0.1:1/v1', apiKey: 'test-key', defaultModel: 'deepseek-flash', models: ['deepseek-flash'], theme: 'dark', startMode: 'new' },
      null,
      2
    )
  );
  console.log(`隔离数据目录: ${appData}`);

  const { createServer } = await import('node:http');
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    console.log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  server = srv;
  server.port = srv.address().port;

  await runPhase('p1', phase1JS);
  await runPhase('p2', phase2JS);

  /* 落盘校验:settings.json 里必须真的有 startMode=last */
  const raw = await readFile(settingsPath, 'utf8').catch(() => '');
  const onDisk = (() => {
    try {
      return JSON.parse(raw).startMode;
    } catch {
      return undefined;
    }
  })();

  const p1 = pageLog.filter((l) => l.startsWith('p1 ')).join(' | ');
  const p2 = pageLog.filter((l) => l.startsWith('p2 ')).join(' | ');
  if (!/cfg=last ui=last/.test(p1)) failures.push(`阶段1 改设置后应为 last,实际:${p1}`);
  if (onDisk !== 'last') failures.push(`settings.json 未持久化 startMode,落盘值=${onDisk}`);
  if (!/cfg=last ui=last/.test(p2)) failures.push(`阶段2 重启后应恢复 last,实际:${p2}`);
} finally {
  if (server) server.close();
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
