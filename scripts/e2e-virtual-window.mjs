/**
 * 虚拟滚动渲染窗口覆盖验证:滚动到任意位置,视口内都不许出现成段空白。
 *
 * 为什么需要它:虚拟滚动把视口外消息换成占位块,窗口算错(边界少算一条、高度模型偏差)
 * 的症状就是「气泡加载不出来 / 没加载的地方都是空白」,而滚一下窗口又会补上,
 * 光读代码很难发现。这里用真实浏览器渲染探针页(frontend/navprobe.html?n=40&tall=1,
 * 每 5 条插一条 60 行的长消息,高度远超 OVERSCAN,正好踩「跨下边界的那条被排除」),
 * 逐段滚动并量出视口里最长的无气泡空白带。
 *
 * 判定:每个滚动位置上最长空白带 ≤ 60px(正常气泡间距 16px,滚动区上下留白 18/10px)。
 *
 * 用法:node scripts/e2e-virtual-window.mjs
 */
import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const PORT = 5199;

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

/** 空白带上限:正常气泡间距 16px、滚动区上下内边距 18/10px,60px 留足余量 */
const MAX_BLANK = 60;
/** 每次滚动的步长(px):模拟用户手动翻页时一屏一屏往下滚 */
const STEP = 140;

const { proc, ready } = startDev();
let browser;
let failed = false;
try {
  await ready;
  browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1000, height: 620 } });
  await page.goto(`http://127.0.0.1:${PORT}/navprobe.html?n=40&tall=1`, { waitUntil: 'load' });
  await page.waitForSelector('[id^="msg-"]', { timeout: 20000 });
  await page.waitForTimeout(600);

  const first = await page.evaluate(() => window.__probe.snapshot());
  const maxScroll = Math.max(0, first.scrollHeight - first.clientHeight);
  console.log(`消息 ${await page.evaluate(() => window.__probe.total())} 条,滚动范围 ${Math.round(maxScroll)}px / 视口 ${first.clientHeight}px`);

  const worst = { px: 0, top: 0, blank: 0 };
  const bad = [];
  for (let top = 0; top <= maxScroll + 1; top += STEP) {
    const at = Math.min(top, maxScroll);
    await page.evaluate((px) => window.__probe.scrollToPx(px), at);
    await page.waitForTimeout(80);
    const snap = await page.evaluate(() => window.__probe.snapshot());
    const blank = await page.evaluate(() => window.__probe.maxBlank());
    if (blank > worst.blank) {
      worst.px = snap.scrollTop;
      worst.top = at;
      worst.blank = blank;
    }
    if (blank > MAX_BLANK) bad.push({ top: at, actual: snap.scrollTop, blank });
  }

  console.log(`最长空白带:${worst.blank.toFixed(0)}px(目标位置 ${Math.round(worst.top)} / 实际 scrollTop ${Math.round(worst.px)})`);
  if (bad.length) {
    failed = true;
    console.log(`校验未通过(${bad.length}/${Math.ceil(maxScroll / STEP) + 1} 个位置视口里有成段空白):`);
    for (const b of bad.slice(0, 12)) {
      console.log(`  - 目标 ${Math.round(b.top)}px(scrollTop ${Math.round(b.actual)})空白 ${b.blank.toFixed(0)}px`);
    }
    if (bad.length > 12) console.log(`  … 其余 ${bad.length - 12} 个位置同样超出 ${MAX_BLANK}px`);
  } else {
    console.log(`通过:逐段滚动全程视口都被已渲染气泡盖住(最长空白带 ≤ ${MAX_BLANK}px)`);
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
