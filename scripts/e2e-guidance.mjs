// node scripts/e2e-guidance.mjs [--complete]：真实 Wails 桥，默认中途停止，--complete 测自然结束。
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dir = await mkdtemp(path.join(tmpdir(), 'felix-guidance-'));
const exe = fileURLToPath(new URL('../build/bin/felix.exe', import.meta.url));
const complete = process.argv.includes('--complete');
const prompts = [];
let release, report;
const result = new Promise(resolve => { report = resolve; });
const server = createServer(async (req, res) => {
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const raw = Buffer.concat(chunks).toString();
  res.setHeader('Access-Control-Allow-Origin', '*');
  if (req.url === '/second') {
    res.end(String(prompts.length));
  } else if (req.url === '/release') {
    release?.();
    res.end();
  } else if (req.url === '/report') {
    report(JSON.parse(raw));
    res.end();
  } else if (req.url.endsWith('/chat/completions')) {
    const { messages, stream } = JSON.parse(raw);
    if (!stream) return res.end(JSON.stringify({ choices: [{ message: { content: '自检' } }] }));
    const text = messages.at(-1).content;
    prompts.push(text);
    console.log('模型收到:', text);
    res.writeHead(200, { 'Content-Type': 'text/event-stream' });
    res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: `收到${prompts.length}` } }] })}\n\n`);
    const finish = () => res.end('data: {"choices":[{"delta":{},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n');
    if (prompts.length <= 2) release = finish;
    if (prompts.length >= 3) finish();
  } else res.writeHead(404).end();
});

async function page(base, image, complete) {
  const sleep = ms => new Promise(r => setTimeout(r, ms));
  const wait = async (fn, name) => {
    for (let i = 0; i < 90; i++) {
      const value = await fn();
      if (value) return value;
      await sleep(100);
    }
    throw Error('等不到' + name);
  };
  const button = label => document.querySelector(`button[aria-label="${label}"]`);
  const send = async text => {
    const ta = await wait(() => document.querySelector('textarea'), '输入框');
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(ta, text);
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    await sleep(150);
    (button('排队发送') || button('发送消息')).click();
    await sleep(150);
  };
  const guide = async text => {
    await send(text);
    (await wait(() => button('引导'), '引导按钮')).click();
    await sleep(250);
  };
  let error;
  try {
    await send('开始');
    await wait(() => document.body.innerText.includes('收到1'), '第一轮');
    await guide('余额已正常');
    await fetch(base + '/release');
    await wait(async () => (await (await fetch(base + '/second')).text()) === '2', '已消费引导');
    if (!complete) {
      await guide('改');
      // 再投两条同文引导，其中一条带图片，不能覆盖已消费的那条。
      await guide('余额已正常');
      window.runtime.EventsEmit('wails:file-drop', 0, 0, [image]);
      await wait(() => button('移除 appicon.png'), '图片附件');
      await guide('余额已正常');
    }
    await send('主动消息');
    if (complete) await fetch(base + '/release');
    else button('停止生成').click();
    await wait(() => document.body.innerText.includes('主动消息') && !button('停止生成'), '队列发完');
    await sleep(900);
  } catch (e) { error = e.message; }
  const texts = sel => [...document.querySelectorAll(sel)].map(el => el.textContent.trim());
  await fetch(base + '/report', { method: 'POST', body: JSON.stringify({ error,
    users: texts('.bubble.user'), guides: texts('.msg-guide-text'),
    pending: [...document.querySelectorAll('li [title="改"],li [title="余额已正常"]')]
      .map(el => [el.title, el.textContent.includes('1 张图')]) }) });
}

let child, timeout;
try {
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const base = `http://127.0.0.1:${server.address().port}`;
  await mkdir(path.join(dir, 'Felix', 'uistate'), { recursive: true });
  await writeFile(path.join(dir, 'Felix', 'settings.json'), JSON.stringify({ apiServer: base + '/v1',
    apiKey: 'test', models: ['mock-model'], defaultModel: 'mock-model', startMode: 'new' }));
  const image = fileURLToPath(new URL('../build/appicon.png', import.meta.url));
  child = spawn(exe, [], { env: { ...process.env, APPDATA: dir,
    FELIX_SELFTEST_JS: `(${page})('${base}', ${JSON.stringify(image)}, ${complete})` } });
  const state = await Promise.race([result, new Promise((_, reject) => {
    timeout = setTimeout(() => reject(Error('页面未回报')), 45000);
  })]);
  console.log(state);
  assert.ifError(state.error);
  assert.deepEqual(prompts, ['开始', '余额已正常', '主动消息']);
  assert.deepEqual(state.users, ['开始', '主动消息']);
  assert.deepEqual(state.guides, ['余额已正常']);
  assert.deepEqual(state.pending, complete ? [] : [['改', false], ['余额已正常', false], ['余额已正常', true]]);
} finally {
  clearTimeout(timeout);
  if (child?.kill()) await once(child, 'exit');
  server.close();
  server.closeAllConnections();
  await rm(dir, { recursive: true, force: true, maxRetries: 5 });
}
