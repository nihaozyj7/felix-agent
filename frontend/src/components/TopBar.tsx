import { CloseIcon, LogoIcon, MaxIcon, MemoryIcon, MinIcon, MoonIcon, SettingsIcon, SunIcon } from './icons';

interface TopBarProps {
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onSettings: () => void;
  /** 打开应用级记忆面板 */
  onMemory: () => void;
}

/**
 * 窗口控制:Wails(WebView2)环境下调用 runtime;
 * 纯浏览器模式下为 no-op。
 * 注意:v2.13 runtime 无 WindowClose,退出应用用 Quit()。
 */
const minimize = () => window.runtime?.WindowMinimise();
const toggleMaximize = () => window.runtime?.WindowToggleMaximise();
const close = () => window.runtime?.Quit();

export function TopBar({ theme, onToggleTheme, onSettings, onMemory }: TopBarProps) {
  return (
    <header className="topbar">
      <div className="brand">
        <div className="brand-logo">
          <LogoIcon />
        </div>
        <span className="brand-name">NyaaChat</span>
        <span className="brand-tag">喵喵聊天</span>
      </div>
      <div className="topbar-spacer"></div>
      <button className="icon-btn" title="记忆库(应用级)" aria-label="记忆库" onClick={onMemory}>
        <MemoryIcon />
      </button>
      <button className="icon-btn" title="切换深浅主题" aria-label="切换深浅主题" onClick={onToggleTheme}>
        {theme === 'dark' ? <MoonIcon /> : <SunIcon />}
      </button>
      <button className="icon-btn" title="设置" aria-label="设置" onClick={onSettings}>
        <SettingsIcon />
      </button>
      <div style={{ width: 2, height: 18, background: 'var(--border)', borderRadius: 1, margin: '0 4px' }}></div>
      <button className="icon-btn win-btn" aria-label="最小化" onClick={minimize}>
        <MinIcon />
      </button>
      <button className="icon-btn win-btn" aria-label="最大化" onClick={toggleMaximize}>
        <MaxIcon />
      </button>
      <button className="icon-btn win-btn win-close" aria-label="关闭" onClick={close}>
        <CloseIcon />
      </button>
    </header>
  );
}
