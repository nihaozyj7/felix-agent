import { spawn, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { createRequire } from 'node:module';
import { existsSync } from 'node:fs';

const require = createRequire(new URL('../app/frontend/package.json', import.meta.url));
const { chromium } = require('playwright-core');
const executablePath = process.env.FELIX_PROBE_BROWSER;
if (executablePath && !existsSync(executablePath)) throw new Error(`找不到浏览器: ${executablePath}`);

// 默认复用系统 Edge,无需安装特定版本的浏览器缓存或外部 Skill。
export const launchProbe = () => chromium.launch(executablePath ? { executablePath } : { channel: 'msedge' });

export function startDev(PORT) {
  const frontend = fileURLToPath(new URL('../app/frontend/', import.meta.url));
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
    proc.once('error', (err) => { clearTimeout(timer); reject(err); });
    proc.stdout.on('data', onData);
    proc.stderr.on('data', onData);
    proc.on('exit', (code) => {
      clearTimeout(timer);
      reject(new Error(`vite dev server 提前退出(code=${code})`));
    });
  });
  return { proc, ready };
}

export function stopDev(proc) {
  if (!proc.pid || proc.exitCode !== null) return;
  if (process.platform === 'win32') spawnSync('taskkill', ['/pid', String(proc.pid), '/T', '/F'], { stdio: 'ignore' });
  else proc.kill('SIGTERM');
}
