# -*- coding: utf-8 -*-
"""细粒度分析:git.commit 全部条目、lowfps 直方图与时间分布、proc 序列。"""
import json, glob, os, collections, datetime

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
            e['_file'] = os.path.basename(f)
            events.append(e)

events.sort(key=lambda e: e.get('t', ''))

print('=== git.commit 全部(按时间) ===')
for e in events:
    if e.get('kind') == 'git.commit':
        print(f"{e['t'][:19]} {e['ms']:10.0f}ms  msg={e.get('msgBytes')}  {e.get('conv')}")

print('\n=== ui.lowfps fps 直方图 ===')
fps = [e['fps'] for e in events if e.get('kind') == 'ui.lowfps']
hist = collections.Counter()
for f in fps:
    hist[(f // 5) * 5] += 1
for bucket in sorted(hist):
    print(f'  {bucket:3d}-{bucket+4:3d} {"#" * min(60, hist[bucket])} {hist[bucket]}')

print('\nlowfps 按对话分布:', collections.Counter(e.get('conv') for e in events if e.get('kind') == 'ui.lowfps').most_common(8))
print('lowfps 按小时:', collections.Counter(e['t'][:13] for e in events if e.get('kind') == 'ui.lowfps').most_common())

print('\n=== proc 序列(cpuPct/wsMB/handles)含 cpuMs 差分 ===')
prev = None
for e in events:
    if e.get('kind') != 'proc':
        continue
    cpu = e.get('cpuMs')
    d = '' if prev is None else f' d={cpu-prev:9.1f}'
    prev = cpu
    print(f"{e['t'][11:19]} cpuPct={e.get('cpuPct'):6.1f} ws={e.get('wsMB'):6.1f} priv={e.get('privateMB'):6.1f} h={e.get('handles')} gor={e.get('goroutines')}{d}")
