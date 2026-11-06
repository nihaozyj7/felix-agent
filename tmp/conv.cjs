const fs = require('fs');
const path = require('path');
const dir = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\conversations';

function summarize(file) {
  const raw = fs.readFileSync(path.join(dir, file), 'utf8');
  let d;
  try { d = JSON.parse(raw); } catch (e) { return file + ' PARSE FAIL ' + e.message; }
  const msgs = d.messages || [];
  const out = [];
  out.push('=== ' + file + ' title=' + (d.title || '') + ' msgs=' + msgs.length);
  const tail = msgs.slice(-14);
  for (const m of tail) {
    const role = m.role || '?';
    let text = (m.text || '').replace(/\s+/g, ' ').slice(0, 220);
    let segs = '';
    if (m.segments) {
      segs = m.segments.map(s => {
        if (s.type === 'tool') return `[tool ${s.tool} ${s.status}${s.error ? ' ERR:' + String(s.error).slice(0, 160) : ''}]`;
        if (s.type === 'think') return '';
        if (s.type === 'text') return '';
        return '[' + s.type + ']';
      }).filter(Boolean).join(' ');
    }
    out.push(`- ${role} ${m.time || ''} | ${text}${segs ? ' || ' + segs : ''}`);
  }
  return out.join('\n');
}

for (const f of ['ws-1793835420222552700.json', 'id-1793901326840-58.json']) {
  console.log(summarize(f));
  console.log('');
}
