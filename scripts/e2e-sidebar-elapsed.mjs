/**
 * 端到端验证:历史栏对话项右侧的时间
 *   ① 执行中显示本轮已消耗时长(mm:ss),结束后回到对话时间(HH:MM)——原有行为;
 *   ② (R2)启动加载老对话时,用 conversation.json 快照的最近保存时刻回填,
 *      不再显示索引里记的首次创建时刻;
 *   ③ (R1)一轮回复正常 done 后,时间跳到「完成时刻」(当前 HH:MM),
 *      而不是停留在创建/上次保存时刻。
 *
 * 为什么需要它:这段逻辑跨了三处(消息 streaming 标志 → startedAt 口径 → 侧栏每秒 tick、
 * done 时回写 conv.time、启动 loadOne 回填),单测只能证明算式,证明不了「列表里那串数字
 * 真的在走、真的会跳」。这里用假 OpenAI 流式服务 + 预置一份「旧对话」隔离验证。
 *
 * 隔离手段同 e2e-picker-default.mjs:APPDATA 指到临时目录,界面操作经 FELIX_SELFTEST_JS
 * 注入执行(外部键鼠事件进不了 WebView2),不碰用户数据与真实实例。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify
 *   node scripts/e2e-sidebar-elapsed.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createServer } from 'node:http';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');

const MODEL = 'deepseek-flash';
/** 假流:每个 chunk 间隔(ms)与块数 → 一轮回复约 7 秒 */
const CHUNK_GAP = 500;
const CHUNK_COUNT = 14;
const SEED_ID = 'id-sidebar-elapsed-seed';

/** 预置旧对话:索引里是首次创建时刻 08:00,快照里是「10 分钟前」的最近保存时刻。
 *  两者相差 10 分钟,且快照时刻与脚本运行时的当前时刻也差 10 分钟 —— 于是
 *  「启动回填」与「done 后跳到当前时刻」两条断言都有确定性的、互不相等的期望值。 */
const seedDate = new Date(Date.now() - 10 * 60 * 1000);
const hhmm = (d) => `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
const seedHHMM = hhmm(seedDate);
const seedFullTime =
  `${seedDate.getFullYear()}-${String(seedDate.getMonth() + 1).padStart(2, '0')}-` +
  `${String(seedDate.getDate()).padStart(2, '0')} ${seedHHMM}`;

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  /** 侧栏第一项右侧的时间文本(圆点与时间同一个 span) */
  const timeText = () => {
    const dot = document.querySelector('.conv-item .conv-status-dot');
    return dot ? (dot.parentElement.innerText || '').trim() : '';
  };
  const isRunning = () => !!document.querySelector('.conv-item .conv-run-bar');
  const setValue = (el, v) => {
    const d = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
    d.set.call(el, v);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  };

  /* 等启动后台加载 seed 对话(loadOne 回填快照保存时刻)完成 */
  for (let i = 0; i < 50 && !document.querySelector('.conv-item'); i++) await sleep(100);
  await sleep(600);
  LOG('seeded=' + timeText());

  /* 点开 seed 对话,在里面发消息(否则会新建对话,seed 的 R1 验证不到) */
  const item = document.querySelector('.conv-item');
  if (!item) { LOG('no conv item'); return; }
  item.click();
  await sleep(400);

  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no textarea'); return; }
  setValue(ta, '你好');
  await sleep(300);
  const sendBtn = document.querySelector('button[aria-label="发送消息"]');
  if (!sendBtn) { LOG('no send button'); return; }
  sendBtn.click();

  /* 运行中每 600ms 采一次样,最多约 12 秒 */
  const samples = [];
  for (let i = 0; i < 20; i++) {
    await sleep(600);
    const run = isRunning();
    samples.push({ run, text: timeText() });
    if (i > 3 && !run) break;
  }
  LOG('samples=' + JSON.stringify(samples));

  /* 等运行条彻底消失,再读最终文本 */
  for (let i = 0; i < 40 && isRunning(); i++) await sleep(500);
  await sleep(1200);
  LOG('final=' + timeText() + ' run=' + (isRunning() ? 1 : 0));
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-sidebar-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });
  await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
  await mkdir(path.join(felixDir, 'conversations'), { recursive: true });

  /* 预置索引: conversations 剥离 messages(messages 从快照读), time 是首次创建时刻 08:00。
   * UIStateLoad 按文件内 key 字段读,文件名不限,故用 seed.json 即可。 */
  const index = {
    conversations: [
      { id: SEED_ID, title: '旧对话', group: '今天', time: '08:00', summary: '旧对话', messages: [] },
    ],
    activeId: null,
  };
  await writeFile(
    path.join(felixDir, 'uistate', 'seed.json'),
    JSON.stringify({ key: 'wrc-chat-index-v1', value: JSON.stringify(index) })
  );
  /* 预置快照: time = 最近保存时刻(10 分钟前),带两条历史消息让 loadOne 真正填充。 */
  await writeFile(
    path.join(felixDir, 'conversations', SEED_ID + '.json'),
    JSON.stringify({
      convId: SEED_ID,
      title: '旧对话',
      summary: '旧对话',
      time: seedFullTime,
      messages: [
        { id: 'seed-u1', role: 'user', time: seedHHMM, text: '在吗' },
        { id: 'seed-a1', role: 'ai', time: seedHHMM, text: '在的' },
      ],
    })
  );

  /* 假 OpenAI 流式服务:接口只回 content 增量,末尾给 finish_reason 与 [DONE] */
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
    const send = (obj) => {
      res.write(`data: ${JSON.stringify(obj)}\n\n`);
    };
    for (let i = 0; i < CHUNK_COUNT; i++) {
      send({ choices: [{ delta: { content: `第${i}段。` }, finish_reason: null }] });
      await sleep(CHUNK_GAP);
    }
    send({ choices: [{ delta: {}, finish_reason: 'stop' }] });
    send({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 20 } });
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
  log(`预置: 索引创建时刻 08:00, 快照保存时刻 ${seedHHMM}, 当前时刻 ${hhmm(new Date())}`);

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body}`);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;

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

  const deadline = Date.now() + 120000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(500);
  await sleep(800);

  const line = (pfx) => pageLog.find((l) => l.startsWith(pfx)) || '';
  const seeded = line('seeded=').slice('seeded='.length).trim();
  const samplesRaw = line('samples=').slice('samples='.length);
  const finalRaw = line('final=').slice('final='.length);
  const samples = samplesRaw ? JSON.parse(samplesRaw) : [];
  const finalText = (finalRaw.split(' run=')[0] || '').trim();

  /* (R2)启动回填:侧栏应显示快照保存时刻,而不是索引里的首次创建时刻 08:00 */
  if (!seeded) failures.push('启动时没读到侧栏时间文本');
  else if (seeded !== seedHHMM) {
    failures.push(`启动应回填快照保存时刻 ${seedHHMM}(R2),实际 ${seeded};索引创建时刻 08:00 不应显示`);
  }

  /* 运行中的采样:应是 mm:ss 且逐秒增长 */
  const running = samples.filter((s) => s.run).map((s) => s.text);
  const toSec = (t) => {
    const m = /^(\d{1,2}):(\d{2})$/.exec(t);
    return m ? Number(m[1]) * 60 + Number(m[2]) : NaN;
  };
  const runningSecs = running.map(toSec).filter((n) => Number.isFinite(n));
  const distinct = [...new Set(running)];
  log(`\n运行中采样 ${running.length} 次,不同值 ${distinct.length}: ${distinct.join(' → ')}`);

  if (running.length < 3) failures.push(`运行中采样太少(${running.length} 次),假流是否没拖住?`);
  else {
    if (running.some((t) => !/^\d{1,2}:\d{2}$/.test(t))) failures.push(`运行中时间不是 mm:ss:${running.join('|')}`);
    if (distinct.length < 3) failures.push(`运行中时间没有走动(只有 ${distinct.length} 个不同值)`);
    if (runningSecs.some((n, i) => i > 0 && n < runningSecs[i - 1])) failures.push('运行中耗时出现回退');
    if (!(runningSecs[0] <= 2)) failures.push(`首个耗时采样应接近 0,实际 ${runningSecs[0]} 秒`);
    if (!(runningSecs[runningSecs.length - 1] >= 4)) {
      failures.push(`末个耗时采样应 ≥ 4 秒,实际 ${runningSecs[runningSecs.length - 1]} 秒`);
    }
  }

  /* (R1)结束:时间应跳到完成时刻(当前 HH:MM),而不是停留在快照保存时刻(10 分钟前) */
  const now = new Date();
  const nowHHMM = hhmm(now);
  if (!finalText) failures.push('结束时没读到侧栏时间文本');
  else if (!/^\d{1,2}:\d{2}$/.test(finalText)) failures.push(`结束时间格式异常:${finalText}`);
  else {
    const [fh, fm] = finalText.split(':').map(Number);
    const asDate = new Date(now.getFullYear(), now.getMonth(), now.getDate(), fh, fm);
    if (Math.abs(now.getTime() - asDate.getTime()) > 90_000) {
      failures.push(`结束时间应为完成时刻、接近当前时钟 ${nowHHMM},实际 ${finalText}`);
    }
    if (finalText === seedHHMM) failures.push(`结束时间不应仍是快照保存时刻 ${seedHHMM}(R1 未生效?)`);
  }
  if (/run=1/.test(finalRaw)) failures.push('结束时仍在运行(流没走完?)');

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
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
