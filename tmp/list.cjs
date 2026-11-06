const fs = require('fs');
const path = require('path');
const dir = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\conversations';
const files = fs.readdirSync(dir).filter(f => f.endsWith('.json'));
for (const f of files) {
  const st = fs.statSync(path.join(dir, f));
  let d;
  try { d = JSON.parse(fs.readFileSync(path.join(dir, f), 'utf8')); } catch (e) { console.log(f + ' PARSE FAIL'); continue; }
  const msgs = d.messages || [];
  const last = msgs[msgs.length - 1] || {};
  const info = msgs.map(m => (m.role || '?')[0] + (m.time || '')).slice(-2).join(',');
  console.log(`${st.mtime.toISOString()} | ${f} | msgs=${msgs.length} | title=${(d.title || '').slice(0, 30)} | lastMsg=${last.role || ''} ${last.time || ''} streaming=${last.streaming}`);
}
