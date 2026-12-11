/**
 * 端到端验证:「置顶」分区标头与分组模式组头的图标/文案对齐,
 * 以及置顶分区里对话项与其它对话项的左沿对齐
 *   - 图钉图标与组头文件夹(闪电)图标同一尺寸(15px)、同一左沿;
 *   - 「置顶」文案与组标题文案同一左沿;
 *   - 图标与文案在同一条水平中线上;
 *   - 分组模式:置顶对话项与组内对话项标题左沿一致(置顶项也要吃 pl-[20px] 缩进);
 *   - 列表模式:置顶对话项与时间分组里的对话项标题左沿一致(都是 pl-2)。
 *
 * 为什么需要它:这套对齐靠的是 px-0.5 / 15px 图标槽 / gap-1.5 三处数值互相咬合,
 * 而且图钉图标声明尺寸是 13px(给对话项悬停按钮用),标头处靠 class 放大到 15px ——
 * 任何一处改动都只在界面上看得出来,所以用计算后的 getBoundingClientRect 兜住。
 *
 * 隔离手段同 e2e-sidebar-group-sort-fold.mjs:APPDATA 指到临时目录,读数经 FELIX_SELFTEST_JS
 * 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify.exe
 *   node scripts/e2e-sidebar-header-align.mjs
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
const log = (m) => console.log(m);

/** 预置数据:一个项目组(projA)+ 两条置顶对话(置顶的不进分组) */
const BASE = Date.now() - 7 * 24 * 3600 * 1000;
const WS_A = 'C:\\seed\\projA';
const seedConvs = [
  { id: `id-${BASE + 9 * 60000}-p1`, title: '置顶一', workspace: WS_A, pinned: true, updatedAt: BASE + 9 * 60000 },
  { id: `id-${BASE + 10 * 60000}-p2`, title: '置顶二', workspace: WS_A, pinned: true, updatedAt: BASE + 10 * 60000 },
  { id: `id-${BASE + 60000}-a1`, title: '甲一', workspace: WS_A, updatedAt: BASE + 60000 },
  { id: `id-${BASE + 120000}-a2`, title: '甲二', workspace: WS_A, updatedAt: BASE + 120000 },
].map((c) => ({
  id: c.id,
  title: c.title,
  group: '更早',
  time: '10:00',
  summary: c.title,
  messages: [],
  workspace: c.workspace,
  pinned: c.pinned || false,
  updatedAt: c.updatedAt,
}));

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const rect = (el) => (el ? el.getBoundingClientRect() : null);
  const box = (r) => (r ? { left: +r.left.toFixed(2), top: +r.top.toFixed(2), w: +r.width.toFixed(2), h: +r.height.toFixed(2), cy: +(r.top + r.height / 2).toFixed(2) } : null);

  for (let i = 0; i < 60; i++) {
    if (document.querySelector('[data-header="pinned"]') && document.querySelector('.hdr-btn')) break;
    await sleep(100);
  }
  await sleep(400);

  const pinned = document.querySelector('[data-header="pinned"]');
  const hdr = document.querySelector('.hdr-btn');
  const snap = {
    pinnedIcon: box(rect(pinned?.querySelector('svg'))),
    pinnedText: box(rect(pinned?.querySelector('span:last-child'))),
    groupIcon: box(rect(hdr?.querySelector('.hdr-folder'))),
    groupText: box(rect(hdr?.querySelector('span.truncate'))),
  };
  LOG('align=' + JSON.stringify(snap));

  // 对话项左沿:置顶区的对话项必须与该模式下其它对话项同一条竖线
  const itemByTitle = (t) =>
    [...document.querySelectorAll('.conv-item')].find((el) => (el.querySelector('.conv-title')?.textContent || '').includes(t));
  const itemLeft = (t) => {
    const el = itemByTitle(t);
    if (!el) return null;
    const title = el.querySelector('.conv-title');
    return { card: box(rect(el)), title: box(rect(title)), pl: getComputedStyle(el).paddingLeft };
  };
  const readItems = (label) => {
    const s = { mode: label, pinnedItem: itemLeft('置顶一'), groupItem: itemLeft('甲一') };
    LOG('items-' + label + '=' + JSON.stringify(s));
  };
  readItems('group');

  // 切到列表模式再看一遍(置顶项与时间分组项必须同样对齐)
  const toggle = document.querySelector('button[aria-label="切换为列表模式"]');
  if (toggle) {
    toggle.click();
    await sleep(500);
    readItems('list');
  } else {
    LOG('items-list=' + JSON.stringify({ error: '没找到模式切换按钮' }));
  }
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-sidebar-align-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
  await mkdir(path.join(felixDir, 'conversations'), { recursive: true });
  await writeFile(
    path.join(felixDir, 'uistate', 'seed.json'),
    JSON.stringify({ key: 'wrc-chat-index-v1', value: JSON.stringify({ conversations: seedConvs, activeId: null }) })
  );

  const api = createServer((req, res) => res.writeHead(404).end());
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `http://127.0.0.1:${api.address().port}/v1`,
        apiKey: 'test-key',
        defaultModel: 'deepseek-flash',
        models: ['deepseek-flash'],
        theme: 'dark',
        startMode: 'new',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));

  exe = spawn(exePath, [], {
    cwd: root,
    env: {
      ...process.env,
      APPDATA: appData,
      FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(sink.address().port)),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const deadline = Date.now() + 120000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(500);
  await sleep(500);

  const raw = (pageLog.find((l) => l.startsWith('align=')) || '').slice('align='.length).trim();
  let snap = null;
  try {
    snap = raw ? JSON.parse(raw) : null;
  } catch {
    snap = null;
  }

  if (!snap) failures.push('没读到标头度量(置顶分区或组头没渲染出来?)');
  else {
    const { pinnedIcon, pinnedText, groupIcon, groupText } = snap;
    if (!pinnedIcon || !pinnedText) failures.push('置顶标头缺少图标或文案节点');
    if (!groupIcon || !groupText) failures.push('分组组头缺少图标或文案节点');
    if (pinnedIcon && groupIcon) {
      if (Math.abs(pinnedIcon.w - groupIcon.w) > 0.5) {
        failures.push(`图标尺寸不一致:置顶 ${pinnedIcon.w}px vs 组头 ${groupIcon.w}px`);
      }
      if (Math.abs(pinnedIcon.left - groupIcon.left) > 0.5) {
        failures.push(`图标左沿不一致:置顶 ${pinnedIcon.left} vs 组头 ${groupIcon.left}`);
      }
      if (Math.abs(pinnedIcon.h - groupIcon.h) > 0.5) {
        failures.push(`图标高度不一致:置顶 ${pinnedIcon.h}px vs 组头 ${groupIcon.h}px`);
      }
    }
    if (pinnedText && groupText && Math.abs(pinnedText.left - groupText.left) > 0.5) {
      failures.push(`文案左沿不一致:置顶 ${pinnedText.left} vs 组头 ${groupText.left}`);
    }
    if (pinnedIcon && pinnedText && Math.abs(pinnedIcon.cy - pinnedText.cy) > 1) {
      failures.push(`图标与文案不在同一中线:图标中心 ${pinnedIcon.cy} vs 文案中心 ${pinnedText.cy}`);
    }
  }

  /* 对话项左沿:置顶区与其它对话项必须落在同一条竖线上(用户在分组模式发现差 12px) */
  for (const mode of ['group', 'list']) {
    const raw = (pageLog.find((l) => l.startsWith(`items-${mode}=`)) || '').slice(`items-${mode}=`.length).trim();
    let s = null;
    try {
      s = raw ? JSON.parse(raw) : null;
    } catch {
      s = null;
    }
    if (!s) {
      failures.push(`[${mode}] 没读到对话项度量`);
      continue;
    }
    if (s.error) {
      failures.push(`[${mode}] ${s.error}`);
      continue;
    }
    if (!s.pinnedItem || !s.groupItem) {
      failures.push(`[${mode}] 置顶项或普通对话项没渲染出来`);
      continue;
    }
    if (Math.abs(s.pinnedItem.title.left - s.groupItem.title.left) > 0.5) {
      failures.push(
        `[${mode}] 置顶项与普通对话项标题左沿不一致:置顶 ${s.pinnedItem.title.left} vs 普通 ${s.groupItem.title.left}` +
          `(padding-left 分别为 ${s.pinnedItem.pl} / ${s.groupItem.pl})`
      );
    }
    if (Math.abs(s.pinnedItem.card.left - s.groupItem.card.left) > 0.5) {
      failures.push(
        `[${mode}] 置顶项与普通对话项卡片左沿不一致:置顶 ${s.pinnedItem.card.left} vs 普通 ${s.groupItem.card.left}`
      );
    }
  }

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
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
