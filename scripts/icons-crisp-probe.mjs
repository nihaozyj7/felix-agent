/**
 * 图标清晰度量化探针(诊断用,不是交付门禁)。
 *
 * 把 icons.ts 里每个图标按它自己的声明尺寸光栅化一次(DPR=1,与桌面窗口一致),
 * 统计像素覆盖度分布,把「图标边缘发虚」变成数字:
 *   ghost = 半覆盖像素(8<alpha<248) / 全部墨迹像素 —— 越高越糊
 *   cover = 平均覆盖度 —— 锐利的线条接近 1.0
 * 另外对同一枚图标扫一组 strokeWidth × 尺寸,给出对照表,用来定「有效线宽取多少」。
 *
 * 用法:node scripts/icons-crisp-probe.mjs [图标名]
 */
import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const PORT = 5198;

const skillPkg = path.join(process.env.APPDATA || '', 'Felix', 'skills', 'motion-showreel', 'scripts', 'package.json');
const require = createRequire(skillPkg);
const { chromium } = require('playwright');
const CHROME = path.join(
  process.env.LOCALAPPDATA || '',
  'ms-playwright', 'chromium_headless_shell-1228', 'chrome-headless-shell-win64', 'chrome-headless-shell.exe',
);

function startDev() {
  const frontend = path.join(root, 'app/frontend');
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

const only = process.argv[2] || '';
const { proc, ready } = startDev();
let browser;
try {
  await ready;
  browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1200, height: 900 }, deviceScaleFactor: 1 });
  await page.goto(`http://127.0.0.1:${PORT}/iconsprobe.html`, { waitUntil: 'load' });
  await page.waitForSelector('.cell svg', { timeout: 20000 });
  await page.waitForTimeout(500);

  let stats = await page.evaluate(() => window.__probe());
  const fmt = (n) => n.toFixed(3);
  const pad = (s, n) => String(s).padEnd(n);

  console.log(`DPR: ${await page.evaluate(() => window.devicePixelRatio)}  图标数: ${stats.length}`);
  console.log(`${pad('图标', 22)} ${pad('尺寸', 8)} ${pad('stroke', 7)} ${pad('墨迹px', 7)} ${pad('满覆盖', 7)} ${pad('半覆盖', 7)} ${pad('ghost', 7)} cover`);
  const sorted = [...stats].sort((a, b) => b.ghost - a.ghost);
  for (const s of sorted) {
    const brief = s.name.replace(/Icon$/, '');
    console.log(
      `${pad(brief, 22)} ${pad(s.size, 8)} ${pad(s.stroke, 7)} ${pad(s.ink, 7)} ${pad(s.solid, 7)} ${pad(s.soft, 7)} ${pad(fmt(s.ghost), 7)} ${fmt(s.cover)}`,
    );
  }
  const avg = (arr) => arr.reduce((a, b) => a + b, 0) / (arr.length || 1);
  console.log('');
  console.log(`平均 ghost: ${fmt(avg(stats.map((s) => s.ghost)))}   平均 cover: ${fmt(avg(stats.map((s) => s.cover)))}`);

  /* ---- 对照实验:同一枚图标扫 strokeWidth × 尺寸 ---- */
  const target = only || 'Trash';
  console.log('');
  console.log(`对照实验(${target}Icon,有效线宽 = strokeWidth × 尺寸 / 24):`);
  console.log(`${pad('size', 6)} ${pad('stroke', 7)} ${pad('有效px', 7)} ${pad('ghost', 7)} ${pad('cover', 7)} 满覆盖/墨迹`);
  for (const size of [12, 14, 16]) {
    for (const sw of [1.5, 1.8, 2.0, 2.25, 2.5, 2.7, 3.0]) {
      const s = await page.evaluate(([n, w, z]) => window.__variants(n, w, z), [`${target}Icon`, sw, size]);
      if (!s) continue;
      const eff = (sw * size) / 24;
      console.log(`${pad(size, 6)} ${pad(sw, 7)} ${pad(eff.toFixed(3), 7)} ${pad(fmt(s.ghost), 7)} ${pad(fmt(s.cover), 7)} ${s.solid}/${s.ink}`);
    }
  }
  /* ---- 合成对照:直角矩形(去掉圆角干扰),看「缩放比 / 位置对齐 / 线宽 / shape-rendering」各自的贡献 ---- */
  const synth = await page.evaluate(async () => {
    async function raster(xml, size) {
      const url = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(xml);
      const img = new Image();
      img.width = size;
      img.height = size;
      await new Promise((res, rej) => {
        img.onload = res;
        img.onerror = rej;
        img.src = url;
      });
      const c = document.createElement('canvas');
      c.width = size;
      c.height = size;
      const ctx = c.getContext('2d');
      ctx.drawImage(img, 0, 0, size, size);
      const d = ctx.getImageData(0, 0, size, size).data;
      let ink = 0;
      let solid = 0;
      let sum = 0;
      for (let i = 3; i < d.length; i += 4) {
        const a = d[i];
        if (a <= 8) continue;
        ink++;
        sum += a;
        if (a >= 248) solid++;
      }
      return { ink, solid, soft: ink - solid, ghost: ink ? (ink - solid) / ink : 0, cover: ink ? sum / ink / 255 : 0 };
    }
    const mk = (vb, size, sw, x, extra = '') =>
      `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 ${vb} ${vb}" fill="none" stroke="#fff" stroke-width="${sw}" stroke-linecap="round" ${extra}><rect x="${x}" y="${x}" width="${vb - 2 * x}" height="${vb - 2 * x}"/></svg>`;
    const cases = [
      ['24格/16px/2.25 x=3(现状口径)', mk(24, 16, 2.25, 3)],
      ['24格/16px/3.0  x=3(有效 2px)', mk(24, 16, 3, 3)],
      ['24格/16px/2 + non-scaling-stroke', mk(24, 16, 2, 3, 'style="vector-effect:non-scaling-stroke"')],
      ['24格/16px/2 + non-scaling + 错位 0.33', mk(24, 16, 2, 3.33, 'style="vector-effect:non-scaling-stroke"')],
      ['24格/16px/2.25 + non-scaling(1.5px 屏幕)', mk(24, 16, 2.25, 3, 'style="vector-effect:non-scaling-stroke"')],
      ['16格/16px/1    x=2.5(1:1 对齐·1px)', mk(16, 16, 1, 2.5)],
      ['16格/16px/2    x=2  (1:1·2px)', mk(16, 16, 2, 2)],
    ];
    const out = [];
    for (const [label, xml] of cases) out.push({ label, ...(await raster(xml, 16)) });
    return out;
  });
  console.log('');
  console.log('合成对照(直角矩形,只看缩放比/对齐/线宽/渲染模式):');
  console.log(`${pad('方案', 34)} ${pad('墨迹px', 7)} ${pad('满覆盖', 7)} ${pad('ghost', 7)} cover`);
  for (const s of synth) {
    console.log(`${pad(s.label, 34)} ${pad(s.ink, 7)} ${pad(s.solid, 7)} ${pad(fmt(s.ghost), 7)} ${fmt(s.cover)}`);
  }
} catch (e) {
  console.error('运行失败:', e && e.message ? e.message : e);
  process.exitCode = 1;
} finally {
  if (browser) await browser.close().catch(() => {});
  if (process.platform === 'win32') spawn('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
  else proc.kill('SIGTERM');
}
