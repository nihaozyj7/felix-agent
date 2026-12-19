/**
 * 端到端验证:设置项「保留空分组」(keepEmptyGroups)
 *   ① 开启时:项目组的最后一个对话被删除后,组不消失(变成空分组:默认折叠、无占位文案、
 *      有「移除分组」按钮但平时 opacity 0);
 *   ①b 删空后没点「移除分组」直接重启,空分组仍保留 —— 盯的是启动时序:settings 初始值是
 *      默认 keepEmptyGroups=false,GetConfig 异步回来才变 true;在那之前若照 false 清空
 *      keptGroups,会把刚从 uistate 读回的空分组抹掉并写盘(重启后分组消失);
 *   ② 点开空分组仍是空的(不出现占位文案);
 *   ③ 空分组组头的「新建对话」按组头路径新建对话(组里没有对话可当复用来源,走 ReuseWorkspacePath),
 *      新建后空分组变回正常组(移除按钮与占位提示消失);
 *   ④ 空分组组头的「移除分组」按钮能把组删掉(脚本直接触发 click,不校验 hover 显隐语义之外的交互);
 *   ⑤ 重启后「已移除的空分组」不再出现(移除立刻落盘,uistate 里没有残留);
 *   ⑥ 临时对话(工作区在 %AppData%\Felix\workspace 下)不会在启动时被误判成「被删空的项目组」
 *      记进空分组 —— 启动时先是只有对话索引、临时工作区根目录后到,root 未知时临时对话
 *      会被当成项目组,root 一到它们集体消失,曾被误当成「组被删空」。
 *
 * 为什么需要它:「组被删空 → 记成空分组 → 用路径新建对话 → 手动移除 → 重启仍在」整条链条跨
 * 组件(激活/加载)、uistate 持久化、Go 的工作区登记与删除探测,只有把界面跑起来
 * 看 DOM 才证明得了,单测覆盖不到。
 *
 * 隔离手段同 e2e-sidebar-group-sort-fold.mjs:APPDATA 指到临时目录,界面操作经
 * FELIX_SELFTEST_JS 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe;Windows 上产物必须带 .exe 后缀,否则 Node spawn 直接 ENOENT):
 *   wails build -o felix-verify.exe
 *   node scripts/e2e-sidebar-keep-empty-group.mjs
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
const hhmm = (d) => `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;

/** 预置数据:keepEmptyA 只有 1 个对话(它一删组就被删空,验证空分组保留),
 *  keepEmptyB 有 2 个对话(验证普通组不受影响),另有一个临时对话(工作区在临时工作区根目录下,
 *  验证它不会被记成空分组) */
const BASE = Date.now() - 3 * 24 * 3600 * 1000;
const WS_A = 'C:\\seed\\keepEmptyA';
const WS_B = 'C:\\seed\\keepEmptyB';
const TEMP_ID = `id-${BASE + 240000}-t1`;

/** 注入脚本公共部分:日志上报 / 分组快照 / 按组名找容器 */
const jsShared = `
  const LOG = (m) => { try { fetch('http://127.0.0.1:PORT/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  /** 分组快照:每个含组头的容器 → 组标题 / 组内对话标题 / 是否有「移除分组」按钮 /
   *  移除按钮的透明度(平时应为 0,除非鼠标悬浮)/ 是否折叠 / 是否出现已被删掉的占位文案 */
  const snap = () =>
    [...document.querySelectorAll('nav > div')]
      .filter((d) => d.querySelector('.hdr-btn'))
      .map((d) => {
        const del = d.querySelector('.hdr-del');
        return {
          title: (d.querySelector('.hdr-btn span.truncate')?.innerText || '').trim(),
          items: [...d.querySelectorAll('.conv-item .conv-title')].map((e) => e.innerText.trim()),
          del: !!del,
          delOpacity: del ? getComputedStyle(del).opacity : null,
          expanded: d.querySelector('.hdr-btn')?.getAttribute('aria-expanded'),
          empty: !!d.querySelector('.conv-empty'),
        };
      });
  const groupDiv = (name) =>
    [...document.querySelectorAll('nav > div')].find(
      (d) => d.querySelector('.hdr-btn') && (d.querySelector('.hdr-btn span.truncate')?.innerText || '').trim() === name
    );
`;

/** 第一次启动:① 删掉 keepEmptyA 唯一的对话 → 组应保留为空分组 */
const jsPhaseOne = `
  for (let i = 0; i < 60; i++) {
    if (snap().length >= 3) break;
    await sleep(100);
  }
  await sleep(600);
  LOG('initial=' + JSON.stringify(snap()));

  /* ① 删掉 keepEmptyA 唯一的对话 → 组应保留为空分组(默认折叠,无占位文案) */
  groupDiv('keepEmptyA')?.querySelector('.conv-act-danger')?.click();
  await sleep(900);
  LOG('afterDelete=' + JSON.stringify(snap()));

  LOG('done');
`;

/** 第二次启动(重启):① 之后没有点「移除分组」→ 空分组必须还在。
 *  这条盯的是启动时序 bug:settings 初始值是默认 keepEmptyGroups=false,GetConfig 异步
 *  回来才变 true;若在那之前按 false 清空 keptGroups,重启后空分组就凭空消失了。 */
const jsRestartKeep = `
  for (let i = 0; i < 60; i++) {
    if (snap().length >= 3) break;
    await sleep(100);
  }
  await sleep(900);
  LOG('afterRestartKeep=' + JSON.stringify(snap()));
  LOG('done');
`;

/** 第三次启动:②③④ 展开空分组 / 空分组下新建 / 再删空 / 移除分组 */
const jsPhaseTwo = `
  for (let i = 0; i < 60; i++) {
    if (snap().length >= 3) break;
    await sleep(100);
  }
  await sleep(600);

  /* ② 点组头展开空分组 → 展开后同样是空的,不显示占位文案 */
  groupDiv('keepEmptyA')?.querySelector('.hdr-btn')?.click();
  await sleep(400);
  LOG('afterExpand=' + JSON.stringify(snap()));

  /* ③ 空分组组头的「新建对话」→ 组里重新有对话,移除按钮消失 */
  groupDiv('keepEmptyA')?.querySelector('.hdr-new')?.click();
  await sleep(1200);
  LOG('afterNew=' + JSON.stringify(snap()));

  /* ④ 再删空一次 → 点「移除分组」(平时 opacity 0,脚本直接触发 click)→ 组彻底消失 */
  groupDiv('keepEmptyA')?.querySelector('.conv-act-danger')?.click();
  await sleep(900);
  LOG('afterDelete2=' + JSON.stringify(snap()));
  groupDiv('keepEmptyA')?.querySelector('.hdr-del')?.click();
  await sleep(600);
  LOG('afterRemove=' + JSON.stringify(snap()));

  LOG('done');
`;

/** 第四次启动(重启):⑤⑥ 只取快照 */
const jsPhaseThree = `
  for (let i = 0; i < 60; i++) {
    if (snap().length >= 2) break;
    await sleep(100);
  }
  await sleep(900);
  LOG('restart=' + JSON.stringify(snap()));
  LOG('done');
`;

const makeInject = (body, port) => `(async () => {\n${jsShared.replace('PORT', String(port))}\n${body}\n})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-keep-empty-'));
const felixDir = path.join(appData, 'Felix');
const pageLog = [];
let exe = null;

/** 起一次 exe,跑注入脚本到打完 'done',再杀掉进程树;返回本次的页面日志 */
const runExe = async (body, port) => {
  pageLog.length = 0;
  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: makeInject(body, port) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));
  const deadline = Date.now() + 120000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(500);
  await sleep(800);
  try {
    spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    /* ignore */
  }
  exe = null;
  await sleep(1000);
  return pageLog.slice();
};

try {
  await mkdir(felixDir, { recursive: true });
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
  await mkdir(path.join(felixDir, 'conversations'), { recursive: true });

  const tempWs = path.join(felixDir, 'workspace', TEMP_ID);
  await mkdir(tempWs, { recursive: true });
  const seed = [
    { id: `id-${BASE + 60000}-a1`, title: '甲1', workspace: WS_A, updatedAt: BASE + 60000 },
    { id: `id-${BASE + 120000}-b1`, title: '乙一', workspace: WS_B, updatedAt: BASE + 120000 },
    { id: `id-${BASE + 180000}-b2`, title: '乙二', workspace: WS_B, updatedAt: BASE + 180000 },
    { id: TEMP_ID, title: '临时一', workspace: tempWs, updatedAt: BASE + 240000 },
  ];
  const seedConvs = seed.map((c) => ({
    id: c.id,
    title: c.title,
    group: '更早',
    time: hhmm(new Date(c.updatedAt)),
    summary: c.title,
    messages: [],
    workspace: c.workspace,
    updatedAt: c.updatedAt,
  }));
  await writeFile(
    path.join(felixDir, 'uistate', 'seed.json'),
    JSON.stringify({ key: 'wrc-chat-index-v1', value: JSON.stringify({ conversations: seedConvs, activeId: null }) })
  );

  /* 假 OpenAI(本脚本不发请求,但设置里要有模型,启动才不提示未配置 key) */
  const api = createServer((req, res) => {
    res.writeHead(404).end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const baseUrl = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${baseUrl}/v1`,
        apiKey: 'test-key',
        defaultModel: 'deepseek-flash',
        models: ['deepseek-flash'],
        theme: 'dark',
        startMode: 'new',
        keepEmptyGroups: true,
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
  const port = sink.address().port;

  const parseFrom = (lines, pfx) => {
    const line = lines.find((l) => l.startsWith(pfx)) || '';
    const raw = line.slice(pfx.length).trim();
    try {
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  };
  const titles = (list) => (list || []).map((g) => g.title).sort();
  const find = (list, name) => (list || []).find((g) => g.title === name);

  const first = await runExe(jsPhaseOne, port);
  const initial = parseFrom(first, 'initial=');
  const afterDelete = parseFrom(first, 'afterDelete=');

  /* ① 之后不点「移除分组」直接重启 → 空分组必须还在(启动时序 bug 回归:settings 默认
   *  值 false 曾把刚从 uistate 读回的 keptGroups 清空并写盘,重启后空分组消失) */
  const keepRun = await runExe(jsRestartKeep, port);
  const afterRestartKeep = parseFrom(keepRun, 'afterRestartKeep=');

  const second = await runExe(jsPhaseTwo, port);
  const afterExpand = parseFrom(second, 'afterExpand=');
  const afterNew = parseFrom(second, 'afterNew=');
  const afterDelete2 = parseFrom(second, 'afterDelete2=');
  const afterRemove = parseFrom(second, 'afterRemove=');

  /* ① 初始:临时对话组 + 两个项目组,都没有移除按钮 / 占位文案;
   *  临时对话不得被误记成空分组(否则会多出一个以对话 id 为标题的空组) */
  if (!initial) failures.push('启动后没读到分组快照');
  else {
    const want = ['keepEmptyA', 'keepEmptyB', '临时对话'];
    if (JSON.stringify(titles(initial)) !== JSON.stringify(want)) {
      failures.push(`启动后应只有 3 个分组(${want.join(',')}),实际 ${JSON.stringify(titles(initial))}`);
    }
    if (initial.some((g) => g.del || g.empty)) failures.push(`有对话的组不该出现移除按钮/占位文案:${JSON.stringify(initial)}`);
    const t = find(initial, '临时对话');
    if (!t || t.items.length !== 1) failures.push(`临时对话组应有 1 条对话,实际 ${JSON.stringify(t)}`);
  }

  /* ①b 删空后没点「移除分组」、直接重启 → 空分组仍在(默认折叠,有移除按钮) */
  if (!afterRestartKeep) failures.push('删空后重启没读到分组快照');
  else {
    const a = find(afterRestartKeep, 'keepEmptyA');
    if (!a) {
      failures.push(
        `删空后不点移除、重启后空分组应保留,实际分组:${afterRestartKeep.map((g) => g.title).join(',')}`
      );
    } else {
      if (a.items.length !== 0) failures.push(`重启后的空分组不该有对话,实际 ${JSON.stringify(a.items)}`);
      if (!a.del) failures.push('重启后的空分组应有「移除分组」按钮(.hdr-del)');
      if (a.expanded !== 'false') failures.push(`重启后空分组应默认折叠,实际 aria-expanded=${a.expanded}`);
    }
    const t = find(afterRestartKeep, '临时对话');
    if (!t || t.items.length !== 1) failures.push(`重启后临时对话组应有 1 条对话,实际 ${JSON.stringify(t)}`);
  }

  /* ② 删空后 projA 组仍在,且是空分组(0 条对话 + 移除按钮,默认折叠且不显示占位文案) */
  if (!afterDelete) failures.push('删除后没读到分组快照');
  else {
    const a = find(afterDelete, 'keepEmptyA');
    if (!a) failures.push(`组被删空后应保留(keepEmptyGroups=true),实际分组:${afterDelete.map((g) => g.title).join(',')}`);
    else {
      if (a.items.length !== 0) failures.push(`空分组不该有对话,实际 ${a.items.join(',')}`);
      if (!a.del) failures.push('空分组应有「移除分组」按钮(.hdr-del)');
      if (a.delOpacity !== '0') failures.push(`「移除分组」按钮平时应隐藏(opacity 0),实际 ${a.delOpacity}`);
      if (a.expanded !== 'false') failures.push(`空分组应默认折叠,实际 aria-expanded=${a.expanded}`);
      if (a.empty) failures.push('空分组不应显示占位文案(.conv-empty)');
    }
    const b = find(afterDelete, 'keepEmptyB');
    if (!b || b.items.length !== 2) failures.push(`keepEmptyB 不应受影响,实际 ${JSON.stringify(b)}`);
    if (b && (b.del || b.empty)) failures.push('keepEmptyB 有对话,不该出现移除按钮/占位文案');
  }

  /* ③ 点开空分组:展开后仍是空的,依然不显示占位文案 */
  if (!afterExpand) failures.push('展开空分组后没读到分组快照');
  else {
    const a = find(afterExpand, 'keepEmptyA');
    if (!a) failures.push('展开空分组后组应仍在');
    else {
      if (a.expanded !== 'true') failures.push(`点组头后空分组应展开,实际 aria-expanded=${a.expanded}`);
      if (a.items.length !== 0) failures.push(`展开空分组不该冒出对话,实际 ${JSON.stringify(a.items)}`);
      if (a.empty) failures.push('空分组展开后也不应显示占位文案(.conv-empty)');
      if (!a.del) failures.push('空分组应仍有「移除分组」按钮');
    }
  }

  /* ④ 空分组下新建:组里重新有 1 条对话,移除按钮与占位文案消失 */
  if (!afterNew) failures.push('新建对话后没读到分组快照');
  else {
    const a = find(afterNew, 'keepEmptyA');
    if (!a) failures.push('在空分组下新建对话后,组应正常存在');
    else {
      if (a.items.length !== 1) failures.push(`空分组下新建后应有 1 条对话,实际 ${JSON.stringify(a.items)}`);
      if (a.del) failures.push('组里已有对话,不应再显示移除按钮');
      if (a.empty) failures.push('组里已有对话,不应显示占位文案');
      if (a.expanded !== 'true') failures.push(`新建对话后组应展开,实际 aria-expanded=${a.expanded}`);
    }
  }

  /* ⑤ 再删空 → 移除分组按钮生效,组消失 */
  if (!afterDelete2) failures.push('二次删除后没读到分组快照');
  else {
    const a = find(afterDelete2, 'keepEmptyA');
    if (!a || !a.del) failures.push(`二次删空后应再次成为空分组:${JSON.stringify(afterDelete2)}`);
  }
  if (!afterRemove) failures.push('移除分组后没读到分组快照');
  else {
    if (find(afterRemove, 'keepEmptyA')) failures.push('点「移除分组」后该组应消失');
    const want = ['keepEmptyB', '临时对话'];
    if (JSON.stringify(titles(afterRemove)) !== JSON.stringify(want)) {
      failures.push(`移除分组后应只剩 ${want.join(',')},实际 ${JSON.stringify(titles(afterRemove))}`);
    }
  }

  /* ⑥ 重启:已移除的空分组不得再出现,临时对话也不得变成空分组 */
  const last = await runExe(jsPhaseThree, port);
  const restart = parseFrom(last, 'restart=');
  if (!restart) failures.push('重启后没读到分组快照');
  else {
    const want = ['keepEmptyB', '临时对话'];
    if (JSON.stringify(titles(restart)) !== JSON.stringify(want)) {
      failures.push(`重启后应只有 ${want.join(',')}(移除的空分组不得回来),实际 ${JSON.stringify(titles(restart))}`);
    }
    const b = find(restart, 'keepEmptyB');
    if (!b || b.items.length !== 2) failures.push(`重启后 keepEmptyB 应有 2 条对话,实际 ${JSON.stringify(b)}`);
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
