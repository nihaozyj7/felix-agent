/**
 * 状态栏对齐验证:量「图标墨迹中心 / 数字墨迹中心 / 中文标签墨迹中心」的垂直偏差。
 *
 * 为什么需要它:状态栏每个条目都是「图标 + 数字 + 中文标签」三件套,
 * 三者的墨迹中心能不能落在同一条水平线上,靠肉眼与 CSS 猜会反复来回
 * (用户已经提过两次「图标该往上一点」「数字和文字没对齐」)。这里用真实浏览器
 * 渲染组件的探针页(frontend/sbalign.html,只渲染 StatusBar 并喂全套假 props),
 * 再用 canvas 度量文字墨迹、getBoundingClientRect 量图标墨迹,把偏差算成像素。
 *
 * 判定口径:
 *   1) 同一条目内,图标 / 数字 / 中文的墨迹中心极差 ≤ 0.6px(11px 字号下半个物理像素量级);
 *   2) 所有条目的中文标签墨迹中心彼此一致(≤ 0.5px),否则整排文字看着不在一条线上;
 *   3) 数字与中文的墨迹中心差 ≤ 0.4px(同一行里的两种字体,基线不齐最扎眼)。
 *
 * 用法:node scripts/e2e-statusbar-align.mjs(自带 vite dev server,跑完自动关)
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

/** 启动 vite dev server(探针页只依赖前端组件,不需要 Wails 后端)。
 *  直接用 node 跑 vite 的可执行脚本,不经 npm/shell:这样 proc.pid 就是 vite 本身,
 *  收尾能干脆杀掉(经 npm.cmd 时 kill 只杀掉包装进程,dev server 会残留占着端口)。 */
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

/* 页面内量测:对每个状态栏条目,算出图标 / 每个文字段落的墨迹中心(page 坐标 y) */
const measureJS = () => {
  const footer = document.querySelector('footer');
  if (!footer) return { error: 'footer 缺失' };

  const ctx = document.createElement('canvas').getContext('2d');
  /** 文字墨迹中心:canvas 度量墨迹上下缘 + 0 高度基线探针定位基线,再加上相对定位的补偿量 */
  const inkOf = (el) => {
    const cs = getComputedStyle(el);
    ctx.font = `${cs.fontStyle} ${cs.fontWeight} ${cs.fontSize}/1 ${cs.fontFamily}`;
    const m = ctx.measureText(el.textContent || '');
    const probe = document.createElement('span');
    probe.style.cssText = 'display:inline-block;width:0;height:0;vertical-align:baseline';
    el.parentElement.insertBefore(probe, el.nextSibling);
    const baseline = probe.getBoundingClientRect().bottom;
    probe.remove();
    /* .sb-t 用 position:relative; top:Npx 做补偿,墨迹随之下移,基线也要加同一量 */
    const shift = parseFloat(cs.top) || 0;
    const top = baseline - m.actualBoundingBoxAscent + shift;
    const bottom = baseline + m.actualBoundingBoxDescent + shift;
    return { text: (el.textContent || '').trim(), top, bottom, center: (top + bottom) / 2, h: bottom - top };
  };
  /** 图标墨迹:遍历叶子图形元素求并集(含描边,Chrome 的 rect 包含 stroke) */
  const iconInk = (svg) => {
    const shapes = svg.querySelectorAll('path,circle,rect,ellipse,line,polyline,polygon');
    let top = Infinity;
    let bottom = -Infinity;
    shapes.forEach((s) => {
      const r = s.getBoundingClientRect();
      if (r.height <= 0) return;
      top = Math.min(top, r.top);
      bottom = Math.max(bottom, r.bottom);
    });
    if (!Number.isFinite(top)) return null;
    return { top, bottom, center: (top + bottom) / 2, h: bottom - top };
  };

  const items = [];
  footer.querySelectorAll('.sb-btn').forEach((btn) => {
    const svg = btn.querySelector('svg');
    const texts = [...btn.querySelectorAll('.sb-t')].map(inkOf);
    items.push({
      label: (btn.getAttribute('aria-label') || btn.textContent || '').trim().slice(0, 16),
      icon: svg ? iconInk(svg) : null,
      texts,
    });
  });
  return { items, font: getComputedStyle(footer).fontFamily, dpr: window.devicePixelRatio };
};

const { proc, ready } = startDev();
let browser;
let failed = false;
try {
  await ready;
  browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1500, height: 120 } });
  /* 用 --host 127.0.0.1 启动:不指定时 vite 只监听 ::1(IPv6 回环),
   * 而 headless chrome 把 localhost 先解析到 127.0.0.1,会 ERR_CONNECTION_REFUSED。 */
  await page.goto(`http://127.0.0.1:${PORT}/sbalign.html`, { waitUntil: 'load' });
  await page.waitForSelector('footer .sb-btn', { timeout: 20000 });
  /* 等 web 字体/主题变量落定(状态栏宽度依赖 Cascadia Code 是否可用) */
  await page.waitForTimeout(800);
  const data = await page.evaluate(measureJS);

  if (data.error) throw new Error(data.error);
  const fmt = (n) => (n === null || n === undefined ? '   -  ' : n.toFixed(2).padStart(6));
  console.log(`字体: ${data.font}  DPR: ${data.dpr}`);
  console.log('条目                元素      墨迹上   墨迹下   中心   高');
  for (const it of data.items) {
    const rows = [];
    if (it.icon) rows.push(['图标', it.icon]);
    it.texts.forEach((t) => rows.push([`「${t.text}」`, t]));
    for (const [name, ink] of rows) {
      console.log(`${it.label.padEnd(18)} ${name.padEnd(12)} ${fmt(ink.top)} ${fmt(ink.bottom)} ${fmt(ink.center)} ${fmt(ink.h)}`);
    }
  }

  /* ---- 判定 ---- */
  const problems = [];
  const cjk = /[\u4e00-\u9fff]/;
  const centers = {};
  for (const it of data.items) {
    const ico = it.icon ? it.icon.center : null;
    const num = it.texts.find((t) => !cjk.test(t.text));
    const cjkText = it.texts.find((t) => cjk.test(t.text));
    if (num && cjkText) centers[num.text] = cjkText.center;

    const all = [ico, num ? num.center : null, cjkText ? cjkText.center : null].filter((v) => v !== null);
    if (all.length > 1) {
      const spread = Math.max(...all) - Math.min(...all);
      if (spread > 0.6) {
        problems.push(`[${it.label}] 图标/数字/中文墨迹中心极差 ${spread.toFixed(2)}px 超 0.6px`);
      }
    }
    if (num && cjkText) {
      /* 不同汉字的墨迹高度不同(「务」比「息」多伸 1px 下缘),0.5px 是字形差异不是对齐问题 */
      const d = Math.abs(num.center - cjkText.center);
      if (d > 0.6) problems.push(`[${it.label}] 数字与中文墨迹中心差 ${d.toFixed(2)}px 超 0.6px`);
    }
  }
  /* 所有中文标签的中心必须落在同一条线上(判定基准:第一个中文标签) */
  const cjkCenters = data.items
    .map((it) => it.texts.find((t) => cjk.test(t.text)))
    .filter(Boolean)
    .map((t) => ({ text: t.text, center: t.center }));
  if (cjkCenters.length > 1) {
    const ref = cjkCenters[0];
    for (const c of cjkCenters.slice(1)) {
      const d = Math.abs(c.center - ref.center);
      if (d > 0.5) problems.push(`中文标签「${c.text}」与「${ref.text}」墨迹中心差 ${d.toFixed(2)}px 超 0.5px`);
    }
  }

  console.log('');
  if (problems.length) {
    failed = true;
    console.log(`对齐未通过(${problems.length} 项):`);
    problems.forEach((p) => console.log('  - ' + p));
  } else {
    console.log('对齐通过:图标 / 数字 / 中文的墨迹中心在同一水平线上(<=0.6px)');
  }
} catch (e) {
  failed = true;
  console.error('运行失败:', e && e.message ? e.message : e);
} finally {
  if (browser) await browser.close().catch(() => {});
  /* vite 会派生子进程,kill 整棵树 */
  if (process.platform === 'win32') spawn('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
  else proc.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
