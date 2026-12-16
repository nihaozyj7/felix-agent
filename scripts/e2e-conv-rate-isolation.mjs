/**
 * 端到端验证:两个对话**同时**流式时,速率读数与模型都不串线。
 *
 * 用户报的现象:两个任务完全相同的临时对话(各自选了不同模型),气泡上的 token 速度几乎一样,
 * 网关里看到的模型与上游也一致 —— 怀疑「多个会话串线了」。
 *
 * 这里把两个可能的串线点都钉死成断言:
 *
 *   ① 模型串线(真 bug,已修):`sendPrompt` 早先用的是**当前激活对话**的模型(`model.value`),
 *      而排队消息出队(flushQueue)、后台对话的「继续/重新生成」都会在**另一个对话**正被看着时
 *      发起请求 —— 于是 A 的第二轮被打到 B 的模型上。本脚本让 A 流式时排队一条消息、随后切到
 *      B,断言假服务收到的请求里 slow-model 有 2 次(A 的首轮 + A 的排队消息)、fast-model 只有
 *      1 次(B 的那条)。旧实现会得到 fast-model 2 次。
 *
 *   ② 速率读数串线(真 bug,已修):`tokRate` / `liveTokRate` 早先是 App 级**单个** ref,
 *      两个对话并发时后写的那个把前一个的读数整段覆盖,两个气泡看起来速度一模一样。
 *      现在按对话各存一个槽位。脚本让两个对话用速度差 4 倍的假流,交替切过去读气泡右下角读数,
 *      断言 A 的读数明显低于 B 的读数。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-conv-rate-isolation.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile, readdir, rm } from 'node:fs/promises';
import { existsSync, copyFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/** wails 在 Windows 上产出的是**不带扩展名**的 `felix-verify`;spawn 无扩展名文件会回落到
 *  目录里同名的旧 `.exe`(于是验证的是旧构建),所以先复制成带时间戳的 `.exe` 再跑。 */
function pickExe() {
  const bare = path.join(root, 'build', 'bin', 'felix-verify');
  const withExt = path.join(root, 'build', 'bin', 'felix-verify.exe');
  if (!existsSync(bare)) return withExt;
  const now = path.join(root, 'build', 'bin', `felix-verify-run-${Date.now()}.exe`);
  copyFileSync(bare, now);
  return now;
}
const exePath = pickExe();

const SLOW_MODEL = 'slow-model';
const FAST_MODEL = 'fast-model';
/** 假流按请求体里的 model 选节奏:两个模型速度差约 4 倍 */
const STREAM = {
  [SLOW_MODEL]: { gap: 700, chunks: 12 }, // ≈8.4s,A 足够长:让它的排队消息在「激活对话已切到 B」之后才发出
  [FAST_MODEL]: { gap: 200, chunks: 24 }, // ≈4.8s
};
const CHUNK = 'abcdefghij'; // 10 个 ASCII 字符 = 5 字符单位
/** 每个 chunk 的 token 数与字符单位同量级(比例 1.0 → 读数与字符计量吻合) */
const TOKENS_PER_UNIT = 1;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  LOG('boot');
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const setValue = (el, v) => {
    const d = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    d.set.call(el, v);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  };
  const waitFor = async (fn, ms) => {
    const end = Date.now() + ms;
    while (Date.now() < end) {
      const v = fn();
      if (v) return v;
      await sleep(150);
    }
    return null;
  };
  /** 停止按钮在 = 该对话（当前激活的那个）请求还在跑 */
  const running = () => !!document.querySelector('button[aria-label="停止生成"]');
  /** 发消息:流式中按钮文案是「排队发送」,空闲时是「发送消息」 */
  const send = async (text) => {
    const ta = await waitFor(() => document.querySelector('textarea'), 8000);
    if (!ta) { LOG('no textarea'); return false; }
    setValue(ta, text);
    await sleep(250);
    const b = document.querySelector('button[aria-label="发送消息"]') || document.querySelector('button[aria-label="排队发送"]');
    if (!b) { LOG('no send button'); return false; }
    LOG('send-button=' + (b.getAttribute('aria-label') || ''));
    b.click();
    await sleep(200);
    return true;
  };
  /** 侧边栏对话项按标题关键词点击（标题取自首条用户消息的截断文本） */
  const clickConv = async (kw) => {
    for (let i = 0; i < 40; i++) {
      const items = [...document.querySelectorAll('.conv-item')];
      const hit = items.find((el) => (el.textContent || '').includes(kw));
      if (hit) {
        hit.click();
        await sleep(500);
        return true;
      }
      await sleep(200);
    }
    LOG('conv-not-found=' + kw);
    return false;
  };
  /** 气泡右下角的速率读数(最后一个气泡) */
  const rateOf = () => {
    const all = document.querySelectorAll('.reply-elapsed');
    if (!all.length) return '';
    const el = all[all.length - 1];
    const texts = [...el.querySelectorAll('.reply-stat')].map((s) => (s.textContent || '').trim());
    const rate = texts.find((t) => t.endsWith('t/s') || t === '~');
    return rate || 'missing:' + JSON.stringify(texts);
  };
  const sample = async (tag, kw, n) => {
    if (!(await clickConv(kw))) return;
    await sleep(400);
    const out = [];
    for (let i = 0; i < n; i++) {
      out.push(rateOf());
      await sleep(700);
    }
    LOG(tag + '=' + JSON.stringify(out));
  };

  /* 1) 对话 A(默认 slow-model)发首条消息 */
  if (!(await send('AAA'))) return;
  await waitFor(running, 8000);
  LOG('A-streaming=' + running());

  /* 2) A 还在流式时排队第二条:A 整轮结束后会自动发出 —— 那时我们会切在 B 上,
   *    正是「后台对话发请求」的场景（旧实现会把它打到 B 的模型上） */
  if (!(await send('A2'))) return;

  /* 3) 新建对话 B,切到 fast-model,发消息 */
  const nb = await waitFor(() => document.querySelector('button[aria-label="在当前工作区新建对话"]'), 8000);
  if (!nb) { LOG('no new-conv button'); return; }
  nb.click();
  await sleep(900);
  const picker = await waitFor(() => document.querySelector('button[aria-label="模型与思考程度"]'), 8000);
  if (!picker) { LOG('no model picker'); return; }
  picker.click();
  await sleep(400);
  const row = await waitFor(() => {
    const items = [...document.querySelectorAll('[role="menuitem"]')];
    return items.find((el) => (el.textContent || '').includes('${FAST_MODEL}')) || null;
  }, 5000);
  if (!row) { LOG('no fast-model row'); return; }
  row.click();
  await sleep(600);
  if (!(await send('BBB'))) return;
  await waitFor(running, 8000);

  /* 4) B 还在流式时切到 A 读 A 的读数:此时 B 的播放器还在往共享槽位里写,
   *    旧实现会把 B 的读数显示在 A 的气泡上 */
  await sample('rateA', 'AAA', 3);
  await sample('rateB', 'BBB', 3);
  /* 继续留在 B 上采样:A 的整轮会在这段时间里结束,它的排队消息随即发出 ——
   * 这一刻正是「后台对话发起请求」的场景,旧实现会用 B 的模型(见文件头 ①) */
  await sample('rateB2', 'BBB', 3);

  /* 5) 停在 B 上等 A 的排队消息自己发出去并跑完 */
  for (let i = 0; i < 70; i++) {
    await sleep(500);
    if (!running() && i > 24) break;
  }
  await sleep(4000);
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-rateiso-'));
const felixDir = path.join(appData, 'Felix');
const uiStateDir = path.join(felixDir, 'uistate');
let exe = null;
const pageLog = [];
/** 假服务收到的每一次模型请求:{ model, at } */
const reqLog = [];

try {
  await mkdir(uiStateDir, { recursive: true });

  const api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let model = '';
    try {
      model = JSON.parse(body).model || '';
    } catch {
      /* 忽略 */
    }
    reqLog.push({ model, at: Date.now() });
    log(`[api] model=${model}`);
    const plan = STREAM[model] || STREAM[SLOW_MODEL];
    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      Connection: 'keep-alive',
    });
    const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
    for (let i = 0; i < plan.chunks; i++) {
      send({ choices: [{ delta: { content: CHUNK }, finish_reason: null }] });
      await sleep(plan.gap);
    }
    const units = CHUNK.length * 0.5 * plan.chunks;
    send({ choices: [{ delta: {}, finish_reason: 'stop' }] });
    send({ choices: [], usage: { prompt_tokens: 10, completion_tokens: Math.round(units * TOKENS_PER_UNIT) } });
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const baseUrl = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${baseUrl}/v1`,
        apiKey: 'test-key',
        defaultModel: SLOW_MODEL,
        models: [SLOW_MODEL, FAST_MODEL],
        theme: 'dark',
        startMode: 'new',
      },
      null,
      2
    )
  );
  log(`隔离数据目录: ${appData}`);
  log(`使用构建: ${exePath}`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;
  const finalJs = injectJS.split('{PORT}').join(String(port));

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: finalJs },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', (d) => log(`[exe] ${String(d).slice(0, 300)}`));
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));
  exe.on('exit', (c) => log(`[exe exit] code=${c}`));

  const deadline = Date.now() + 240000;
  const startedAt = Date.now();
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) {
    await sleep(500);
    const el = Math.round((Date.now() - startedAt) / 1000);
    if (el % 20 === 0) log(`… ${el}s 页面消息 ${pageLog.length} 条, exe ${exe.exitCode ?? 'still running'}`);
  }
  log(`等待结束: 用时 ${Math.round((Date.now() - startedAt) / 1000)}s`);
  await sleep(800);

  const line = (pfx) => pageLog.find((l) => l.startsWith(pfx)) || '';
  const numList = (pfx) => {
    const s = line(pfx).slice(pfx.length);
    if (!s) return [];
    try {
      return JSON.parse(s).map((t) => (/^\d+ t\/s$/.test(t) ? parseInt(t, 10) : 0));
    } catch {
      return [];
    }
  };

  /* ---------- ① 模型不串线:slow 2 次(A 首轮 + A 的排队消息)、fast 1 次(B) ---------- */
  const slowCount = reqLog.filter((r) => r.model === SLOW_MODEL).length;
  const fastCount = reqLog.filter((r) => r.model === FAST_MODEL).length;
  log(`\n假服务收到的请求: slow=${slowCount} fast=${fastCount}`);
  if (slowCount !== 2) {
    failures.push(`slow-model 应收到 2 次请求(A 首轮 + A 排队的第二条),实际 ${slowCount} 次 —— 排队/后台请求用错了模型`);
  }
  if (fastCount !== 1) {
    failures.push(`fast-model 应只收到 1 次请求(只有 B 用它),实际 ${fastCount} 次 —— 有请求串到了激活对话的模型上`);
  }

  /* ---------- ② 速率读数不串线:A 明显慢于 B ---------- */
  const aRates = numList('rateA=');
  const bRates = [...numList('rateB='), ...numList('rateB2=')];
  const maxA = Math.max(0, ...aRates);
  const maxB = Math.max(0, ...bRates);
  log(`慢模型对话读数: ${JSON.stringify(aRates)} → 峰值 ${maxA}`);
  log(`快模型对话读数: ${JSON.stringify(bRates)} → 峰值 ${maxB}`);
  if (!aRates.length || !bRates.length) {
    failures.push(`读数采样不足(A ${aRates.length} 次 / B ${bRates.length} 次),假流是否没拖住?`);
  } else {
    if (maxA <= 0) failures.push(`慢模型对话在流式中应出现 >0 的读数,实际 ${JSON.stringify(aRates)}`);
    if (maxB <= 0) failures.push(`快模型对话在流式中应出现 >0 的读数,实际 ${JSON.stringify(bRates)}`);
    /* 两个模型的实际速度差约 4 倍:读数若互相覆盖,两个气泡会显示同一个值 */
    if (maxA > 0 && maxB > 0 && !(maxA < maxB * 0.6)) {
      failures.push(`慢模型对话读数(${maxA})应明显低于快模型对话(${maxB})——速率读数疑似被另一个对话覆盖`);
    }
  }

  /* ---------- ③ 两个对话各自留下了正确的模型选择(uistate 镜像) ---------- */
  let convModels = [];
  for (const f of await readdir(uiStateDir)) {
    if (!f.startsWith('wrc-chat-index')) continue;
    try {
      const entry = JSON.parse(await readFile(path.join(uiStateDir, f), 'utf8'));
      const idx = JSON.parse(entry.value || '{}');
      convModels = (idx.conversations || []).map((c) => c.model || '');
    } catch {
      /* 忽略损坏文件 */
    }
  }
  log(`对话模型记录: ${JSON.stringify(convModels)}`);
  if (convModels.length && !convModels.includes(FAST_MODEL)) {
    failures.push(`uistate 里没有任何对话记录 ${FAST_MODEL}(模型选择没有落到对话上)`);
  }

  api.close();
  sink.close();
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(800);
  }
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`\n(隔离数据目录保留在 ${appData},便于排查)`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
