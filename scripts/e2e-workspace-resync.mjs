/**
 * 端到端验证:界面里的「对话工作区」以后端登记为准,启动时自动回填。
 *
 * 为什么需要它:UI 状态索引(wrc-chat-index-v1)里的 workspace 只是镜像。一旦这个
 * 字段丢了(旧版本写回索引时丢字段 / 手工改文件 / 迁移),就会出现三方对不上——
 * system prompt 与工具用的是后端登记的真实工作区(对话确实在那里干活),而界面状态栏
 * 显示「无工作区」、历史栏把它归进「临时对话」组。修复前没有任何地方按后端重建它,
 * 丢一次就永久错。
 *
 * 本脚本刻意只种「后端有登记、UI 索引没有 workspace」这一种数据,再启动进程核对三处:
 *   1) 状态栏不再是「无工作区」
 *   2) 历史栏分组模式的组头 title = 后端登记的那个路径
 *   3) 不存在「应用自建的临时工作区」组(没被误判成临时对话)
 *
 * 隔离:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件
 * 进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify  然后改名为 felix-verify.exe
 *   node scripts/e2e-workspace-resync.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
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

/** 只读界面,不做任何点击:这一屏的三处信息就是全部断言对象 */
const probeJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'p ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  await sleep(3000);
  const sb = document.querySelector('.sb-t');
  LOG('status=' + (sb ? sb.textContent.trim() : '(找不到状态栏)'));
  /* 分组模式组头的 title 就是该组的工作区路径(临时对话组是固定文案) */
  const titles = Array.from(document.querySelectorAll('button[aria-expanded]')).map((b) => b.getAttribute('title') || '');
  LOG('groups=' + JSON.stringify(titles));
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-resync-'));
const felixDir = path.join(appData, 'Felix');
const pageLog = [];
let server = null;

async function runOnce() {
  const exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: probeJS.replace('{PORT}', String(server.port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => console.log(`[stderr] ${String(d).slice(0, 300)}`));
  const deadline = Date.now() + 90000;
  while (Date.now() < deadline && !pageLog.some((l) => l.startsWith('p ') && l.includes('done'))) await sleep(400);
  await sleep(800);
  try {
    spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    /* ignore */
  }
  await sleep(1200);
}

try {
  const uistateDir = path.join(felixDir, 'uistate');
  const wsRoot = path.join(felixDir, 'workspace');
  await mkdir(uistateDir, { recursive: true });
  await mkdir(wsRoot, { recursive: true });

  const convId = 'id-1796897077657-3';
  /* 后端登记(user 打开的文件夹):它就是这一屏的唯一真相 */
  const wsPath = path.join(appData, 'proj', 'resync-ws-target');
  await mkdir(wsPath, { recursive: true });
  await writeFile(path.join(wsRoot, 'index.json'), JSON.stringify({ workspaces: { [convId]: wsPath } }, null, 2));

  /* UI 索引:刻意**不带 workspace**(复现字段丢失后的现场)。
   * 文件名 = <净化 key>_<crc32(key)>.json,见 uistate.go 的 uiStateFilePath;
   * wrc-chat-index-v1 的 crc32 是 1cccedbd。 */
  const index = {
    conversations: [
      { id: convId, title: '开mygo分支重写前端', group: '今天', time: '21:11', summary: '摘要', messages: [] },
    ],
    activeId: convId,
  };
  await writeFile(
    path.join(uistateDir, 'wrc-chat-index-v1_1cccedbd.json'),
    JSON.stringify({ key: 'wrc-chat-index-v1', value: JSON.stringify(index) })
  );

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
  console.log(`隔离数据目录: ${appData}`);
  console.log(`后端登记的工作区: ${wsPath}`);

  const { createServer } = await import('node:http');
  const srv = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    console.log(`[page] ${body.slice(0, 400)}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  server = srv;
  server.port = srv.address().port;

  await runOnce();

  const status = (pageLog.find((l) => l.startsWith('p status=')) || '').replace('p status=', '').trim();
  const groupsRaw = (pageLog.find((l) => l.startsWith('p groups=')) || '').replace('p groups=', '').trim();
  let groups = [];
  try {
    groups = JSON.parse(groupsRaw);
  } catch {
    /* 解析失败下面按空处理 */
  }

  if (!status) failures.push('没读到状态栏文本(注入脚本可能没执行)');
  else if (status === '无工作区') failures.push(`状态栏仍是「无工作区」:后端已登记 ${wsPath}`);
  /* 状态栏对长路径保留头尾(见 StatusBar 的 shortPath),所以比对尾部 12 个字符 */
  else if (!status.endsWith(wsPath.slice(-12))) {
    failures.push(`状态栏没显示后端登记的工作区,实际:${status},期望以「${wsPath.slice(-12)}」结尾`);
  }

  if (!groups.length) failures.push('没读到历史栏分组组头');
  else {
    if (!groups.includes(wsPath)) failures.push(`历史栏没有以「${wsPath}」为工作区的组,实际组头:${JSON.stringify(groups)}`);
    if (groups.includes('应用自建的临时工作区')) failures.push('对话被误判成临时对话(出现了「临时对话」组)');
  }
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
