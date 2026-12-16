import { spawn } from 'node:child_process';
import { mkdtemp, mkdir, writeFile, readFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createServer } from 'node:http';

const root = process.cwd();
const appData = await mkdtemp(path.join(tmpdir(), 'felix-probe2-'));
const felixDir = path.join(appData, 'Felix');
await mkdir(path.join(felixDir, 'uistate'), { recursive: true });
await writeFile(
  path.join(felixDir, 'settings.json'),
  JSON.stringify({ apiServer: 'http://127.0.0.1:1/v1', apiKey: 'k', defaultModel: 'm', models: ['m'], startMode: 'new' })
);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const logs = [];
const sink = createServer(async (req, res) => {
  let body = '';
  for await (const c of req) body += c;
  console.log('[page]', body.slice(0, 400));
  logs.push(body);
  res.writeHead(204).end();
});
await new Promise((r) => sink.listen(0, '127.0.0.1', r));
const port = sink.address().port;

const src = await readFile('scripts/e2e-reply-rate.mjs', 'utf8');
const startMarker = 'const injectJS = `';
const s = src.indexOf(startMarker) + startMarker.length;
const e = src.indexOf('})();`;', s) + '})();'.length;
const payload = src.slice(s, e).replace('{PORT}', String(port));
console.log('payload len', payload.length);
await writeFile(path.join(process.env.TEMP, 'payload.js'), payload);

const exe = spawn(path.join(root, 'build', 'bin', 'felix-verify'), [], {
  cwd: root,
  env: { ...process.env, APPDATA: appData, FELIX_SELFTEST_JS: payload },
  stdio: ['ignore', 'pipe', 'pipe'],
});
exe.stderr.on('data', (d) => console.log('[exe stderr]', String(d).slice(0, 300)));

await sleep(20000);
spawn('taskkill', ['/PID', String(exe.pid), '/T', '/F'], { stdio: 'ignore' });
sink.close();
console.log('messages:', logs.length);
process.exit(0);
