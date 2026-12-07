/**
 * 端到端验证:历史栏「分组模式」的两项行为
 *   ① 组内对话按最后活动时间倒序(最近活动的在最上),组之间按各自最新那条对话的时刻排;
 *   ② 组内超过 5 个对话时只展示前 5 个,其余折叠成一行「展开剩下的 N 个对话」;
 *      点击后全部展开且不再显示「收起」;只有把整组收起再张开才重新折叠。
 *
 * 为什么需要它:排序键来自 updatedAt(启动时按对话快照时刻回填,发消息时刷新),
 * 折叠状态是组件内的临时状态 —— 两者都只有把界面跑起来看 DOM 顺序才能证明,
 * 单测覆盖不到。这里预置两份索引(两 个「项目」、共 9 个对话)一次性验证。
 *
 * 隔离手段同 e2e-sidebar-elapsed.mjs:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS
 * 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-sidebar-group-sort-fold.mjs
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

/** 预置数据:两个工作区,projA 有 7 个对话(验证折叠),projB 有 2 个(且最新一条比 projA 新)。
 *  updatedAt 用固定基准时间前后铺开,**刻意让数组顺序与时间顺序相反**——
 *  如果只按数组次序渲染,断言会立刻失败。 */
const BASE = Date.now() - 7 * 24 * 3600 * 1000;
const WS_A = 'C:\\seed\\projA';
const WS_B = 'C:\\seed\\projB';
const groupA = [1, 2, 3, 4, 5, 6, 7].map((n) => ({
  id: `id-${BASE + n * 60000}-a${n}`,
  title: `甲${n}`,
  workspace: WS_A,
  updatedAt: BASE + n * 60000,
}));
const groupB = [
  { id: `id-${BASE + 900 * 60000}-b1`, title: '乙一', workspace: WS_B, updatedAt: BASE + 900 * 60000 },
  { id: `id-${BASE + 950 * 60000}-b2`, title: '乙二', workspace: WS_B, updatedAt: BASE + 950 * 60000 },
];
/** 索引里倒着放(旧的在前),排序必须靠 updatedAt 而不是数组位置 */
const seedConvs = [...groupB, ...[...groupA].reverse()].map((c) => ({
  id: c.id,
  title: c.title,
  group: '更早',
  time: hhmm(new Date(c.updatedAt)),
  summary: c.title,
  messages: [],
  workspace: c.workspace,
  updatedAt: c.updatedAt,
}));

const EXPECT_FOLDED = ['甲7', '甲6', '甲5', '甲4', '甲3'];
const EXPECT_ALL = ['甲7', '甲6', '甲5', '甲4', '甲3', '甲2', '甲1'];

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  /** 分组快照:每个含组头的容器 → 组标题 / 组内对话标题(按渲染顺序)/ 「展开」按钮文案 */
  const snap = () =>
    [...document.querySelectorAll('nav > div')]
      .filter((d) => d.querySelector('.hdr-btn'))
      .map((d) => ({
        title: (d.querySelector('.hdr-btn span.truncate')?.innerText || '').trim(),
        items: [...d.querySelectorAll('.conv-item .conv-title')].map((e) => e.innerText.trim()),
        more: (d.querySelector('.conv-more')?.innerText || '').trim(),
      }));

  /* 等索引恢复:至少出现两个组头 */
  for (let i = 0; i < 60; i++) {
    if (snap().length >= 2) break;
    await sleep(100);
  }
  await sleep(400);
  LOG('initial=' + JSON.stringify(snap()));

  const hdrs = () => [...document.querySelectorAll('.hdr-btn')];
  /* 收起再张开第一组(临时/项目组都在列表里,这里固定取组下标 1 = projA) */
  const toggle = async (idx) => {
    if (!hdrs()[idx]) { LOG('no hdr ' + idx); return; }
    hdrs()[idx].click();
    await sleep(350);
  };

  /* ① 展开 projA 的「展开剩下的 N 个对话」 */
  const moreBtn = document.querySelectorAll('.conv-more')[0];
  if (!moreBtn) LOG('no conv-more');
  else {
    moreBtn.click();
    await sleep(400);
  }
  LOG('expanded=' + JSON.stringify(snap()));

  /* ② 收起 projA 再张开 → 折叠效果复位 */
  await toggle(1); // 收起
  LOG('collapsed=' + JSON.stringify(snap()));
  await toggle(1); // 张开
  await sleep(200);
  LOG('refolded=' + JSON.stringify(snap()));

  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-sidebar-group-'));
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

  const deadline = Date.now() + 120000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(500);
  await sleep(800);

  const line = (pfx) => pageLog.find((l) => l.startsWith(pfx)) || '';
  const parse = (pfx) => {
    const raw = line(pfx).slice(pfx.length).trim();
    try {
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  };
  const initial = parse('initial=');
  const expanded = parse('expanded=');
  const refolded = parse('refolded=');

  /* ① 组顺序:projB 最新一条更晚 → 排在 projA 前面 */
  if (!initial) failures.push('启动后没读到分组快照(索引恢复失败?)');
  else if (initial.length !== 2) failures.push(`应有 2 个项目组,实际 ${initial.length} 个`);
  else {
    if (initial[0].title !== 'projB') failures.push(`组顺序应按最新活动时间排,首组应为 projB,实际 ${initial[0].title}`);
    const a = initial.find((g) => g.title === 'projA');
    const b = initial.find((g) => g.title === 'projB');
    if (!a || !b) failures.push('缺少 projA / projB 组');
    else {
      /* ② 组内排序:时间倒序(与数组次序相反) */
      if (JSON.stringify(b.items) !== JSON.stringify(['乙二', '乙一'])) {
        failures.push(`projB 组内应按时间倒序为 乙二→乙一,实际 ${b.items.join('→')}`);
      }
      /* ③ 折叠:只展示前 5 个 + 「展开剩下的 2 个对话」 */
      if (JSON.stringify(a.items) !== JSON.stringify(EXPECT_FOLDED)) {
        failures.push(`projA 折叠时应只显示 ${EXPECT_FOLDED.join('→')},实际 ${a.items.join('→')}`);
      }
      if (!a.more.includes('展开剩下的 2 个对话')) {
        failures.push(`projA 应显示「展开剩下的 2 个对话」,实际「${a.more}」`);
      }
      if (b.more) failures.push(`projB 只有 2 个对话,不应出现展开按钮(实际「${b.more}」)`);
    }
  }

  /* ④ 点展开:全部 7 个,且不再有「收起」类按钮 */
  if (!expanded) failures.push('点击展开后没读到分组快照');
  else {
    const a = expanded.find((g) => g.title === 'projA');
    if (!a) failures.push('展开后找不到 projA 组');
    else {
      if (JSON.stringify(a.items) !== JSON.stringify(EXPECT_ALL)) {
        failures.push(`展开后应显示全部 7 个(甲7→甲1),实际 ${a.items.join('→')}`);
      }
      if (a.more) failures.push(`展开后不应再出现收起/展开按钮(实际「${a.more}」)`);
    }
  }

  /* ⑤ 整组收起再张开:折叠效果复位 */
  if (!refolded) failures.push('收起再张开后没读到分组快照');
  else {
    const a = refolded.find((g) => g.title === 'projA');
    if (!a) failures.push('收起再张开后找不到 projA 组');
    else {
      if (JSON.stringify(a.items) !== JSON.stringify(EXPECT_FOLDED)) {
        failures.push(`整组收起再张开后应重新折叠成 5 个,实际 ${a.items.join('→')}`);
      }
      if (!a.more.includes('展开剩下的 2 个对话')) failures.push('整组收起再张开后应重新出现展开按钮');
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
