/**
 * 端到端验证:开「轮末压缩」连跑两轮,确认摘要写回不互相覆盖、落盘正确。
 *
 * 为什么需要它:轮末压缩的串行排队在 App.vue 里,单测(scripts 里的
 * frontend/scripts/test-compact-queue.mjs)只覆盖队列本身,覆盖不到
 * 「真实流式结束后前端确实调了 CompactRound 并写回 uistate」这条链路。
 *
 * 隔离手段:启动时把 APPDATA 指到临时目录 —— 应用的数据目录来自
 * os.UserConfigDir(),于是设置、对话、uistate 全部落在临时区,
 * 不碰用户自己的 %AppData%\Felix,也不碰正在运行的实例。
 * 模型请求指向本脚本内置的假 OpenAI 服务,不消耗真实额度。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-e2e
 *   node scripts/e2e-round-compact.mjs
 *
 * 注意:仓库里内嵌的 Go 注入钩子是为了在 WebView2 里驱动界面
 * (外部键鼠事件进不了 WebView2),见 selftest_tmp.go;该文件与
 * app.go 里的调用行都属于临时验证脚手架。
 */
import http from 'node:http';
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readdir, readFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/* wails build -o felix-e2e 会原样使用这个名字(不自动补 .exe),两种都兼容 */
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-e2e.exe'))
  ? path.join(root, 'build', 'bin', 'felix-e2e.exe')
  : path.join(root, 'build', 'bin', 'felix-e2e');

/** 两条测试消息(首条超过 1200 字 → 走模型摘要而不是机械追加) */
const LONG_TAIL = '甲乙丙丁戊己庚辛壬癸'.repeat(140); // 1400 字
const MSG1 = 'E2E第一条需求:请准备一份材料说明压缩与记忆的区别。' + LONG_TAIL;
const MSG2 = 'E2E第二条需求:再补充一段关于轮末压缩触发时机的说明。' + LONG_TAIL;
const MARK1 = 'E2E第一条需求';
const MARK2 = 'E2E第二条需求';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/* ---------------- 假 OpenAI 服务 ---------------- */
const seen = { chat: 0, summary: 0 };

/** 从摘要提示词里取出「已有摘要」与「本轮记录」两段 */
function splitSummaryPrompt(text) {
  const prev = /【已有摘要】\n([\s\S]*?)\n\n【本轮记录】/.exec(text)?.[1] ?? '';
  /* 本轮记录是摘要子 agent 用户消息的最后一段,后面没有别的结构 */
  const round = /【本轮记录】\n([\s\S]*)$/.exec(text)?.[1] ?? '';
  return { prev: prev.trim(), round: round.trim() };
}

/** 摘要模型:把「本轮记录」压成一行追加到已有摘要 —— 够真实,且能暴露覆盖 bug */
function fakeSummary(prompt) {
  const { prev, round } = splitSummaryPrompt(prompt);
  const picked = round
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean)
    .find((s) => s.includes('E2E')) || round.slice(0, 60);
  const line = '- ' + picked.slice(0, 120);
  return prev ? `${prev}\n${line}` : line;
}

const server = http.createServer(async (req, res) => {
  if (req.method === 'POST' && req.url.includes('/log')) {
    let msg = '';
    for await (const chunk of req) msg += chunk;
    log(`[page] ${msg}`);
    res.writeHead(204).end();
    return;
  }
  if (req.method !== 'POST' || !req.url.includes('/chat/completions')) {
    res.writeHead(404).end();
    return;
  }
  let body = '';
  for await (const chunk of req) body += chunk;
  let parsed = {};
  try {
    parsed = JSON.parse(body);
  } catch {
    /* ignore */
  }
  const messages = parsed.messages || [];
  const lastText = messages.length ? String(messages[messages.length - 1]?.content ?? '') : '';
  /* 摘要请求的识别只看提示词内容(不看 max_tokens 数值:预算调整时不该让脚本失效) */
  const isSummary = lastText.includes('【本轮记录】') || lastText.includes('【需要压缩的摘要】');

  if (isSummary) {
    seen.summary += 1;
    /* 人为延迟:给「第二轮在我写回之前就结束」制造真实的重叠窗口 */
    await sleep(1200);
    const content = fakeSummary(lastText);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        id: 'sum',
        object: 'chat.completion',
        created: 0,
        model: parsed.model || 'fake',
        choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 10, completion_tokens: 10, total_tokens: 20 },
      })
    );
    return;
  }

  seen.chat += 1;
  const text = `已收到:${lastText.slice(0, 20)}`;
  if (parsed.stream) {
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
    const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
    send({ id: 'c', object: 'chat.completion.chunk', choices: [{ index: 0, delta: { role: 'assistant', content: '' } }] });
    await sleep(120);
    for (const piece of [text.slice(0, 6), text.slice(6)]) {
      send({ id: 'c', object: 'chat.completion.chunk', choices: [{ index: 0, delta: { content: piece }, finish_reason: null }] });
      await sleep(60);
    }
    send({
      id: 'c',
      object: 'chat.completion.chunk',
      choices: [{ index: 0, delta: {}, finish_reason: 'stop' }],
      usage: { prompt_tokens: 20, completion_tokens: 8, total_tokens: 28 },
    });
    res.write('data: [DONE]\n\n');
    res.end();
    return;
  }
  res.writeHead(200, { 'content-type': 'application/json' });
  res.end(
    JSON.stringify({
      id: 'c',
      object: 'chat.completion',
      created: 0,
      model: parsed.model || 'fake',
      choices: [{ index: 0, message: { role: 'assistant', content: text }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 20, completion_tokens: 8, total_tokens: 28 },
    })
  );
});

/* ---------------- 注入脚本(在 WebView2 页面里驱动界面) ---------------- */
const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:${'{PORT}'}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const setVal = (el, v) => {
    const d = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    d.set.call(el, v);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  };
  const pick = () => document.querySelector('textarea[placeholder*="Felix"]') || document.querySelector('textarea');
  const send = async (text) => {
    const ta = pick();
    if (!ta) { LOG('no textarea'); return; }
    ta.focus();
    setVal(ta, text);
    await sleep(200);
    ta.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true, cancelable: true,
    }));
    LOG('sent: ' + text.slice(0, 12));
  };
  await sleep(2500);
  LOG('go=' + !!window.go + ' ta=' + !!pick() + ' ph=' + (pick() && pick().getAttribute('placeholder')));
  await send(${JSON.stringify(MSG1)});
  await sleep(3000);
  LOG('after1 text=' + document.body.innerText.replace(/\\s+/g, ' ').slice(0, 300));
  await sleep(6000);
  await send(${JSON.stringify(MSG2)});
  await sleep(6000);
  LOG('after2 text=' + document.body.innerText.replace(/\\s+/g, ' ').slice(0, 300));
  LOG('done');
})();`;

/* ---------------- 主流程 ---------------- */
const appData = await mkdtemp(path.join(tmpdir(), 'felix-e2e-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const failures = [];
const log = (m) => console.log(m);

try {
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const port = server.address().port;
  log(`假 LLM 服务: http://127.0.0.1:${port}/v1`);

  await mkdir(felixDir, { recursive: true });
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `http://127.0.0.1:${port}/v1`,
        apiKey: 'test-key',
        defaultModel: 'fake-model',
        models: ['fake-model'],
        roundCompact: true,
        theme: 'dark',
        startMode: 'new',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);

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

  /* 轮询 uistate 里的对话索引,直到两轮都写回(或超时) */
  const indexDir = path.join(felixDir, 'uistate');
  const deadline = Date.now() + 120000;
  let conv = null;
  while (Date.now() < deadline) {
    await sleep(1000);
    let files = [];
    try {
      files = await readdir(indexDir);
    } catch {
      continue;
    }
    const f = files.find((n) => n.startsWith('wrc-chat-index-v1_'));
    if (!f) continue;
    try {
      const entry = JSON.parse(await readFile(path.join(indexDir, f), 'utf8'));
      const state = JSON.parse(entry.value);
      /* 索引里的 conversations 是剥离 messages 的轻量副本,直接取第一个 */
      const c = (state.conversations || [])[0];
      if (c?.compacted?.count >= 4) {
        conv = c;
        break;
      }
      if (c) conv = c;
    } catch {
      /* 写一半,下轮再读 */
    }
  }

  if (!conv) {
    failures.push('没有读到任何对话索引(前端未成功建立对话?)');
  } else {
    const summary = conv.compacted?.summary || '';
    log(`\ncompacted.count = ${conv.compacted?.count}`);
    log(`compacted.summary =\n${summary}\n`);
    if (!(conv.compacted?.count >= 4)) failures.push(`覆盖条数应 >= 4,实际 ${conv.compacted?.count}`);
    if (!summary.includes(MARK1)) failures.push('摘要缺第一轮内容(被后一次写回覆盖 → 丢数据)');
    if (!summary.includes(MARK2)) failures.push('摘要缺第二轮内容');
    if (seen.summary < 1) failures.push('没有向摘要模型发起过调用(长消息应走模型摘要路径)');
    if (seen.chat < 2) failures.push(`应有 ≥2 次对话请求,实际 ${seen.chat}`);
    log(`假服务调用:对话 ${seen.chat} 次 / 摘要 ${seen.summary} 次`);
  }
} finally {
  if (exe) {
    /* 只结束本次评测启动的这个进程树(exe 名是 felix-e2e,与用户正在用的 felix.exe 无关) */
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(800);
  }
  server.close();
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  /* 保留隔离目录便于排查(打印出来,人工确认后自行删除) */
  try {
    const walk = async (dir, depth) => {
      const list = await readdir(dir, { withFileTypes: true });
      for (const ent of list) {
        console.log('    ' + '  '.repeat(3 - depth) + ent.name + (ent.isDirectory() ? '/' : ''));
        if (ent.isDirectory() && depth > 1) await walk(path.join(dir, ent.name), depth - 1);
      }
    };
    console.log(`\n隔离目录(未删除):${appData}`);
    await walk(appData, 3);
  } catch {
    /* ignore */
  }
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
