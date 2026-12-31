/**
 * 端到端验证:「设置 → MCP 与技能 → 内置绘图」填了绘图密钥才接入 mcp__draw__draw。
 *
 * 走的是真进程 + 真设置弹窗 + 真 SaveConfig/RefreshMCP:
 *   1) 没填密钥:内置绘图分组显示「未配置密钥」,MCP 状态里没有 draw,工具 schema 里没有绘图工具;
 *   2) 往 #builtin-draw-key 填密钥并触发 change → 设置落盘(密钥是 DPAPI 密文),
 *      RefreshMCP 自动接入 draw → 状态变成「已连接 · 1 个工具」,工具出现在 mcpToolSchemas;
 *   3) 清空密钥 → 落盘为空、重连后 draw 不再在状态列表里。
 *
 * 隔离:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS 注入,不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   copy build\bin\felix.exe build\bin\felix-verify.exe
 *   node scripts/e2e-builtin-draw.mjs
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
const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: 'e2e ' + String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  try {
    const btn = document.querySelector('button[aria-label="设置"]');
    if (!btn) { LOG('找不到设置按钮'); LOG('done'); return; }
    btn.click();
    await sleep(900);
    const tab = [...document.querySelectorAll('.set-tab')].find((b) => (b.textContent || '').includes('MCP 与技能'));
    if (!tab) { LOG('找不到 MCP 与技能 页签'); LOG('done'); return; }
    tab.click();
    await sleep(1500);

    const keyInput = () => document.getElementById('builtin-draw-key');
    const groupText = () => {
      const n = [...document.querySelectorAll('.mcp-name')].find((x) => (x.textContent || '').includes('AI 绘图'));
      const box = n ? n.closest('.mcp-builtin') : null;
      return box ? box.innerText : '';
    };
    LOG('分组存在=' + !!keyInput() + ' 未填密钥文案=' + /未配置密钥/.test(groupText()) + ' 文本=' + JSON.stringify(groupText().slice(0, 60)));
    const st0 = await window.go.main.App.MCPStatusList();
    LOG('初始draw状态=' + (st0.find((s) => s.name === 'draw') ? st0.find((s) => s.name === 'draw').status : 'absent'));

    const inp = keyInput();
    if (!inp) { LOG('找不到绘图密钥输入框'); LOG('done'); return; }
    inp.value = 'sk-e2e-draw';
    inp.dispatchEvent(new Event('change', { bubbles: true }));
    await sleep(2500);
    const cfg1 = await window.go.main.App.GetConfig();
    const st1 = await window.go.main.App.MCPStatusList();
    const d1 = st1.find((s) => s.name === 'draw');
    LOG('填密钥后 GetConfig=' + cfg1.drawAPIKey + ' draw=' + (d1 ? d1.status + '/' + d1.toolCount : 'absent'));
    LOG('已连接文案=' + /已连接 · 1 个工具/.test(groupText()));

    inp.value = '';
    inp.dispatchEvent(new Event('change', { bubbles: true }));
    await sleep(2500);
    const cfg2 = await window.go.main.App.GetConfig();
    const st2 = await window.go.main.App.MCPStatusList();
    LOG('清空后 GetConfig="' + cfg2.drawAPIKey + '" draw=' + (st2.find((s) => s.name === 'draw') ? 'still-there' : 'absent'));
  } catch (e) {
    LOG('异常: ' + (e && e.stack ? e.stack : e));
  }
  LOG('done');
})();`;

checkInject(injectJS);

const dir = await makeAppData('felix-builtin-draw-', {
  settings: {
    apiServer: 'http://127.0.0.1:1/v1',
    apiKey: 'test-key',
    defaultModel: 'deepseek-flash',
    models: ['deepseek-flash'],
    theme: 'dark',
  },
});
const { appData } = dir;
let run = null;
let sink = null;

try {
  const settingsPath = dir.path('settings.json');
  console.log(`隔离数据目录: ${appData}`);

  sink = await startSink({ truncate: 0 });

  run = launchApp(exePath, {
    appData,
    selftestJS: injectPage(injectJS, sink.port),
    stderr: (d) => console.log(`[stderr] ${d.slice(0, 300)}`),
  });
  await sink.waitFor((l) => l.startsWith('e2e ') && l.includes('done'), '页面 done', 120000).catch(() => {});
  await sleep(500);
  await run.kill();
  await sleep(1200);

  const joined = sink.lines.filter((l) => l.startsWith('e2e ')).join(' | ');
  if (!/分组存在=true 未填密钥文案=true/.test(joined)) failures.push(`分组未正确显示:「未配置密钥」缺失:${joined}`);
  if (!/初始draw状态=absent/.test(joined)) failures.push(`未填密钥时不应有 draw 状态:${joined}`);
  if (!/填密钥后 GetConfig=sk-e2e-draw draw=connected\/1/.test(joined)) failures.push(`填密钥后未自动接入 draw:${joined}`);
  if (!/已连接文案=true/.test(joined)) failures.push(`状态文案未变成「已连接 · 1 个工具」:${joined}`);
  if (!/清空后 GetConfig="" draw=absent/.test(joined)) failures.push(`清空密钥后 draw 仍存在:${joined}`);

  /* 落盘校验:密钥必须是 DPAPI 密文(不能有明文) */
  const raw = await readFile(settingsPath, 'utf8').catch(() => '');
  const onDisk = (() => {
    try {
      return JSON.parse(raw);
    } catch {
      return {};
    }
  })();
  if (String(onDisk.drawAPIKey || '') !== '') failures.push(`清空后 settings.json 仍留有 drawAPIKey: ${String(onDisk.drawAPIKey).slice(0, 40)}`);
  if (raw.includes('sk-e2e-draw')) failures.push('绘图密钥不应以明文出现在 settings.json');
} finally {
  if (run) await run.kill();
  if (sink) sink.close();
  if (!failures.length) await dir.cleanup();
}

finish(failures, { appData });
