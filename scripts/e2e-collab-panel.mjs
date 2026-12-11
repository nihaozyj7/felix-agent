/**
 * 端到端验证:协同 agent(多对话互联)的状态栏入口与面板。
 *
 * 验的是一整条链(单测覆盖不到「真实界面 + 真实工具循环」这段):
 *   1) 派单前这个对话没有协同 agent,状态栏不出现协同入口(没有就不显示);
 *   2) 主对话的模型调用 agent_spawn → 协同 agent 真的被派出去并跑起来,
 *      状态栏出现「协同 N」入口;
 *   3) 点开面板能看到它(名字/状态/最近活动),且面板向上弹(底边在按钮上方);
 *   3b) 面板不是黑箱:收起态就有 token 用量与工具调用次数;
 *   3c) 「过程」页滚出请求/工具调用/工具结果/收尾日志;
 *   3d) 「输出」页能看到它写的正文;
 *   4) 展开「往来」能看到派单消息;
 *   5) 面板位置被钳制在视口内:量当前窗口与缩到最小窗口(520×480)两次矩形,
 *      两次都要求整块在视口内(状态栏按钮不在窗口右端,写死 absolute 会被裁);
 *   6) 点销毁 → 全部销毁后入口与面板一起消失(没有就不显示)。
 *
 * 隔离手段同 e2e-plan-panel.mjs:APPDATA 指到临时目录,模型指向脚本内置的假 OpenAI 服务,
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify.exe
 *   node scripts/e2e-collab-panel.mjs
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
const MODEL = 'collab-e2e-model';
const AGENT_NAME = '写手';

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const panel = () => document.querySelector('[role="dialog"][aria-label="协同 agent"]');
  const rectOf = (el) => {
    const r = el.getBoundingClientRect();
    return { left: Math.round(r.left), right: Math.round(r.right), top: Math.round(r.top), bottom: Math.round(r.bottom) };
  };
  await sleep(2500);

  /* 派单前:这个对话还没有协同 agent,状态栏不该有这个入口(用户要求:没有就不显示) */
  if (!document.querySelector('button[aria-label="协同 agent"]')) LOG('pre-hidden');

  /* 发一条消息:模型会调用 agent_spawn 把任务派出去(假服务决定的) */
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-conv: 没有输入框'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '把写文档这件事派给协同 agent');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const sendBtn = document.querySelector('button[aria-label="发送消息"]');
  if (!sendBtn) { LOG('no-conv: 没有发送按钮'); return; }
  sendBtn.click();

  /* 等协同 agent 跑起来(派单 + 它自己的第一轮) */
  await sleep(5000);

  const btn = document.querySelector('button[aria-label="协同 agent"]');
  if (!btn) { LOG('no-btn: 状态栏没有协同按钮'); return; }
  LOG('badge ' + norm(btn.innerText));
  const btnRect = btn.getBoundingClientRect();
  LOG('btn top ' + Math.round(btnRect.top) + ' bottom ' + Math.round(btnRect.bottom));
  btn.click();
  await sleep(600);

  let last = '';
  let phase = 0;
  let rectNormalSent = false;
  let stopClicked = false;
  let goneSent = false;
  setInterval(async () => {
    const dlg = panel();
    const state = dlg ? 'OPEN ' + norm(dlg.innerText) : 'CLOSED';
    if (state !== last) { last = state; LOG('state ' + state); }
    /* 销毁后所有 agent 都没了:状态栏入口应当整个消失(没有就不显示) */
    if (stopClicked && !goneSent && !document.querySelector('button[aria-label="协同 agent"]')) {
      goneSent = true;
      LOG('entry-gone');
    }
    if (!dlg) return;

    if (!rectNormalSent) {
      rectNormalSent = true;
      LOG('rect normal ' + JSON.stringify(rectOf(dlg)) + ' vw ' + window.innerWidth + ' vh ' + window.innerHeight);
      /* 元信息条:面板不能是黑箱 —— 收起态就要看得见「烧了多少 token / 调了几次工具」 */
      LOG('meta ' + norm(dlg.innerText));
      const tabBtn = (re) => Array.from(dlg.querySelectorAll('button')).find((b) => re.test(b.innerText));
      /* 「过程」页:每次请求、每个工具调用都要滚出来 */
      const logTab = tabBtn(/^过程/);
      if (logTab) { logTab.click(); await sleep(500); LOG('logtab ' + norm(dlg.innerText)); }
      else LOG('no-logtab');
      /* 「往来」页:派单消息 */
      const openBtn = tabBtn(/^往来/);
      if (openBtn) { openBtn.click(); await sleep(400); LOG('expanded ' + norm(dlg.innerText)); }
      /* 「输出」页:各轮正文全文 */
      const outTab = tabBtn(/^输出/);
      if (outTab) { outTab.click(); await sleep(400); LOG('outtab ' + norm(dlg.innerText)); }
      else LOG('no-outtab');
      /* 缩小窗口,面板必须重新钳制 */
      try { window.runtime.WindowSetSize(520, 480); } catch (e) {}
      await sleep(1800);
      const d2 = panel();
      LOG('rect small ' + (d2 ? JSON.stringify(rectOf(d2)) : 'MISSING') + ' vw ' + window.innerWidth + ' vh ' + window.innerHeight);
      // 恢复窗口,方便看销毁按钮
      try { window.runtime.WindowSetSize(1100, 760); } catch (e) {}
      await sleep(900);
      const d3 = panel();
      if (d3) {
        const del = d3.querySelector('button[aria-label="销毁该协同 agent"]');
        if (del) { del.click(); stopClicked = true; LOG('stopped-clicked'); }
        else LOG('no-stop-btn');
      }
    }
  }, 300);
  LOG('ready');
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const appData = await mkdtemp(path.join(tmpdir(), 'felix-collab-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });

  /* 假 OpenAI 服务:
   *   - 协同 agent 的请求(prompt 里有「## 你的任务」)→ 直接回正文;
   *   - 主对话第一轮 → 返回 agent_spawn 工具调用;
   *   - 主对话第二轮(已有 tool 结果)→ 回正文。 */
  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let parsed = {};
    try {
      parsed = JSON.parse(body);
    } catch {
      /* ignore */
    }
    const msgs = Array.isArray(parsed.messages) ? parsed.messages : [];
    const text = msgs.map((m) => (typeof m.content === 'string' ? m.content : '')).join('\n');
    const isCollab = text.includes('## 你的任务') || text.includes('主对话的引导');
    const hasToolResult = msgs.some((m) => m.role === 'tool');

    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const chunk = (o) => res.write(`data: ${JSON.stringify(o)}\n\n`);
    if (isCollab) {
      /* 协同 agent:先调一次工具(ls),拿到结果后再输出正文 ——
       * 面板的过程页必须能看见「调了什么工具、结果是什么」,这是「不是黑箱」的核心 */
      if (!hasToolResult) {
        chunk({
          choices: [
            {
              delta: {
                tool_calls: [{ index: 0, id: 'call_ls', type: 'function', function: { name: 'ls', arguments: '' } }],
              },
            },
          ],
        });
        chunk({
          choices: [
            { delta: { tool_calls: [{ index: 0, function: { arguments: JSON.stringify({ path: '.' }) } }] } },
          ],
        });
        chunk({ choices: [{ delta: {}, finish_reason: 'tool_calls' }] });
      } else {
        chunk({ choices: [{ delta: { content: '我先列提纲,然后逐章写。', reasoning_content: '' } }] });
        chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
        chunk({ choices: [], usage: { prompt_tokens: 20, completion_tokens: 8 } });
      }
    } else if (!hasToolResult) {
      chunk({
        choices: [
          {
            delta: {
              tool_calls: [
                { index: 0, id: 'call_spawn', type: 'function', function: { name: 'agent_spawn', arguments: '' } },
              ],
            },
          },
        ],
      });
      chunk({
        choices: [
          {
            delta: {
              tool_calls: [
                {
                  index: 0,
                  function: {
                    arguments: JSON.stringify({ name: AGENT_NAME, task: '写三章使用文档,放在 docs 目录' }),
                  },
                },
              ],
            },
          },
        ],
      });
      chunk({ choices: [{ delta: {}, finish_reason: 'tool_calls' }] });
    } else {
      chunk({ choices: [{ delta: { content: '已安排写手去做,我这边等它的进展。', reasoning_content: '' } }] });
      chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
      chunk({ choices: [], usage: { prompt_tokens: 30, completion_tokens: 9 } });
    }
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
        permissionMode: 'auto',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim()}`);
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

  const waitFor = async (pred, what, timeoutMs = 90000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  /* 0) 派单前状态栏不该有协同入口 */
  await waitFor((l) => l === 'pre-hidden' || l.startsWith('no-conv:'), '派单前没有协同入口');

  /* 1) 状态栏出现协同入口,数字是还在干活的个数 */
  const badge = await waitFor((l) => l.startsWith('badge '), '状态栏协同入口');
  if (!/协同/.test(badge)) failures.push(`状态栏协同入口文案不对: ${badge}`);
  const btnLine = await waitFor((l) => l.startsWith('btn top '), '协同按钮矩形');
  const btnTop = Number((btnLine.match(/^btn top (\d+)/) || [])[1] || 0);

  /* 2) 面板展开且显示协同 agent 的名字与状态 */
  const opened = await waitFor((l) => l.startsWith('state OPEN'), '协同面板展开');
  if (!opened.includes(AGENT_NAME)) failures.push(`面板里看不到协同 agent 名字「${AGENT_NAME}」: ${opened}`);
  if (!/运行中|待命|已完成/.test(opened)) failures.push(`面板里没有状态胶囊: ${opened}`);

  /* 3) 展开「往来」能看到派单消息 */
  const expanded = await waitFor((l) => l.startsWith('expanded '), '展开消息往来');
  if (!/派单/.test(expanded)) failures.push(`展开往来后没看到派单消息: ${expanded}`);
  if (!expanded.includes('写三章')) failures.push(`往来里没看到任务原话: ${expanded}`);

  /* 3b) 面板不能是黑箱:收起态就把「干什么 / 在干什么 / 上次输出 / 工具 / 用量」全摆出来 */
  const meta = await waitFor((l) => l.startsWith('meta '), '元信息条');
  if (!/个工具调用/.test(meta)) failures.push(`面板没显示工具调用次数: ${meta}`);
  if (!/↑\d/.test(meta)) failures.push(`面板没显示 token 用量: ${meta}`);
  if (!/任务/.test(meta) || !/写三章/.test(meta)) failures.push(`卡片没显示「它是干什么的」: ${meta}`);
  if (!/正在/.test(meta)) failures.push(`卡片没显示「此刻在干什么」: ${meta}`);
  if (!/输出/.test(meta)) failures.push(`卡片没显示上一次输出的正文: ${meta}`);
  /* 工具行只给名字(不给详情、点了不响应):假服务里它调了 ls */
  if (!/列出目录/.test(meta)) failures.push(`工具行没显示工具名: ${meta}`);
  /* 模型与主对话一致,不要占一行 */
  if (meta.includes(MODEL)) failures.push(`卡片不该显示模型名: ${meta}`);

  /* 3c) 「过程」页:请求、工具调用、结果、用量都要滚出来 */
  const logtab = await waitFor((l) => l.startsWith('logtab ') || l === 'no-logtab', '「过程」页');
  if (logtab === 'no-logtab') failures.push('面板里没有「过程」页');
  else {
    if (!/轮开始/.test(logtab)) failures.push(`过程日志里没有请求记录: ${logtab}`);
    if (!/调用 ls/.test(logtab)) failures.push(`过程日志里没有工具调用记录: ${logtab}`);
    if (!/完成 ls/.test(logtab)) failures.push(`过程日志里没有工具结果记录: ${logtab}`);
    if (!/token 用量|本轮结束/.test(logtab)) failures.push(`过程日志里没有用量/收尾记录: ${logtab}`);
  }

  /* 3d) 「输出」页:它写出来的正文全文 */
  const outtab = await waitFor((l) => l.startsWith('outtab ') || l === 'no-outtab', '「输出」页');
  if (outtab === 'no-outtab') failures.push('面板里没有「输出」页');
  else if (!/列提纲/.test(outtab)) failures.push(`输出页里没看到它写的正文: ${outtab}`);

  /* 4) 位置钳制:当前窗口与最小窗口都整块在视口内 */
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
    if (r.left < 0) failures.push(`${label}: 左边缘跑出窗口(left=${r.left})`);
    if (r.right > vw) failures.push(`${label}: 右边缘跑出窗口(right=${r.right}, 窗口宽 ${vw})`);
    if (r.top < 0) failures.push(`${label}: 上边缘跑出窗口(top=${r.top})`);
    if (r.bottom > vh) failures.push(`${label}: 下边缘跑出窗口(bottom=${r.bottom}, 窗口高 ${vh})`);
    if (r.right - r.left < 220) failures.push(`${label}: 面板被压得过窄(${r.right - r.left}px)`);
    return { r, vw, vh };
  };
  const normal = parseRect('当前窗口', await waitFor((l) => l.startsWith('rect normal '), '面板矩形(当前窗口)'));
  /* 面板从状态栏向上弹:底边必须在按钮顶上方(否则就是改回了向下弹) */
  if (normal && btnTop && normal.r.bottom > btnTop) {
    failures.push(`面板没有向上弹(面板底 ${normal.r.bottom} > 按钮顶 ${btnTop})`);
  }
  const small = parseRect('最小窗口', await waitFor((l) => l.startsWith('rect small '), '面板矩形(最小窗口)'));
  if (normal && small && small.vw >= normal.vw) {
    failures.push(`窗口没能缩小(${normal.vw} → ${small.vw}),这条用例没验到窄窗口`);
  }

  /* 5) 点销毁;6) 全部销毁后入口与面板一起消失(没有就不显示) */
  await waitFor((l) => l === 'stopped-clicked' || l === 'no-stop-btn', '点销毁按钮');
  if (pageLog.some((l) => l.trim() === 'no-stop-btn')) failures.push('面板里没有销毁按钮');
  await waitFor(() => pageLog.some((l) => l.trim() === 'entry-gone'), '销毁后状态栏入口消失');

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
  console.log(`  (临时数据目录保留以便排查: ${appData})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
