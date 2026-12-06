/**
 * 端到端验证:「上下文」弹层与「设置」弹层长得同一套,并且三个分类标签在标题栏内贴左。
 *
 * 为什么需要它:两者是同一层级的浮层,骨架(settings-dialog / settings-head / settings-tabs /
 * set-tab)共用一套类,一旦某一侧(或 css 里)分叉,视觉上就会出现两种弹窗。单测与类型检查
 * 都看不出这种事,这里在真实 exe 里依次打开两个弹层量几何与计算样式做逐项比对。
 * 另外 .settings-head 是 gap 排布:标签落点、关闭按钮是否贴右也只有量出来才知道。
 *
 * 隔离手段同 e2e-sidebar-elapsed.mjs:APPDATA 指到临时目录(不碰用户数据),
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2)。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   # 产物无扩展名时补成 felix-verify.exe
 *   node scripts/e2e-context-tabs-head.mjs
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

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const failures = [];

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const q = (s) => document.querySelector(s);
  const rect = (e) => {
    if (!e) return null;
    const r = e.getBoundingClientRect();
    return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, w: r.width, h: r.height, cx: (r.left + r.right) / 2, cy: (r.top + r.bottom) / 2 };
  };
  const css = (e, props) => {
    if (!e) return null;
    const s = getComputedStyle(e);
    const o = {};
    for (const p of props) o[p] = s[p];
    return o;
  };
  const waitFor = async (sel, ms = 8000) => {
    const t = Date.now() + ms;
    while (Date.now() < t) {
      const e = q(sel);
      if (e) return e;
      await sleep(120);
    }
    return null;
  };

  /* 一套「外观指纹」:两个弹层逐项比对,任一项不同即是分叉 */
  const probe = (root, closeSel) => {
    if (!root) return null;
    const head = root.querySelector('.settings-head');
    const title = root.querySelector('.settings-title');
    const mono = root.querySelector('.settings-title .mono');
    const tabs = root.querySelector('.settings-tabs');
    const items = [...root.querySelectorAll('.set-tab')];
    const active = items.find((e) => e.classList.contains('active')) || null;
    return {
      dialog: { ...rect(root), ...css(root, ['backgroundColor', 'borderWidth', 'borderRadius', 'boxShadow']) },
      head: { ...rect(head), ...css(head, ['backgroundColor', 'borderBottomWidth', 'paddingLeft', 'paddingRight']) },
      title: { ...rect(title), ...css(title, ['fontSize', 'fontWeight', 'color']) },
      mono: { ...rect(mono), ...css(mono, ['fontSize', 'color', 'letterSpacing']) },
      tabs: rect(tabs),
      tab: items.length ? { ...rect(items[0]), ...css(items[0], ['fontSize', 'borderRadius', 'paddingLeft']) } : null,
      active: active ? { ...rect(active), ...css(active, ['backgroundImage', 'boxShadow', 'color', 'fontWeight', 'borderRadius']) } : null,
      items: items.map((e) => ({ text: (e.innerText || '').trim(), active: e.classList.contains('active'), ...rect(e) })),
      close: { ...rect(root.querySelector(closeSel)), ...css(root.querySelector(closeSel), ['width', 'height']) },
    };
  };

  /* 点遍所有 tab,记下每次点击后每个按钮的 left/宽度。
   * 选中态加粗会改变文字宽度,整排按钮就跟着左右挪(点哪哪跳)——只有量出来才知道,
   * 这里要求任意两个状态的落点差异都为 0。 */
  const tabShift = async (root) => {
    const items = [...root.querySelectorAll('.set-tab')];
    const snap = () => items.map((e) => { const r = e.getBoundingClientRect(); return [r.left, r.width]; });
    const base = snap();
    let maxDelta = 0;
    const rows = [];
    for (const it of items) {
      it.click();
      await sleep(320);
      const cur = snap();
      cur.forEach((c, i) => {
        const d = Math.max(Math.abs(c[0] - base[i][0]), Math.abs(c[1] - base[i][1]));
        if (d > maxDelta) maxDelta = d;
      });
      rows.push({ clicked: (it.innerText || '').trim(), lefts: cur.map((c) => +c[0].toFixed(1)), widths: cur.map((c) => +c[1].toFixed(1)) });
    }
    items[0].click();
    await sleep(260);
    return { maxDelta: +maxDelta.toFixed(2), rows };
  };

  await sleep(2600);
  const ctxBtn = q('button[aria-label="上下文"]');
  if (!ctxBtn) { LOG('no ctx button'); return; }
  ctxBtn.click();
  await waitFor('.mem-dialog.settings-dialog');
  await sleep(900);
  const ctxRoot = q('.mem-dialog');
  const ctx = probe(ctxRoot, 'button[aria-label="关闭上下文面板"]') || {};
  ctx.loadError = (q('.mem-dialog .mem-empty') || {}).innerText || '';
  const foot = q('.mem-dialog .mem-foot');
  ctx.foot = { ...rect(foot), ...css(foot, ['backgroundColor', 'borderTopWidth']) };
  ctx.area = css(q('.mem-dialog .mem-area'), ['backgroundColor', 'borderRadius', 'borderWidth']);
  LOG('ctx=' + JSON.stringify(ctx));
  LOG('ctxShift=' + JSON.stringify(await tabShift(ctxRoot)));

  /* 关掉上下文(草稿有改动时要按两次),再开设置量同一批指标 */
  const closeCtx = () => {
    const b = q('button[aria-label="关闭上下文面板"]');
    if (b) b.click();
  };
  closeCtx();
  await sleep(500);
  if (q('.mem-dialog')) { closeCtx(); await sleep(700); }
  const setBtn = q('button[aria-label="设置"]');
  if (!setBtn) { LOG('no settings button'); return; }
  setBtn.click();
  await waitFor('.settings-dialog:not(.mem-dialog)');
  await sleep(1200);
  const set = probe(q('.settings-dialog:not(.mem-dialog)'), 'button[aria-label="关闭设置"]');
  LOG('set=' + JSON.stringify(set));
  /* 点遍所有标签页,顺便把「已移除的东西」也查一遍(懒挂载的页要等点开才存在) */
  LOG('setShift=' + JSON.stringify(await tabShift(q('.settings-dialog:not(.mem-dialog)'))));
  const dlg = q('.settings-dialog:not(.mem-dialog)');
  const btns = [...dlg.querySelectorAll('button')].map((b) => (b.innerText || '').replace(/\\s+/g, ''));
  LOG('setGone=' + JSON.stringify({
    foot: !!dlg.querySelector('.settings-foot'),
    saveState: !!dlg.querySelector('#settings-save-state'),
    toolbarCreate: btns.some((b) => b.includes('创建MCP服务器')),
    emptyCreate: btns.some((b) => b.includes('创建第一个')),
    sectionDesc: dlg.querySelectorAll('.section-desc').length,
  }));
  await sleep(1200);
  LOG('done');
})();`;

const appData = await mkdtemp(path.join(tmpdir(), 'felix-ctxhead-'));
const felixDir = path.join(appData, 'Felix');
let exe = null;
const pageLog = [];

try {
  await mkdir(felixDir, { recursive: true });
  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify({ apiServer: 'http://127.0.0.1:1/v1', apiKey: 'x', defaultModel: 'deepseek-flash', models: ['deepseek-flash'], theme: 'dark', startMode: 'new' }, null, 2)
  );

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    res.writeHead(204).end();
  });
  await new Promise((r) => sink.listen(0, '127.0.0.1', r));
  const port = sink.address().port;

  exe = spawn(exePath, [], {
    cwd: root,
    env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: injectJS.replace('{PORT}', String(port)) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  exe.stdout.on('data', () => {});
  exe.stderr.on('data', (d) => console.log(`[exe stderr] ${String(d).slice(0, 300)}`));

  const deadline = Date.now() + 60000;
  while (Date.now() < deadline && !pageLog.some((l) => l.trim() === 'done')) await sleep(400);

  const ctxLine = pageLog.find((l) => l.startsWith('ctx='));
  const setLine = pageLog.find((l) => l.startsWith('set='));
  if (!ctxLine) failures.push('没拿到上下文弹层数据(面板没打开?)');
  if (!setLine) failures.push('没拿到设置弹层数据(设置没打开?)');
  if (ctxLine && setLine) {
    const g = JSON.parse(ctxLine.slice('ctx='.length));
    const s = JSON.parse(setLine.slice('set='.length));
    if (g.loadError) failures.push(`上下文面板报错:${g.loadError}`);
    if (!g.head || !g.title || !g.tabs || !g.close) failures.push('上下文弹层:标题栏/标题/标签/关闭按钮有元素缺失');
    else {
      const gap = g.tabs.left - g.title.right;
      const centerOffset = g.tabs.cx - g.head.cx;
      const closeGap = g.head.right - g.close.right;
      console.log(
        `上下文 标题栏 left=${g.head.left.toFixed(1)} right=${g.head.right.toFixed(1)} 中心=${g.head.cx.toFixed(1)}\n` +
          `  标题 right=${g.title.right.toFixed(1)} → 标签 left=${g.tabs.left.toFixed(1)}(间距 ${gap.toFixed(1)}px)\n` +
          `  标签组中心 ${g.tabs.cx.toFixed(1)}(相对标题栏中心偏移 ${centerOffset.toFixed(1)}px)\n` +
          `  关闭按钮 right=${g.close.right.toFixed(1)}(距右内边距 ${closeGap.toFixed(1)}px)\n` +
          `  标签:${g.items.map((i) => `${i.text}${i.active ? '*' : ''}@${i.left.toFixed(0)}-${i.right.toFixed(0)}`).join(' | ')}`
      );

      /* 标签页是动态的(有才显示):临时对话没有工作区,只剩「全局记忆」。
   * 这里只断言「有标签、且全局记忆在」,比死数字稳 —— 标签数随工作区与文件存在与否变 */
  if (!g.items.length) failures.push('上下文弹层没有标签页');
  if (!g.items.some((i) => i.text === '全局记忆')) failures.push(`弹层缺少「全局记忆」标签: ${JSON.stringify(g.items)}`);
      if (gap < 4 || gap > 26) failures.push(`标签应紧贴标题左对齐,间距 ${gap.toFixed(1)}px 不在 4~26 之间`);
      /* 居中会得到 ≈0,左对齐时标签组中心明显在标题栏中心左侧 */
      if (centerOffset > -60) failures.push(`标签组像被居中摆放(偏移 ${centerOffset.toFixed(1)}px),应靠左`);
      if (closeGap < 4 || closeGap > 16) failures.push(`关闭按钮应贴右侧内边距,实际距右 ${closeGap.toFixed(1)}px`);
      for (const i of g.items) {
        if (Math.abs(i.cy - g.head.cy) > 3) failures.push(`标签「${i.text}」未在标题栏内垂直居中(Δ${(i.cy - g.head.cy).toFixed(1)}px)`);
        if (i.right > g.close.left) failures.push(`标签「${i.text}」与关闭按钮重叠`);
        if (i.h < 18 || i.h > g.head.h) failures.push(`标签「${i.text}」高度异常 ${i.h.toFixed(1)}px`);
      }
      const actives = g.items.filter((i) => i.active);
      if (actives.length !== 1) failures.push(`应有且仅有一个选中标签,实际 ${actives.length}`);
    }

    /* 与设置弹层逐项比对:同一套骨架就不该有任何一项不同 */
    const diff = [];
    const cmp = (label, a, b, tol = 0.6) => {
      if (typeof a === 'number' && typeof b === 'number') {
        if (Math.abs(a - b) > tol) diff.push(`${label}: 上下文 ${a.toFixed(1)} ≠ 设置 ${b.toFixed(1)}`);
      } else if (a !== b) diff.push(`${label}: 上下文「${a}」≠ 设置「${b}」`);
    };
    console.log(
      `\n并排比对(上下文 vs 设置)\n` +
        `  弹层 ${g.dialog.w.toFixed(0)}×${g.dialog.h.toFixed(0)} vs ${s.dialog.w.toFixed(0)}×${s.dialog.h.toFixed(0)}\n` +
        `  标题栏 h=${g.head.h.toFixed(0)} vs ${s.head.h.toFixed(0)}  标题字号 ${g.title.fontSize} vs ${s.title.fontSize}  tab 高 ${g.tab?.h.toFixed(0)} vs ${s.tab?.h.toFixed(0)}`
    );
    for (const k of ['w', 'h', 'borderWidth', 'borderRadius', 'boxShadow', 'backgroundColor']) cmp(`弹层 ${k}`, g.dialog[k], s.dialog[k]);
    for (const k of ['h', 'backgroundColor', 'borderBottomWidth', 'paddingLeft']) cmp(`标题栏 ${k}`, g.head[k], s.head[k]);
    for (const k of ['fontSize', 'fontWeight', 'color']) cmp(`标题 ${k}`, g.title[k], s.title[k]);
    for (const k of ['fontSize', 'color', 'letterSpacing']) cmp(`英文小标 ${k}`, g.mono[k], s.mono[k]);
    for (const k of ['h', 'fontSize', 'borderRadius', 'paddingLeft']) cmp(`标签 ${k}`, g.tab?.[k], s.tab?.[k]);
    for (const k of ['backgroundImage', 'boxShadow', 'color', 'fontWeight', 'borderRadius']) cmp(`选中标签 ${k}`, g.active?.[k], s.active?.[k]);
    for (const k of ['width', 'height']) cmp(`关闭按钮 ${k}`, g.close[k], s.close[k]);
    /* 标题→标签的间距由 gap-3 决定,两边必须一致(这条同时兜住「有人只改了单侧内边距」) */
    cmp('标题→标签间距', +(g.tabs.left - g.title.right).toFixed(1), +(s.tabs.left - s.title.right).toFixed(1));
    if (diff.length) failures.push(...diff.map((d) => `与设置弹层不一致 — ${d}`));
  }

  /* 选中态不得改变按钮落点:加粗会让整排标签左右抖,两个弹层都要为 0 */
  for (const [label, key] of [['上下文', 'ctxShift='], ['设置', 'setShift=']]) {
    const line = pageLog.find((l) => l.startsWith(key));
    if (!line) {
      failures.push(`没拿到${label}弹层的标签页位移数据`);
      continue;
    }
    const r = JSON.parse(line.slice(key.length));
    console.log(`${label} 标签页切换位移 maxΔ=${r.maxDelta}px`);
    if (r.maxDelta > 0.6) {
      failures.push(`${label}弹层的标签页在切换选中时左右跳动 ${r.maxDelta}px(选中态不应改变按钮宽度)`);
      for (const row of r.rows) console.log(`    点「${row.clicked}」→ left ${row.lefts.join(',')} / width ${row.widths.join(',')}`);
    }
  }

  /* 本轮的三处「减法」:底部状态栏、MCP 页顶部重复入口、标签页开头的描述文字 */
  const goneLine = pageLog.find((l) => l.startsWith('setGone='));
  if (!goneLine) failures.push('没拿到设置弹层的结构检查数据');
  else {
    const g = JSON.parse(goneLine.slice('setGone='.length));
    if (g.foot || g.saveState) failures.push('设置面板底部状态栏应已移除,仍在 DOM 里');
    if (g.toolbarCreate) failures.push('MCP 页顶部的「创建 MCP 服务器」按钮应已移除');
    if (!g.emptyCreate) failures.push('MCP 列表里的「创建第一个」入口不该消失(它是唯一的添加入口)');
    if (g.sectionDesc) failures.push(`标签页开头的描述性文字应已移除,仍有 ${g.sectionDesc} 处 .section-desc`);
  }
  sink.close();
} finally {
  if (exe) {
    try {
      spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
    } catch {
      /* ignore */
    }
    await sleep(700);
  }
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
  else console.log(`\n(隔离目录保留供排查: ${appData})`);
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
