// 真实 WebView2：千条历史按页挂载，直接拖至末页，再切换模式仍能定位当前对话。
import { readdir, readFile } from 'node:fs/promises';
import {
  checkInject, finish, injectPage, launchApp, makeAppData, pickNewestExe, sleep, startMockApi, startSink,
} from './e2eCommon.mjs';

const exe = pickNewestExe(['felix.exe']);
const js = `(async () => {
  const log = m => fetch('http://127.0.0.1:{PORT}/log', {method:'POST', mode:'no-cors', body:m});
  const frame = () => new Promise(r => requestAnimationFrame(r));
  const wait = async (ok, label) => {
    const until = performance.now() + 5000;
    while (!ok()) {
      if (performance.now() > until) throw Error(label);
      await frame();
    }
  };
  try {
    const nav = document.querySelector('aside nav');
    const items = () => [...nav.querySelectorAll('.conv-title')];
    const toggle = async mode => {
      const button = document.querySelector('[aria-label="切换为' + mode + '模式"]');
      const t = performance.now();
      button.click();
      await frame(); await frame();
      return Math.round(performance.now() - t);
    };
    const times = [];
    for (let i = 0; i < 4; i++) {
      if (i) await toggle('分组');
      times.push(await toggle('列表'));
    }
    const initial = items().length;
    await log('切换列表(ms)=' + times + ' 首屏条数=' + initial);
    if (!initial || initial > 100 || items()[0].title !== '历史0') throw Error('首屏渲染范围或顺序异常');
    const height = nav.scrollHeight;
    nav.scrollTop = height / 2;
    await wait(() => items().some(el => el.title === '历史510'), '中间页未挂载');
    nav.scrollTop = nav.scrollHeight;
    await wait(() => items().some(el => el.title === '历史999'), '末页未挂载');
    const last = items().at(-1);
    if (Math.abs(height - nav.scrollHeight) > 10 || last.getBoundingClientRect().top > nav.getBoundingClientRect().bottom)
      throw Error('占位高度偏差过大或末项不可见');
    last.click();
    const active = () => nav.querySelector('.conv-active .conv-title')?.title === '历史999';
    await wait(active, '末项未激活');
    await toggle('分组'); await toggle('列表');
    if (!active() || items().length > 150) throw Error('切换后未保留激活页或挂载过多');
    await log('done');
  } catch (e) { await log('error:' + e.message); }
})();`;
checkInject(js);
const failures = [];
const dir = await makeAppData('felix-history-');
const api = await startMockApi(({res}) => res.writeHead(404).end());
const sink = await startSink();
let run;
try {
  const now = Date.now();
  const conversations = Array.from({length: 1000}, (_, i) => ({
    id: `id-${now - i}-h${i}`, title: `历史${i}`, group: '今天', time: '12:00', summary: '',
    updatedAt: now - i, messages: [],
  }));
  await dir.write('uistate/seed.json', {key: 'wrc-chat-index-v1', value: JSON.stringify({conversations, activeId: null})});
  await dir.write('settings.json', {
    apiServer: api.base, apiKey: 'test', models: ['mock'], defaultModel: 'mock', startMode: 'new', historyLimit: 0,
  });
  run = launchApp(exe, {appData: dir.appData, selftestJS: injectPage(js, sink.port)});
  const result = await sink.waitFor(l => l === 'done' || l.startsWith('error:'), '历史分页', 30000);
  if (result !== 'done') failures.push(result);
  const until = Date.now() + 6000;
  for (;;) {
    const file = (await readdir(dir.path('logs'))).find(f => f.startsWith('perf-'));
    const lines = file ? (await readFile(dir.path('logs', file), 'utf8')).split('\n') : [];
    const records = lines.slice(0, -1).filter(Boolean).map(s => JSON.parse(s));
    const get = kind => records.find(e => e.kind === kind);
    if (get('startup')?.webviewMs >= 0 && get('uistate.load')?.bytes > 0 && get('ui.startup')?.inputReadyMs > 0) {
      console.log('启动采样:', get('startup'), get('uistate.load'), get('ui.startup'));
      break;
    }
    if (Date.now() > until) throw Error('启动采样不完整');
    await sleep(150);
  }
} catch (e) { failures.push(e.message); }
finally {
  await run?.kill();
  sink.close(); api.close();
  if (!failures.length) await dir.cleanup();
}
finish(failures, {appData: dir.appData});
