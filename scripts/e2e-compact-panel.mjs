/**
 * 端到端验证:上下文面板的第 4 个 tab「上下文」(查看占用构成 + 手动压缩)。
 *
 * 验的是真实 exe 里的一整条链,单测覆盖不到:
 *   1) 上下文弹层只显示「成立」的标签:临时工作区里没有 AGENTS.md / MEMORY.md,
 *      所以只剩「上下文」与「全局记忆」(有才显示,没有不显示);
 *   2) 「上下文」tab 点开能看到占用概览(总量 / 窗口 / 固定开销)与构成清单
 *      (system、工具 schema、逐条消息),清单行的类型徽标不与 label 重复;
 *   3) 点清单某一行弹出详情浮层,正文是该行全文(远长于一行预览),能正常关掉;
 *   4) 清单里有实际消息分类(用户 / 助手),不是一屏空壳;
 *   5) 点「保留质量」后,后端把当前上下文落盘交给压缩子 agent(假模型按
 *      ls → read → write chapter.json 的协议应答),拿回摘要;
 *   6) 压缩完成后前端把摘要与覆盖条数写回会话(uistate 里 compacted.count > 0),
 *      下一次发送才会真的用摘要替换被压段。
 *
 * 隔离手段同其它 e2e:APPDATA 指到临时目录、模型指向脚本内置的假 OpenAI 服务、
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 为什么要连发三条消息:压缩按用户回合切段,并保底保留最近 2 个回合——
 * 少于 3 个回合就没有可压的段,后端会直接报「没有可压缩的旧内容」。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify.exe
 *   node scripts/e2e-compact-panel.mjs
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
const MODEL = 'compact-e2e-model';
const SEG_RE = /input\/[0-9a-f]{8}\.md/g;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);

/** 假模型的压缩流程:ls input/ → 逐段 read → 写 out/chapter.json */
const compressStep = (messages) => {
  const segs = [];
  const read = [];
  for (const m of messages) {
    const role = m.role;
    const content = typeof m.content === 'string' ? m.content : '';
    if (role === 'tool') {
      for (const s of content.match(SEG_RE) || []) if (!segs.includes(s)) segs.push(s);
    } else if (role === 'assistant' && Array.isArray(m.tool_calls)) {
      for (const tc of m.tool_calls) {
        const name = tc.function?.name;
        const args = tc.function?.arguments || '';
        if (name === 'read') {
          const hit = (args.match(SEG_RE) || [])[0];
          if (hit && !read.includes(hit)) read.push(hit);
        }
      }
    }
  }
  const call = (id, name, args) => ({
    role: 'assistant',
    content: '',
    tool_calls: [{ id, type: 'function', function: { name, arguments: JSON.stringify(args) } }],
  });
  if (segs.length === 0) return call('c-ls', 'ls', { path: 'input/' });
  const next = segs.find((s) => !read.includes(s));
  if (next) return call('c-read-' + read.length, 'read', { path: next });
  const chapter = {
    segments: segs.map((s) => path.basename(s, '.md')),
    goal: '端到端验证手动压缩',
    constraints: ['不要动 README.md'],
    state: ['压缩子 agent 已读完全部段'],
  };
  return call('c-write', 'write', { path: 'out/chapter.json', content: JSON.stringify(chapter) });
};

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const app = () => window.go.main.App;
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();
  const activeConv = async () => {
    try {
      const vals = (await app().UIStateLoad()).values || {};
      const idx = JSON.parse(vals['wrc-chat-index-v1'] || '{}');
      return idx.activeId || null;
    } catch (e) { return null; }
  };
  await sleep(2500);

  /* 连发三条消息:压缩按用户回合切段并保底保留最近 2 个回合,少于 3 个回合就压不出东西 */
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-conv: 没有输入框'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  for (const text of ['第一条:建对话', '第二条:补充需求', '第三条:再补充']) {
    desc.set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    /* 先让 Vue 完成一次重渲染:按钮的 disabled 状态依赖输入框内容,
     * 刚 dispatch 完就点会点在仍处于 disabled 的按钮上(点了等于没点) */
    await sleep(300);
    /* 等「发送」按钮可用:上一轮流式播放期间它会变成「停止」 */
    let btn = null;
    for (let i = 0; i < 60; i++) {
      btn = document.querySelector('button[aria-label="发送消息"]');
      if (btn) break;
      await sleep(250);
    }
    if (!btn) { LOG('no-conv: 没有发送按钮'); return; }
    btn.click();
    await sleep(600);
    LOG('send "' + text + '" cleared=' + (ta.value === ''));
    await sleep(2200);
  }
  const idx0v = (await app().UIStateLoad()).values || {};
  const idx0 = JSON.parse(idx0v['wrc-chat-index-v1'] || '{}');
  const conv0 = (idx0.conversations || []).find((x) => x.id === idx0.activeId) || {};
  LOG('conv-keys ' + Object.keys(conv0).join(',') + ' msgLen ' + ((conv0.messages || []).length || 0));

  /* 打开上下文弹层并切到「上下文」tab */
  const ctxBtn = document.querySelector('button[aria-label="上下文"]');
  if (!ctxBtn) { LOG('no-panel: 没有上下文按钮'); return; }
  ctxBtn.click();
  await sleep(700);
  const dlg = document.querySelector('[role="dialog"][aria-label="上下文"]');
  if (!dlg) { LOG('no-panel: 弹层没打开'); return; }
  const tabs = [...dlg.querySelectorAll('.set-tab')].map((el) => norm(el.innerText));
  LOG('tabs ' + JSON.stringify(tabs));
  const ctxTab = [...dlg.querySelectorAll('.set-tab')].find((el) => norm(el.innerText) === '上下文');
  if (!ctxTab) { LOG('no-tab: 没有「上下文」标签'); return; }
  ctxTab.click();
  /* 切到该 tab 才向后端取上下文构成,等概览与清单渲染出来 */
  for (let i = 0; i < 40; i++) {
    await sleep(250);
    if (dlg.querySelector('.ctx-item')) break;
  }
  const overview = norm(dlg.querySelector('.ctx-overview')?.innerText || '');
  LOG('overview ' + overview.slice(0, 300));
  const items = [...dlg.querySelectorAll('.ctx-item')].map((el) => norm(el.innerText));
  LOG('items ' + items.length + ' :: ' + items.slice(0, 4).join(' | '));
  const kinds = [...dlg.querySelectorAll('.ctx-kind')].map((el) => norm(el.innerText));
  LOG('kinds ' + JSON.stringify([...new Set(kinds)]));

  /* 徽标不与 label 重复:同一行里「用户 用户 …」「工具 工具 schema …」都算重复 */
  const rows = [...dlg.querySelectorAll('.ctx-item')].map((el) => ({
    kind: norm(el.querySelector('.ctx-kind')?.innerText || ''),
    label: norm(el.querySelector('.ctx-label')?.innerText || ''),
  }));
  LOG('rows ' + JSON.stringify(rows.slice(0, 6)));
  LOG('dup ' + JSON.stringify(rows.filter((r) => r.label && (r.label === r.kind || r.label.startsWith(r.kind + ' ')))));

  /* 点清单某一行 → 弹出详情浮层,正文是该行全文(远长于一行预览) */
  const firstRow = dlg.querySelector('.ctx-item');
  firstRow.click();
  await sleep(1200);
  const detailDlg = document.querySelector('[role="dialog"][aria-label="上下文详情"]');
  LOG('detail ' + JSON.stringify({
    open: !!detailDlg,
    meta: norm(detailDlg?.querySelector('.ctx-detail-meta')?.innerText || ''),
    textLen: (detailDlg?.querySelector('.ctx-detail-text')?.textContent || '').length,
  }));
  /* 详情遮罩会挡住面板,先关掉再继续压缩流程 */
  detailDlg?.querySelector('button[aria-label="关闭上下文详情"]')?.click();
  await sleep(500);
  LOG('detail-closed ' + !document.querySelector('[role="dialog"][aria-label="上下文详情"]'));

  const buttons = [...dlg.querySelectorAll('button')].map((el) => norm(el.innerText));
  LOG('buttons ' + JSON.stringify(buttons));
  /* 布局断言:概要卡(含压缩与刷新按钮)必须在固定区里,只有构成清单跟随滚动 */
  const pinned = dlg.querySelector('.ctx-pinned');
  const scroll = dlg.querySelector('.ctx-scroll');
  LOG('pinned ' + JSON.stringify({
    overviewInPinned: !!pinned?.querySelector('.ctx-overview'),
    overviewInScroll: !!scroll?.querySelector('.ctx-overview'),
    actions: [...dlg.querySelectorAll('.ctx-overview .ctx-actions button')].map((el) => norm(el.innerText)),
  }));
  const quality = [...dlg.querySelectorAll('button')].find((el) => norm(el.innerText) === '保留质量');
  const maxBtn = [...dlg.querySelectorAll('button')].find((el) => norm(el.innerText) === '极致压缩');
  if (!quality || !maxBtn) { LOG('no-buttons: 两档压缩率按钮不全'); return; }
  quality.click();

  /* 等结果提示:成功 = 已压缩…;失败 = 后端报错(把原文带出来便于排查) */
  let last = '';
  for (let i = 0; i < 200; i++) {
    await sleep(500);
    const cur = document.querySelector('[role="dialog"][aria-label="上下文"]');
    const text = norm(cur ? cur.innerText : '');
    if (text !== last) { last = text; }
    if (text.includes('已压缩')) { LOG('done ' + text.slice(0, 200)); break; }
    if (text.includes('失败') || text.includes('没有可压缩')) { LOG('error ' + text.slice(0, 300)); break; }
  }
  const convId = await activeConv();
  if (!convId) { LOG('no-conv-id'); return; }
  LOG('conv ' + convId);
  /* UI 状态落盘有防抖:压缩完立刻读可能还是旧值,轮询一小会儿 */
  for (let i = 0; i < 15; i++) {
    await sleep(800);
    const vals = (await app().UIStateLoad()).values || {};
    const idx = JSON.parse(vals['wrc-chat-index-v1'] || '{}');
    const conv = (idx.conversations || []).find((c) => c.id === convId) || {};
    if (conv.compacted && conv.compacted.count > 0) {
      LOG('compacted ' + JSON.stringify(conv.compacted));
      return;
    }
  }
  LOG('compacted null');
})();`;

let failures = [];
const pageLog = [];
const states = [];

let exe = null;
let api = null;
let appData = '';

try {
  appData = await mkdtemp(path.join(tmpdir(), 'felix-compact-e2e-'));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });

  let compressCalls = 0;
  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let payload = {};
    try {
      payload = JSON.parse(body);
    } catch {
      /* 忽略:下面按普通对话处理 */
    }
    /* 压缩子 agent 的调用:非流式 + 带 tools(普通对话是流式、也带 tools,不能只看 tools) */
    if (payload.stream === false && Array.isArray(payload.tools) && payload.tools.length > 0) {
      compressCalls++;
      const msg = compressStep(payload.messages || []);
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ choices: [{ message: msg, finish_reason: 'stop' }] }));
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
        compressThreshold: 70,
      },
      null,
      2
    )
  );

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    const line = body.trim();
    log(`[page] ${line}`);
    if (
      line.startsWith('tabs ') ||
      line.startsWith('buttons ') ||
      line.startsWith('done ') ||
      line.startsWith('error ')
    ) {
      states.push(line);
    }
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const waitFor = async (pred, what, timeoutMs = 120000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  const tabsLine = await waitFor((l) => l.startsWith('tabs '), '上下文面板标签');
  const tabs = JSON.parse(tabsLine.slice(5));
  if (!tabs.includes('上下文')) failures.push(`上下文面板没有「上下文」标签: ${JSON.stringify(tabs)}`);
  if (!tabs.includes('全局记忆')) failures.push(`上下文面板没有「全局记忆」标签: ${JSON.stringify(tabs)}`);
  /* 临时工作区里既没有 AGENTS.md 也没有 MEMORY.md:这两份文件的标签不该出现
   * (有才显示,没有不显示 —— 否则打开面板看到的是一堆空编辑器) */
  for (const gone of ['项目规范', '工作区记忆']) {
    if (tabs.includes(gone)) failures.push(`文件不存在时不该显示「${gone}」标签: ${JSON.stringify(tabs)}`);
  }

  /* 徽标与 label 不重复 */
  const rowsLine = await waitFor((l) => l.startsWith('rows '), '构成清单行');
  if (!rowsLine.includes('"kind"')) failures.push(`清单行没解析出来: ${rowsLine}`);
  const dupLine = await waitFor((l) => l.startsWith('dup '), '清单行重复检查');
  const dupRows = JSON.parse(dupLine.slice(4));
  if (dupRows.length) failures.push(`清单行出现徽标与 label 重复: ${dupLine}`);

  /* 点开某一行的详情:浮层打开、有元信息、正文比一行预览长 */
  const detailLine = await waitFor((l) => l.startsWith('detail '), '上下文详情浮层');
  const detail = JSON.parse(detailLine.slice(7));
  if (!detail.open) failures.push(`点清单行没打开详情浮层: ${detailLine}`);
  if (!/token/.test(detail.meta || '')) failures.push(`详情浮层缺少用量信息: ${detailLine}`);
  if (!(detail.textLen > 200)) failures.push(`详情正文过短(${detail.textLen} 字),不像全文: ${detailLine}`);
  const detailClosed = await waitFor((l) => l.startsWith('detail-closed '), '详情浮层关闭');
  if (detailClosed.trim() !== 'detail-closed true') failures.push(`详情浮层没关掉: ${detailClosed}`);

  /* 上下文查看:概览要有数字,清单要列出实际消息(至少 system/工具 + 用户/助手) */
  const overviewLine = await waitFor((l) => l.startsWith('overview '), '上下文占用概览');
  if (!/token/.test(overviewLine)) failures.push(`概览里没有 token 数字: ${overviewLine}`);
  if (!overviewLine.includes('固定开销')) failures.push(`概览缺少固定开销明细: ${overviewLine}`);

  const itemsLine = await waitFor((l) => l.startsWith('items '), '上下文构成清单');
  const itemCount = Number(itemsLine.slice(6).split(' :: ')[0]);
  if (!(itemCount > 2)) failures.push(`构成清单条数 = ${itemCount}, want > 2: ${itemsLine}`);

  const kindsLine = await waitFor((l) => l.startsWith('kinds '), '构成清单分类');
  const kinds = JSON.parse(kindsLine.slice(6));
  for (const want of ['系统', '工具', '用户', '助手']) {
    if (!kinds.includes(want)) failures.push(`清单里缺少「${want}」类项目: ${kindsLine}`);
  }

  const btnsLine = await waitFor((l) => l.startsWith('buttons '), '压缩按钮');
  const btns = JSON.parse(btnsLine.slice(8));
  if (!btns.includes('保留质量')) failures.push(`缺少「保留质量」按钮: ${btnsLine}`);
  if (!btns.includes('极致压缩')) failures.push(`缺少「极致压缩」按钮: ${btnsLine}`);

  /* 布局:概要卡在固定区(不在滚动区里),压缩两档与刷新都在概要卡内 */
  const pinnedLine = await waitFor((l) => l.startsWith('pinned '), '上下文固定区布局');
  const pinned = JSON.parse(pinnedLine.slice(7));
  if (!pinned.overviewInPinned) failures.push(`概要卡不在固定区 .ctx-pinned 内: ${pinnedLine}`);
  if (pinned.overviewInScroll) failures.push(`概要卡仍在滚动区 .ctx-scroll 内(应固定): ${pinnedLine}`);
  for (const want of ['保留质量', '极致压缩', '刷新']) {
    if (!pinned.actions.includes(want)) failures.push(`「${want}」不在概要卡操作区里: ${pinnedLine}`);
  }

  const doneLine = await waitFor((l) => l.startsWith('done ') || l.startsWith('error '), '压缩结果');
  if (doneLine.startsWith('error ')) {
    // 注入侧只在后端报错时打 error 前缀(文案可能被截断,失败原因仍然可读)
    failures.push(`压缩失败: ${doneLine}`);
  }

  const compactedLine = await waitFor((l) => l.startsWith('compacted '), '会话 compacted 状态');
  const compacted = JSON.parse(compactedLine.slice(10));
  if (!compacted || !(compacted.count > 0)) {
    failures.push(`压缩后 compacted.count 应 > 0,实际 ${compactedLine}`);
  }
  if (!compacted?.summary || !String(compacted.summary).includes('目标')) {
    failures.push(`摘要内容不像渲染后的产物: ${compactedLine.slice(0, 200)}`);
  }
  if (compressCalls === 0) failures.push('假服务没收到压缩子 agent 的请求(链路没走通)');

  log(`\n压缩子 agent 调用 ${compressCalls} 次`);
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
