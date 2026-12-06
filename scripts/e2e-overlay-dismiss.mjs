/**
 * 端到端验证:遮罩「单击」才关闭(v-dismiss,见 frontend/src/directives/overlayDismiss.ts)。
 *
 * 验的是这个误关场景,配置与单测都覆盖不到:
 *   1) 在弹层内容里按下鼠标、拖到遮罩上松开(用户拖选文本/拖选一段内容时的常见动作)
 *      → 弹层必须仍在(旧实现 `@click` 挂在遮罩上,click 的 target 是公共祖先 = 遮罩,于是被关掉);
 *   2) 按下与抬起都落在遮罩上 → 弹层关闭(正常单击仍然有效);
 *   3) 按下在遮罩上、抬起到弹层内容里 → 不关闭。
 *
 * 隔离手段同 e2e-plan-panel.mjs:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS 注入
 * (外部键鼠事件进不了 WebView2)。注入脚本派发的是合成 PointerEvent,target 由 dispatch
 * 的元素决定、currentTarget 由监听器所在元素决定,正好能表达「按下点 ≠ 抬起点」。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   (产物无扩展名时改名为 felix-verify.exe)
 *   node scripts/e2e-overlay-dismiss.mjs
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

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const pd = (el) => el.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true }));
  const pu = (el) => el.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, cancelable: true }));
  /* 浏览器在「按下点 → 抬起点」的公共祖先上补发 click(合成 pointer 事件不会自动产生),
   * 旧实现 @click 挂遮罩,正是靠它误关弹层;这里显式补发,才能验到旧行为会挂 */
  const ck = (el) => el.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
  const overlayOf = () => document.querySelector('.overlay .settings-dialog')?.parentElement || null;
  await sleep(2200);

  const btn = document.querySelector('button[aria-label="设置"]');
  if (!btn) { LOG('FAIL 找不到设置按钮'); return; }
  btn.click();
  await sleep(900);
  if (!overlayOf()) { LOG('FAIL 设置弹层没打开'); return; }
  LOG('opened');

  /* 1) 弹层内容按下 → 遮罩上松开:必须不关(用户拖选文本时的误关场景) */
  const dialog = overlayOf().querySelector('.settings-dialog');
  pd(dialog);
  pu(overlayOf());
  ck(overlayOf());
  await sleep(250);
  LOG('case1 ' + (overlayOf() ? 'STILL_OPEN' : 'CLOSED'));

  /* 2) 遮罩上按下 → 弹层内容里松开:必须不关 */
  if (overlayOf()) {
    pd(overlayOf());
    pu(overlayOf().querySelector('.settings-dialog'));
    ck(overlayOf());
    await sleep(250);
    LOG('case2 ' + (overlayOf() ? 'STILL_OPEN' : 'CLOSED'));
  }

  /* 3) 遮罩上按下 + 遮罩上松开:必须关闭(正常单击仍有效) */
  if (overlayOf()) {
    pd(overlayOf());
    pu(overlayOf());
    ck(overlayOf());
    await sleep(400);
    LOG('case3 ' + (overlayOf() ? 'STILL_OPEN' : 'CLOSED'));
  }

  /* 4) 再开一次,验证同一遮罩的第二次打开后单击仍能关闭(指令回调随渲染更新) */
  const btn2 = document.querySelector('button[aria-label="设置"]');
  if (btn2 && !overlayOf()) {
    btn2.click();
    await sleep(700);
    if (overlayOf()) {
      pd(overlayOf());
      pu(overlayOf());
      ck(overlayOf());
      await sleep(400);
      LOG('case4 ' + (overlayOf() ? 'STILL_OPEN' : 'CLOSED'));
    } else {
      LOG('case4 FAIL 第二次没能打开设置弹层');
    }
  }
  LOG('done');
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];

const appData = await mkdtemp(path.join(tmpdir(), 'felix-dismiss-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });
  /* 不发送消息,所以不需要假模型服务;只需一个不指向真实服务的地址,避免任何出网 */
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      { apiServer: 'http://127.0.0.1:1/v1', apiKey: 'test-key', defaultModel: 'dismiss-e2e', models: ['dismiss-e2e'], theme: 'dark' },
      null,
      2
    )
  );

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    console.log(`[page] ${body.trim()}`);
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
  exe.stderr.on('data', (d) => console.log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const deadline = Date.now() + 60000;
  let done = false;
  while (Date.now() < deadline) {
    if (pageLog.some((l) => l.trim() === 'done' || l.trim().startsWith('FAIL'))) {
      done = true;
      break;
    }
    await sleep(300);
  }
  if (!done) failures.push('注入脚本没跑完(等不到 done)');

  const last = (prefix) => {
    const hits = pageLog.map((l) => l.trim()).filter((l) => l.startsWith(prefix));
    return hits.length ? hits[hits.length - 1] : '';
  };
  const expect = (label, prefix, want) => {
    const got = last(prefix);
    if (got !== `${prefix} ${want}`) failures.push(`${label}: 期望 ${prefix} ${want},实际 ${got || '(无输出)'}`);
  };
  if (done) {
    expect('在弹层内按下、在遮罩上松开', 'case1', 'STILL_OPEN');
    expect('在遮罩上按下、在弹层内松开', 'case2', 'STILL_OPEN');
    expect('在遮罩上单击', 'case3', 'CLOSED');
    expect('再次打开后的单击', 'case4', 'CLOSED');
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
