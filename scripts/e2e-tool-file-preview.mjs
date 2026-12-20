/**
 * 端到端验证:工具详情里的「读取的文件」入口 + 交付卡片的图片预览。
 *
 * 验的是真界面 + 真文件系统这一整链(单测只覆盖 Go 侧解析,前端这条链路测不到):
 *   1) read 过一次文本文件 → 展开工具详情能看到「读取的文件」一行,点开弹出文本预览,
 *      内容就是文件正文(证据:预览层里出现文件里的标记文本);
 *   2) read 过一次图片 → 同一行点开弹出图片预览,<img> 的 src 是 data:image/…;
 *   3) show_files 交付的图片卡片给出「🖼 预览」,点开同样是图片预览层。
 *
 * 隔离手段同 e2e-plan-panel.mjs:APPDATA 指到临时目录,模型指向脚本内置的假 OpenAI 服务,
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 流程:页面先发一条普通消息把对话/工作区建起来 → Node 往工作区写 note.txt 与 pic.png
 * → 页面确认两个文件出现在工作区清单后再发「读取文件」→ 假服务回三个工具调用
 * (read note.txt / read pic.png / show_files pic.png)→ 页面展开详情逐个点开预览。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   (产物无扩展名时改名为 felix-verify.exe)
 *   node scripts/e2e-tool-file-preview.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import zlib from 'node:zlib';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');
const MODEL = 'tool-preview-e2e-model';

/** 文本文件里的标记:预览层出现它 = 确实读到了这个文件 */
const NOTE_MARKER = 'NOTE_MARKER_9f3a';
const NOTE_TXT = `# 测试笔记\n\n${NOTE_MARKER}\n`;

/** 最小合法 PNG(1×1 纯色),供 read 与 show_files 走图片链路 */
function tinyPng() {
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const body = Buffer.concat([Buffer.from(type, 'ascii'), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(body) >>> 0);
    return Buffer.concat([len, body, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(1, 0);
  ihdr.writeUInt32BE(1, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // truecolor
  const raw = Buffer.from([0, 200, 60, 60]); // 一行:过滤字节 + RGB
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', zlib.deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}

function crc32(buf) {
  let c = ~0;
  for (const b of buf) {
    c ^= b;
    for (let k = 0; k < 8; k++) c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
  }
  return ~c;
}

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
  const send = async (text) => {
    const ta = document.querySelector('textarea');
    if (!ta) { LOG('no-textarea'); return false; }
    const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    desc.set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(250);
    const btn = document.querySelector('button[aria-label="发送消息"]');
    if (!btn) { LOG('no-send-btn'); return false; }
    btn.click();
    return true;
  };
  await sleep(2500);

  /* 1) 建对话与工作区 */
  if (!(await send('先建一个对话'))) return;
  await sleep(2500);
  const convId = await activeConv();
  if (!convId) { LOG('no-conv'); return; }
  LOG('conv ' + convId);
  const ws = await app().CreateWorkspace(convId);
  LOG('ws ' + ws);

  /* 2) 等 Node 把两个文件写进工作区(@ 文件清单是只读接口,顺便验证它看得见) */
  let ready = false;
  for (let i = 0; i < 40; i++) {
    const list = await app().ListWorkspaceFiles(convId).catch(() => null);
    const names = (list && list.entries ? list.entries : []).map((e) => e.rel);
    if (names.includes('note.txt') && names.includes('pic.png')) { ready = true; break; }
    await sleep(300);
  }
  LOG('files-ready ' + ready);

  /* 3) 发「读取文件」:假服务回 read note.txt / read pic.png / show_files pic.png */
  if (!(await send('读取文件'))) return;

  /* 4) 等这一轮真的结束(收尾回答已进 DOM 且没有「停止生成」),再展开工具详情。
   * 别按工具条计数判断:过程折叠入口的 meta 是快照,位数未必等于实际到达的工具数 */
  let done = false;
  for (let i = 0; i < 160; i++) {
    await sleep(300);
    const stop = document.querySelector('button[aria-label="停止生成"]');
    if (!stop && document.body.innerText.includes('文件都读完了')) { done = true; break; }
  }
  LOG('round-done ' + done);
  /* 展开过程折叠区(更早的组)→ 再展开各组的工具条 → 再展开每张工具卡片 */
  const fold = document.querySelector('.round-tools.process-fold');
  if (fold) fold.click();
  await sleep(700);
  [...document.querySelectorAll('.round-tools:not(.process-fold)')].forEach((b) => b.click());
  await sleep(700);
  [...document.querySelectorAll('.step.tool .step-head')].forEach((h) => h.click());
  await sleep(800);

  const rows = [...document.querySelectorAll('.read-file')];
  LOG('read-file-rows ' + rows.length + ' :: ' + rows.map((r) => norm(r.innerText)).join(' | '));

  const closeOverlay = async () => {
    const btn = document.querySelector('button[aria-label="关闭预览"]');
    if (btn) btn.click();
    else window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    await sleep(400);
  };

  /* 5) 文本文件:点第一行(等 Node 侧确认顺序,见脚本注释),期待文本预览层出现文件正文 */
  if (rows.length < 2) { LOG('FAIL 读取的文件行数不足'); return; }
  const textRow = rows.find((r) => norm(r.innerText).includes('note.txt'));
  if (!textRow) { LOG('FAIL 没找到 note.txt 那一行'); return; }
  textRow.click();
  await sleep(1200);
  const tp = document.querySelector('.text-preview-body');
  const tpText = tp ? norm(tp.innerText) : '';
  LOG('text-preview ' + (tpText.includes('${NOTE_MARKER}') ? 'OK' : 'MISSING ' + tpText.slice(0, 120)));
  await closeOverlay();

  /* 6) 图片:点 pic.png 那一行,期待图片预览层的 <img> 是本地图片 URL(见 localimage.go) */
  const imgRow = rows.find((r) => norm(r.innerText).includes('pic.png'));
  if (!imgRow) { LOG('FAIL 没找到 pic.png 那一行'); return; }
  imgRow.click();
  await sleep(1500);
  let img = document.querySelector('.img-preview');
  LOG('image-preview ' + (img && String(img.getAttribute('src')).startsWith('/__felix/img/') ? 'OK' : 'MISSING'));
  await closeOverlay();

  /* 7) 交付卡片(show_files)里的图片也要能预览 */
  const cardBtn = [...document.querySelectorAll('.delivery-item.photo .delivery-main')].find((b) => norm(b.innerText).includes('预览'));
  LOG('attach-preview-btn ' + (cardBtn ? 'FOUND :: ' + norm(cardBtn.innerText) : 'MISSING'));
  if (cardBtn) {
    cardBtn.click();
    await sleep(1500);
    img = document.querySelector('.img-preview');
    LOG('attach-preview ' + (img && String(img.getAttribute('src')).startsWith('/__felix/img/') ? 'OK' : 'MISSING'));
    await closeOverlay();
  }
  LOG('finished');
})();`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const appData = await mkdtemp(path.join(tmpdir(), 'felix-toolpreview-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
let api = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });

  /* 假 OpenAI 服务:一轮普通回答(建对话)+ 一轮三个工具调用 + 收尾回答 */
  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let hasToolResult = false;
    try {
      const parsed = JSON.parse(body);
      hasToolResult = (parsed.messages || []).some((m) => m.role === 'tool');
    } catch {
      /* ignore */
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const delta = (d, finish = null) =>
      res.write(`data: ${JSON.stringify({ choices: [{ delta: d, finish_reason: finish }] })}\n\n`);
    if (hasToolResult) {
      delta({ content: '文件都读完了。' });
      delta({}, 'stop');
    } else {
      const call = (index, id, name, args) =>
        delta({
          tool_calls: [{ index, id, type: 'function', function: { name, arguments: JSON.stringify(args) } }],
        });
      call(0, 'call_read_txt', 'read', { path: 'note.txt' });
      call(1, 'call_read_img', 'read', { path: 'pic.png' });
      call(2, 'call_show', 'show_files', { files: ['pic.png'], intro: '交付的图片' });
      delta({}, 'tool_calls');
    }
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

  /* 工作区路径一出来就把两个样本文件写进去(页面自己会轮询等它们就位) */
  const wsLine = await waitFor((l) => l.startsWith('ws ') && l.length > 3, '工作区路径');
  const ws = wsLine.slice(3).trim();
  if (!ws) throw new Error('CreateWorkspace 返回空路径');
  await writeFile(path.join(ws, 'note.txt'), NOTE_TXT, 'utf8');
  await writeFile(path.join(ws, 'pic.png'), tinyPng());
  log(`工作区: ${ws}`);

  const ready = await waitFor((l) => l.startsWith('files-ready'), '页面看到两个文件');
  if (ready !== 'files-ready true') failures.push(`工作区文件没就绪: ${ready}`);

  const rowsLine = await waitFor((l) => l.startsWith('read-file-rows'), '工具详情里的读取入口');
  const rowCount = Number(rowsLine.match(/read-file-rows (\d+)/)?.[1] || 0);
  if (rowCount < 2) failures.push(`「读取的文件」行数应为 2(read note.txt / read pic.png),实际 ${rowCount}: ${rowsLine}`);
  if (!rowsLine.includes('note.txt') || !rowsLine.includes('pic.png')) {
    failures.push(`两行里应各显示一个文件路径: ${rowsLine}`);
  }

  const textPreview = await waitFor((l) => l.startsWith('text-preview'), '文本预览结果');
  if (!textPreview.includes('OK')) failures.push(`文本预览没显示文件正文: ${textPreview}`);

  const imgPreview = await waitFor((l) => l.startsWith('image-preview'), '图片预览结果');
  if (!imgPreview.includes('OK')) failures.push(`read 图片点开没有图片预览层: ${imgPreview}`);

  const attachBtn = await waitFor((l) => l.startsWith('attach-preview-btn'), '交付卡片预览按钮');
  if (!attachBtn.includes('FOUND')) failures.push(`交付卡片没有图片预览入口: ${attachBtn}`);
  const attachPreview = await waitFor((l) => l.startsWith('attach-preview '), '交付卡片图片预览');
  if (!attachPreview.includes('OK')) failures.push(`交付卡片图片预览没打开: ${attachPreview}`);

  await waitFor((l) => l === 'finished', '脚本收尾');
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
