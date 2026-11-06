const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\logs\\ctx-2026-11-06.jsonl';
const lines = fs.readFileSync(p, 'utf8').split(/\r?\n/).filter(Boolean);
const conv = process.argv[2] || 'ws-1793835420222552700';
const recs = lines.map(l => { try { return JSON.parse(l); } catch { return null; } }).filter(Boolean).filter(r => r.conv === conv);
console.log('total=' + recs.length);
const tail = recs.slice(-40);
for (const r of tail) {
  const keep = {};
  for (const k of ['t','kind','round','tool','isErr','finish','ms','reqId','promptTok','completion','toolCalls','reasoning','cached','preview','rawChars','fedChars','pressure','cacheHit','cacheMiss','estSent','ratio','note','err','stop','abort','reason']) {
    if (r[k] !== undefined) keep[k] = r[k];
  }
  console.log(JSON.stringify(keep));
}
