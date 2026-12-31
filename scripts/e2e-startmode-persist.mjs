/**
 * 端到端验证:设置里的「启动时」选项能真正持久化。
 *
 * 为什么需要它:StartMode 曾只在 Go Settings 结构体里缺席——JSON 反序列化静默丢弃
 * 该键,于是用户改成「恢复上次的对话」后只要有任何一次保存(改别的设置/关窗口),
 * 落盘的 settings.json 就没有 startMode,下次启动又变回「打开新对话」。
 * 所以本脚本必须真的重启一次进程来核对,单进程内读内存看不出问题。
 *
 * 隔离:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件
 * 进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify  然后改名为 felix-verify.exe
 *   node scripts/e2e-startmode-persist.mjs
 */
import { readFile } from 'node:fs/promises';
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

/** 打开设置弹层并返回「启动时」下拉框所在文档的通用步骤 */
const openSettingsStep = `
  const openSettings = async () => {
    const b = document.querySelector('button[aria-label="设置"]');
    if (!b) { LOG('找不到设置按钮'); return false; }
    b.click();
    // 启动模式位于按需挂载的「对话」页,不能在默认通用页直接查找。
    for (let i = 0; i < 100; i++) {
      const tab = [...document.querySelectorAll('.set-tab')].find(el => el.innerText.trim() === '对话');
      if (tab) {
        tab.click();
        await sleep(50);
        if (startSel()) return true;
      }
      await sleep(50);
    }
    LOG('找不到对话设置页');
    return false;
  };
  const startSel = () => document.querySelector('select[aria-label="启动时打开的对话"]');
`;

/** 阶段 1:界面上把「启动时」改成 last,并确认后端 GetConfig 已返回 last */
const phase1JS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'p1 ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  ${openSettingsStep}
  await sleep(2500);
  if (!(await openSettings())) return;
  const sel = startSel();
  if (!sel) { LOG('找不到「启动时」下拉框'); return; }
  LOG('初始 ui=' + sel.value);
  sel.value = 'last';
  sel.dispatchEvent(new Event('change', { bubbles: true }));
  await sleep(1500);
  const cfg = await window.go.main.App.GetConfig();
  LOG('cfg=' + cfg.startMode + ' ui=' + (startSel() || {}).value);
  LOG('done');
})();`;

/** 阶段 2(重启后):下拉框与后端都应是 last */
const phase2JS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'p2 ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  ${openSettingsStep}
  await sleep(2500);
  if (!(await openSettings())) return;
  const sel = startSel();
  if (!sel) { LOG('找不到「启动时」下拉框'); return; }
  const cfg = await window.go.main.App.GetConfig();
  LOG('cfg=' + cfg.startMode + ' ui=' + sel.value);
  LOG('done');
})();`;

checkInject(phase1JS);
checkInject(phase2JS);

const dir = await makeAppData('felix-startmode-', {
  settings: {
    apiServer: 'http://127.0.0.1:1/v1',
    apiKey: 'test-key',
    defaultModel: 'deepseek-flash',
    models: ['deepseek-flash'],
    theme: 'dark',
    startMode: 'new',
  },
});
const { appData } = dir;
let sink = null;

/** 跑一个阶段:拉起 exe、等到该阶段的 done、强杀 */
async function runPhase(tag, injectJS) {
  const run = launchApp(exePath, {
    appData,
    selftestJS: injectPage(injectJS, sink.port),
    stderr: (d) => console.log(`[${tag} stderr] ${d.slice(0, 300)}`),
  });
  await sink.waitFor((l) => l.startsWith(`${tag} `) && l.includes('done'), `${tag} done`, 90000).catch(() => {});
  await sleep(800);
  await run.kill();
  await sleep(1200);
}

try {
  const settingsPath = dir.path('settings.json');
  console.log(`隔离数据目录: ${appData}`);

  sink = await startSink({ truncate: 0 });

  await runPhase('p1', phase1JS);
  await runPhase('p2', phase2JS);

  /* 落盘校验:settings.json 里必须真的有 startMode=last */
  const raw = await readFile(settingsPath, 'utf8').catch(() => '');
  const onDisk = (() => {
    try {
      return JSON.parse(raw).startMode;
    } catch {
      return undefined;
    }
  })();

  const p1 = sink.lines.filter((l) => l.startsWith('p1 ')).join(' | ');
  const p2 = sink.lines.filter((l) => l.startsWith('p2 ')).join(' | ');
  if (!/cfg=last ui=last/.test(p1)) failures.push(`阶段1 改设置后应为 last,实际:${p1}`);
  if (onDisk !== 'last') failures.push(`settings.json 未持久化 startMode,落盘值=${onDisk}`);
  if (!/cfg=last ui=last/.test(p2)) failures.push(`阶段2 重启后应恢复 last,实际:${p2}`);
} finally {
  if (sink) sink.close();
  if (!failures.length) await dir.cleanup();
}

finish(failures, { appData });
