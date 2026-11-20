# -*- coding: utf-8 -*-
"""聚合 %AppData%\\Felix\\logs\\perf-*.jsonl,输出按 kind 的分布与慢操作排行。"""
import json, glob, os, collections

logs = glob.glob(os.path.join(os.environ['APPDATA'], 'Felix', 'logs', 'perf-*.jsonl'))
events = []
for f in logs:
    with open(f, 'r', encoding='utf-8', errors='replace') as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            try:
                events.append(json.loads(line))
            except Exception:
                pass

print('文件:', [os.path.basename(f) for f in logs])
print('事件总数:', len(events))
by_kind = collections.Counter(e.get('kind') for e in events)
for k, v in by_kind.most_common():
    print(f'  {k:20s} {v}')

# 数值字段统计:每个 kind 下各数值字段的最大/平均/样本
num = collections.defaultdict(lambda: collections.defaultdict(list))
for e in events:
    k = e.get('kind')
    for key, val in e.items():
        if isinstance(val, (int, float)) and not isinstance(val, bool):
            num[k][key].append(val)

print('\n=== 每类事件的数值字段 ===')
for k in sorted(num):
    print(f'[{k}]')
    for key, vals in sorted(num[k].items()):
        vals2 = sorted(vals)
        n = len(vals2)
        avg = sum(vals2) / n
        p95 = vals2[min(n - 1, int(n * 0.95))]
        print(f'   {key:14s} n={n:5d} min={vals2[0]:.1f} avg={avg:.1f} p95={p95:.1f} max={vals2[-1]:.1f}')

# 最慢的 20 条(按耗时字段)
def dur(e):
    for key in ('ms', 'elapsedMs', 'durMs', 'totalMs', 'elapsed', 'firstByteMs', 'lagMs', 'commitMs', 'costMs', 'latencyMs', 'cpuPct', 'heapMB'):
        if isinstance(e.get(key), (int, float)):
            return e[key]
    return 0

print('\n=== 按耗时字段排序 Top 25 ===')
for e in sorted(events, key=dur, reverse=True)[:25]:
    slim = {k: v for k, v in e.items() if k not in ('ts',)}
    print(json.dumps(slim, ensure_ascii=False)[:400])
