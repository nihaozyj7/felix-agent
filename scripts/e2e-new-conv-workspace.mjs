/**
 * 端到端验证:新建对话是否落在预期工作区。
 *
 * 用户报的现象:分组模式下点「新建」,新对话总是出现在「临时对话」组里(工作区变成
 * %AppData%\Felix\workspace\<id>),而不是复用当时所在的项目工作区。
 *
 * 这里用隔离 APPDATA + 预置 index.json/uistate 造出「一个项目对话 + 一个临时对话」,
 * 再从页面内部点三个入口(输入区「新对话」、非临时组头「+」、临时组头「+」),
 * 读侧栏分组结构 + 后端 index.json 的双重证据。
 *
 * 外部键鼠事件进不了 WebView2(前台锁),所以经 FELIX_SELFTEST_JS 注入执行。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-new-conv-workspace.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile, rm } from 'node:fs/promises';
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
const log = (m) => console.log(m);
const failures = [];
const TEMP_GROUP = '临时对话';

/* crc32(IEEE):与 Go 端 uistate 文件名后缀同算法,用于预置 uistate 文件 */
const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();
function crc32(s) {
  let c = 0xffffffff;
  for (const x of Buffer.from(s, 'utf8')) c = CRC_TABLE[(c ^ x) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}
const safeName = (key) => key.replace(/[^A-Za-z0-9._-]/g, '_').replace(/^[._-]+|[._-]+$/g, '') || 'key';
const uiStateFile = (dir, key) =>
  path.join(dir, `${safeName(key).slice(0, 64)}_${crc32(key).toString(16).padStart(8, '0')}.json`);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  /** 分组模式下侧栏结构:每组标题 + 组内对话标题 */
  const groups = () => {
    const out = [];
    for (const btn of document.querySelectorAll('nav button')) {
      const sp = btn.querySelector('span.truncate');
      if (!sp) continue;
      const box = btn.parentElement && btn.parentElement.parentElement;
      if (!box) continue;
      const items = [...box.querySelectorAll('div[role="button"]')].map((e) => (e.innerText || '').split('\\n')[0].trim());
      out.push({ title: sp.textContent.trim(), items });
    }
    return out;
  };
  /** 某个组标题右侧的「新建」按钮 */
  const plusOf = (title) => {
    for (const btn of document.querySelectorAll('nav button')) {
      const sp = btn.querySelector('span.truncate');
      if (!sp || sp.textContent.trim() !== title) continue;
      const bs = btn.parentElement.querySelectorAll('button');
      return bs[bs.length - 1];
    }
    return null;
  };
  /** 点侧栏里标题为 t 的对话 */
  const selectConv = (t) => {
    for (const e of document.querySelectorAll('div[role="button"]')) {
      if ((e.innerText || '').split('\\n')[0].trim() === t) { e.click(); return true; }
    }
    return false;
  };
  const paneNew = () => document.querySelector('button[aria-label="在当前工作区新建对话"]');
  const topText = () => {
    const h = document.querySelector('header');
    return h ? (h.innerText || '').replace(/\\s+/g, ' ').trim().slice(0, 80) : '';
  };
  const itemCls = (t) => {
    for (const e of document.querySelectorAll('div[role="button"]')) {
      if ((e.innerText || '').split('\\n')[0].trim() === t) return e.className;
    }
    return '';
  };

  await sleep(3000);
  LOG('init=' + JSON.stringify(groups()));
  LOG('init-top=' + topText());
  LOG('init-cls-projA=' + itemCls('projA 里的对话'));

  /* 场景1:先明确选中项目对话,再点输入区「新对话」→ 应复用项目工作区 */
  LOG('select-projA=' + selectConv('projA 里的对话'));
  await sleep(900);
  LOG('after-select-top=' + topText());
  const p1 = paneNew();
  if (p1) p1.click();
  await sleep(1800);
  LOG('after-pane-new=' + JSON.stringify(groups()));
  LOG('after-pane-new-top=' + topText());

  /* 场景2:切到临时对话后再点「新对话」→ 复用临时工作区(设计行为) */
  LOG('select-temp=' + selectConv('临时对话里的对话'));
  await sleep(900);
  const p2 = paneNew();
  if (p2) p2.click();
  await sleep(1800);
  LOG('after-pane-new-from-temp=' + JSON.stringify(groups()));

  /* 场景3:点非临时组头「+」→ 应复用该项目工作区,不受当前激活对话影响 */
  const projGroup = groups().find((g) => g.title !== '${TEMP_GROUP}');
  const plus = projGroup ? plusOf(projGroup.title) : null;
  LOG('group-plus-found=' + (plus ? 1 : 0) + ' title=' + (projGroup ? projGroup.title : ''));
  if (plus) plus.click();
  await sleep(1800);
  LOG('after-group-plus=' + JSON.stringify(groups()));
  LOG('after-group-plus-top=' + topText());

  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-newconv-'));
const felixDir = path.join(appData, 'Felix');
const projDir = await mkdtemp(path.join(tmpdir(), 'felix-projA-'));
let exe = null;
const pageLog = [];
let passed = false;

try {
  await mkdir(path.join(felixDir, 'workspace'), { recursive: true });
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });

  const tempWs = path.join(felixDir, 'workspace', 'convTemp');
  await mkdir(tempWs, { recursive: true });

  await writeFile(
    path.join(felixDir, 'workspace', 'index.json'),
    JSON.stringify({ workspaces: { convA: projDir, convTemp: tempWs } }, null, 2)
  );

  const chatIndex = {
    conversations: [
      { id: 'convA', title: 'projA 里的对话', group: '今天', time: '10:00', summary: 's', messages: [], workspace: projDir },
      {
        id: 'convTemp',
        title: '临时对话里的对话',
        group: '今天',
        time: '09:00',
        summary: 's',
        messages: [],
        workspace: tempWs,
      },
    ],
    activeId: 'convA',
  };
  const uiDir = path.join(felixDir, 'uistate');
  await writeFile(
    uiStateFile(uiDir, 'wrc-chat-index-v1'),
    JSON.stringify({ key: 'wrc-chat-index-v1', value: JSON.stringify(chatIndex) })
  );
  await writeFile(uiStateFile(uiDir, 'wrc-history-mode'), JSON.stringify({ key: 'wrc-history-mode', value: '"group"' }));

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: 'http://127.0.0.1:1/v1',
        apiKey: 'test-key',
        defaultModel: 'deepseek-flash',
        models: ['deepseek-flash'],
        theme: 'dark',
        startMode: 'last', /* 恢复上次会话:首帧 activeId 才会指向预置的项目对话 */
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);
  log(`项目文件夹: ${projDir}`);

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

  const line = (pfx) => (pageLog.find((l) => l.startsWith(pfx)) || '').slice(pfx.length);
  const json = (pfx) => {
    const raw = line(pfx);
    try {
      return raw ? JSON.parse(raw) : null;
    } catch {
      return null;
    }
  };

  const init = json('init=');
  const afterPane = json('after-pane-new=');
  const afterPaneFromTemp = json('after-pane-new-from-temp=');
  const afterPlus = json('after-group-plus=');
  log(`\n初始顶栏: ${line('init-top=')}`);
  log(`选中项目对话后顶栏: ${line('after-select-top=')}`);

  const groupOf = (gs, title) => (gs || []).find((g) => g.title === title) || null;
  const projTitle = (gs) => ((gs || []).find((g) => g.title !== TEMP_GROUP) || {}).title || '';
  const projGroupOf = (gs) => (gs || []).find((g) => g.title !== TEMP_GROUP) || null;

  const g0p = projGroupOf(init);
  const g0t = groupOf(init, TEMP_GROUP);
  if (!g0p) failures.push('初始分组里没有项目组(预置数据没被读到?)');
  if (!g0t) failures.push('初始分组里没有「临时对话」组');
  /* 基线:以启动后的实际数量为准(启动流程自身可能补建一条,不影响相对断言) */
  const baseProj = g0p ? g0p.items.length : 0;
  const baseTemp = g0t ? g0t.items.length : 0;

  /* 场景1:从项目对话新建 → 项目组 +1,临时组不变 */
  const g1p = projGroupOf(afterPane);
  const g1t = groupOf(afterPane, TEMP_GROUP);
  if (!g1p || g1p.items.length !== baseProj + 1) {
    failures.push(`在项目对话里点「新对话」后项目组应有 ${baseProj + 1} 个对话,实际 ${g1p ? g1p.items.length : '无该组'}`);
  }
  if (g1t && g1t.items.length !== baseTemp) {
    failures.push(`该场景下临时对话组不应增加(应为 ${baseTemp}),实际 ${g1t.items.length}`);
  }
  if (!line('after-pane-new-top=').includes(path.basename(projDir))) {
    failures.push(`在项目对话里点「新对话」后顶栏应显示项目名,实际「${line('after-pane-new-top=')}」`);
  }

  /* 场景2:从临时对话新建 → 临时组 +1(设计行为) */
  const g2t = groupOf(afterPaneFromTemp, TEMP_GROUP);
  const g2p = projGroupOf(afterPaneFromTemp);
  if (!g2t || g2t.items.length !== baseTemp + 1) {
    failures.push(`在临时对话里点「新对话」后临时组应有 ${baseTemp + 1} 个,实际 ${g2t ? g2t.items.length : '无该组'}`);
  }
  if (g2p && g2p.items.length !== baseProj + 1) failures.push(`从临时新建不应变动项目组,实际 ${g2p.items.length}`);

  /* 场景3:点项目组头 + → 项目组再 +1 */
  const g3p = projGroupOf(afterPlus);
  if (!g3p || g3p.items.length !== baseProj + 2) {
    failures.push(`点项目组头「+」后项目组应有 ${baseProj + 2} 个对话,实际 ${g3p ? g3p.items.length : '无该组'}`);
  }
  if (!line('after-group-plus-top=').includes(path.basename(projDir))) {
    failures.push(`点项目组头「+」后顶栏应显示项目名,实际「${line('after-group-plus-top=')}」`);
  }
  log(`项目组标题: ${projTitle(init)}`);

  /* 后端证据:新登记的对话必须指向项目文件夹,而不是 workspace 根下的临时目录 */
  const idx = JSON.parse(await readFile(path.join(felixDir, 'workspace', 'index.json'), 'utf8'));
  const map = idx.workspaces || {};
  const newIds = Object.keys(map).filter((k) => k !== 'convA' && k !== 'convTemp');
  const norm = (p) => String(p).replace(/\//g, '\\').toLowerCase();
  const toProj = newIds.filter((k) => norm(map[k]) === norm(projDir));
  const toTemp = newIds.filter((k) => norm(map[k]).startsWith(norm(path.join(felixDir, 'workspace')) + '\\'));
  log(`\n新登记对话 ${newIds.length} 个:指向项目 ${toProj.length} 个,指向临时工作区 ${toTemp.length} 个`);
  for (const k of newIds) log(`  ${k} -> ${map[k]}`);
  /* 输入区新对话 + 组头 + 都应落项目(>=2);只有「从临时对话新建」那一个落临时 */
  if (toProj.length < 2) failures.push(`应有至少 2 个新对话登记在项目工作区,实际 ${toProj.length}`);
  if (toTemp.length !== 1) failures.push(`应只有「从临时对话新建」那 1 个落临时工作区,实际 ${toTemp.length}`);

  sink.close();
  passed = failures.length === 0;
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(800);
  }
  if (passed) {
    await rm(appData, { recursive: true, force: true }).catch(() => {});
    await rm(projDir, { recursive: true, force: true }).catch(() => {});
  } else {
    log(`\n失败现场保留: ${appData} / ${projDir}`);
  }
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
