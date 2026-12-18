/**
 * 平滑滚动验证:点「滚动到底部」、位置指示器 / 搜索跳转到某条消息都要**有动画**
 * (逐帧采样 scrollTop:中间值不止一个),而且落点正确;自动跟随到底仍然是瞬时的
 * (流式跟随 / 打开对话 / 新消息到底不能变慢)。
 *
 * 为什么需要它:动画与瞬移的差别只在动画期间那几十帧的 scrollTop 上,肉眼在 WebView2
 * 里看到「好像动了」不足以说明没有回归;反过来给滚动容器加 CSS `scroll-behavior: smooth`
 * 会安静地破坏所有「每帧直接写 scrollTop」的收敛式循环(滚不到底 / 视口自己飘),
 * 那类故障也只有在真的滚一次之后才看得出来。
 *
 * 用法:node scripts/e2e-smooth-scroll.mjs(自带 vite dev server + 探针页 scrollprobe.html,跑完自动关)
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

const problems = [];
const fail = (msg) => problems.push(msg);

/** 去重后的 scrollTop 序列(相邻相同合并) */
const uniq = (frames) => {
  const out = [];
  for (const f of frames) if (!out.length || out[out.length - 1] !== f.top) out.push(f.top);
  return out;
};

const { proc, ready } = startDev();
let browser;
try {
  await ready;
  browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1000, height: 640 } });
  await page.goto(`http://127.0.0.1:${PORT}/scrollprobe.html`, { waitUntil: 'load' });
  await page.waitForSelector('#app .overflow-y-auto [id^="msg-"]', { timeout: 20000 });
  await page.waitForTimeout(600); // 等字体/布局落定(高度模型此时才有真实值)

  /* ---------- 场景 1:点「滚动到底部」按钮 = 一段动画,不是瞬移 ---------- */
  console.log('场景 1:点「滚动到底部」');
  await page.evaluate('window.__probe.scrollToRatio(0)');
  await page.waitForTimeout(200);
  const before = await page.evaluate('window.__probe.snapshot()');
  console.log(`  上滑后:scrollTop=${before.top} 按钮=${before.btn ? '在' : '不在'}`);
  if (!before.btn) fail('上滑到顶后「滚动到底部」按钮没有出现');

  const f1 = await page.evaluate('window.__probe.clickBottom(900)');
  const u1 = uniq(f1);
  const last1 = f1[f1.length - 1];
  /* 落点比的是「动画结束那一刻」的底部:飞过去之后窗口平移会补测高度,总高度本身会变 */
  const after1 = await page.evaluate('window.__probe.snapshot()');
  const bottomTarget = after1.height - after1.client;
  console.log(`  采样帧数=${f1.length} 不同位置数=${u1.length} 路径=${u1.slice(0, 6).join(' → ')}${u1.length > 6 ? ' → …' : ''}`);
  console.log(`  末帧 scrollTop=${last1.top} 底部应为 ${bottomTarget}(上滑时的底部是 ${before.height - before.client})`);
  if (u1.length < 3) fail(`点「滚动到底部」是瞬移(采样里只有 ${u1.length} 个不同位置,应有动画}`);
  for (let i = 1; i < u1.length; i++) {
    if (u1[i] < u1[i - 1]) fail(`滚动到底的路径不单调:${u1[i - 1]} → ${u1[i]}`);
  }
  if (Math.abs(last1.top - bottomTarget) > 4) fail(`滚动到底的落点差 ${Math.abs(last1.top - bottomTarget)}px`);
  /* 按钮在动画途中不能闪回来(中途 nearBottom=false 会把它翻出来) */
  if (f1.some((f) => f.btn)) fail('「滚动到底部」按钮在飞行动画中途又出现了(闪一下)');

  /* ---------- 场景 2:跳转到中间某条消息 = 一段动画 + 精确对齐 ---------- */
  console.log('场景 2:跳转到 m2');
  const f2 = await page.evaluate('window.__probe.jump("m2", 900)');
  const u2 = uniq(f2);
  const last2 = f2[f2.length - 1];
  const rect2 = await page.evaluate('window.__probe.msgRect("m2")');
  console.log(`  采样帧数=${f2.length} 不同位置数=${u2.length} 路径=${u2.slice(0, 6).join(' → ')}${u2.length > 6 ? ' → …' : ''}`);
  console.log(`  末帧 scrollTop=${last2.top} 目标消息顶部=${rect2 ? rect2.top : '未挂载'}`);
  if (u2.length < 3) fail(`跳转到消息是瞬移(采样里只有 ${u2.length} 个不同位置,应有动画)`);
  if (!rect2) fail('跳转结束后目标消息不在渲染窗口内');
  else {
    const off = rect2.top - rect2.scrollerTop;
    if (Math.abs(off - 8) > 24) fail(`跳转落点没有对齐目标消息顶部(消息距视口顶 ${off}px,应约 8px)`);
  }
  if (!last2.btn) fail('跳到中间后「滚动到底部」按钮没有出现(说明 atBottom 收尾没有补上)');

  /* ---------- 场景 3:新消息自动到底仍是瞬时的(不被平滑污染) ---------- */
  console.log('场景 3:新消息自动到底(应瞬时)');
  await page.evaluate('window.__probe.scrollToRatio(1)');
  await page.waitForTimeout(200);
  const before3 = await page.evaluate('window.__probe.snapshot()');
  const f3 = await page.evaluate('window.__probe.append(500)');
  const u3 = uniq(f3);
  const last3 = f3[f3.length - 1];
  const after3 = await page.evaluate('window.__probe.snapshot()');
  console.log(`  不同位置数=${u3.length} 路径=${u3.join(' → ')} 末帧 scrollTop=${last3.top} 底部应为 ${after3.height - after3.client}`);
  if (u3.length > 2) fail(`新消息到底走了多帧动画(${u3.length} 个不同位置),自动跟随应瞬时完成`);
  if (Math.abs(last3.top - (after3.height - after3.client)) > 4) fail('追加消息后没有落到底部');

  /* ---------- 场景 4:滚轮上滑可以打断平滑跳转 ---------- */
  console.log('场景 4:滚轮打断');
  await page.evaluate('window.__probe.scrollToRatio(1)');
  await page.waitForTimeout(200);
  await page.evaluate('window.__probe.jump("m1", 0)'); // 只触发,不采样
  await page.waitForTimeout(60);
  await page.mouse.move(400, 320);
  await page.mouse.wheel(0, -600);
  await page.waitForTimeout(60);
  const t1 = await page.evaluate('window.__probe.snapshot()');
  await page.waitForTimeout(700);
  const t2 = await page.evaluate('window.__probe.snapshot()');
  console.log(`  滚轮后 scrollTop=${t1.top},0.7s 后=${t2.top}`);
  /* 打断之后视口只该被滚轮带走(往上),不能被动画拽回去往下走一段 */
  if (t2.top > t1.top + 8) fail(`滚轮上滑没有打断平滑跳转(视口又被拽回 ${t1.top} → ${t2.top})`);

  /* ---------- 场景 5:长对话里远距离跳转(虚拟窗口要大段平移 + 沿途补测高度) ---------- */
  console.log('场景 5:长对话(60 条)从底部跳到 m1');
  await page.goto(`http://127.0.0.1:${PORT}/scrollprobe.html?n=60`, { waitUntil: 'load' });
  await page.waitForSelector('#app .overflow-y-auto [id^="msg-"]', { timeout: 20000 });
  await page.waitForTimeout(600);
  const b5 = await page.evaluate('window.__probe.snapshot()');
  const f5 = await page.evaluate('window.__probe.jump("m1", 1400)');
  const u5 = uniq(f5);
  const last5 = f5[f5.length - 1];
  const rect5 = await page.evaluate('window.__probe.msgRect("m1")');
  console.log(`  起点 scrollTop=${b5.top}(总高 ${b5.height})`);
  console.log(`  采样帧数=${f5.length} 不同位置数=${u5.length} 路径=${u5.slice(0, 6).join(' → ')}${u5.length > 6 ? ' → …' : ''}`);
  console.log(`  末帧 scrollTop=${last5.top} 目标消息顶部=${rect5 ? rect5.top : '未挂载'}`);
  if (u5.length < 3) fail(`长对话跳转是瞬移(采样里只有 ${u5.length} 个不同位置,应有动画)`);
  for (let i = 1; i < u5.length; i++) {
    if (u5[i] > u5[i - 1]) fail(`长对话跳转路径不单调:${u5[i - 1]} → ${u5[i]}`);
  }
  if (!rect5) fail('长对话跳转结束后目标消息不在渲染窗口内');
  else {
    const off = rect5.top - rect5.scrollerTop;
    if (Math.abs(off - 8) > 24) fail(`长对话跳转落点没有对齐目标消息顶部(消息距视口顶 ${off}px,应约 8px)`);
  }

  console.log('');
  if (problems.length) {
    console.log(`校验未通过(${problems.length} 项):`);
    problems.forEach((p) => console.log('  - ' + p));
  } else {
    console.log('通过:点按钮 / 跳转消息都有逐帧动画且落点正确,自动跟随仍是瞬时,滚轮能打断');
  }
} catch (e) {
  fail(`运行失败:${e && e.message ? e.message : e}`);
  console.log(`校验未通过(${problems.length} 项):`);
  problems.forEach((p) => console.log('  - ' + p));
} finally {
  if (browser) await browser.close().catch(() => {});
  if (process.platform === 'win32') spawn('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
  else proc.kill('SIGTERM');
}
process.exit(problems.length ? 1 : 0);
