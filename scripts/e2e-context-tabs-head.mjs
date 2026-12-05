/**
 * 端到端验证:「上下文」弹层里的三个分类标签在标题栏内、贴左对齐,关闭按钮在最右。
 *
 * 为什么需要它:.dialog-head 是 justify-between 的三子元素布局,标签会自动落到弹层正中
 * (看着像悬在标题栏中间),单测与类型检查都发现不了这种「位置」问题。这里在真实 exe 里
 * 打开面板量几何:标签距标题的间距、标签组中心相对标题栏中心的偏移、关闭按钮是否贴右。
 *
 * 隔离手段同 e2e-sidebar-elapsed.mjs:APPDATA 指到临时目录(不碰用户数据),
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2)。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   # 产物无扩展名时补成 felix-verify.exe
 *   node scripts/e2e-context-tabs-head.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const q = (s) => document.querySelector(s);
  const rect = (e) => {
    if (!e) return null;
    const r = e.getBoundingClientRect();
    return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, w: r.width, h: r.height, cx: (r.left + r.right) / 2, cy: (r.top + r.bottom) / 2 };
  };

  await sleep(2600);
  const btn = q('button[aria-label="上下文"]');
  if (!btn) { LOG('no ctx button'); return; }
  btn.click();
  await sleep(1500);

  const items = [...document.querySelectorAll('.mem-tabs .mem-tab')].map((e) => ({
    text: (e.innerText || '').trim(),
    active: e.classList.contains('is-active'),
    ...rect(e),
  }));
  LOG('geometry=' + JSON.stringify({
    head: rect(q('.mem-dialog .dialog-head')),
    title: rect(q('.mem-dialog .mem-title')),
    tabs: rect(q('.mem-dialog .mem-tabs')),
    close: rect(q('button[aria-label="关闭上下文面板"]')),
    items,
    loadError: (q('.mem-dialog .mem-empty') || {}).innerText || '',
  }));
  await sleep(1200);
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-ctxhead-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify({ apiServer: 'http://127.0.0.1:1/v1', apiKey: 'x', defaultModel: 'deepseek-flash', models: ['deepseek-flash'], theme: 'dark', startMode: 'new' }, null, 2)
  );

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => console.log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const deadline = Date.now() + 60000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(400);

  const geoLine = pageLog.find((l) => l.startsWith('geometry='));
  if (!geoLine) failures.push('没拿到几何数据(面板没打开?)');
  else {
    const g = JSON.parse(geoLine.slice('geometry='.length));
    if (g.loadError) failures.push(`面板报错:${g.loadError}`);
    if (!g.head || !g.title || !g.tabs || !g.close) failures.push('标题栏/标题/标签/关闭按钮有元素缺失');
    else {
      const gap = g.tabs.left - g.title.right;
      const centerOffset = g.tabs.cx - g.head.cx;
      const closeGap = g.head.right - g.close.right;
      console.log(
        `标题栏 left=${g.head.left.toFixed(1)} right=${g.head.right.toFixed(1)} 中心=${g.head.cx.toFixed(1)}\n` +
          `标题 right=${g.title.right.toFixed(1)} → 标签 left=${g.tabs.left.toFixed(1)}(间距 ${gap.toFixed(1)}px)\n` +
          `标签组中心 ${g.tabs.cx.toFixed(1)}(相对标题栏中心偏移 ${centerOffset.toFixed(1)}px)\n` +
          `关闭按钮 right=${g.close.right.toFixed(1)}(距右内边距 ${closeGap.toFixed(1)}px)\n` +
          `标签:${g.items.map((i) => `${i.text}${i.active ? '*' : ''}@${i.left.toFixed(0)}-${i.right.toFixed(0)}`).join(' | ')}`
      );

      if (g.items.length !== 3) failures.push(`标签数应为 3,实际 ${g.items.length}`);
      if (gap < 4 || gap > 26) failures.push(`标签应紧贴标题左对齐,间距 ${gap.toFixed(1)}px 不在 4~26 之间`);
      /* 居中会得到 ≈0,左对齐时标签组中心明显在标题栏中心左侧 */
      if (centerOffset > -60) failures.push(`标签组像被居中摆放(偏移 ${centerOffset.toFixed(1)}px),应靠左`);
      if (closeGap < 4 || closeGap > 16) failures.push(`关闭按钮应贴右侧内边距,实际距右 ${closeGap.toFixed(1)}px`);
      for (const i of g.items) {
        if (Math.abs(i.cy - g.head.cy) > 3) failures.push(`标签「${i.text}」未在标题栏内垂直居中(Δ${(i.cy - g.head.cy).toFixed(1)}px)`);
        if (i.right > g.close.left) failures.push(`标签「${i.text}」与关闭按钮重叠`);
        if (i.h < 18 || i.h > g.head.h) failures.push(`标签「${i.text}」高度异常 ${i.h.toFixed(1)}px`);
      }
      const actives = g.items.filter((i) => i.active);
      if (actives.length !== 1) failures.push(`应有且仅有一个选中标签,实际 ${actives.length}`);
    }
  }
  sink.close();
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(700);
  }
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
  else console.log(`\n(隔离目录保留供排查: ${appData})`);
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
