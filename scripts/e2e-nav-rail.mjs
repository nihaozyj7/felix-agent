/**
 * 对话位置指示器(右侧刻度条)验证:滚动到不同位置,阅读位置下标必须是「视口里正在读的那条」。
 *
 * 为什么需要它:指示器只有「当前刻度加长加亮」一处可见反馈,
 * 出问题时症状永远是「滚到底了指示器还停在前面」,而根因可能是
 * 偏移量模型(估算/实测高度)、scrollTop 同步、虚拟滚动占位三者之一,
 * 靠读代码猜会反复来回。这里用真实浏览器渲染探针页(frontend/navprobe.html,
 * 只渲染 MessageList + ChatNavRail 并喂 10 条长度不等的假消息),
 * 真的滚过去、把「下标 / 刻度位置 / 每条消息的真实位置」一起打出来。
 *
 * 判定:
 *   1) 滚到底(ratio=1)时高亮刻度必须是最后一根(阅读位置在最末几条消息里);
 *   2) 下标随滚动单调不减,且前 25% / 中段 / 底部三处互不相同;
 *   3) 高亮刻度的竖直位置随滚动下移(刻度本身没被固定住)。
 *
 * 用法:node scripts/e2e-nav-rail.mjs
 */
import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const PORT = 5198;

const skillPkg = path.join(
  process.env.APPDATA || '',
  'Felix', 'skills', 'motion-showreel', 'scripts', 'package.json',
);
const require = createRequire(skillPkg);
const { chromium } = require('playwright');
const CHROME = path.join(
  process.env.LOCALAPPDATA || '',
  'ms-playwright', 'chromium_headless_shell-1228', 'chrome-headless-shell-win64', 'chrome-headless-shell.exe',
);

/** 启动 vite dev server(探针页只依赖前端组件,不需要 Wails 后端) */
function startDev() {
  const frontend = path.join(root, 'frontend');
  const viteBin = path.join(frontend, 'node_modules', 'vite', 'bin', 'vite.js');
  const proc = spawn(process.execPath, [viteBin, '--port', String(PORT), '--strictPort', '--host', '127.0.0.1'], {
    cwd: frontend,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const ready = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('vite dev server 启动超时')), 60000);
    const onData = (buf) => {
      const s = buf.toString();
      if (s.includes('ready in') || s.includes(`localhost:${PORT}`)) {
        clearTimeout(timer);
        resolve();
      }
    };
    proc.stdout.on('data', onData);
    proc.stderr.on('data', onData);
    proc.on('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`vite dev server 提前退出(code=${code})`));
    });
  });
  return { proc, ready };
}

const { proc, ready } = startDev();
let browser;
let failed = false;
/** 消息条数(第二个参数;默认 10,不足一屏时用 ?n=40 看虚拟滚动下的表现) */
const N = process.argv[2] || '10';
/** fit=1:整段对话不足一屏(滚动范围 0),复现「滚不动却停在第二条」的场景 */
const FIT = process.argv[3] === 'fit' ? '&fit=1' : '';
try {
  await ready;
  browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1000, height: 620 } });
  await page.goto(`http://127.0.0.1:${PORT}/navprobe.html?n=${N}${FIT}`, { waitUntil: 'load' });
  await page.waitForSelector('.nav-tick', { timeout: 20000 });
  await page.waitForTimeout(500);

  const ratios = [0, 0.25, 0.5, 0.75, 1];
  const rows = [];
  for (const r of ratios) {
    await page.evaluate((ratio) => window.__probe.scrollToRatio(ratio), r);
    await page.waitForTimeout(120);
    const snap = await page.evaluate(() => window.__probe.snapshot());
    rows.push({ ratio: r, ...snap });
  }

  const total = await page.evaluate(() => window.__probe.total());
  console.log(`消息 ${total} 条,滚动容器: 内容 ${rows[0].scrollHeight}px / 视口 ${rows[0].clientHeight}px`);
  for (const r of rows) {
    const act = r.ticks.find((t) => t.active);
    console.log(
      `ratio=${r.ratio.toFixed(2)} scrollTop=${String(Math.round(r.scrollTop)).padStart(5)} ` +
        `上报下标=${String(r.progress).padStart(2)} 高亮刻度(消息号)=${String(act ? act.i : -1).padStart(2)} ` +
        `刻度Y=${act ? act.top.toFixed(0) : '-'} 可见刻度=${r.ticks.length}`
    );
  }
  /* 每条消息的真实位置(只打印,便于判断偏移量模型是否靠谱) */
  console.log('消息实测位置:');
  for (const m of rows[0].msgs) console.log(`  ${m.id} top=${m.top.toFixed(0)} h=${m.height.toFixed(0)}`);

  const problems = [];
  const bottom = rows[rows.length - 1];
  const tickAt = (r) => {
    const act = r.ticks.find((t) => t.active);
    return act ? act.i : -1;
  };
  const fits = rows[0].scrollHeight <= rows[0].clientHeight + 1;
  if (fits) {
    /* 整段对话不足一屏:没有可滚动的范围,位置就是「已经看到底了」——指针必须在最后一根,
     * 而不是卡在第二条(旧口径下探针固定在顶部往下 180px,永远停在第 2 条)。 */
    if (tickAt(rows[0]) !== total - 1) {
      problems.push(`内容不足一屏时高亮刻度是消息 ${tickAt(rows[0])},应为最后一条 ${total - 1}`);
    }
  } else {
    /* 1) 贴顶时指针在第一根刻度上(第一条消息) */
    if (tickAt(rows[0]) !== 0) problems.push(`贴顶时高亮刻度是消息 ${tickAt(rows[0])},应为第 0 条`);
    /* 2) 滚到底时指针在最后一根刻度上(最后一条消息) */
    if (bottom.progress !== total - 1 || tickAt(bottom) !== total - 1) {
      problems.push(`滚到底时阅读位置是 ${bottom.progress}(高亮刻度 ${tickAt(bottom)}),应为 ${total - 1}`);
    }
    /* 3) 单调不减,且全程至少有 3 个不同的位置(否则等于没跟着滚) */
    const progresses = rows.map((r) => r.progress);
    for (let k = 1; k < progresses.length; k++) {
      if (progresses[k] < progresses[k - 1]) problems.push(`下标随滚动回退:${progresses.join(' → ')}`);
    }
    if (new Set(progresses).size < 3) problems.push(`三处以上滚动位置的下标几乎不变:${progresses.join(' → ')}`);
    /* 4) 高亮刻度的竖直位置随滚动单调下移(刻度本身没被钉住) */
    const ys = rows.map((r) => r.ticks.find((t) => t.active)?.top ?? -1);
    for (let k = 1; k < ys.length; k++) {
      if (ys[k] < ys[k - 1] - 0.5) problems.push(`高亮刻度随滚动上移:${ys.map((y) => y.toFixed(0)).join(' → ')}`);
    }
  }

  console.log('');
  if (problems.length) {
    failed = true;
    console.log(`校验未通过(${problems.length} 项):`);
    problems.forEach((p) => console.log('  - ' + p));
  } else {
    console.log('通过:阅读位置下标随滚动单调推进,滚到底时落在最后几条消息上');
  }
} catch (e) {
  failed = true;
  console.error('运行失败:', e && e.message ? e.message : e);
} finally {
  if (browser) await browser.close().catch(() => {});
  if (process.platform === 'win32') spawn('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
  else proc.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
