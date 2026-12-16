/**
 * 端到端验证:agent_wait —— 主对话阻塞等待协同 agent 的事件。
 *
 * 验的是单测覆盖不到的一段(真实界面 + 真实工具循环 + 真实阻塞等待):
 *   1) 主对话的模型调 agent_spawn 派出「写手」,紧接着调 agent_wait 阻塞等它 done;
 *   2) 等待期间(假服务让协同 agent 先挂 3.2s 再上报完成,这段就是等待窗口):
 *      - CollabList 返回的 wait 非空,summary 含目标名字,event 是 done;
 *      - 协同面板顶部出现「主对话正在等待 写手 的收工(完成/出错/销毁)」,且「已等 Ns」在走;
 *      - 状态栏协同按钮上出现脉冲点(aria-label="主对话正在等待协同 agent");
 *   3) 协同 agent 上报完成后:wait 变回 null、面板那一行消失、脉冲点消失,
 *      气泡里的 agent_wait 工具卡显示中文名「等待协同 agent」,结果文本含「等到了」与命中描述;
 *   4) 主对话的收尾正文正常出现。
 *
 * 为什么需要它:等待期间「界面一片安静但其实在等」正是这类功能最容易退化的地方
 * (脉冲点漏刷、面板行不消失、wait 字段残留),这些只有真跑一遍界面才看得见。
 *
 * 隔离手段同 scripts/e2e-collab-panel.mjs:
 *   - APPDATA 指向临时目录(设置/对话/uistate/collab 全在临时区),用完删掉;
 *   - 模型指向脚本内置的假 OpenAI 服务(剧本化响应,不发真请求);
 *   - 界面操作经 FELIX_SELFTEST_JS 注入执行(外部键鼠事件进不了 WebView2),
 *     不设该变量时是空操作,不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix.exe          # → build/bin/felix.exe
 *   node scripts/e2e-collab-wait.mjs
 */
import { spawn } from 'node:child_process';
import { copyFile, mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/* 被测 exe:优先 build/bin/felix-verify.exe(另存一份,不与正在运行的 felix.exe 抢
 * WebView2 用户数据目录 —— 那个目录是按 exe 名/所在目录隔离的,同名第二个实例会
 * 直接报「WebView2 未能正常启动」)。没有就现复制一份到 build/bin 下同目录
 * —— 注意不要复制到 %TEMP%:从系统临时目录启动 WebView2 起不来。 */
const verifyExe = path.join(root, 'build', 'bin', 'felix-verify.exe');
const builtExe = path.join(root, 'build', 'bin', 'felix.exe');
const exeSrc = existsSync(verifyExe) ? verifyExe : builtExe;
/** 真用到 felix.exe 时复制出来的临时副本(收尾删掉) */
let tempExe = '';
const MODEL = 'collab-wait-e2e-model';
const AGENT_NAME = '写手';
/** 协同 agent 第一次请求的延迟:这段就是主对话 agent_wait 的等待窗口(约 3 秒) */
const COLLAB_FIRST_DELAY_MS = 3200;
/** 主对话收尾正文(断言它真的走完了一轮) */
const FINAL_TEXT = '已经收到写手的结论:三章文档写好了。';

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const api = () => (window.go && window.go.main && window.go.main.App) || null;
  /* 协同面板:role=dialog + aria-label(见 CollabPanel.vue) */
  const panel = () => document.querySelector('[role="dialog"][aria-label="协同 agent"]');
  /* 「主对话正在等待 …」那一行是面板里唯一的 aria-live=polite 区块 */
  const waitRow = () => { const d = panel(); return d ? d.querySelector('[aria-live="polite"]') : null; };
  /* 状态栏协同按钮上的脉冲点(等待中才有) */
  const pulseDot = () => document.querySelector('[aria-label="主对话正在等待协同 agent"]');
  const collabBtn = () => document.querySelector('button[aria-label="协同 agent"]');

  /* 主对话 id:UI 索引里 id-* 的那些(协同 agent 的对话 id 是 cl-*,不落索引)。
   * CollabList 要按主对话 id 查,这是从页面内拿到它的唯一途径。 */
  const readConvId = async () => {
    const a = api();
    if (!a) return '';
    try {
      if (a.UIStateLoad) {
        const snap = await a.UIStateLoad();
        const raw = snap && snap.values ? snap.values['wrc-chat-index-v1'] : '';
        if (raw) {
          const idx = JSON.parse(raw);
          const list = Array.isArray(idx && idx.conversations) ? idx.conversations : [];
          const ids = list.map((c) => String((c && c.id) || '')).filter((x) => x && x.indexOf('cl-') !== 0);
          const act = String((idx && idx.activeId) || '');
          if (act && act.indexOf('cl-') !== 0 && ids.indexOf(act) >= 0) return act;
          if (ids.length) return ids[0];
        }
      }
    } catch (e) {}
    try {
      /* 兜底:后端登记过工作区的对话 id */
      if (a.RegisteredWorkspaces) {
        const reg = await a.RegisteredWorkspaces();
        const ids = Object.keys(reg || {}).filter((x) => x.indexOf('cl-') !== 0);
        if (ids.length) return ids[ids.length - 1];
      }
    } catch (e) {}
    return '';
  };

  await sleep(2500);

  /* 发一条消息:模型会先 agent_spawn 派单,再 agent_wait 阻塞等它收工(假服务决定的) */
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-conv: 没有输入框'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '派个写手去写文档,我要等它干完');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(250);
  /* 面板里也有 aria-label=发送消息 的按钮(以用户身份发消息),按对话区第一个定位 */
  const sendBtn = Array.from(document.querySelectorAll('button[aria-label="发送消息"]'))
    .find((b) => !b.closest('[role="dialog"]'));
  if (!sendBtn) { LOG('no-conv: 没有发送按钮'); return; }
  sendBtn.click();
  LOG('sent');

  let convId = '';
  let convLogged = false;
  let waitOnSeen = false;
  let waitOffSeen = false;
  let rowSeen = false;
  let rowGoneSeen = false;
  let pulseSeen = false;
  let pulseGoneSeen = false;
  const elapsedSamples = [];
  let panelClicks = 0;
  let lastClick = 0;
  const t0 = Date.now();

  while (Date.now() - t0 < 60000) {
    if (!convId) {
      convId = await readConvId();
      if (convId && !convLogged) { convLogged = true; LOG('conv ' + convId); }
    }
    /* 后端快照:wait 字段是「主对话正在等待」的权威来源 */
    if (convId && api() && api().CollabList) {
      let r = null;
      try { r = await api().CollabList(convId); } catch (e) { r = null; }
      const w = r && r.wait;
      if (w && !waitOnSeen) {
        waitOnSeen = true;
        LOG('wait-on ' + JSON.stringify({ agents: w.agents, event: w.event, summary: w.summary, since: w.since }));
      }
      if (!w && waitOnSeen && !waitOffSeen) { waitOffSeen = true; LOG('wait-off'); }
    }
    /* 面板:打开一次就够(它自己 2s 兜一次快照 + 后端事件即时刷新) */
    const btn = collabBtn();
    if (btn && !panel() && panelClicks < 6 && Date.now() - lastClick > 700) {
      lastClick = Date.now();
      panelClicks += 1;
      btn.click();
      LOG('panel-open-click ' + panelClicks);
    }
    const row = waitRow();
    if (row) {
      const text = norm(row.innerText);
      if (!rowSeen) { rowSeen = true; LOG('wait-row ' + text); }
      const m = text.match(/已等\\s*(\\d+\\S*)/);
      if (m && elapsedSamples.indexOf(m[1]) < 0) {
        elapsedSamples.push(m[1]);
        LOG('wait-elapsed ' + m[1]);
      }
    } else if (rowSeen && !rowGoneSeen) {
      rowGoneSeen = true;
      LOG('wait-row-gone');
    }
    const dot = pulseDot();
    if (dot && !pulseSeen) { pulseSeen = true; LOG('pulse-on ' + norm(dot.getAttribute('aria-label'))); }
    if (!dot && pulseSeen && !pulseGoneSeen) { pulseGoneSeen = true; LOG('pulse-gone'); }
    if (waitOffSeen && rowGoneSeen && pulseGoneSeen) break;
    await sleep(150);
  }

  /* 气泡里的 agent_wait 工具卡:折叠态只在工具条上露出名字,详情(参数/结果)要点开
   * 本轮的 .round-tools 行才挂载(见 RoundBlock.vue 的 v-if="open");过程折叠行
   * (.process-fold)里是同一轮的工具卡片,也要点开(照 e2e-tool-file-preview 的做法)。 */
  let cardText = '';
  let lastDump = '';
  for (let i = 0; i < 60; i++) {
    if (i === 0 || i % 6 === 0) {
      Array.from(document.querySelectorAll('.round-tools:not(.process-fold)')).forEach((b) => b.click());
      const fold = document.querySelector('.round-tools.process-fold');
      if (fold && i % 12 === 0) fold.click();
      await sleep(400);
    }
    Array.from(document.querySelectorAll('.step.tool .step-head')).forEach((h) => h.click());
    await sleep(120);
    cardText = '';
    const seen = [];
    for (const c of Array.from(document.querySelectorAll('.step.tool'))) {
      const txt = String(c.textContent || '');
      seen.push(norm(txt).slice(0, 80));
      if (txt.indexOf('等待协同 agent') >= 0 || txt.indexOf('agent_wait') >= 0) cardText = norm(txt);
    }
    lastDump = seen.join(' | ');
    if (cardText && cardText.indexOf('等到了') >= 0) break;
    await sleep(400);
  }
  LOG('wait-card ' + (cardText ? cardText.slice(0, 700) : 'MISSING'));
  LOG('wait-card-dump ' + (lastDump || '(没有 .step.tool)'));

  /* 收尾:主对话最后一条助手消息 */
  let finalSeen = false;
  for (let i = 0; i < 40; i++) {
    if ((document.body.innerText || '').indexOf('已经收到写手的结论') >= 0) { finalSeen = true; break; }
    await sleep(400);
  }
  LOG(finalSeen ? 'final-text ok' : 'final-text MISSING');
  LOG('done');
})();`;

/* 注入脚本先自检语法:模板字符串里写错一个括号时 WindowExecJS 会静默失败
 * (页面里什么都不发生、日志一条没有),排查起来非常费劲。 */
try {
  new Function(injectJS.replace(/\{PORT\}/g, '1'));
} catch (e) {
  console.error(`注入脚本语法错误:${e && e.message}`);
  process.exit(1);
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const appData = await mkdtemp(path.join(tmpdir(), 'felix-collab-wait-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];

try {
  if (!existsSync(exeSrc)) {
    throw new Error(`找不到被测 exe:${exeSrc}(先跑 wails build -o felix.exe)`);
  }
  await mkdir(felixDir, { recursive: true });

  /* 假 OpenAI 服务(剧本):
   *   协同 agent(工具表里没有 agent_spawn、有 agent_report):
   *     第 1 次请求 → 先挂 3.2s,再返回 agent_report{text,done:true}(这 3.2s 就是等待窗口);
   *     第 2 次请求(带 agent_report 的结果)→ 返回收尾正文。
   *   主对话:
   *     第 1 次请求 → agent_spawn{name:"写手",task:...};
   *     第 2 次请求(带「已派出协同 agent」的工具结果)→ agent_wait{agent:"写手",event:"done",timeout_sec:20};
   *     第 3 次请求(带「等到了…」的工具结果)→ 收尾正文。
   * 主/协同两侧靠请求体里的工具表区分(工具的可见性由 collabMainOnlyTools /
   * collabAgentOnlyTools 决定,见 collab_run.go)。 */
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
    const toolNames = (Array.isArray(parsed.tools) ? parsed.tools : []).map((t, i) => {
      const fn = t && t.function;
      return (fn && fn.name) || `#${i}`;
    });
    const isCollab = toolNames.includes('agent_report') && !toolNames.includes('agent_spawn');
    const toolResults = msgs
      .filter((m) => m && m.role === 'tool')
      .map((m) => (typeof m.content === 'string' ? m.content : ''))
      .join('\n');

    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const chunk = (o) => res.write(`data: ${JSON.stringify(o)}\n\n`);
    const toolCall = (id, name, argsObj) => {
      chunk({
        choices: [{ delta: { tool_calls: [{ index: 0, id, type: 'function', function: { name, arguments: '' } }] } }],
      });
      chunk({
        choices: [{ delta: { tool_calls: [{ index: 0, function: { arguments: JSON.stringify(argsObj) } }] } }],
      });
      chunk({ choices: [{ delta: {}, finish_reason: 'tool_calls' }] });
    };
    const textReply = (text, usage) => {
      chunk({ choices: [{ delta: { content: text, reasoning_content: '' } }] });
      chunk({ choices: [{ delta: {}, finish_reason: 'stop' }] });
      chunk({ choices: [], usage });
    };

    if (isCollab) {
      if (!toolResults) {
        /* 先挂一会儿:主对话的 agent_wait 就有了一个几秒的等待窗口 */
        await sleep(COLLAB_FIRST_DELAY_MS);
        toolCall('call_report', 'agent_report', {
          text: '三章使用文档写完了,放在 docs/ 目录,索引也更新了。',
          done: true,
        });
      } else {
        textReply('收尾:文档已经写完并交付。', { prompt_tokens: 20, completion_tokens: 8 });
      }
    } else {
      const spawnDone = toolResults.includes('已派出协同 agent');
      const waitDone = toolResults.includes('等到了') || toolResults.includes('等了 ');
      if (!spawnDone) {
        toolCall('call_spawn', 'agent_spawn', {
          name: AGENT_NAME,
          task: '写三章使用文档,放在 docs 目录',
        });
      } else if (!waitDone) {
        toolCall('call_wait', 'agent_wait', { agent: AGENT_NAME, event: 'done', timeout_sec: 20 });
      } else {
        textReply(FINAL_TEXT, { prompt_tokens: 40, completion_tokens: 12 });
      }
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

  /* 用 felix-verify.exe 时直接跑它(名字独立 → WebView2 数据目录独立);
   * 只有退回到 felix.exe 时才在旁边复制一份唯一命名的副本,绝不动原文件
   * (它常常正被宿主进程占用),也绝不放到 %TEMP%。 */
  let exePath = exeSrc;
  if (exeSrc === builtExe) {
    try {
      const copy = path.join(path.dirname(builtExe), `felix-e2e-wait-${process.pid}.exe`);
      await copyFile(exeSrc, copy);
      exePath = copy;
      tempExe = copy;
    } catch (e) {
      log(`[warn] 复制 exe 失败(${e && e.message}),直接跑原文件`);
    }
  }
  log(`被测 exe: ${exePath}`);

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
  /* 起不来(端口/WebView2 环境问题)时别傻等到断言超时:一眼看到原因 */
  let exeDied = '';
  exe.on('exit', (code) => {
    if (code !== 0 && code !== null) exeDied = `被测 exe 提前退出(退出码 ${code})`;
  });

  /* 脚本总时长上限 90s:任何一条断言等不到都立刻报错退出,不无限挂着 */
  const deadline = Date.now() + 90000;
  const waitFor = async (pred, what, timeoutMs = 60000) => {
    const until = Math.min(Date.now() + timeoutMs, deadline);
    while (Date.now() < until) {
      if (exeDied) throw new Error(`${exeDied}:${what} 等不到了`);
      const hit = pageLog.map((l) => l.trim()).find(pred);
      if (hit) return hit;
      await sleep(200);
    }
    throw new Error(`等待超时:${what}`);
  };

  /* ---------- a) 等待期间 ---------- */

  /* a1) 后端快照:wait 非空、指向「写手」、等的是 done */
  const waitOn = await waitFor((l) => l.startsWith('wait-on '), 'CollabList.wait 非空(等待开始)', 60000);
  log(`  等待快照: ${waitOn}`);
  let waitState = null;
  try {
    waitState = JSON.parse(waitOn.slice('wait-on '.length));
  } catch {
    failures.push(`wait-on 日志不是合法 JSON: ${waitOn}`);
  }
  if (waitState) {
    if (!String(waitState.summary || '').includes(AGENT_NAME)) {
      failures.push(`wait.summary 里没有目标名字「${AGENT_NAME}」: ${waitState.summary}`);
    }
    if (waitState.event !== 'done') failures.push(`wait.event 应为 done,实际 ${waitState.event}`);
    if (!Array.isArray(waitState.agents) || !waitState.agents.length) {
      failures.push(`wait.agents 应为目标引用数组,实际 ${JSON.stringify(waitState.agents)}`);
    }
    if (!(typeof waitState.since === 'number' && waitState.since > 0)) {
      failures.push(`wait.since 应为毫秒时间戳,实际 ${waitState.since}`);
    }
  }

  /* a2) 协同面板顶部那一行 */
  const rowLine = await waitFor((l) => l.startsWith('wait-row '), '面板顶部「主对话正在等待」行', 30000);
  log(`  面板等待行: ${rowLine}`);
  if (!rowLine.includes('主对话正在等待')) failures.push(`面板等待行文案不对: ${rowLine}`);
  if (!/已等\s*\d/.test(rowLine)) failures.push(`面板等待行没有「已等 Ns」: ${rowLine}`);

  /* a3) 「已等 Ns」在走(至少出现两个不同的秒数) */
  await waitFor((l) => l.startsWith('wait-off'), '等待结束', 40000);
  const elapsed = pageLog
    .map((l) => l.trim().match(/^wait-elapsed (.+)$/))
    .filter(Boolean)
    .map((m) => m[1]);
  log(`  已等秒数采样: ${[...new Set(elapsed)].join(' / ') || '(无)'}`);
  if (new Set(elapsed).size < 2) {
    failures.push(`「已等 Ns」没有在走(只采到 ${JSON.stringify([...new Set(elapsed)])})`);
  }

  /* a4) 状态栏脉冲点 */
  const pulseOn = await waitFor((l) => l.startsWith('pulse-on'), '状态栏协同按钮上的等待脉冲点', 30000);
  log(`  ${pulseOn} (aria-label 命中)`);

  /* ---------- b) 等待结束(协同 agent 上报完成) ---------- */

  const waitOff = pageLog.map((l) => l.trim()).filter((l) => l === 'wait-off');
  if (!waitOff.length) failures.push('等待结束后 CollabList.wait 没有变回 null');

  await waitFor((l) => l === 'wait-row-gone', '面板等待行消失', 30000);
  log('  面板等待行已消失');

  await waitFor((l) => l === 'pulse-gone', '状态栏脉冲点消失', 30000);
  log('  状态栏脉冲点已消失');

  /* b3) 气泡里的 agent_wait 工具卡:中文名 + 结果文本 */
  const card = await waitFor((l) => l.startsWith('wait-card '), 'agent_wait 工具卡', 40000);
  log(`  agent_wait 工具卡: ${card.slice(0, 300)}…`);
  if (card === 'wait-card MISSING') {
    failures.push('气泡里找不到 agent_wait 的工具卡');
  } else {
    if (!card.includes('等待协同 agent')) failures.push(`工具卡没显示中文名「等待协同 agent」: ${card}`);
    if (!card.includes('等到了')) failures.push(`工具卡结果里没有「等到了」: ${card}`);
    if (!/已结束|上报或提问|有新来信/.test(card)) {
      failures.push(`工具卡结果里没有命中描述(已结束/上报或提问): ${card}`);
    }
    // 等待只终止阻塞:结果里不该附带目标现状清单(轮次/工具次数/用量/最近一行)
    if (card.includes('它们现在的状态') || /工具 \d+ 次/.test(card) || card.includes('↑')) {
      failures.push(`等待结果不该附带目标现状清单: ${card}`);
    }
  }

  /* ---------- c) 收尾 ---------- */
  await waitFor((l) => l === 'final-text ok' || l === 'final-text MISSING', '主对话收尾正文', 40000);
  if (pageLog.some((l) => l.trim() === 'final-text MISSING')) {
    failures.push('主对话最后的助手消息没有出现');
  }
  if (!pageLog.some((l) => l.trim() === 'done')) {
    failures.push('注入脚本没有跑完(检查是否中途 return 或报错)');
  }

  server.close();
} catch (e) {
  failures.push(String((e && e.message) || e));
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(900);
  }
  if (api) api.close();
  /* 临时副本 + 它的 WebView2 数据目录都要清掉(数据目录按 exe 名建在 exe 旁边) */
  if (tempExe) {
    await rm(tempExe, { force: true }).catch(() => {});
    await rm(`${tempExe}.WebView2`, { recursive: true, force: true }).catch(() => {});
  }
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
