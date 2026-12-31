/**
 * 端到端验证:模型级联选择器里「直接点模型 = 取该模型第二档思考程度」。
 *
 * 为什么需要它:默认档位由后端 ThinkingCaps 的档位列表决定(各模型档位数不同),
 * 前端逻辑正确但 caps 尚未取回时会退化成通用四档,必须用真实后端核对一遍。
 *
 * 隔离手段同 e2e-round-compact.mjs:APPDATA 指到临时目录,界面操作经
 * FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-picker-default.mjs
 */
import { readdir, readFile } from 'node:fs/promises';
import path from 'node:path';
import {
  log,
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

/** 两档模型(关闭思考 / 开启思考)与四档模型(关闭 / 低 / 中 / 高) */
const SWITCH_MODEL = 'mimo-v2.6-flash';
const LEVEL_MODEL = 'deepseek-flash';
/** 期望:第二档 → 两档模型为「开启思考」(medium),四档模型为「低强度」(low) */
const EXPECT = [
  { model: SWITCH_MODEL, level: 'medium', short: '开' },
  { model: LEVEL_MODEL, level: 'low', short: '低' },
  { model: SWITCH_MODEL, level: 'medium', short: '开' },
];

const failures = [];

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const btn = () => document.querySelector('button[aria-label="模型与思考程度"]');
  const clickModel = async (name) => {
    if (!btn()) { LOG('no picker button'); return; }
    btn().click();
    await sleep(500);
    const items = [...document.querySelectorAll('[role="menuitem"]')];
    const hit = items.find((e) => (e.innerText || '').trim() === name);
    if (!hit) { LOG('model not found: ' + name + ' have=' + items.map((e) => (e.innerText || '').trim()).join('|')); return; }
    hit.click();
    await sleep(900);
    LOG('picked ' + name + ' btn=' + (btn().innerText || '').replace(/\\s+/g, ' '));
  };
  await sleep(2500);
  for (const m of ${JSON.stringify(EXPECT.map((e) => e.model))}) await clickModel(m);
  /* 待建新会话(启动默认新会话、activeId 为空)里点模型不该建出对话 —— 首条消息发出时才建,
   * 且要把这期间选好的模型/档位带上(见 App.vue 的 pendingConv) */
  LOG('convs-before-send=' + document.querySelectorAll('.conv-item').length);
  const ta = document.querySelector('textarea');
  if (ta) {
    const d = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    d.set.call(ta, 'picker case');
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(250);
    const sb = document.querySelector('button[aria-label="发送消息"]');
    if (!sb) LOG('no send button');
    else sb.click();
    await sleep(1500);
  }
  LOG('convs-after-send=' + document.querySelectorAll('.conv-item').length);
  LOG('done');
})();`;

checkInject(injectJS);

const dir = await makeAppData('felix-picker-', {
  settings: {
    apiServer: 'http://127.0.0.1:1/v1',
    apiKey: 'test-key',
    defaultModel: SWITCH_MODEL,
    models: [SWITCH_MODEL, LEVEL_MODEL],
    theme: 'dark',
    startMode: 'new',
  },
});
const { appData } = dir;
let run = null;
let sink = null;

try {
  log(`隔离数据目录: ${appData}`);

  sink = await startSink({ truncate: 0 });

  run = launchApp(exePath, { appData, selftestJS: injectPage(injectJS, sink.port) });

  /* 等注入脚本跑完(看 'done'),再读落盘的 thinking */
  await sink.waitFor((l) => l === 'done', '页面 done', 90000).catch((e) => log(e.message));
  await sleep(1200);

  const picked = sink.lines
    .filter((l) => l.startsWith('picked '))
    .map((l) => {
      const [, model, btnText] = /^picked (\S+) btn=(.*)$/.exec(l) || [];
      return { model, btnText };
    });
  log(`\n界面实测 ${picked.length} 次点击`);

  /* 落盘校验:thinking 应等于期望的第二档 */
  const indexDir = dir.path('uistate');
  let conv = null;
  try {
    const files = await readdir(indexDir);
    const f = files.find((n) => n.startsWith('wrc-chat-index-v1_'));
    if (f) {
      const entry = JSON.parse(await readFile(path.join(indexDir, f), 'utf8'));
      conv = (JSON.parse(entry.value).conversations || [])[0] || null;
    }
  } catch {
    /* ignore */
  }

  if (picked.length !== EXPECT.length) failures.push(`应点击 ${EXPECT.length} 次模型,实际 ${picked.length}`);
  EXPECT.forEach((e, i) => {
    const got = picked[i];
    if (!got) return;
    if (!got.btnText.includes(`· ${e.short}`)) {
      failures.push(`第 ${i + 1} 次点 ${e.model}:按钮应显示「· ${e.short}」,实际「${got.btnText}」`);
    }
  });
  /* 待建新会话里点模型不建对话;首条消息发出建出的对话要带上选好的模型与档位 */
  if (!sink.lines.some((l) => /^convs-before-send=0$/.test(l.trim()))) {
    failures.push('待建新会话里点模型不该建出对话(应仍是 0 条)');
  }
  if (!sink.lines.some((l) => /^convs-after-send=1$/.test(l.trim()))) {
    failures.push('首条消息发出后才应建出 1 条对话');
  }
  if (!conv) failures.push('没有读到对话索引(发送后未创建会话?)');
  else if (conv.thinking !== EXPECT[EXPECT.length - 1].level) {
    failures.push(`落盘 thinking 应为 ${EXPECT[EXPECT.length - 1].level},实际 ${conv.thinking}`);
  } else if (conv.model !== EXPECT[EXPECT.length - 1].model) {
    failures.push(`落盘 model 应为 ${EXPECT[EXPECT.length - 1].model},实际 ${conv.model}`);
  }

} finally {
  if (run) await run.kill();
  if (sink) sink.close();
  if (!failures.length) await dir.cleanup();
}

finish(failures, { appData });
