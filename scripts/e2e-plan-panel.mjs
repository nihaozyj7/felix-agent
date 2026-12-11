/**
 * 端到端验证:任务面板(工作区 plan.md)。
 *
 * 验的是四条一整链的行为,单测覆盖不到「真实界面 + 真实文件系统」这段:
 *   1) 工作区写入 plan.md → 状态栏出现「任务 done/total」入口;
 *   2) 点开入口能看到清单条目的内容(编号、行为描述、验证方式真的渲染出来);
 *   3) 面板位置被钳制在视口内:量三次矩形——当前窗口、缩到最小窗口(920×640,main.go 的
 *      MinWidth/MinHeight)、以及把状态栏数值项撑宽后(等价于用量位数更多时的布局)。
 *      三次都要求整块在视口内。旧实现是 `absolute right-0` 相对触发按钮定位,而按钮并不在
 *      窗口右端,实测最小窗口下 left=-1、状态栏项变宽后 left=-201(左半截被窗口裁掉)。
 *   4) 删除 plan.md → 入口与面板自动消失(轮询收敛到「没有计划」)。
 *
 * 隔离手段同 e2e-sidebar-elapsed.mjs:APPDATA 指到临时目录,模型指向脚本内置的假
 * OpenAI 服务,界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),
 * 不碰用户数据与真实实例。
 *
 * 为什么要发一条消息:对话与工作区都是懒创建的,前端的 activeId 也只有发过消息才有;
 * 面板本身只读工作区里的一个文本文件,所以假服务回一句话即可,后续与模型无关。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   (产物无扩展名时改名为 felix-verify.exe)
 *   node scripts/e2e-plan-panel.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');
const MODEL = 'plan-e2e-model';

/** 样本 plan.md:1 条已完成 + 2 条未完成(进度应为 1/3) */
const PLAN_MD = `目标: 端到端验证任务面板
假设: 面板挂在状态栏
未验证项: 无

- [x] R1: 后端解析 plan.md 成任务快照 | 验证: go test | 依赖: -
- [ ] R2: 前端轮询并显示入口 | 验证: npm run build | 依赖: R1
- [ ] R3: 删文件后面板消失 | 验证: 手工删文件 | 依赖: R2
`;

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const app = () => window.go.main.App;
  const activeConv = async () => {
    try {
      const vals = (await app().UIStateLoad()).values || {};
      const idx = JSON.parse(vals['wrc-chat-index-v1'] || '{}');
      return idx.activeId || null;
    } catch (e) { return null; }
  };
  await sleep(2500);

  /* 发一条消息把对话与工作区建起来(假服务回一句,不影响面板) */
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-conv: 没有输入框'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '触发建对话与工作区');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const sendBtn = document.querySelector('button[aria-label="发送消息"]');
  if (!sendBtn) { LOG('no-conv: 没有发送按钮'); return; }
  sendBtn.click();
  await sleep(2500);

  const convId = await activeConv();
  if (!convId) { LOG('no-conv: 索引里没有激活对话'); return; }
  LOG('conv ' + convId);
  const ws = await app().CreateWorkspace(convId);
  LOG('ws ' + ws);

  /* 轮询 DOM:入口出现/消失、面板展开后的内容都上报(状态变化才报,避免刷屏) */
  let last = '';
  let clicked = false;
  let barChecked = false;
  let rectPhase = 0;
  const rectOf = (el) => {
    const r = el.getBoundingClientRect();
    return { left: Math.round(r.left), right: Math.round(r.right), top: Math.round(r.top), bottom: Math.round(r.bottom) };
  };
  setInterval(async () => {
    /* 状态栏入口的 aria-label 是「进度面板」(可见文案「进度 6/6」),弹出的面板本身仍叫「任务面板」 */
    const btn = document.querySelector('button[aria-label="进度面板"]');
    if (btn && !clicked) { clicked = true; btn.click(); }
    const dlg = document.querySelector('[role="dialog"][aria-label="任务面板"]');
    const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
    const state = (btn ? 'ON ' + norm(btn.innerText) : 'OFF') + ' | ' + (dlg ? 'OPEN ' + norm(dlg.innerText) : 'CLOSED');
    if (state !== last) { last = state; LOG('state ' + state); }
    /* 面板里不该再有一条占满宽度的进度横杆(用户要求移除),只保留标题栏的 done/total */
    if (dlg && !barChecked) {
      barChecked = true;
      LOG('bar ' + (dlg.querySelector('.bg-progress-track') ? 'YES' : 'NO'));
    }

    /* 位置实测:先量当前窗口,再把窗口缩小重量一次(缩窗后状态栏项会换布局,面板必须重新钳制) */
    if (dlg && rectPhase === 0) {
      rectPhase = 1;
      LOG('rect normal ' + JSON.stringify(rectOf(dlg)) + ' vw ' + window.innerWidth + ' vh ' + window.innerHeight);
      try {
        window.runtime.WindowSetSize(520, 480);
      } catch (e) {
        LOG('rect-resize-fail ' + (e && e.message ? e.message : e));
      }
      await sleep(1600);
      const d2 = document.querySelector('[role="dialog"][aria-label="任务面板"]');
      LOG(
        'rect small ' + (d2 ? JSON.stringify(rectOf(d2)) : 'MISSING') +
        ' vw ' + window.innerWidth + ' vh ' + window.innerHeight
      );
      /* 再把状态栏右侧的数值项撑宽(等价于用量/token 位数更多时的布局):
       * 那些项变宽 → 「任务」按钮左移 → 面板越界量成比例变大,这才是用户看到的明显截断 */
      document.querySelectorAll('footer .sb-btn .num').forEach((el) => {
        el.textContent = '9,999,999,999';
      });
      // 等面板的位置轮询(1s)把它重新钳制一次;旧实现靠 CSS 自动跟随,这里也会跟着越界
      await sleep(1500);
      const d3 = document.querySelector('[role="dialog"][aria-label="任务面板"]');
      LOG(
        'rect wide-items ' + (d3 ? JSON.stringify(rectOf(d3)) : 'MISSING') +
        ' vw ' + window.innerWidth + ' vh ' + window.innerHeight
      );
      rectPhase = 2;
    }
  }, 300);
  LOG('ready');
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const appData = await mkdtemp(path.join(tmpdir(), 'felix-plan-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];
const states = [];
let planPath = null;

try {
  await mkdir(felixDir, { recursive: true });

  /* 假 OpenAI 服务:一次性回一句话(只为建对话,面板与模型无关) */
  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: '收到。' }, finish_reason: null }] })}\n\n`);
    res.write(`data: ${JSON.stringify({ choices: [{ delta: {}, finish_reason: 'stop' }] })}\n\n`);
    res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 5 } })}\n\n`);
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const apiBase = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${apiBase}/v1`,
        apiKey: 'test-key',
        defaultModel: MODEL,
        models: [MODEL],
        theme: 'dark',
        startMode: 'new',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);

  /* 页面日志用极简 HTTP 服务接收 */
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    const line = body.trim();
    log(`[page] ${line}`);
    if (line.startsWith('state ')) states.push(line.slice(6));
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;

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

  /** 等到 pageLog 里出现满足条件的行 */
  const waitFor = async (pred, what, timeoutMs = 60000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  /* 1) 拿到工作区路径 */
  const wsLine = await waitFor((l) => l.startsWith('ws ') && l.length > 3, '工作区路径');
  const ws = wsLine.slice(3).trim();
  if (!ws) throw new Error('CreateWorkspace 返回空路径');
  planPath = path.join(ws, 'plan.md');
  log(`工作区: ${ws}`);

  /* 2) 写下 plan.md,等状态栏出现「任务 1/3」入口且面板被展开、内容渲染出来 */
  await writeFile(planPath, PLAN_MD, 'utf8');
  const shown = await waitFor(
    (l) => l.startsWith('state ON') && l.includes('1/3') && l.includes('OPEN'),
    '任务入口与面板出现'
  );
  if (!shown.includes('后端解析 plan.md 成任务快照')) {
    failures.push(`面板没渲染出任务行为描述: ${shown}`);
  }
  if (!shown.includes('验证: go test')) {
    failures.push(`面板没渲染出验证方式: ${shown}`);
  }
  if (!shown.includes('端到端验证任务面板')) {
    failures.push(`面板没渲染出目标行: ${shown}`);
  }
  const barLine = await waitFor((l) => l.startsWith('bar '), '面板进度条检测');
  if (barLine.trim() !== 'bar NO') failures.push(`任务面板里仍有进度横杆: ${barLine}`);

  /* 3) 位置校验:当前窗口与缩小后的窗口,面板都必须整块在视口内
   *    (旧实现 absolute right-0 相对状态栏按钮定位,窄窗口下左边缘为负 = 被裁掉) */
  const parseRect = (label, line) => {
    const m = line.match(/^rect [\w-]+ (\{.*\}) vw (\d+) vh (\d+)$/);
    if (!m) {
      failures.push(`${label}: 日志格式不对 ${line}`);
      return null;
    }
    const r = JSON.parse(m[1]);
    const vw = Number(m[2]);
    const vh = Number(m[3]);
    log(`  ${label}: 面板 x ${r.left}..${r.right}(宽 ${r.right - r.left}) y ${r.top}..${r.bottom} / 窗口 ${vw}×${vh}`);
    if (r.left < 0) failures.push(`${label}: 面板左边缘跑出窗口(left=${r.left}, 窗口宽 ${vw})`);
    if (r.right > vw) failures.push(`${label}: 面板右边缘跑出窗口(right=${r.right}, 窗口宽 ${vw})`);
    if (r.top < 0) failures.push(`${label}: 面板上边缘跑出窗口(top=${r.top})`);
    if (r.bottom > vh) failures.push(`${label}: 面板下边缘跑出窗口(bottom=${r.bottom}, 窗口高 ${vh})`);
    if (r.right - r.left < 220) failures.push(`${label}: 面板被压得过窄(${r.right - r.left}px)`);
    if (r.bottom - r.top < 96) failures.push(`${label}: 面板被压得过矮(${r.bottom - r.top}px)`);
    return { r, vw, vh };
  };
  const rectNormal = await waitFor((l) => l.startsWith('rect normal '), '面板矩形(当前窗口)');
  const rectSmall = await waitFor((l) => l.startsWith('rect small '), '面板矩形(缩小窗口)');
  const rectWide = await waitFor((l) => l.startsWith('rect wide-items '), '面板矩形(状态栏项变宽)');
  const normal = parseRect('当前窗口', rectNormal);
  const small = parseRect('缩小窗口', rectSmall);
  const wide = parseRect('状态栏项变宽', rectWide);
  // 窗口最小尺寸是 920×640(main.go 的 MinWidth/MinHeight),所以「窄窗口」就是缩到最小;
  // 只要求确实变小了,否则这条用例根本没验到窄窗口下的钳制
  if (small && normal && small.vw >= normal.vw) {
    failures.push(`窗口没能缩小(${normal.vw} → ${small.vw}),这条用例没验到窄窗口`);
  }
  // 撑宽后按钮明显左移,面板必须跟着重新钳制(left 必须仍 >= 8,不能停在原地越界)
  if (wide && small && wide.r.left < 8) {
    failures.push(`状态栏项变宽后面板没重新钳制(left=${wide.r.left}, 应为 8)`);
  }

  /* 4) 删除 plan.md,入口与面板应自动消失 */
  await rm(planPath, { force: true });
  await waitFor((l) => l.startsWith('state OFF') && l.includes('CLOSED'), '入口与面板消失');

  log(`\n状态变化 ${states.length} 次`);
  server.close();
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(800);
  }
  if (api) api.close();
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  if (planPath) console.log(`  (临时数据目录保留以便排查: ${appData})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
