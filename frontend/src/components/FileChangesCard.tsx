import { useState } from 'react';
import type { WailsWorkspaceDiff } from '../wails.d';

/**
 * 对话结束自动 diff 的可折叠变更卡片:
 * 默认折叠整个卡片;展开后显示文件列表(路径 + 新增/删除行数),
 * 每个文件可再展开查看 unified diff(逐行着色)。
 * 仅本轮展示,不随对话消息持久化。
 */
export function FileChangesCard({ diff }: { diff: WailsWorkspaceDiff }) {
  const [cardOpen, setCardOpen] = useState(false);
  const [openPaths, setOpenPaths] = useState<Set<string>>(new Set());

  const togglePath = (path: string) =>
    setOpenPaths((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });

  return (
    <div className="file-changes-card">
      <button className="file-changes-head" onClick={() => setCardOpen((v) => !v)} title={cardOpen ? '折叠' : '展开'}>
        <span className={`fc-chevron${cardOpen ? ' open' : ''}`}>▸</span>
        <span className="fc-head-title">本轮文件变更</span>
        <span className="fc-head-count">{diff.total} 个文件</span>
      </button>
      {cardOpen && (
        <div className="file-changes-body">
          {diff.files.map((f) => (
            <div key={f.path} className="fc-file">
              <button className="fc-file-row" onClick={() => togglePath(f.path)} title={f.path}>
                <span className={`fc-chevron${openPaths.has(f.path) ? ' open' : ''}`}>▸</span>
                <span className="fc-path">{f.path}</span>
                <span className="fc-stats">
                  {f.added > 0 && <span className="fc-add">+{f.added}</span>}
                  {f.removed > 0 && <span className="fc-del">-{f.removed}</span>}
                </span>
              </button>
              {openPaths.has(f.path) &&
                (f.diff ? (
                  <pre className="fc-diff">
                    {f.diff.split('\n').map((line, i) => {
                      let cls = '';
                      if (line.startsWith('@@')) cls = 'fc-diff-hunk';
                      else if (
                        line.startsWith('+++') ||
                        line.startsWith('---') ||
                        line.startsWith('diff ') ||
                        line.startsWith('index ')
                      )
                        cls = 'fc-diff-meta';
                      else if (line.startsWith('+')) cls = 'fc-diff-add';
                      else if (line.startsWith('-')) cls = 'fc-diff-del';
                      return (
                        <div key={i} className={`fc-diff-line ${cls}`}>
                          {line || ' '}
                        </div>
                      );
                    })}
                    {f.truncated && <div className="fc-diff-truncated">…(diff 过长,已截断)</div>}
                  </pre>
                ) : (
                  <div className="fc-diff-empty">(二进制文件,无法展示 diff)</div>
                ))}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
