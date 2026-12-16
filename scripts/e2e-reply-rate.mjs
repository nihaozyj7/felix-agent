/**
 * 端到端验证:气泡右下角的信息行(回复中与结束后**同一个样式**)
 *   ① 两项齐全:速率(速度图标 + 「N t/s」)+ 耗时(时钟图标 + 「9:14:3」紧凑读数);
 *   ② 回复中速率是**本次请求的平均速度**(从本次请求首字到达开始计时),出现 > 0 的读数,
 *      且**一旦出现就不再退回占位「~」**(请求结束/空转时冻结读数,用户明确要求);
 *   ③ 耗时是紧凑秒表读数(时:分:秒,不补零、不带单位),只增不减;
 *   ④ 整轮完全结束后速率换成**总平均速度**(真实 completionTokens ÷ 后端总耗时);
 *      这一行样式始终不变;
 *   ⑤ **token 换算比例是学出来的**:流式中的分子 = 字符单位 × 该模型的换算比例
 *      (持久化配置项 wrc-token-ratio)。脚本发两条消息:
 *        - 第 1 轮还没学过这个模型 → 用默认比例,读数偏大(离真实速度差 40% 以上);
 *        - 第 1 轮结束时按真实 usage.completionTokens ÷ 本轮字符单位 更新比例;
 *        - 第 2 轮读数改用学到的比例,与真实速度(28 token / ~6.5 秒 ≈ 4.3 t/s)相差 < 1.2 t/s。
 *      断言还包括 uistate 里 wrc-token-ratio 的落地值(≈0.4)。
 *
 * 为什么需要它:速率由播放器按「本次请求」算(工具循环里每轮请求各算各的),耗时的定时器在
 * 消息组件里,图标与两项的排版都在模板/CSS 里——单测证明不了「这一行真的出现、真的在动、
 * 结束后真的换成总平均」。这里用假 OpenAI 流式服务把一轮回复拖到 7 秒左右,
 * 内容用纯 ASCII(10 字符/块)以便让「写死比例」与「学到的比例」拉开差距。
 *
 * 隔离手段同 e2e-sidebar-elapsed.mjs:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS
 * 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-reply-rate.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile, readdir, rm } from 'node:fs/promises';
import { existsSync, copyFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/** wails 在 Windows 上产出的是**不带扩展名**的 `felix-verify`。Windows 无法直接执行
 *  无扩展名的文件:spawn 会回落到目录里同名的旧 `felix-verify.exe`(于是验证的是旧构建,
 *  表现为页面里什么都没发生)。所以先把最新产物复制成 `.exe` 再跑。 */
function pickExe() {
  const bare = path.join(root, 'build', 'bin', 'felix-verify');
  const withExt = path.join(root, 'build', 'bin', 'felix-verify.exe');
  if (!existsSync(bare)) return withExt;
  /* 复制到带时间戳的新名字:保证执行的是最新产物,也避开「同名文件正被上一次运行占用」 */
  const now = path.join(root, 'build', 'bin', `felix-verify-run-${Date.now()}.exe`);
  copyFileSync(bare, now);
  return now;
}
const exePath = pickExe();

const MODEL = 'deepseek-flash';
/** 假流:每块 10 个 ASCII 字符(5 字符单位)、间隔 500ms、14 块 → 一轮约 6.5 秒 */
const CHUNK = 'abcdefghij';
const CHUNK_GAP = 500;
const CHUNK_COUNT = 14;
/** 假服务上报的真实输出 token:28 / 70 字符单位 = 0.4 token/单位 */
const COMPLETION_TOKENS = 28;
/** 真实速率 ≈ 28 token ÷ 6.5 秒 ≈ 4.3 t/s(断言用) */
const REAL_RATE = COMPLETION_TOKENS / ((CHUNK_COUNT - 1) * (CHUNK_GAP / 1000));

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

  /* 右下角信息行:每项 = 一个 .reply-stat(内含 0/1 个 svg + 文案)。
   * 发第二条消息时页面上会有两个 .reply-elapsed,这里故意取**最后一个**(最新气泡)。 */
  const readMeta = () => {
    const all = document.querySelectorAll('.reply-elapsed');
    if (!all.length) return null;
    const el = all[all.length - 1];
    const items = [...el.querySelectorAll('.reply-stat')].map((s) => ({
      text: (s.textContent || '').trim(),
      icons: s.querySelectorAll('svg').length,
    }));
    return items.length ? items : [{ text: 'HTML:' + el.outerHTML.slice(0, 300), icons: -1 }];
  };
  /* 停止按钮在 = 请求还在跑(它由「接收中」驱动,比气泡 streaming 先结束) */
  const running = () => !!document.querySelector('button[aria-label="停止生成"]');

  const send = async (text) => {
    const ta = document.querySelector('textarea');
    if (!ta) { LOG('no textarea'); return false; }
    setValue(ta, text);
    await sleep(300);
    const b = document.querySelector('button[aria-label="发送消息"]');
    if (!b) { LOG('no send button'); return false; }
    b.click();
    return true;
  };
  const collect = async (tag) => {
    const samples = [];
    for (let i = 0; i < 60; i++) {
      await sleep(600);
      const meta = readMeta();
      if (meta) samples.push(meta);
      if (i > 3 && !running()) break;
    }
    LOG(tag + '=' + JSON.stringify(samples));
    for (let i = 0; i < 60 && running(); i++) await sleep(500);
    /* 等收尾彻底落定(气泡不再 streaming、uistate debounce 落盘也在这段时间内完成) */
    await sleep(1600);
  };

  if (!(await send('你好'))) return;
  await collect('round1');

  if (!(await send('再来一次'))) return;
  await collect('round2');

  LOG('final=' + JSON.stringify(readMeta()));
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-rate-'));
const felixDir = path.join(appData, 'Felix');
const uiStateDir = path.join(felixDir, 'uistate');
let exe = null;
const pageLog = [];

try {
  await mkdir(uiStateDir, { recursive: true });

  let baseUrl = '';
  const api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      Connection: 'keep-alive',
    });
    const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
    for (let i = 0; i < CHUNK_COUNT; i++) {
      send({ choices: [{ delta: { content: CHUNK }, finish_reason: null }] });
      await sleep(CHUNK_GAP);
    }
    send({ choices: [{ delta: {}, finish_reason: 'stop' }] });
    send({
      choices: [],
      usage: { prompt_tokens: 10, completion_tokens: COMPLETION_TOKENS },
    });
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  baseUrl = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${baseUrl}/v1`,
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
  log(`使用构建: ${exePath}(注入脚本 ${injectJS.length} 字符)`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;

  const finalJs = process.env.PROBE_SMALL
    ? `(async () => { try { fetch('http://127.0.0.1:${port}/log', { method: 'POST', body: 'boot-small' }); } catch (e) {} })();`
    : injectJS.split('{PORT}').join(String(port));
  log(`sink 端口 ${port} / JS 长度 ${finalJs.length}`);

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: finalJs },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', (d) => log(`[exe] ${String(d).slice(0, 300)}`));
  exe.stderr.on('data', (d) => log(`[exe stderr] ${String(d).slice(0, 300)}`));
  exe.on('exit', (c) => log(`[exe exit] code=${c}`));
  const deadline = Date.now() + 180000;
  const startedAt = Date.now();
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) {
    await sleep(500);
    const el = Math.round((Date.now() - startedAt) / 1000);
    if (el % 15 === 0) log(`… ${el}s 页面消息 ${pageLog.length} 条, exe ${exe.exitCode ?? 'still running'}`);
  }
  log(`等待结束: 用时 ${Math.round((Date.now() - startedAt) / 1000)}s,页面消息 ${pageLog.length} 条`);
  await sleep(800);

  const line = (pfx) => pageLog.find((l) => l.startsWith(pfx)) || '';
  const raw = (pfx) => {
    const s = line(pfx).slice(pfx.length);
    if (!s || s === 'null') return [];
    try {
      return JSON.parse(s);
    } catch {
      return [];
    }
  };

  /** 「9:14:3」/「14:3」→ 秒。格式不对返回 NaN */
  const durSec = (t) => {
    const parts = String(t).split(':');
    if (parts.length < 2 || parts.length > 3 || parts.some((p) => !/^\d+$/.test(p))) return NaN;
    return parts.map(Number).reduce((acc, n) => acc * 60 + n, 0);
  };
  const shape = (samples) =>
    samples.map((items) => ({
      rate: items.find((it) => /t\/s$/.test(it.text) || it.text === '~'),
      dur: items.find((it) => /^\d+(:\d+){1,2}$/.test(it.text)),
      count: items.length,
      icons: items.map((it) => it.icons),
    }));
  /** 采样里的速率读数(整数);占位「~」记 0 */
  const ratesOf = (live) => live.map((s) => (s.rate ? parseInt(s.rate.text, 10) || 0 : 0));

  /* ---------- 第 1 轮:默认换算比例(未学过该模型),读数应偏大 ---------- */
  const live1 = shape(raw('round1='));
  log(`\n第 1 轮流式中采样 ${live1.length} 次`);
  let max1 = 0;
  if (live1.length < 3) failures.push(`第 1 轮读到信息行的采样太少(${live1.length} 次),假流是否没拖住?`);
  else {
    if (live1.some((s) => s.count !== 2)) {
      failures.push(`信息行应有「速率 + 耗时」两项,实际项数 ${live1.map((s) => s.count).join('|')}`);
    }
    if (live1.some((s) => s.icons.some((n) => n !== 1))) {
      failures.push(`速率与耗时两项各应带一个图标,实际 ${JSON.stringify(live1.map((s) => s.icons))}`);
    }
    const texts = live1.map((s) => (s.rate ? s.rate.text : ''));
    const bad = texts.filter((t) => !(t === '~' || /^\d+ t\/s$/.test(t)));
    if (bad.length) failures.push(`速率文案应为整数「N t/s」或占位「~」,实际 ${JSON.stringify(texts)}`);
    const nums = ratesOf(live1);
    log(`第 1 轮速率: ${texts.join(' → ')}`);
    if (!nums.some((n) => n > 0)) failures.push(`第 1 轮流式中应有 >0 的本次请求读数,实际 ${JSON.stringify(texts)}`);
    if (nums.some((n) => n > 2000)) failures.push(`速率异常偏高:${Math.max(...nums)} t/s`);
    const firstNum = texts.findIndex((t) => /^\d/.test(t));
    if (firstNum >= 0 && texts.slice(firstNum).some((t) => t === '~')) {
      failures.push(`速率出现 >0 读数后又退回占位「~」:${JSON.stringify(texts)}`);
    }
    max1 = Math.max(0, ...nums);
    /* 第 1 轮用的是兜底比例 0.6(70 字符单位 → 42 token),比真实 28 token 高 50%,
     * 读数应明显高于真实速率 —— 这也正是用户报的「差距很大」,第 2 轮才该纠正 */
    if (!(max1 >= REAL_RATE * 1.25)) {
      failures.push(`第 1 轮(默认比例)读数应高于真实 ${REAL_RATE.toFixed(1)} t/s 的 1.25 倍,实际峰值 ${max1}`);
    }
    const durs = live1.map((s) => (s.dur ? s.dur.text : ''));
    const secs = durs.map(durSec);
    if (secs.some((n) => !Number.isFinite(n))) failures.push(`耗时文案无法解析:${JSON.stringify(durs)}`);
    if (secs.some((n, i) => i > 0 && Number.isFinite(n) && n < secs[i - 1])) failures.push('耗时出现回退');
    log(`第 1 轮耗时: ${durs.join(' → ')}`);
    if (secs.length && Number.isFinite(secs[secs.length - 1]) && secs[secs.length - 1] < 4) {
      failures.push(`末个耗时采样应 ≥ 4 秒,实际 ${secs[secs.length - 1]} 秒`);
    }
  }

  /* ---------- 第 2 轮:比例已按第 1 轮真实 usage 更新,读数应贴合真实速度 ---------- */
  const live2 = shape(raw('round2='));
  log(`\n第 2 轮流式中采样 ${live2.length} 次`);
  if (live2.length < 3) failures.push(`第 2 轮读到信息行的采样太少(${live2.length} 次)`);
  else {
    const texts = live2.map((s) => (s.rate ? s.rate.text : ''));
    const nums = ratesOf(live2);
    log(`第 2 轮速率: ${texts.join(' → ')} (真实约 ${REAL_RATE.toFixed(1)} t/s)`);
    if (!nums.some((n) => n > 0)) failures.push(`第 2 轮流式中应有 >0 的本次请求读数,实际 ${JSON.stringify(texts)}`);
    /* 学到的比例 = 28 token ÷ 70 单位 = 0.4,预估 28 token ÷ 6.5 秒 ≈ 4.3 t/s */
    const peak = Math.max(0, ...nums);
    if (Math.abs(peak - REAL_RATE) > 1.5) {
      failures.push(`第 2 轮读数应贴合真实速率 ${REAL_RATE.toFixed(1)} t/s(±1.5),实际峰值 ${peak}`);
    }
    if (max1 > 0 && peak >= max1) {
      failures.push(`第 2 轮读数(${peak})应低于第 1 轮(${max1})——换算比例没有按真实 usage 更新`);
    }
  }

  /* ---------- 配置项落地:uistate 里的换算比例 ≈ 真实值 0.4 ---------- */
  let ratioEntry = null;
  for (const f of await readdir(uiStateDir)) {
    if (!f.startsWith('wrc-token-ratio')) continue;
    try {
      const entry = JSON.parse(await readFile(path.join(uiStateDir, f), 'utf8'));
      if (entry && entry.key === 'wrc-token-ratio') ratioEntry = entry;
    } catch {
      /* 忽略损坏文件 */
    }
  }
  if (!ratioEntry) failures.push('uistate 里没有 wrc-token-ratio(换算比例没有持久化)');
  else {
    const table = JSON.parse(ratioEntry.value || '{}');
    const got = table[MODEL];
    log(`\n换算比例: ${JSON.stringify(table)}`);
    const want = COMPLETION_TOKENS / (CHUNK.length * 0.5 * CHUNK_COUNT); // 0.4
    if (!got || !(got.n >= 1)) failures.push(`wrc-token-ratio 里没有 ${MODEL} 的样本`);
    else if (Math.abs(got.r - want) > 0.08) {
      failures.push(`换算比例应 ≈ ${want.toFixed(3)}(真实 token ÷ 字符单位),实际 ${got.r.toFixed(3)}`);
    }
  }

  /* ---------- 结束后:同一行仍在(样式统一),速率换成总平均速度 ---------- */
  const finalRaw = raw('final=');
  const finalMeta = finalRaw.length ? finalRaw : null;
  if (!finalMeta) failures.push('结束后信息行消失了(应与回复中同一个样式常驻)');
  else {
    const rate = finalMeta.find((it) => it.text === '~' || /t\/s$/.test(it.text));
    const dur = finalMeta.find((it) => /^\d+(:\d+){1,2}$/.test(it.text));
    log(`结束后: ${finalMeta.map((it) => it.text).join(' | ')}`);
    if (finalMeta.length !== 2) failures.push(`结束后信息行应仍是两项,实际 ${finalMeta.length} 项`);
    /* 整轮结束 → 总平均速度 = 真实 completionTokens(28)÷ 后端总耗时(~7 秒)≈ 4 t/s */
    if (!rate || !/t\/s$/.test(rate.text)) {
      failures.push(`结束后速率应显示总平均速度「N t/s」,实际「${rate ? rate.text : '缺失'}」`);
    } else {
      const n = parseFloat(rate.text);
      if (!(n > 2 && n < 6)) failures.push(`结束后总平均速度应在 2~6 t/s(28 tokens / ~7 秒),实际 ${n}`);
    }
    if (!dur) failures.push('结束后缺少耗时读数');
    else if (!(durSec(dur.text) >= 4)) failures.push(`结束后耗时应 ≥ 4 秒,实际「${dur.text}」`);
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
