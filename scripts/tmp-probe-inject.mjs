import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createServer } from 'node:http';

const root = process.cwd();
const appData = await mkdtemp(path.join(tmpdir(), 'felix-probe-'));
const felixDir = path.join(appData, 'Felix');
await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
await writeFile(path.join(felixDir, 'settings.json'), JSON.stringify({ apiServer: 'http://127.0.0.1:1/v1', apiKey: 'k', defaultModel: 'm', models: ['m'], startMode: 'new' }));

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const logs = [];
const sink = createServer(async (req, res) => {
  let body = '';
  for await (const c of req) body += c;
  console.log('[page]', body);
  logs.push(body);
  res.writeHead(204).end();
});
await new Promise((r) => sink.listen(0, '127.0.0.1', r));
const port = sink.address().port;

const js = `(async () => {
  const LOG = (m) => { try { fetch('http://127.0.0.1:${port}/log', { method: 'POST', body: String(m) }); } catch (e) {} };
  LOG('boot ' + location.href);
  await new Promise((r) => setTimeout(r, 1500));
  LOG('textarea=' + !!document.querySelector('textarea') + ' buttons=' + document.querySelectorAll('button').length);
})();`;

const exe = spawn(path.join(root, 'build', 'bin', 'felix-verify'), [], {
  cwd: root,
  env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: js },
  stdio: ['ignore', 'pipe', 'pipe'],
});
exe.stdout.on('data', (d) => console.log('[exe]', String(d).slice(0, 200)));
exe.stderr.on('data', (d) => console.log('[exe stderr]', String(d).slice(0, 200)));

await sleep(15000);
spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
sink.close();
console.log('messages:', logs.length);
process.exit(0);
