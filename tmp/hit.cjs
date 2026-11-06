const fs = require('fs');
const p = 'C:\\Users\\Easecat\\AppData\\Roaming\\Felix\\conversations\\ws-1793835420222552700.json';
const d = JSON.parse(fs.readFileSync(p, 'utf8'));
const kw = /重试|空闲超时|模型调用失败|model_retry/;
d.messages.forEach((m, i) => {
  if (kw.test(m.text || '')) console.log(`msg#${i} text hit: ...${(m.text || '').slice(-400)}`);
  if (m.interrupt) console.log(`msg#${i} interrupt: ` + JSON.stringify(m.interrupt).slice(0, 600));
  (m.segments || []).forEach((s, j) => {
    const blob = JSON.stringify(s);
    if (kw.test(blob)) console.log(`msg#${i} seg#${j} ${s.type} ${s.tool || ''}: ` + blob.slice(0, 600));
  });
});
