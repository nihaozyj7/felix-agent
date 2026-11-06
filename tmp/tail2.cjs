const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\logs\\ctx-2026-11-06.jsonl';
const lines = fs.readFileSync(p, 'utf8').split(/\r?\n/).filter(Boolean);
for (const l of lines.slice(-30)) {
  let r; try { r = JSON.parse(l); } catch { console.log('bad'); continue; }
  console.log([r.t, r.conv, r.reqId, r.kind, r.round, r.tool || '', r.finish || '', r.err || ''].join(' | '));
}
