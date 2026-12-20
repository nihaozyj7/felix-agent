/**
 * 端到端验证:气泡里写的本地图片路径能真正显示,且不会反复重挂载(闪烁)。
 *
 * 覆盖三条链路(单测只到 Go 的 URL 登记,前端这几处只有真界面才测得到):
 *   1) 中文绝对路径 ![](C:/.../截图/…png) —— Markdown 会把非 ASCII 做 percent 编码,
 *      DOMPurify 还必须放行「盘符 + 斜杠」才算 URI(否则整个 src 被删,图变成「打不开」);
 *   2) 工作区相对路径 ![](pic.png) —— 由宿主按对话工作区解析后换 URL;
 *   3) https 图片 —— 直接设 src 加载。
 * 另外断言:渲染后连续 5 秒内 <img> 没有反复增删(重复 key 会让 Vue 每次 patch 都重挂节点,
 * 配合 ResizeObserver 的高度测量会自我循环,表现就是整块消息区疯狂闪烁)。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify && node scripts/e2e-bubble-local-image.mjs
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
const MODEL = 'bubble-image-e2e-model';

/** 最小合法 PNG(width×height 纯色),自产自用,不依赖本机任何文件 */
function png(width, height, rgb) {
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const body = Buffer.concat([Buffer.from(type, 'ascii'), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(crc32(body) >>> 0);
    return Buffer.concat([len, body, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const stride = 1 + width * 3;
  const raw = Buffer.alloc(stride * height);
  for (let y = 0; y < height; y++) {
    raw[y * stride] = 0;
    for (let x = 0; x < width; x++) {
      raw[y * stride + 1 + x * 3] = rgb[0];
      raw[y * stride + 2 + x * 3] = rgb[1];
      raw[y * stride + 3 + x * 3] = rgb[2];
    }
  }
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

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);
const failures = [];
const appData = await mkdtemp(path.join(tmpdir(), 'felix-bubbleimg-'));
const felixDir = path.join(appData, 'Felix');
/** 中文目录里的绝对路径样本(percent 编码 + DOMPurify 放行盘符两条规则一起验) */
const cnDir = path.join(appData, '截图-2024');
const absPath = path.join(cnDir, '图01-中文.png').replaceAll('\\', '/');
let exe = null;
let api = null;
const pageLog = [];

const REPLY = [
  '绝对路径:',
  `![](${absPath})`,
  '相对路径:',
  '![](pic.png)',
  '![](pic2.png)',
  '网络图:',
  '![](https://picsum.photos/seed/felix3/480/320)',
  '完。',
].join('\n\n');

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const app = () => window.go.main.App;
  const send = async (text) => {
    const ta = document.querySelector('textarea');
    if (!ta) return false;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(250);
    const btn = document.querySelector('button[aria-label="发送消息"]');
    if (!btn) return false;
    btn.click();
    return true;
  };
  await sleep(2500);

  if (!(await send('建个对话'))) { LOG('no-send'); return; }
  await sleep(3000);
  const vals = (await app().UIStateLoad()).values || {};
  const convId = JSON.parse(vals['wrc-chat-index-v1'] || '{}').activeId || null;
  LOG('conv ' + convId);
  if (!convId) return;
  const ws = await app().CreateWorkspace(convId);
  LOG('ws ' + ws);
  let ready = false;
  for (let i = 0; i < 40; i++) {
    const list = await app().ListWorkspaceFiles(convId).catch(() => null);
    if (((list && list.entries) || []).some((e) => e.rel === 'pic.png')) { ready = true; break; }
    await sleep(300);
  }
  LOG('files-ready ' + ready);

  for (const p of [${JSON.stringify(absPath)}, 'pic.png']) {
    let u = '';
    try { u = await app().ConversationImageURL(convId, p); } catch (e) { LOG('api-err ' + p + ' :: ' + e); }
    let st = '-';
    if (u) { try { st = (await fetch(u)).status; } catch (e) { st = 'fetch-err'; } }
    LOG('probe ' + p + ' :: url=' + u + ' status=' + st);
    /* 带尺寸的接口:前端靠它先占版面(图片字节到达前不改变消息高度) */
    try {
      const v = await app().ConversationImageView(convId, p);
      LOG('view ' + p.split('/').pop() + ' :: ' + v.width + 'x' + v.height + ' url=' + (v.url || '').slice(0, 20));
    } catch (e) { LOG('view-err ' + p + ' :: ' + e); }
  }

  LOG('send2 ' + (await send('给我看图')));
  await sleep(4000);
  let adds = 0, removes = 0;
  const mo = new MutationObserver((recs) => {
    for (const r of recs) {
      for (const n of r.addedNodes) if (n.nodeType === 1 && n.tagName === 'IMG') adds++;
      for (const n of r.removedNodes) if (n.nodeType === 1 && n.tagName === 'IMG') removes++;
    }
  });
  mo.observe(document.body, { childList: true, subtree: true });
  await sleep(5000);
  mo.disconnect();
  LOG('mutations img adds=' + adds + ' removes=' + removes);

  const imgs = [...document.querySelectorAll('.chat-md img')];
  LOG('imgs ' + imgs.length + ' :: ' + imgs.map((i) => (i.getAttribute('src') || '').slice(0, 40) + ' nw=' + i.naturalWidth).join(' | '));
  /* 本地图片必须带 width/height 属性(宿主回传的出图尺寸):图片字节到达前就把版面占住,
   * 否则加载完成时消息高度跳一次,虚拟滚动会连带重算窗口与滚动位置(表现为闪一下)。 */
  const attrs = imgs
    .filter((i) => (i.getAttribute('src') || '').startsWith('/__felix/img/'))
    .map((i) => (i.getAttribute('width') || '0') + 'x' + (i.getAttribute('height') || '0'));
  LOG('local-attrs ' + attrs.join(' | '));
  const btns = [...document.querySelectorAll('.chat-md button')].map((b) => String(b.innerText).trim()).filter((t) => t.includes('图片'));
  LOG('fallback-btns ' + btns.length + ' :: ' + btns.join(' | '));
  const groups = [...document.querySelectorAll('.chat-md .album')];
  const sizes = groups.map(g => g.querySelectorAll('img').length).join(',');
  groups[1]?.querySelector('button')?.click();
  await sleep(300);
  const viewer = () => document.querySelector('[role="dialog"][aria-label="图片预览"]');
  const opened = viewer()?.textContent.includes('2 / 4');
  window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' }));
  await sleep(100);
  const moved = viewer()?.textContent.includes('3 / 4');
  window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
  await sleep(100);
  LOG('albums ' + sizes + ' ' + [opened,moved,!viewer()].join(','));
  LOG('finished');
})();`;

try {
  await mkdir(felixDir, { recursive: true });
  await mkdir(cnDir, { recursive: true });
  await writeFile(path.join(cnDir, '图01-中文.png'), png(64, 48, [30, 120, 220]));

  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) { res.writeHead(404).end(); return; }
    let isSecond = false;
    try {
      isSecond = (JSON.parse(body).messages || []).filter((m) => m.role === 'user').length > 1;
    } catch { /* ignore */ }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const delta = (d, finish = null) => res.write(`data: ${JSON.stringify({ choices: [{ delta: d, finish_reason: finish }] })}\n\n`);
    delta({ content: isSecond ? REPLY : '好,对话建好了。' });
    delta({}, 'stop');
    res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 5 } })}\n\n`);
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const apiBase = `http://127.0.0.1:${api.address().port}`;
  await writeFile(path.join(felixDir, 'settings.json'), JSON.stringify({
    apiServer: `${apiBase}/v1`, apiKey: 'test-key', defaultModel: MODEL, models: [MODEL], theme: 'dark', startMode: 'new',
  }, null, 2));

  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replaceAll('{PORT}', String(port)) },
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
  let wroteWs = false;
  const deadline = Date.now() + 90000;
  while (Date.now() < deadline) {
    if (!wroteWs) {
      const wsLine = pageLog.find((l) => l.trim().startsWith('ws '));
      if (wsLine) {
        const ws = wsLine.trim().slice(3).trim();
        await writeFile(path.join(ws, 'pic.png'), png(40, 30, [200, 60, 60]));
        await writeFile(path.join(ws, 'pic2.png'), png(40, 30, [60, 200, 60]));
        wroteWs = true;
      }
    }
    if (pageLog.some((l) => l.trim() === 'finished')) break;
    await sleep(300);
  }
  server.close();

  const line = await waitFor((l) => l.startsWith('imgs '), '图片渲染结果');
  const count = Number(line.match(/imgs (\d+)/)?.[1] || 0);
  const albums = await waitFor((l) => l.startsWith('albums '), '相册分组和导航');
  if (!albums.includes('1,2,1 true,true,true')) failures.push(albums);
  if (count !== 4) failures.push(`应渲染 4 张图(绝对路径 1 + 工作区相对 2 + https 1),实际 ${count}: ${line}`);
  if ((line.match(/nw=0/g) || []).length) failures.push(`有图片没加载出来: ${line}`);
  if (!line.includes('/__felix/img/')) failures.push(`本地图片应走宿主登记的 URL: ${line}`);

  const btns = await waitFor((l) => l.startsWith('fallback-btns'), '回落按钮计数');
  if (!btns.includes('fallback-btns 0')) failures.push(`不该出现「图片打不开」按钮: ${btns}`);

  /* 宿主回的尺寸 + 图片上的 width/height 属性 —— 保证加载完成不改变消息高度 */
  const viewLine = pageLog.find((l) => l.trim().startsWith('view 图01-中文.png'));
  if (!viewLine || !/:: (\d+)x(\d+)/.test(viewLine)) failures.push(`ConversationImageView 应回宽高: ${viewLine || '(无)'}`);
  else if (!viewLine.includes(':: 64x48')) failures.push(`64×48 图片应回 64x48: ${viewLine}`);
  const attrs = await waitFor((l) => l.startsWith('local-attrs '), '本地图片的宽高属性');
  const attrList = attrs.replace('local-attrs ', '').split(' | ');
  if (attrList.length !== 3) failures.push(`应有 3 张本地图片带宽高属性,实际 ${attrList.length}: ${attrs}`);
  if (attrList.some((a) => a === '0x0')) failures.push(`本地图片缺 width/height 属性: ${attrs}`);
  if (!attrs.includes('64x48') || !attrs.includes('40x30')) failures.push(`属性应为宿主回传的出图尺寸: ${attrs}`);

  const mut = await waitFor((l) => l.startsWith('mutations '), '重挂载计数');
  if (!mut.includes('adds=0 removes=0')) failures.push(`图片节点在反复重挂载(闪烁): ${mut}`);
} finally {
  if (exe) {
    try { spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' }); } catch { /* ignore */ }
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
