const fs = require('fs');
const dir = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\logs';
const recs = [];
for (const f of fs.readdirSync(dir).filter(x => x.endsWith('.jsonl'))) {
  for (const l of fs.readFileSync(dir + '\\' + f, 'utf8').split(/\r?\n/)) {
    if (!l) continue;
    try { recs.push(JSON.parse(l)); } catch { }
  }
}
for (const r of recs) {
  if (r.kind !== 'request_end') continue;
  if (!r.t.startsWith('2026-11-05') && !r.t.startsWith('2026-11-06')) continue;
  console.log([r.t, r.conv, r.reqId, 'rounds=' + r.rounds, 'err=' + (r.err || '-'), 'ms=' + r.ms, 'compl=' + r.completion].join(' | '));
}
