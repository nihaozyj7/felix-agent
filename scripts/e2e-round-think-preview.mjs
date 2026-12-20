/**
 * 端到端验证:「本块没有正文时顶在正文位置的那段思考摘要」只显示它自己。
 *
 * 复现的形态(首轮回复最常见的形态):
 *   第 1 轮:思考 B → 工具调用(没有正文)
 *   第 2 轮:思考 D → 工具调用(没有正文)
 *   第 3 轮:正文 A
 * 前两轮没有正文,按 MessageItem 的切块规则并进同一块,于是这一块里有**两段思考**。
 * 收起态顶上那行摘要(round-think-preview-row)早先用的是「本块全部已结束思考拼接」,
 * 于是点开第一段思考看到的是「B + D 拼在一起」——
 * 而工具条展开的详情里这些思考又逐条列着,读起来就是「工具调用栏里的思考被追加到第一段里」。
 *
 * 断言:
 *   1) 预览行里只有第一段思考(FIRST 标记在、SECOND 标记不在);
 *   2) 工具条展开的详情里两段思考都在(各是独立一条,不是被合并成一条);
 *   3) 拼接后的字数不再出现在预览行(字数 meta 等于第一段自己的字数档位)。
 *
 * 隔离手段同其它 e2e 脚本:APPDATA 指到临时目录、模型指向脚本内置的假 OpenAI 服务、
 * 界面操作经 FELIX_SELFTEST_JS 注入(外部键鼠事件进不了 WebView2),不碰用户数据。
 *
 * 用法(需要先构建 exe):
 *   wails build -o felix-verify   (产物无扩展名时改名为 felix-verify.exe)
 *   node scripts/e2e-round-think-preview.mjs
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, rm, writeFile } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const exePath = existsSync(path.join(root, 'build', 'bin', 'felix-verify.exe'))
  ? path.join(root, 'build', 'bin', 'felix-verify.exe')
  : path.join(root, 'build', 'bin', 'felix-verify');
const MODEL = 'think-preview-e2e-model';

/** 两段思考各自的标识(必须放在各自正文开头:预览行会被截到 120 字) */
const FIRST_MARK = 'FIRST_THINK_MARK';
const SECOND_MARK = 'SECOND_THINK_MARK';
const FIRST_THINK = `${FIRST_MARK} 第一次推理,想完就去调工具。`;
const SECOND_THINK = `${SECOND_MARK} 第二次推理,再调一次工具。`;
const FINAL_TEXT = '都做完了。';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const log = (m) => console.log(m);

const injectJS = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => String(s || '').replace(/\\s+/g, ' ').trim();

  await sleep(2600);
  const ta = document.querySelector('textarea');
  if (!ta) { LOG('no-input'); return; }
  const desc = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
  desc.set.call(ta, '开始干活');
  ta.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(300);
  const btn = document.querySelector('button[aria-label="发送消息"]');
  if (!btn) { LOG('no-send-btn'); return; }
  btn.click();

  /* 等整轮结束:正文进 DOM 且「停止生成」按钮消失 */
  let done = false;
  for (let i = 0; i < 200; i++) {
    await sleep(300);
    const stop = document.querySelector('button[aria-label="停止生成"]');
    if (!stop && document.body.innerText.includes('${FINAL_TEXT}')) { done = true; break; }
  }
  LOG('round-done ' + done);

  /* 收起态只渲染最后一组,「思考+工具」那组被折叠在「前面 N 段过程」里:先展开 */
  const fold = document.querySelector('.round-tools.process-fold');
  if (fold) { fold.click(); await sleep(700); }
  LOG('fold ' + (fold ? 'opened' : 'none'));

  /* 收起态的预览行(本块没有正文时顶在正文位置的那一枚) */
  const previewRows = [...document.querySelectorAll('.round-think-preview-row')];
  const preview = previewRows.map((r) => norm(r.innerText));
  LOG('preview ' + JSON.stringify({ count: previewRows.length, text: preview }));

  /* 图标墨迹左缘对齐:预览行的灯泡图标与下方工具调用条前的 >_ 图标,墨迹左缘必须落在同一条竖线上。
     两个 svg 都是 14px / 24 格 viewBox,墨迹左缘(含描边一半)分别是 5.8 与 5 格。
     只量几何(round-tools-icon 的内层 svg 必须是 14px,不能按 width 属性的 16px 画)。 */
  const inkLeft = (svg, minX) => {
    if (!svg) return null;
    const b = svg.getBoundingClientRect();
    const sw = parseFloat(getComputedStyle(svg).strokeWidth) || 0;
    return +(b.left + (minX - sw / 2) * (b.width / 24)).toFixed(2);
  };
  const bulbSvg = document.querySelector('.round-think-preview-row .think-bulb-icon svg');
  const toolSvg = document.querySelector('.round-tools:not(.process-fold) .round-tools-icon svg');
  LOG('align ' + JSON.stringify({
    bulb: inkLeft(bulbSvg, 5.8),
    tool: inkLeft(toolSvg, 5),
    bulbW: bulbSvg ? bulbSvg.getBoundingClientRect().width : null,
    toolW: toolSvg ? toolSvg.getBoundingClientRect().width : null,
  }));

  /* 展开工具条 → 详情区里的思考条数(每段思考一条,不是合并成一条) */
  [...document.querySelectorAll('.round-tools:not(.process-fold)')].forEach((r) => r.click());
  await sleep(700);
  const detailThinks = [...document.querySelectorAll('.round-detail .round-think')].map((el) => norm(el.innerText));
  LOG('detail ' + JSON.stringify({ count: detailThinks.length, text: detailThinks }));

  /* 再点开每条思考看全文,确认两段标记确实分别落在两条里 */
  const heads = [...document.querySelectorAll('.round-detail .round-think .step-head')];
  for (const h of heads) { h.click(); await sleep(120); }
  await sleep(400);
  const fulls = [...document.querySelectorAll('.round-detail .round-think .thought-text')].map((el) => norm(el.innerText));
  LOG('full ' + JSON.stringify({
    count: fulls.length,
    first: fulls.filter((t) => t.includes('${FIRST_MARK}')).length,
    second: fulls.filter((t) => t.includes('${SECOND_MARK}')).length,
    mixed: fulls.filter((t) => t.includes('${FIRST_MARK}') && t.includes('${SECOND_MARK}')).length,
  }));
})();`;

const failures = [];
const pageLog = [];
/* 注入脚本语法自检:写错一个引号会静默不执行(WindowExecJS 吞掉异常) */
try {
  new Function(injectJS.replace('{PORT}', '1'));
} catch (e) {
  console.error('注入脚本有语法错误:', e.message);
  process.exit(2);
}

let exe = null;
let api = null;
let appData = '';

try {
  appData = await mkdtemp(path.join(tmpdir(), 'felix-think-preview-'));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });

  api = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    let toolResults = 0;
    try {
      const parsed = JSON.parse(body);
      toolResults = (parsed.messages || []).filter((m) => m.role === 'tool').length;
    } catch {
      /* ignore */
    }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' });
    const delta = (d, finish = null) =>
      res.write(`data: ${JSON.stringify({ choices: [{ delta: d, finish_reason: finish }] })}\n\n`);
    const callRead = (index, id, file) =>
      delta({
        tool_calls: [
          { index, id, type: 'function', function: { name: 'read', arguments: JSON.stringify({ path: file }) } },
        ],
      });
    if (toolResults === 0) {
      /* 第 1 轮:思考 B → 工具(无正文) */
      delta({ reasoning_content: FIRST_THINK });
      callRead(0, 'call_first', 'not-exist-1.txt');
      delta({}, 'tool_calls');
    } else if (toolResults === 1) {
      /* 第 2 轮:思考 D → 工具(无正文) */
      delta({ reasoning_content: SECOND_THINK });
      callRead(0, 'call_second', 'not-exist-2.txt');
      delta({}, 'tool_calls');
    } else {
      /* 第 3 轮:正文 */
      delta({ content: FINAL_TEXT });
      delta({}, 'stop');
    }
    res.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 5 } })}\n\n`);
    res.write('data: [DONE]\n\n');
    res.end();
  });
  await new Promise((r) => api.listen(0, '127.0.0.1', r));
  const apiBase = `http://127.0.0.1:${api.address().port}`;

  await writeFile(
    path.join(felixDir, 'settings.json'),
    JSON.stringify(
      {
        apiServer: `${apiBase}/v1`,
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

  const sink = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    pageLog.push(body);
    log(`[page] ${body.trim().slice(0, 400)}`);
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

  const waitFor = async (pred, what, timeoutMs = 180000) => {
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const hit = pageLog.find((l) => pred(l.trim()));
      if (hit) return hit.trim();
      await sleep(300);
    }
    throw new Error(`等待超时:${what}`);
  };

  const doneLine = await waitFor((l) => l.startsWith('round-done'), '整轮结束');
  if (!doneLine.endsWith('true')) failures.push(`这一轮没有正常结束: ${doneLine}`);

  const previewLine = await waitFor((l) => l.startsWith('preview '), '收起态思考预览行');
  const preview = JSON.parse(previewLine.slice('preview '.length));
  if (preview.count !== 1) failures.push(`收态预览行应有 1 条,实际 ${preview.count}: ${previewLine}`);
  const previewText = (preview.text || []).join(' | ');
  if (!previewText.includes(FIRST_MARK)) {
    failures.push(`预览行里没有第一段思考: ${previewLine}`);
  }
  if (previewText.includes(SECOND_MARK)) {
    failures.push(`预览行把工具调用栏里的第二段思考也拼进来了: ${previewLine}`);
  }

  /* 工具条前的 >_ 与预览行灯泡的墨迹左缘同一条竖线(±1px) */
  const alignLine = await waitFor((l) => l.startsWith('align '), '图标墨迹对齐');
  const align = JSON.parse(alignLine.slice('align '.length));
  if (align.bulb === null || align.tool === null) {
    failures.push(`没量到两个图标的墨迹左缘: ${alignLine}`);
  } else if (Math.abs(align.bulb - align.tool) > 1) {
    failures.push(
      `工具条 >_ 的墨迹左缘与思考灯泡没对齐(差 ${(align.tool - align.bulb).toFixed(2)}px): ${alignLine}`
    );
  }
  if (align.toolW === null || Math.abs(align.toolW - 14) > 0.01) {
    failures.push(`工具条图标的内层 svg 应为 14px(与图标槽同宽),实际 ${align.toolW}: ${alignLine}`);
  }

  const detailLine = await waitFor((l) => l.startsWith('detail '), '详情区思考条');
  const detail = JSON.parse(detailLine.slice('detail '.length));
  if (detail.count !== 2) failures.push(`详情区应逐条列出 2 段思考,实际 ${detail.count}: ${detailLine}`);

  const fullLine = await waitFor((l) => l.startsWith('full '), '展开后的思考全文');
  const full = JSON.parse(fullLine.slice('full '.length));
  if (full.first !== 1) failures.push(`展开后应恰好有 1 条含第一段思考的正文: ${fullLine}`);
  if (full.second !== 1) failures.push(`展开后应恰好有 1 条含第二段思考的正文: ${fullLine}`);
  if (full.mixed !== 0) failures.push(`有思考正文被拼在了一起(${full.mixed} 条含两段标记): ${fullLine}`);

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
  if (api) api.close();
  if (!failures.length) await rm(appData, { recursive: true, force: true }).catch(() => {});
}

if (failures.length) {
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  console.log(`  (临时数据目录保留以便排查: ${appData})`);
  process.exit(1);
}
console.log('\n全部通过');
process.exit(0);
