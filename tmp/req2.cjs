const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\logs\\ctx-2026-11-06.jsonl';
const lines = fs.readFileSync(p, 'utf8').split(/\r?\n/).filter(Boolean);
const recs = lines.map(l => { try { return JSON.parse(l); } catch { return null; } }).filter(Boolean);
const reqId = process.argv[2];
const rs = recs.filter(r => r.reqId === reqId);
console.log('n=' + rs.length);
console.log('--- last 22 (all fields except huge) ---');
for (const r of rs.slice(-22)) {
  const o = {};
  for (const [k, v] of Object.entries(r)) {
    if (typeof v === 'string' && v.length > 200) o[k] = v.slice(0, 200) + '…';
    else o[k] = v;
  }
  console.log(JSON.stringify(o));
}
console.log('--- llm finish counts ---');
const m = new Map();
for (const r of rs) if (r.kind === 'llm') m.set(r.finish, (m.get(r.finish) || 0) + 1);
console.log(JSON.stringify([...m]));
