# -*- coding: utf-8 -*-
"""校验《性能审查报告-2026-11-20.md》里引用的数字。

从原始 JSONL 重算,逐条 assert。任何一条失败说明报告与日志不一致。
用法:python verify_perf_report.py
"""
import json, glob, os, sys, collections

# 报告的数据窗口上界:日志仍在被运行中的应用追加,固定窗口才能让断言可重复。
# 2026-11-20 11:00:51 之后的事件不计入(报告快照时刻,日志仍在追加)。
WINDOW_END = '2026-11-20T11:01:00'

FAIL = []
OK = []


def check(name, actual, expect, tol=0.06):
    if isinstance(expect, str) or isinstance(actual, str):
        good = actual == expect
    elif isinstance(expect, (int,)) and isinstance(actual, (int,)):
        good = actual == expect
    else:
        good = abs(actual - expect) <= tol
    (OK if good else FAIL).append((name, actual, expect))


logs = sorted(glob.glob(os.path.join(os.environ['APPDATA'], 'Felix', 'logs', 'perf-*.jsonl')))
events = []
for f in logs:
    with open(f, 'r', encoding='utf-8', errors='replace') as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            try:
                e = json.loads(line)
            except Exception:
                continue
            if e.get('t', '') < WINDOW_END:
                events.append(e)

kinds = collections.Counter(e.get('kind') for e in events)
gitc = [e for e in events if e.get('kind') == 'git.commit']
proc = [e for e in events if e.get('kind') == 'proc']
low = [e for e in events if e.get('kind') == 'ui.lowfps']
lt = [e for e in events if e.get('kind') == 'ui.longtask']
lag = [e for e in events if e.get('kind') == 'ui.loopLag']
uis = [e for e in events if e.get('kind') == 'uistate']

# §1 总量
check('事件总数', len(events), 919)
check('ui.lowfps 条数', kinds['ui.lowfps'], 726)
check('proc 条数', kinds['proc'], 118)
check('ui.longtask 条数', kinds['ui.longtask'], 27)
check('git.commit 条数', kinds['git.commit'], 25)
check('uistate 条数', kinds['uistate'], 19)
check('ui.loopLag 条数', kinds['ui.loopLag'], 4)

# §2.1 提交长尾
ms = sorted(e['ms'] for e in gitc)
check('git.commit 中位数', ms[len(ms) // 2], 3280, tol=0)
check('git.commit 均值', sum(ms) / len(ms), 114723.1, tol=1.0)
check('git.commit 最大值', ms[-1], 1950058.7, tol=0.1)
check('git.commit >60s 条数', sum(1 for v in ms if v > 60000), 7, tol=0)
check('git.commit 最小消息字节', min(e['msgBytes'] for e in gitc), 113423, tol=0)
check('最小消息对应耗时', [e['ms'] for e in gitc if e['msgBytes'] == 113423][0], 240532.3, tol=0.1)
check('12.4MB 对话提交耗时', [e['ms'] for e in gitc if e['msgBytes'] == 12379008][0], 286, tol=0.5)
check('12.6MB 对话提交耗时', [e['ms'] for e in gitc if e['msgBytes'] == 12579313][0], 1120.8, tol=0.1)

# §2.2 主进程 CPU
pcts = [e['cpuPct'] for e in proc]
check('proc cpuPct 均值', sum(pcts) / len(pcts), 43.6, tol=0.1)
check('proc cpuPct 峰值', max(pcts), 111.9, tol=0.1)
check('proc ws 最小', min(e['wsMB'] for e in proc), 48.0, tol=0.1)
check('proc ws 最大', max(e['wsMB'] for e in proc), 386.7, tol=0.1)
seg = [e['cpuPct'] for e in proc if '2026-11-19T20:' in e['t']]
full = [v for v in seg if v >= 100]
check('20 点段(20:15-20:45)满载采样条数', len(full), 31, tol=0)
check('满载段最小 cpuPct', min(full), 105.7, tol=0.2)
check('满载段最大 cpuPct', max(full), 111.9, tol=0.2)
check('收尾条(20:46:25) cpuPct', [e['cpuPct'] for e in proc if e['t'][11:19] == '20:46:25'][0], 72.2, tol=0.2)
check('20 点段满载占比(%)', len(full) / len(seg) * 100, 86.1, tol=0.2)

# §2.4 掉帧
fps = [e['fps'] for e in low]
check('lowfps fps 最小值', min(fps), 27, tol=0)
check('lowfps fps 均值', sum(fps) / len(fps), 59.4, tol=0.1)
check('lowfps 基线', max(e['baseline'] for e in low), 122, tol=0)
check('lowfps 阈值', max(e['threshold'] for e in low), 73, tol=0)
check('lowfps streak 峰值', max(e['streak'] for e in low), 44, tol=0)
check('fps>=55 条数', sum(1 for v in fps if v >= 55), 545, tol=0)
check('fps>=55 占比(%)', sum(1 for v in fps if v >= 55) / len(fps) * 100, 75.1, tol=0.2)
check('fps<45 条数', sum(1 for v in fps if v < 45), 56, tol=0)
check('fps<45 占比(%)', sum(1 for v in fps if v < 45) / len(fps) * 100, 7.7, tol=0.2)
conv = collections.Counter(e.get('conv') for e in low)
check('最多掉帧对话条数', conv.most_common(1)[0][1], 534, tol=0)
check('最多掉帧对话占比(%)', conv.most_common(1)[0][1] / len(low) * 100, 73.6, tol=0.2)
hour = collections.Counter(e['t'][:13] for e in low)
check('最多掉帧小时条数', hour.most_common(1)[0][1], 534, tol=0)

# §2.6 前端
check('longtask 峰值 ms', max(e['longMs'] for e in lt), 557, tol=0)
check('JS 堆峰值 MB', max(e['heapMB'] for e in lt), 349.2, tol=0.1)
check('loopLag 峰值 ms', max(e['lagMs'] for e in lag), 353, tol=0)
check('longtask 时段消息数峰值', max(e['msgs'] for e in lt), 14, tol=0)

# §2.5 uistate
ums = sorted(e['ms'] for e in uis)
check('uistate 均值 ms', sum(ums) / len(ums), 175.5, tol=0.2)
check('uistate 峰值 ms', ums[-1], 1028, tol=0)
check('uistate 峰值 key', [e['key'] for e in uis if e['ms'] == ums[-1]][0], 'wrc-chat-index-v1')

print('通过 %d 项,失败 %d 项' % (len(OK), len(FAIL)))
for name, actual, expect in FAIL:
    print('  ✗ %-28s 实际=%s 报告=%s' % (name, actual, expect))
sys.exit(1 if FAIL else 0)
