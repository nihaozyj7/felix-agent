// 用隔离配置检查懒加载、切页、返回已加载页和弹窗重开。
import path from 'node:path';
import { binDir, makeAppData, startSink, launchApp, injectPage, checkInject } from './e2eCommon.mjs';

const js = String.raw`(async () => {
  const report = body => fetch('http://127.0.0.1:{PORT}/log', { method: 'POST', mode: 'no-cors', body });
  const wait = async (condition, label) => {
    for (let i = 0; i < 100; i++) {
      if (condition()) return;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    throw Error(label);
  };
  const tabs = () => [...document.querySelectorAll('.set-tab[role=tab]')];
  const open = async () => {
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: ',', ctrlKey: true, bubbles: true }));
    await wait(() => tabs().length >= 7, '设置未打开');
  };
  try {
    await wait(() => document.querySelector('#root[data-v-app] > *'), '应用未加载');
    await open();
    const expected = ['外观与字体','发送与回复','服务连接','工具审批','内置网页搜索','','手机访问'];
    for (const i of [0,1,2,3,4,5,6,1,0]) {
      const tab = tabs()[i];
      tab.click();
      await wait(() => {
        const pages = [...document.querySelectorAll('.settings-content .settings-page')].filter(p => p.offsetWidth);
        return tab.getAttribute('aria-selected') === 'true' && pages.length === 1 &&
          pages[0].innerText.trim() && pages[0].innerText.includes(expected[i]);
      }, '页面未正确显示: ' + tab.innerText);
    }
    document.querySelector('[aria-label="关闭设置"]').click();
    await wait(() => !tabs().length, '设置未关闭');
    await open();
    await report('ok');
  } catch (e) { await report(String(e)); }
})();`;
checkInject(js);
const dir = await makeAppData('felix-settings-tabs-');
const sink = await startSink();
let run;
try {
  run = launchApp(process.env.FELIX_E2E_EXE || path.join(binDir, 'felix.exe'), {
    appData: dir.appData, selftestJS: injectPage(js, sink.port),
  });
  const result = await sink.waitFor(Boolean, '设置页检查', 30000);
  if (result !== 'ok') throw Error(result);
} finally {
  sink.close();
  await run?.kill();
  await dir.cleanup();
}
