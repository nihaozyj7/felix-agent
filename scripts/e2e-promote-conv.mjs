/**
 * 端到端验证:「临时对话 → 转为永久对话」。
 *
 * 覆盖:
 *  1) 临时对话的右键菜单里有「转为永久对话」,项目对话没有;
 *  2) 弹层里「原地重命名」→ 工作区搬进 %AppData%\Felix\projects\<新名字>,对话从「临时对话」组
 *     变成同名项目组,后端 index.json 指向新路径,文件跟着搬走;
 *  3) 弹层里「移动并重命名」→ 选目录(SelectDirectory 打桩返回预定目录)后搬到 <目录>\<新名字>;
 *  4) 转换后该对话的右键菜单不再有「转为永久对话」(已经不是临时对话);
 *  5) 菜单是单例:右键 A 再右键 B 后页面上只有一份菜单,且内容属于 B(不是两份叠加);
 *     点空白处与按 Esc 都能关掉它。
 *
 * 隔离 APPDATA + FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2)。
 * 用法(先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-promote-conv.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile, rm, stat, copyFile } from 'node:fs/promises';
import { existsSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/* wails 在 Windows 上产出的是不带扩展名的 felix-verify;直接 spawn 无扩展名文件会回落到
 * 同名的旧 .exe(见 AGENTS.md)。这里取两者中较新的那个,复制成带时间戳的 .exe 再跑。 */
const candidates = [path.join(root, 'build', 'bin', 'felix-verify'), path.join(root, 'build', 'bin', 'felix-verify.exe')].filter(
  (p) => existsSync(p)
);
candidates.sort((a, b) => statSync(b).mtimeMs - statSync(a).mtimeMs);
const builtExe = candidates[0];
if (!builtExe) {
  console.error('找不到 felix-verify,先运行:wails build -o felix-verify');
  process.exit(1);
}
const exePath = path.join(path.dirname(builtExe), `felix-verify-run-${Date.now()}.exe`);
await copyFile(builtExe, exePath);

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
  const itemOf = (t) => {
    for (const e of document.querySelectorAll('div[role="button"]')) {
      if ((e.innerText || '').split('\\n')[0].trim() === t) return e;
    }
    return null;
  };
  const menuTexts = () => [...document.querySelectorAll('.conv-menu .conv-menu-item')].map((b) => (b.innerText || '').trim());
  const menuCount = () => document.querySelectorAll('.conv-menu').length;
  const closeMenu = () => document.body.click();
  const openMenuOf = (t) => {
    const el = itemOf(t);
    if (!el) return false;
    el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 220, clientY: 220 }));
    return true;
  };
  const clickMenuItem = (label) => {
    for (const b of document.querySelectorAll('.conv-menu .conv-menu-item')) {
      if ((b.innerText || '').trim() === label) { b.click(); return true; }
    }
    return false;
  };
  const dialogEl = () => {
    for (const d of document.querySelectorAll('.dialog')) {
      if ((d.querySelector('.dialog-head')?.innerText || '').includes('转为永久对话')) return d;
    }
    return null;
  };
  const clickDialogBtn = (label) => {
    const d = dialogEl();
    if (!d) return false;
    for (const b of d.querySelectorAll('button')) {
      if ((b.textContent || '').trim().startsWith(label)) { b.click(); return true; }
    }
    return false;
  };
  const setName = (name) => {
    const d = dialogEl();
    const inp = d && d.querySelector('input.qs-input');
    if (!inp) return false;
    inp.value = name;
    inp.dispatchEvent(new Event('input', { bubbles: true }));
    return true;
  };

  await sleep(3000);
  LOG('init=' + JSON.stringify(groups()));

  /* 场景 1:临时对话右键 → 菜单里有「转为永久对话」;项目对话没有 */
  LOG('menu-temp=' + openMenuOf('临时对话里的对话'));
  await sleep(300);
  LOG('menu-temp-items=' + JSON.stringify(menuTexts()));
  closeMenu();
  await sleep(200);
  LOG('menu-proj=' + openMenuOf('项目里的对话'));
  await sleep(300);
  LOG('menu-proj-items=' + JSON.stringify(menuTexts()));
  closeMenu();
  await sleep(200);

  /* 场景 2:原地重命名 */
  openMenuOf('临时对话里的对话');
  await sleep(300);
  LOG('open-promote=' + clickMenuItem('转为永久对话'));
  await sleep(500);
  LOG('dialog-open=' + !!dialogEl());
  LOG('set-name=' + setName('永久项目'));
  await sleep(150);
  LOG('click-inplace=' + clickDialogBtn('原地重命名'));
  await sleep(2500);
  LOG('dialog-closed=' + !dialogEl());
  LOG('after-inplace=' + JSON.stringify(groups()));

  /* 场景 3:移动并重命名(SelectDirectory 打桩返回预定目录,不弹系统对话框) */
  window.go.main.App.SelectDirectory = async () => '{MOVE_DEST}';
  openMenuOf('第二个临时对话');
  await sleep(300);
  LOG('open-promote2=' + clickMenuItem('转为永久对话'));
  await sleep(500);
  LOG('set-name2=' + setName('搬家项目'));
  await sleep(150);
  LOG('click-move=' + clickDialogBtn('移动并重命名'));
  await sleep(2500);
  LOG('dialog-closed2=' + !dialogEl());
  LOG('after-move=' + JSON.stringify(groups()));

  /* 场景 4:转换完的对话(已是项目)右键菜单不再有「转为永久对话」 */
  openMenuOf('永久项目');
  await sleep(300);
  LOG('menu-after-items=' + JSON.stringify(menuTexts()));
  closeMenu();
  await sleep(200);

  /* 场景 5:菜单单例 —— 右键 A 再右键 B,页面上始终只有一份菜单(不是两份叠在一起);
     点空白与 Esc 都能关掉它 */
  openMenuOf('永久项目');
  await sleep(250);
  LOG('menu-count-one=' + menuCount());
  openMenuOf('项目里的对话');
  await sleep(250);
  LOG('menu-count-two=' + menuCount());
  LOG('menu-second-items=' + JSON.stringify(menuTexts()));
  closeMenu();
  await sleep(200);
  LOG('menu-count-closed=' + menuCount());
  openMenuOf('永久项目');
  await sleep(250);
  LOG('menu-count-reopen=' + menuCount());
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  await sleep(200);
  LOG('menu-count-esc=' + menuCount());

  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-promote-'));
const felixDir = path.join(appData, 'Felix');
const moveDest = await mkdtemp(path.join(tmpdir(), 'felix-promote-dest-'));
let exe = null;
const pageLog = [];
let passed = false;

try {
  const wsRoot = path.join(felixDir, 'workspace');
  const tempWs = path.join(wsRoot, 'convTemp');
  const tempWs2 = path.join(wsRoot, 'convTemp2');
  const projDir = await mkdtemp(path.join(tmpdir(), 'felix-promote-proj-'));
  await mkdir(tempWs, { recursive: true });
  await mkdir(tempWs2, { recursive: true });
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
  await writeFile(path.join(tempWs, 'hello.txt'), 'hi');
  await writeFile(path.join(tempWs2, 'x.txt'), 'xx');
  await writeFile(path.join(projDir, 'p.txt'), 'pp');

  await writeFile(
    path.join(felixDir, 'workspace', 'index.json'),
    JSON.stringify(
      { workspaces: { convTemp: tempWs, convTemp2: tempWs2, convProj: projDir } },
      null,
      2
    )
  );

  const chatIndex = {
    conversations: [
      {
        id: 'convTemp',
        title: '临时对话里的对话',
        group: '今天',
        time: '10:00',
        summary: 's',
        messages: [],
        workspace: tempWs,
      },
      {
        id: 'convTemp2',
        title: '第二个临时对话',
        group: '今天',
        time: '09:30',
        summary: 's',
        messages: [],
        workspace: tempWs2,
      },
      {
        id: 'convProj',
        title: '项目里的对话',
        group: '今天',
        time: '09:00',
        summary: 's',
        messages: [],
        workspace: projDir,
      },
    ],
    activeId: 'convProj',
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
        startMode: 'last',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);
  log(`移动目标目录: ${moveDest}`);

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
      FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)).replace('{MOVE_DEST}', moveDest.replace(/\\/g, '\\\\')),
    },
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
  const groupOf = (gs, title) => (gs || []).find((g) => g.title === title) || null;

  /* 场景 1:菜单项只出现在临时对话上 */
  const menuTemp = json('menu-temp-items=') || [];
  const menuProj = json('menu-proj-items=') || [];
  if (!menuTemp.includes('转为永久对话')) failures.push(`临时对话右键菜单里没有「转为永久对话」: ${JSON.stringify(menuTemp)}`);
  if (menuProj.includes('转为永久对话')) failures.push(`项目对话右键菜单里不该有「转为永久对话」: ${JSON.stringify(menuProj)}`);
  if (line('open-promote=') !== 'true') failures.push('点击「转为永久对话」后没有打开弹层');
  if (line('dialog-open=') !== 'true') failures.push('「转为永久对话」弹层未出现');

  /* 场景 2:原地重命名(新名字同时作为对话标题,所以组内显示的就是新名字) */
  const afterInplace = json('after-inplace=') || [];
  const projGroup = groupOf(afterInplace, '永久项目');
  if (!projGroup || !projGroup.items.includes('永久项目')) {
    failures.push(`原地重命名后应出现「永久项目」组并包含该对话,实际: ${JSON.stringify(afterInplace)}`);
  }
  const tempGroup = groupOf(afterInplace, TEMP_GROUP);
  if (tempGroup && (tempGroup.items.includes('临时对话里的对话') || tempGroup.items.includes('永久项目'))) {
    failures.push(`原地重命名后该对话仍留在「临时对话」组: ${JSON.stringify(tempGroup)}`);
  }
  if (line('dialog-closed=') !== 'true') failures.push('原地重命名成功后弹层没有关闭');

  /* 场景 3:移动并重命名 */
  const afterMove = json('after-move=') || [];
  const movedGroup = groupOf(afterMove, '搬家项目');
  if (!movedGroup || !movedGroup.items.includes('搬家项目')) {
    failures.push(`移动并重命名后应出现「搬家项目」组并包含该对话,实际: ${JSON.stringify(afterMove)}`);
  }
  if (line('dialog-closed2=') !== 'true') failures.push('移动并重命名成功后弹层没有关闭');

  /* 场景 4:转换后的对话不再有该菜单项 */
  const menuAfter = json('menu-after-items=') || [];
  if (menuAfter.includes('转为永久对话')) failures.push(`已转为永久的对话右键菜单里仍显示「转为永久对话」: ${JSON.stringify(menuAfter)}`);

  /* 场景 5:菜单单例(右键 A 再右键 B 只有一份;点空白/Esc 能关) */
  if (line('menu-count-one=') !== '1') failures.push(`右键第一项后菜单份数应为 1,实际 ${line('menu-count-one=')}`);
  if (line('menu-count-two=') !== '1') failures.push(`再右键另一项后菜单份数应仍为 1(不能叠两份),实际 ${line('menu-count-two=')}`);
  if (line('menu-count-closed=') !== '0') failures.push(`点空白后菜单没关掉,剩余份数 ${line('menu-count-closed=')}`);
  if (line('menu-count-reopen=') !== '1') failures.push(`再次右键后菜单没重新打开,份数 ${line('menu-count-reopen=')}`);
  if (line('menu-count-esc=') !== '0') failures.push(`按 Esc 后菜单没关掉,剩余份数 ${line('menu-count-esc=')}`);

  /* 后端证据:index.json 登记 + 磁盘上的文件 */
  const idx = JSON.parse(await readFile(path.join(felixDir, 'workspace', 'index.json'), 'utf8'));
  const map = idx.workspaces || {};
  const inplaceWant = path.join(felixDir, 'projects', '永久项目');
  const moveWant = path.join(moveDest, '搬家项目');
  const norm = (p) => String(p).replace(/\//g, '\\').toLowerCase();
  if (norm(map.convTemp) !== norm(inplaceWant)) failures.push(`convTemp 登记 = ${map.convTemp},want ${inplaceWant}`);
  if (norm(map.convTemp2) !== norm(moveWant)) failures.push(`convTemp2 登记 = ${map.convTemp2},want ${moveWant}`);
  if (norm(map.convProj) !== norm(projDir)) failures.push(`项目对话的登记被改动: ${map.convProj}`);
  try {
    await stat(path.join(inplaceWant, 'hello.txt'));
  } catch {
    failures.push(`原地重命名后文件没搬过去: ${inplaceWant}\\hello.txt`);
  }
  try {
    await stat(path.join(tempWs, 'hello.txt'));
    failures.push(`原地重命名后旧目录仍在: ${tempWs}`);
  } catch {
    /* 旧目录应已消失 */
  }
  try {
    await stat(path.join(moveWant, 'x.txt'));
  } catch {
    failures.push(`移动并重命名后文件没搬过去: ${moveWant}\\x.txt`);
  }

  sink.close();
  passed = failures.length === 0;
  await rm(projDir, { recursive: true, force: true }).catch(() => {});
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
    await rm(moveDest, { recursive: true, force: true }).catch(() => {});
  } else {
    log(`\n失败现场保留: ${appData} / ${moveDest}`);
  }
  await rm(exePath, { force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
