/**
 * 端到端脚本(e2e-*.mjs)的公共底座。
 *
 * 为什么要有它:二十几个界面 E2E 脚本各自把同一段「选产物 → 临时数据目录 + settings.json →
 * 假 OpenAI 流式服务 → 页面日志 sink → 拉起 exe 注入 FELIX_SELFTEST_JS → 强杀 + 清理」抄了一遍,
 * 改一处(比如产物无扩展名要先复制成 .exe、注入脚本要做语法自检)得改二十遍。
 *
 * 文件名刻意不以 `e2e-` 开头:scripts/e2e.ps1 把 `scripts/e2e-*.mjs` 都当成待跑脚本,
 * 本文件是库,不是脚本。探针组(nav-rail / smooth-scroll / statusbar-align / virtual-window)
 * 不用 exe,也不走这里。
 *
 * 用法(典型骨架):
 *   import { makeAppData, startMockApi, startSink, launchApp, pickVerifyExe, checkInject, finish } from './e2eCommon.mjs';
 *   const dir = await makeAppData('felix-xxx-', { dirs: ['uistate'] });
 *   const api = await startMockApi(async ({ res, body }) => { const sse = openSse(res); ... });
 *   await dir.write('settings.json', { apiServer: api.base, ... });
 *   const sink = await startSink();
 *   checkInject(injectJS);
 *   const run = launchApp(exePath, { appData: dir.appData, selftestJS: injectPage(injectJS, sink.port) });
 *   await sink.waitFor();
 *   ...
 *   await run.kill();
 *   api.close(); sink.close(); if (!failures.length) await dir.cleanup();
 *   finish(failures, { appData: dir.appData });
 */
import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { existsSync, copyFileSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

/** 仓库根(本文件在 scripts/ 下) */
export const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/** 构建产物目录 */
export const binDir = path.join(root, 'build', 'bin');

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
export const log = (m) => console.log(m);

/* ------------------------------------------------------------------ 选产物 */

/**
 * 把产物复制成带时间戳的独立 `.exe`。
 * Windows 不能直接执行无扩展名文件(spawn 会回落到目录里同名的旧 `.exe`),复制还能避开
 * 「同名文件正被上一次运行占用」。
 */
export function copyExe(src, prefix = 'felix-e2e-run') {
  const dst = path.join(path.dirname(src), `${prefix}-${Date.now()}.exe`);
  copyFileSync(src, dst);
  return dst;
}

/**
 * verify 组默认口径:优先 `build/bin/felix-verify.exe`,没有就用不带扩展名的 `felix-verify`
 * (由 e2e.ps1 预先改名/复制好)。
 */
export function pickVerifyExe() {
  const withExt = path.join(binDir, 'felix-verify.exe');
  return existsSync(withExt) ? withExt : path.join(binDir, 'felix-verify');
}

/**
 * 复制一份 `felix-verify` 再跑(取代各脚本里各写一份的 `pickExe`)。
 * 有不带扩展名的产物就复制成带时间戳的 `.exe`;只有 `.exe` 时直接用。
 */
export function pickVerifyExeCopy(prefix = 'felix-verify-run') {
  const bare = path.join(binDir, 'felix-verify');
  const withExt = path.join(binDir, 'felix-verify.exe');
  if (!existsSync(bare)) return withExt;
  return copyExe(bare, prefix);
}

/**
 * 按 mtime 取 `build/bin` 下最新的产物(避免误跑上一次的旧构建)。
 * 选到没有扩展名的产物时先复制成 `.exe`。
 */
export function pickNewestExe(names = ['felix.exe', 'felix-verify', 'felix-verify.exe'], prefix = 'felix-verify-run') {
  const cands = names
    .map((n) => path.join(binDir, n))
    .filter((p) => existsSync(p))
    .map((p) => ({ p, t: statSync(p).mtimeMs }))
    .sort((a, b) => b.t - a.t);
  if (!cands.length) throw new Error(`build/bin 下没有可执行产物:${binDir}`);
  const pick = cands[0].p;
  return path.extname(pick) ? pick : copyExe(pick, prefix);
}

/* ------------------------------------------------------------ 临时数据目录 */

/**
 * 建隔离的 `%AppData%` 临时目录(数据落在 <tmp>/Felix 下,应用按 `os.UserConfigDir()` 读写):
 *   dir.appData   临时 APPDATA 字符串(spawn 时传 APPDATA)
 *   dir.felixDir  <appData>/Felix
 *   dir.path(rel) felixDir 下的绝对路径
 *   dir.write(rel, value) 写文件(value 不是字符串就按 JSON 落盘);自动建父目录与
 *                          <appData>/Felix,返回写出的绝对路径
 *   dir.cleanup() 删掉整个临时目录
 * @param {string} prefix mkdtemp 前缀,如 'felix-sidebar-'
 * @param {{dirs?: string[], settings?: object}} [opts] dirs: 预先建好的 felixDir 子目录
 */
export async function makeAppData(prefix, { dirs = [], settings } = {}) {
  const appData = await mkdtemp(path.join(tmpdir(), prefix));
  const felixDir = path.join(appData, 'Felix');
  await mkdir(felixDir, { recursive: true });
  for (const d of dirs) await mkdir(path.join(felixDir, d), { recursive: true });
  const dir = {
    appData,
    felixDir,
    path: (...seg) => path.join(felixDir, ...seg),
    async write(rel, value) {
      const p = path.join(felixDir, rel);
      await mkdir(path.dirname(p), { recursive: true });
      await writeFile(p, typeof value === 'string' ? value : JSON.stringify(value, null, 2));
      return p;
    },
    async cleanup() {
      await rm(appData, { recursive: true, force: true }).catch(() => {});
    },
  };
  if (settings) await dir.write('settings.json', settings);
  return dir;
}

/* --------------------------------------------------------- 假 OpenAI 服务 */

/** 宽松 JSON.parse:失败返回 fallback(脚本常要看「模型收到的请求体」) */
export function tryJson(text, fallback = null) {
  try {
    return JSON.parse(text);
  } catch {
    return fallback;
  }
}

/**
 * 开 SSE 响应头并返回写 delta 的小工具:
 *   sse.delta({ content: 'x' })            内容增量
 *   sse.delta({}, 'stop')                  结束帧
 *   sse.toolCall(name, args, id?)          工具调用(单条)
 *   sse.usage(prompt?, completion?)        usage 帧
 *   sse.write(obj)                         任意原始帧
 *   sse.end()                              `data: [DONE]` 并收尾
 */
export function openSse(res, { headers = {} } = {}) {
  res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', ...headers });
  const write = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
  return {
    write,
    delta(d, finish = null) {
      write({ choices: [{ delta: d, finish_reason: finish }] });
    },
    toolCall(name, args, id = 'call_e2e') {
      write({
        choices: [
          {
            delta: {
              tool_calls: [
                { index: 0, id, type: 'function', function: { name, arguments: JSON.stringify(args) } },
              ],
            },
            finish_reason: 'tool_calls',
          },
        ],
      });
    },
    usage(prompt = 10, completion = 5) {
      write({ choices: [], usage: { prompt_tokens: prompt, completion_tokens: completion } });
    },
    end() {
      res.write('data: [DONE]\n\n');
      res.end();
    },
  };
}

/**
 * 假 OpenAI 服务:只接 `/chat/completions`(其余 404),监听 127.0.0.1 随机端口。
 * @param {(ctx: {req: import('node:http').IncomingMessage, res: any, body: string, payloads: string[]}) => any} handle
 * @param {{record?: boolean}} [opts] record=true(默认)时把每个请求体原文记到 api.payloads
 * @returns {Promise<{port: number, url: string, base: string, payloads: string[], server: any, close: () => void}>}
 *   url  = http://127.0.0.1:<port>;base = 带 /v1 的 apiServer 值
 */
export async function startMockApi(handle, { record = true } = {}) {
  const payloads = [];
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    if (!req.url || !req.url.includes('/chat/completions')) {
      res.writeHead(404).end();
      return;
    }
    if (record) payloads.push(body);
    await handle({ req, res, body, payloads });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;
  const url = `http://127.0.0.1:${port}`;
  return {
    port,
    url,
    base: `${url}/v1`,
    payloads,
    server,
    close: () => {
      try {
        server.close();
      } catch {
        /* ignore */
      }
    },
  };
}

/* --------------------------------------------------------------- 页面日志 */

/**
 * 页面日志 sink:注入脚本里 `fetch('http://127.0.0.1:{PORT}/log', {method:'POST', body})` 打到这里。
 *   sink.port        注入端口(用 injectPage 替换 {PORT} 即可)
 *   sink.lines       收到的日志正文数组(POST body 原文)
 *   sink.waitFor(pred?, what?, timeoutMs?)  轮询等某行(N 秒后抛错)
 *   sink.find(prefix) 取以 prefix 开头的第一行(已 trim),没有返回 ''
 *   sink.close()
 * @param {{tag?: string, truncate?: number|0, echo?: boolean}} [opts]
 *   echo 默认 true,truncate 默认 400(0 = 不截断)
 */
export async function startSink({ tag = '[page]', truncate = 400, echo = true } = {}) {
  const lines = [];
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    lines.push(body);
    if (echo) {
      const text = body.trim();
      log(`${tag} ${truncate ? text.slice(0, truncate) : text}`);
    }
    res.writeHead(204).end();
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const port = server.address().port;
  return {
    port,
    lines,
    server,
    close: () => {
      try {
        server.close();
      } catch {
        /* ignore */
      }
    },
    /** 轮询等某一行:pred 收到 trim 后的行;默认等 'done' */
    async waitFor(pred = (l) => l === 'done', what = 'done', timeoutMs = 180000) {
      const deadline = Date.now() + timeoutMs;
      while (Date.now() < deadline) {
        const hit = lines.find((l) => pred(l.trim()));
        if (hit !== undefined) return hit.trim();
        await sleep(300);
      }
      throw new Error(`等待超时:${what}`);
    },
    /** 以 prefix 开头的第一行(已 trim),没有返回 '' */
    find(prefix) {
      return (lines.find((l) => l.startsWith(prefix)) || '').trim();
    },
  };
}

/* ---------------------------------------------------------------- 注入脚本 */

/** 把注入脚本里的 `{PORT}` 全部换成 sink 端口 */
export function injectPage(js, port) {
  return js.split('{PORT}').join(String(port));
}

/**
 * 注入脚本语法自检:写错一个引号会被 WindowExecJS 静默吞掉,表现为「等某条日志超时」,
 * 排查成本很高。语法错直接退出(退出码 2,与断言失败区分)。
 */
export function checkInject(js) {
  try {
    new Function(injectPage(js, '1'));
  } catch (e) {
    console.error('注入脚本有语法错误:', e.message);
    process.exit(2);
  }
}

/* ---------------------------------------------------------------- 拉起 exe */

/**
 * 用隔离的 APPDATA + FELIX_SELFTEST_JS 拉起 exe。
 *   run.child / run.exe   子进程
 *   run.exited            进程退出时 resolve 的 Promise(强杀时可 await)
 *   run.kill()            taskkill /T /F 整个进程树,并等它退出(最多 8s)
 * @param {string} exePath
 * @param {{appData: string, selftestJS?: string, env?: object, cwd?: string,
 *          stdout?: (text: string) => void, stderr?: (text: string) => void}} opts
 *   stdout 默认丢弃;stderr 默认打 `[exe stderr] ...`(前 300 字符)
 */
export function launchApp(exePath, { appData, selftestJS, env = {}, cwd = root, stdout, stderr } = {}) {
  const child = spawn(exePath, [], {
    cwd,
    env: { ...process.env, ...env, APPDATA: appData, ...(selftestJS === undefined ? {} : { FELIX_SELFTEST_JS: selftestJS }) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  child.stdout.on('data', (d) => {
    if (stdout) stdout(String(d));
  });
  child.stderr.on('data', (d) => {
    if (stderr) stderr(String(d));
    else log(`[exe stderr] ${String(d).slice(0, 300)}`);
  });
  const exited = new Promise((r) => child.on('exit', () => r(true)));
  return {
    child,
    exe: child,
    exited,
    async kill() {
      try {
        spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
      } catch {
        /* ignore */
      }
      await Promise.race([exited, sleep(8000)]);
      await sleep(800);
    },
  };
}

/* -------------------------------------------------------------------- 收尾 */

/**
 * 打印失败清单并退出:全部通过 → exit 0,否则逐条列出 → exit 1。
 * 有失败时保留临时数据目录(appData 的字符串)并在末尾提示,便于排查。
 * @param {string[]} failures
 * @param {{appData?: string, notes?: string[]}} [opts] notes: 通过/失败都要多打的一行(如总数统计)
 */
export function finish(failures, { appData, notes = [] } = {}) {
  for (const n of notes) console.log(n);
  if (!failures.length) {
    console.log('\n全部通过');
    process.exit(0);
  }
  console.log('\n失败:');
  for (const f of failures) console.log('  - ' + f);
  if (appData) console.log(`  (临时数据目录保留以便排查: ${appData})`);
  process.exit(1);
}
