/**
 * 状态栏对齐验证:量「图标墨迹中心 / 数字墨迹中心 / 中文标签墨迹中心」的垂直偏差。
 *
 * 为什么需要它:状态栏每个条目都是「图标 + 数字 + 中文标签」三件套,
 * 三者的墨迹中心能不能落在同一条水平线上,靠肉眼与 CSS 猜会反复来回
 * (用户已经提过两次「图标该往上一点」「数字和文字没对齐」)。这里用真实浏览器
 * 渲染组件的探针页(frontend/sbalign.html,只渲染 StatusBar 并喂全套假 props),
 * 再用 canvas 度量文字墨迹、getBoundingClientRect 量图标墨迹,把偏差算成像素。
 *
 * 判定口径(现状:用户手动校准过的视觉口径,不是「三者绝对重合」):
 *   1) 所有条目的数字墨迹中心彼此一致(≤ 0.5px)——某一处数字自己歪了必须被抓出来;
 *   2) 所有条目的图标墨迹中心彼此一致(≤ 0.5px);
 *   3) 所有条目的中文标签墨迹中心彼此一致(≤ 0.5px);
 *   4) 图标 / 数字 相对中文标签的**整体偏移量只打印不判定**——用户按视觉要求把数字
 *      统一下移了(.sb-num 的 top),把这条也写死成「必须 0」会让守卫永远红着。
 *   5) 竖线只画在**相邻条目之间**:指示器区最前面不能是孤线,也不能出现两条紧挨的线。
 *      逐个指示器组合(?only=…)渲染检查,覆盖「只有某一个指示器」的情形。
 * 要改相对偏移就改 .sb-num / svg 的 CSS 一处,再跑本脚本看打印出的偏差量。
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
    const texts = [...btn.querySelectorAll('.sb-t')].map((el) => ({
      ...inkOf(el),
      adjusted: el.classList.contains('sb-num'),
      /* 消息数是 .sb-num 里唯一被单独微调过的那一个(.sb-num-msg),判定时单列一组 */
      msgNum: el.classList.contains('sb-num-msg'),
    }));
    items.push({
      label: (btn.getAttribute('aria-label') || btn.textContent || '').trim().slice(0, 16),
      icon: svg ? iconInk(svg) : null,
      texts,
    });
  });
  return { items, font: getComputedStyle(footer).fontFamily, dpr: window.devicePixelRatio };
};

/* 右区的竖线排布:分隔线(`w-px`)与条目按 DOM 顺序压成一条序列。
 * 判定只两条:①指示器区最前面不留孤线(第一条就只能是条目,不能是线);
 * ②任意两条线不相邻(缺某个指示器时不能既留它前排线又留收口线)。 */
const dividerJS = () => {
  const right = document.querySelector('footer').children[1];
  const seq = [];
  for (const el of right.children) {
    const isDivider = el.tagName === 'SPAN' && el.className.includes('w-px');
    if (isDivider) { seq.push('|'); continue; }
    const label = el.querySelector('svg')?.parentElement?.getAttribute('aria-label');
    seq.push(label || (el.textContent || '').trim().slice(0, 6) || el.tagName);
  }
  return seq;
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
  const nums = [];
  const msgNums = [];
  const cjks = [];
  const icons = [];
  /* 分组口径按**类名**认,不按「含不含中文」认:
   *   nums    = 显式标了 .sb-num 的数字(用户要求统一下移 2px 的那批)
   *   msgNums = 消息数(.sb-num-msg,用户单独上抬 2px),自成一组,组内只有一条 → 不判定
   *   cjks    = 中文标签;其余(工作区路径、5/6 这类纯展示)只打印不判定 */
  for (const it of data.items) {
    if (it.icon) icons.push({ label: it.label, ...it.icon });
    for (const t of it.texts) {
      const rec = { label: it.label, text: t.text, center: t.center };
      if (t.msgNum) msgNums.push(rec);
      else if (t.adjusted) nums.push(rec);
      else if (cjk.test(t.text)) cjks.push(rec);
    }
  }
  /** 同组内彼此一致(以第一条为基准),一条自己歪了会在报告里点名 */
  const sameLine = (group, what, tol) => {
    if (group.length < 2) return;
    const ref = group[0];
    for (const g of group.slice(1)) {
      const d = Math.abs(g.center - ref.center);
      if (d > tol) {
        problems.push(`${what}「${g.text || g.label}」与「${ref.text || ref.label}」墨迹中心差 ${d.toFixed(2)}px 超 ${tol}px`);
      }
    }
  };
  sameLine(nums, '数字', 0.5);
  sameLine(cjks, '中文标签', 0.5);
  sameLine(icons, '图标', 0.5);

  /* 相对偏移量:只打印。图标 vs 中文、数字 vs 中文各给一个中位偏差,
   * 用户手调的视觉口径就体现在这两个数上。 */
  const median = (arr) => {
    const s = [...arr].sort((a, b) => a - b);
    const m = Math.floor(s.length / 2);
    return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
  };
  const cjkMed = cjks.length ? median(cjks.map((c) => c.center)) : null;
  const numMed = nums.length ? median(nums.map((c) => c.center)) : null;
  const iconMed = icons.length ? median(icons.map((c) => c.center)) : null;
  const rel = (v) => (v === null || cjkMed === null ? '  n/a ' : (v - cjkMed).toFixed(2).padStart(6));
  const msgRel = (v) => (v === null || numMed === null ? '  n/a ' : (v - numMed).toFixed(2).padStart(6));
  const msgMed = msgNums.length ? median(msgNums.map((c) => c.center)) : null;
  console.log(`相对中文标签的墨迹中心偏移(正=更靠下):图标 ${rel(iconMed)}  数字 ${rel(numMed)}  消息数 ${rel(msgMed)}`);
  console.log(`消息数相对其它数字:${msgRel(msgMed)}(负数=更靠上,用户单独微调的量)`);

  /* ---- 竖线结构:逐个指示器组合看右区的线与条目排布 ----
   * 探针页用 ?only=collab,plan,bg,usage 选渲染哪几个,覆盖「只有某一个指示器」
   * 这种最容易留孤线的组合。 */
  const VARIANTS = [
    'collab,plan,bg,usage',
    'plan,usage',
    'collab,plan,usage',
    'plan,bg,usage',
    'collab,bg,usage',
    'collab,usage',
    'bg,usage',
    'usage',
  ];
  console.log('');
  console.log('竖线排布(「|」= 分隔线):');
  for (const only of VARIANTS) {
    await page.goto(`http://127.0.0.1:${PORT}/sbalign.html?only=${only}`, { waitUntil: 'load' });
    await page.waitForSelector('footer .sb-btn', { timeout: 20000 });
    await page.waitForTimeout(300);
    const seq = await page.evaluate(dividerJS);
    console.log(`  ${only.padEnd(20)} ${seq.join(' ')}`);
    if (seq[0] === '|') problems.push(`${only}: 指示器区最前面是一条孤线(它左边没有条目)`);
    if (seq.some((v, i) => v === '|' && seq[i + 1] === '|')) problems.push(`${only}: 出现两条相邻的分隔线`);
  }

  console.log('');
  if (problems.length) {
    failed = true;
    console.log(`校验未通过(${problems.length} 项):`);
    problems.forEach((p) => console.log('  - ' + p));
  } else {
    console.log('通过:同类元素(图标 / 数字 / 中文各自)墨迹中心在同一水平线上(<=0.5px);竖线只在相邻条目之间');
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
