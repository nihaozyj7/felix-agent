import type { CSSProperties } from 'react';
import type { Conversation, GroupName } from '../types';
import { GROUP_ORDER } from '../types';
import { PlusIcon, SearchIcon, XSmallIcon } from './icons';

interface SidebarProps {
  conversations: Conversation[];
  activeId: string | null;
  search: string;
  style?: CSSProperties;
  onSearch: (q: string) => void;
  onSelect: (id: string) => void;
  onNew: () => void;
  onDelete: (id: string) => void;
}

export function Sidebar({ conversations, activeId, search, style, onSearch, onSelect, onNew, onDelete }: SidebarProps) {
  const q = search.trim().toLowerCase();
  const filtered = conversations.filter(
    (c) => !q || c.title.toLowerCase().includes(q) || c.summary.toLowerCase().includes(q)
  );

  return (
    <aside className="sidebar" style={style}>
      <div className="sidebar-top">
        <div className="qs-search">
          <SearchIcon />
          <input
            type="text"
            placeholder="搜索对话…"
            value={search}
            onChange={(e) => onSearch(e.target.value)}
            aria-label="搜索对话"
          />
          <button
            className={`qs-clear ${search ? 'show' : ''}`}
            aria-label="清除搜索"
            onClick={() => {
              onSearch('');
              document.querySelector<HTMLInputElement>('.qs-search input')?.focus();
            }}
          >
            <XSmallIcon />
          </button>
        </div>
        <button className="btn-new" onClick={onNew}>
          <PlusIcon />
          新建对话
        </button>
      </div>
      <nav className="convo-list scroll">
        {filtered.length === 0 ? (
          <div className="list-empty">{search.trim() ? '没有匹配的对话' : '还没有对话,点上方新建吧'}</div>
        ) : (
          GROUP_ORDER.map((g: GroupName) => {
            const items = filtered.filter((c) => c.group === g);
            if (!items.length) return null;
            return (
              <div className="convo-group" key={g}>
                <div className="group-head">
                  <span>{g}</span>
                </div>
                {items.map((c) => (
                  <button key={c.id} className={`convo-item ${c.id === activeId ? 'active' : ''}`} onClick={() => onSelect(c.id)}>
                    <div className="convo-title-row">
                      <span className="convo-title">{c.title}</span>
                      <span className="convo-time">{c.time}</span>
                    </div>
                    <span
                      className="convo-del"
                      role="button"
                      tabIndex={0}
                      aria-label="删除对话"
                      onClick={(e) => {
                        e.stopPropagation();
                        onDelete(c.id);
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          e.stopPropagation();
                          onDelete(c.id);
                        }
                      }}
                    >
                      <XSmallIcon />
                    </span>
                  </button>
                ))}
              </div>
            );
          })
        )}
      </nav>
    </aside>
  );
}
