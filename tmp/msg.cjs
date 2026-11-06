const fs = require('fs');
const p = process.argv[2];
const raw = fs.readFileSync(p, 'utf8');
const d = JSON.parse(raw);
const msgs = d.messages || [];
console.log('msgCount=' + msgs.length);
console.log('topKeys=' + Object.keys(d).join(','));
msgs.forEach((m, i) => {
  const keys = Object.keys(m).filter(k => !['segments','text','think','time','id','role','startedAt','ts'].includes(k));
  if (keys.length) console.log('#' + i + ' role=' + m.role + ' keys=' + keys.join(',') + ' | ' + keys.map(k => k + '=' + JSON.stringify(m[k]).slice(0, 300)).join(' '));
});
const last = msgs[msgs.length - 1];
console.log('--- last msg ---');
console.log('role=' + last.role + ' streaming=' + last.streaming + ' time=' + last.time + ' startedAt=' + new Date(last.startedAt).toISOString());
console.log('text=' + (last.text || '').slice(-1500));
const segs = last.segments || [];
console.log('segments=' + segs.length);
for (const s of segs.slice(-12)) {
  console.log('  seg ' + s.type + ' ' + (s.tool || '') + ' status=' + s.status + ' ' + JSON.stringify(s.error || s.text || '').slice(0, 400));
}
