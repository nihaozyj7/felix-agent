const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\conversations\\ws-1793835420222552700.json';
const d = JSON.parse(fs.readFileSync(p, 'utf8'));
const errs = [];
d.messages.forEach((m, i) => {
  (m.segments || []).forEach((s) => {
    if (s.type === 'tool' && s.status === 'error') errs.push({ msg: i, time: s.time || m.time, tool: s.tool, err: String(s.error || s.result || '').replace(/\s+/g, ' ').slice(0, 180) });
  });
  if (m.interrupt) errs.push({ msg: i, time: m.time, tool: 'INTERRUPT', err: JSON.stringify(m.interrupt).slice(0, 300) });
});
console.log('total error segs=' + errs.length);
for (const e of errs.slice(-15)) console.log(`msg#${e.msg} ${e.time} [${e.tool}] ${e.err}`);
