const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\logs\\ctx-2026-11-06.jsonl';
const lines = fs.readFileSync(p, 'utf8').split(/\r?\n/).filter(Boolean);
const recs = lines.map(l => { try { return JSON.parse(l); } catch { return null; } }).filter(Boolean);
const conv = process.argv[2];
const byReq = new Map();
for (const r of recs) {
  if (r.conv !== conv || !r.reqId) continue;
  let e = byReq.get(r.reqId);
  if (!e) { e = { reqId: r.reqId, first: r.t, last: r.t, n: 0, maxRound: 0, errs: 0, lastKind: '', lastFinish: '' }; byReq.set(r.reqId, e); }
  e.last = r.t; e.n++;
  if (r.round > e.maxRound) e.maxRound = r.round;
  if (r.isErr) e.errs++;
  e.lastKind = r.kind;
  if (r.finish) e.lastFinish = r.finish;
}
for (const e of byReq.values()) console.log(JSON.stringify(e));
