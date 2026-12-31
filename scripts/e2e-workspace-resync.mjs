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
import { mkdir } from 'node:fs/promises';
import path from 'node:path';
import {
  sleep,
  pickVerifyExe,
  makeAppData,
  startSink,
  injectPage,
  checkInject,
  launchApp,
  finish,
} from './e2eCommon.mjs';

const exePath = pickVerifyExe();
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

checkInject(probeJS);

const dir = await makeAppData('felix-resync-', { dirs: ['uistate', 'workspace'] });
const { appData } = dir;
let sink = null;

async function runOnce() {
  const run = launchApp(exePath, {
    appData,
    selftestJS: injectPage(probeJS, sink.port),
    stderr: (d) => console.log(`[stderr] ${d.slice(0, 300)}`),
  });
  await sink.waitFor((l) => l.startsWith('p ') && l.includes('done'), '页面 done', 90000).catch(() => {});
  await sleep(800);
  await run.kill();
  await sleep(1200);
}

try {
  const convId = 'id-1796897077657-3';
  /* 后端登记(user 打开的文件夹):它就是这一屏的唯一真相 */
  const wsPath = path.join(appData, 'proj', 'resync-ws-target');
  await mkdir(wsPath, { recursive: true });
  await dir.write('workspace/index.json', { workspaces: { [convId]: wsPath } });

  /* UI 索引:刻意**不带 workspace**(复现字段丢失后的现场)。
   * 文件名 = <净化 key>_<crc32(key)>.json,见 uistate.go 的 uiStateFilePath;
   * wrc-chat-index-v1 的 crc32 是 1cccedbd。 */
  const index = {
    conversations: [
      { id: convId, title: '开mygo分支重写前端', group: '今天', time: '21:11', summary: '摘要', messages: [] },
    ],
    activeId: convId,
  };
  await dir.write('uistate/wrc-chat-index-v1_1cccedbd.json', { key: 'wrc-chat-index-v1', value: JSON.stringify(index) });

  await dir.write('settings.json', {
    apiServer: 'http://127.0.0.1:1/v1',
    apiKey: 'test-key',
    defaultModel: 'deepseek-flash',
    models: ['deepseek-flash'],
    theme: 'dark',
    startMode: 'last',
  });
  console.log(`隔离数据目录: ${appData}`);
  console.log(`后端登记的工作区: ${wsPath}`);

  sink = await startSink();
  await runOnce();

  const status = (sink.lines.find((l) => l.startsWith('p status=')) || '').replace('p status=', '').trim();
  const groupsRaw = (sink.lines.find((l) => l.startsWith('p groups=')) || '').replace('p groups=', '').trim();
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
  if (sink) sink.close();
  if (!failures.length) await dir.cleanup();
}

finish(failures, { appData });
