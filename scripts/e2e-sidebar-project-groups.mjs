/**
 * 端到端验证:历史栏「分组模式」项目分区的两件事。
 *
 * 1) 折叠上限:展开态的项目分区最多列 5 个对话,其余折成一行「展开其余 N 个」,点开可再收起;
 *    当前选中的对话若藏在折叠区里,该组自动全展开(否则用户找不到自己在看哪个对话)。
 * 2) 重排动画:新建一个对话会让它所属项目整体跳到最前,这一步必须是平滑位移(FLIP)
 *    而不是瞬跳——采样组元素的 transform 帧,证明过渡真的在跑。
 *
 * 隔离手段同其它 e2e 脚本:APPDATA 指到临时目录、界面操作经 FELIX_SELFTEST_JS 注入。
 * 对话索引直接预置进 uistate(wrc-chat-index-v1),workspace/index.json 也要预置,
 * 否则「在项目里新建对话」找不到源对话的工作区、只能新建默认工作区(会跑到「临时对话」组)。
 *
 * 用法(需要先构建 exe,且文件名带 .exe):
 *   wails build -o felix-verify   → 改名为 build/bin/felix-verify.exe
 *   node scripts/e2e-sidebar-project-groups.mjs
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

const MODEL = 'deepseek-flash';
const INDEX_KEY = 'wrc-chat-index-v1';
/** 项目分区展开态的上限(与 Sidebar.vue 的 GROUP_PREVIEW_LIMIT 保持一致) */
const LIMIT = 5;
/** projA 里的对话条数(用来验证「折叠了多少个」) */
const A_COUNT = 7;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

/** 与 Go 端 crc32.ChecksumIEEE 同算法:uistate 文件名 = 净化 key + '_' + crc32(hex) */
const crc32hex = (str) => {
  const buf = Buffer.from(str, 'utf8');
  let crc = 0xffffffff;
  for (const b of buf) {
    crc ^= b;
    for (let k = 0; k < 8; k++) crc = crc & 1 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1;
  }
  return ((crc ^ 0xffffffff) >>> 0).toString(16).padStart(8, '0');
};

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const groups = () => Array.from(document.querySelectorAll('.proj-list > div'));
  const titleOf = (g) => ((g.querySelector('.hdr-btn') || {}).innerText || '').trim();
  const titles = () => groups().map(titleOf);
  const find = (t) => groups().find((g) => titleOf(g) === t) || null;
  const items = (g) => Array.from(g.querySelectorAll('.conv-item'));
  /** 组内「展开其余 N 个 / 收起」小行(没有则 null) */
  const foldBtn = (g) =>
    Array.from(g.querySelectorAll('button')).find((b) => /展开其余|收起/.test((b.innerText || '').trim())) || null;
  const state = (g) => items(g).length + '|' + (foldBtn(g) ? foldBtn(g).innerText.trim() : 'none');

  await sleep(2600);
  LOG('order0=' + JSON.stringify(titles()));
  const A = find('projA');
  if (!A) { LOG('missing groups:' + JSON.stringify(titles())); LOG('done'); return; }

  /* ① 默认(没有选中折叠区里的对话):只列 5 条 + 展开行 */
  LOG('a0=' + state(A));

  /* ② 手动展开:7 条 + 收起 */
  foldBtn(A)?.click();
  await sleep(400);
  LOG('a1=' + state(A));

  /* ③ 点开折叠区里的那条(组内最旧)→ 仍 7 条 + 收起(手动展开还生效) */
  items(A)[items(A).length - 1]?.click();
  await sleep(400);
  LOG('a2=' + state(A));

  /* ④ 再点收起:选中的对话还在折叠区,应保持全展开,且不再给「收起」 */
  foldBtn(A)?.click();
  await sleep(400);
  LOG('a3=' + state(A));

  /* ⑤ 换成组内第一条(移出折叠区)→ 收回 5 条 + 展开行 */
  items(A)[0]?.click();
  await sleep(400);
  LOG('a4=' + state(A));

  /* ⑥ 在 projC 里新建对话 → 该组跳到最前:采样 projA 组的 transform 帧(FLIP)与
        projC 组内新对话项的 opacity(淡入) */
  const C = find('projC');
  const newBtn = C && C.querySelector('button[aria-label*="新建对话"]');
  if (!newBtn) { LOG('no new button in projC'); LOG('done'); return; }
  const before = find('projA');
  const beforeTop = before ? Math.round(before.getBoundingClientRect().top) : null;
  newBtn.click();
  const frames = [];
  const t0 = performance.now();
  await new Promise((res) => {
    const step = () => {
      const g = find('projA');
      const c = find('projC');
      if (g && c) {
        const minOpacity = items(c).reduce((m, el) => Math.min(m, parseFloat(getComputedStyle(el).opacity)), 1);
        frames.push({
          t: Math.round(performance.now() - t0),
          top: Math.round(g.getBoundingClientRect().top),
          tf: getComputedStyle(g).transform,
          op: Number(minOpacity.toFixed(2)),
        });
      }
      if (performance.now() - t0 < 600) requestAnimationFrame(step);
      else res();
    };
    requestAnimationFrame(step);
  });
  await sleep(300);
  LOG('beforeTop=' + beforeTop);
  LOG('flip=' + JSON.stringify(frames));
  LOG('order1=' + JSON.stringify(titles()));
  LOG('cCount=' + (find('projC') ? items(find('projC')).length : -1));
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-groups-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

const conv = (id, title, ws) => ({
  id,
  title,
  group: '今天',
  time: '12:00',
  summary: '',
  messages: [],
  workspace: ws,
});

try {
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
  await mkdir(path.join(felixDir, 'workspace'), { recursive: true });
  const wsA = path.join(appData, 'ws', 'projA');
  const wsB = path.join(appData, 'ws', 'projB');
  const wsC = path.join(appData, 'ws', 'projC');
  for (const ws of [wsA, wsB, wsC]) await mkdir(ws, { recursive: true });

  /* 索引:projA 7 个(测 5 条上限)、projB/projC 各 1 个。
     activeId 留空:App 的 startMode 不在 Go 的 settings 结构里,恢复上次对话这条路径
     目前在真实运行中拿不到(既有问题,与本脚本无关),所以 R4 改成运行时点选来验证。 */
  const conversations = [
    ...Array.from({ length: A_COUNT }, (_, i) => conv(`c${i + 1}`, `A${i + 1} 号对话`, wsA)),
    conv('d1', 'B1 号对话', wsB),
    conv('e1', 'C1 号对话', wsC),
  ];
  await writeFile(
    path.join(felixDir, 'uistate', `${INDEX_KEY}_${crc32hex(INDEX_KEY)}.json`),
    JSON.stringify({ key: INDEX_KEY, value: JSON.stringify({ conversations, activeId: null }) })
  );
  /* 分组模式 */
  await writeFile(
    path.join(felixDir, 'uistate', `wrc-history-mode_${crc32hex('wrc-history-mode')}.json`),
    JSON.stringify({ key: 'wrc-history-mode', value: JSON.stringify('group') })
  );
  /* 工作区登记:后端 ReuseWorkspace 靠它找源对话的工作区,缺了就会新建默认工作区 */
  await writeFile(
    path.join(felixDir, 'workspace', 'index.json'),
    JSON.stringify({ workspaces: Object.fromEntries(conversations.map((c) => [c.id, c.workspace])) }, null, 2)
  );
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: 'http://127.0.0.1:9/v1',
        apiKey: 'test-key',
        defaultModel: MODEL,
        models: [MODEL],
        theme: 'dark',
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
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const deadline = Date.now() + 120000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(500);
  await sleep(800);
  sink.close();

  const line = (pfx) => (pageLog.find((l) => l.startsWith(pfx)) || '').slice(pfx.length).trim();
  const pair = (s) => {
    const [n, more] = s.split('|');
    return { count: Number(n), more: more || '' };
  };

  const order0 = JSON.parse(line('order0=') || '[]');
  const a0 = pair(line('a0='));
  const a1 = pair(line('a1='));
  const a2 = pair(line('a2='));
  const a3 = pair(line('a3='));
  const a4 = pair(line('a4='));
  const order1 = JSON.parse(line('order1=') || '[]');
  const frames = JSON.parse(line('flip=') || '[]');
  const beforeTop = Number(line('beforeTop='));
  const cCount = Number(line('cCount='));

  log(`\n初始顺序 ${order0.join(' > ')}`);
  log(`折叠 ${a0.count} 条(${a0.more}) → 展开 ${a1.count} 条(${a1.more}) → 点折叠区里的对话 ${a2.count} 条(${a2.more})`);
  log(`收起 ${a3.count} 条(${a3.more}) → 换成组内第一条 ${a4.count} 条(${a4.more})`);
  log(`新建后顺序 ${order1.join(' > ')};projA 顶部 ${beforeTop} → ${frames.at(-1)?.top}`);

  /* ① 默认折叠到 5 条 */
  if (a0.count !== LIMIT) failures.push(`项目分区默认应只列 ${LIMIT} 条,实际 ${a0.count}`);
  if (!/展开其余 2 个/.test(a0.more)) failures.push(`5 条之外应显示「展开其余 2 个」,实际「${a0.more}」`);
  /* ② 手动展开 → 全部 + 收起 */
  if (a1.count !== A_COUNT) failures.push(`展开后应显示 ${A_COUNT} 条,实际 ${a1.count}`);
  if (!/收起/.test(a1.more)) failures.push(`展开后应出现「收起」,实际「${a1.more}」`);
  /* ③ 选中折叠区里的对话后仍保持手动展开 */
  if (a2.count !== A_COUNT) failures.push(`手动展开期间选中折叠区里的对话不该收起,实际 ${a2.count}`);
  /* ④ 收起后,因选中项仍在折叠区 → 自动全展开,且不给「收起」 */
  if (a3.count !== A_COUNT) failures.push(`选中项在折叠区时该组应自动全展开,实际 ${a3.count}`);
  if (a3.more !== 'none') failures.push(`自动展开时不该显示展开/收起行,实际「${a3.more}」`);
  /* ⑤ 选中项移出折叠区 → 回到 5 条 */
  if (a4.count !== LIMIT) failures.push(`选中项移出折叠区后应收回 ${LIMIT} 条,实际 ${a4.count}`);

  /* ⑥ 排序:projC 新建后应排到最前,且位移是动画(transform 有中间帧) */
  if (order0.join(',') !== 'projA,projB,projC') failures.push(`初始顺序应为 projA,projB,projC,实际 ${order0.join(',')}`);
  if (order1[0] !== 'projC') failures.push(`在 projC 新建对话后它应排最前,实际 ${order1.join(',')}`);
  if (cCount !== 2) failures.push(`projC 新建后应有 2 条对话,实际 ${cCount}`);
  const moving = frames.filter((f) => /^matrix/.test(f.tf));
  if (!frames.length) failures.push('没采到任何帧,新建对话是否没触发重排?');
  else if (!moving.length) failures.push('projA 组重排时没有 transform 过渡(FLIP 动画未生效)');
  else {
    const tops = frames.map((f) => f.top);
    const last = tops[tops.length - 1];
    const mid = tops.filter((t) => t !== last && t !== beforeTop);
    if (!mid.length) failures.push(`projA 位移没有中间帧(瞬跳):${tops.join(' → ')}`);
  }
  const fading = frames.filter((f) => f.op < 0.99);
  if (!fading.length) failures.push('projC 组内新对话没有淡入(opacity 全程为 1)');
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
