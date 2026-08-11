import type { SVGProps } from 'react';

type P = SVGProps<SVGSVGElement>;

const base = {
  fill: 'none',
  stroke: 'currentColor',
  strokeLinecap: 'round' as const,
  strokeLinejoin: 'round' as const,
};

/** 品牌 logo:极简猫咪(双尖耳猫头,currentColor 适配深浅主题;默认尺寸仅比背景容器小一圈) */
export const LogoIcon = (p: P) => (
  <svg width="21" height="21" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    {/* 猫头轮廓 + 双耳 */}
    <path d="M12 3.5 L15.2 7.2 L18.8 5.2 L18 10.5 C19 13.5 18 17.5 15.4 18.7 C13.4 19.7 10.6 19.7 8.6 18.7 C6 17.5 5 13.5 6 10.5 L5.2 5.2 L8.8 7.2 Z" />
    {/* 眼睛 */}
    <circle cx="9.4" cy="11.2" r="0.95" fill="currentColor" stroke="none" />
    <circle cx="14.6" cy="11.2" r="0.95" fill="currentColor" stroke="none" />
    {/* 嘴(小弧线) */}
    <path d="M10.8 14.8 Q12 15.7 13.2 14.8" />
  </svg>
);

/** 月亮:深色主题图标 */
export const MoonIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
  </svg>
);

/** 太阳:浅色主题图标 */
export const SunIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <circle cx="12" cy="12" r="4" />
    <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
  </svg>
);

/** 设置齿轮 */
export const SettingsIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <circle cx="12" cy="12" r="3" />
    <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
  </svg>
);

/** 最小化 */
export const MinIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M5 12h14" />
  </svg>
);

/** 最大化 */
export const MaxIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <rect x="5" y="5" width="14" height="14" rx="1" />
  </svg>
);

/** 关闭 */
export const CloseIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M6 6l12 12M18 6L6 18" />
  </svg>
);

/** 搜索 */
export const SearchIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <circle cx="11" cy="11" r="7" />
    <path d="M21 21l-4.35-4.35" />
  </svg>
);

/** 新建(加号) */
export const PlusIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M12 5v14M5 12h14" />
  </svg>
);

/** 删除(垃圾桶) */
export const TrashIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M3 6h18M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
  </svg>
);

/** 用户头像(人形) */
export const UserIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="2" {...p}>
    <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
    <circle cx="12" cy="7" r="4" />
  </svg>
);

/** 附件(回形针) */
export const AttachIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48" />
  </svg>
);

/** 发送(纸飞机) */
export const SendIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M22 2L11 13" />
    <path d="M22 2l-7 20-4-9-9-4 20-7z" />
  </svg>
);

/** 下拉箭头 */
export const ChevronDownIcon = (p: P) => (
  <svg width="10" height="10" viewBox="0 0 24 24" {...base} strokeWidth="2" {...p}>
    <path d="M6 9l6 6 6-6" />
  </svg>
);

/* ============ 过程步骤卡片图标(参考 tool-call-reply-demo 的 step-icon) ============ */

/** 思考过程(灯泡):步骤卡片 · 思考段头部图标 */
export const ThinkIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M9 18h6M10.2 21h3.6" />
    <path d="M12 3.2a6.2 6.2 0 0 0-3.8 11.1c.7.6 1.1 1.2 1.1 2.2h5.4c0-1 .4-1.6 1.1-2.2A6.2 6.2 0 0 0 12 3.2Z" />
  </svg>
);

/** 正文内容(文本行):步骤卡片 · 正文段头部图标 */
export const BodyIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M4 6.5h16M4 12h10M4 17.5h7" />
  </svg>
);

/** 工具调用(箭头+线):步骤卡片 · 工具段/执行过程折叠块头部图标 */
export const ToolIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M5 7l4 4-4 4" />
    <path d="M12 17.5h7" />
  </svg>
);

/** 步骤卡片 chevron(展开箭头) */
export const StepChevronIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M6 9.5l6 6 6-6" />
  </svg>
);

/** 小号 X(清除按钮) */
export const XSmallIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 24 24" {...base} strokeWidth="2" {...p}>
    <path d="M6 6l12 12M18 6L6 18" />
  </svg>
);

/** 成功对勾(Toast) */
export const CheckIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="2" {...p}>
    <path d="M20 6L9 17l-5-5" />
  </svg>
);

/** 眼睛(密钥显示切换) */
export const EyeIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M1 12s4-7 11-7 11 7 11 7-4 7-11 7-11-7-11-7z" />
    <circle cx="12" cy="12" r="3" />
  </svg>
);

/** 眼睛斜杠(密钥隐藏) */
export const EyeOffIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24" />
    <path d="M1 1l22 22" />
  </svg>
);

/** 停止生成(方块) */
export const StopIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor" stroke="none" {...p}>
    <rect x="5" y="5" width="14" height="14" rx="2" />
  </svg>
);

/** 复制(双框) */
export const CopyIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <rect x="9" y="9" width="12" height="12" rx="2" />
    <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
  </svg>
);

/** 重新生成(循环箭头) */
export const RefreshIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M21 12a9 9 0 1 1-2.64-6.36" />
    <path d="M21 3v6h-6" />
  </svg>
);

/** 分叉(git 分支) */
export const ForkIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <circle cx="6" cy="5" r="2.2" />
    <circle cx="18" cy="5" r="2.2" />
    <circle cx="12" cy="19" r="2.2" />
    <path d="M6 7.5V9a3 3 0 0 0 3 3h6a3 3 0 0 0 3-3V7.5" />
    <path d="M12 12v4.5" />
  </svg>
);

/** 编辑(铅笔) */
export const EditIcon = (p: P) => (
  <svg width="13" height="13" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M17 3a2.85 2.85 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3z" />
  </svg>
);

/** 上下文管理(列表) */
export const ContextIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <path d="M8 6h13M8 12h13M8 18h13" />
    <path d="M3 6h.01M3 12h.01M3 18h.01" />
  </svg>
);

/** 侧栏折叠(面板 + 左箭头,点击收起历史记录) */
export const PanelLeftCloseIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <rect x="3" y="5" width="18" height="14" rx="2" />
    <path d="M9.5 5v14" />
    <path d="M14 10l-2 2 2 2" />
  </svg>
);

/** 侧栏展开(面板 + 右箭头,点击展开历史记录) */
export const PanelLeftOpenIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <rect x="3" y="5" width="18" height="14" rx="2" />
    <path d="M9.5 5v14" />
    <path d="M14 10l2 2-2 2" />
  </svg>
);

/** 聊天气泡(新建对话) */
export const ChatBubbleIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
  </svg>
);

/** 对话导航(消息索引) */
export const NavIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 24 24" {...base} strokeWidth="1.8" {...p}>
    <rect x="3" y="4" width="18" height="16" rx="2" />
    <path d="M7 9h10M7 13h10M7 17h6" />
  </svg>
);

/** 向下箭头(滚动到底部) */
export const ArrowDownIcon = (p: P) => (
  <svg width="16" height="16" viewBox="0 0 24 24" {...base} strokeWidth="2" {...p}>
    <path d="M12 5v14M5 12l7 7 7-7" />
  </svg>
);

/** 运行(播放三角形,HTML 预览) */
export const RunIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor" stroke="none" {...p}>
    <path d="M6 4.5v15a1 1 0 0 0 1.52.86l12.5-7.5a1 1 0 0 0 0-1.72L7.52 3.64A1 1 0 0 0 6 4.5z" />
  </svg>
);

/** 打开文件夹(选择工作区) */
export const FolderIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
  </svg>
);

/** 历史/时钟(版本记录) */
export const HistoryIcon = (p: P) => (
  <svg width="15" height="15" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <path d="M3 3v5h5" />
    <path d="M3.05 13A9 9 0 1 0 6 5.3L3 8" />
    <path d="M12 7v5l4 2" />
  </svg>
);

/** 机器人(agent 标识) */
export const BotIcon = (p: P) => (
  <svg width="14" height="14" viewBox="0 0 24 24" {...base} strokeWidth="1.7" {...p}>
    <rect x="4" y="8" width="16" height="12" rx="2" />
    <path d="M12 8V4M8 4h8" />
    <circle cx="9" cy="14" r="1" fill="currentColor" stroke="none" />
    <circle cx="15" cy="14" r="1" fill="currentColor" stroke="none" />
    <path d="M9 17.5h6" />
  </svg>
);

/** 上下文占用(六边形 + 感叹号,状态栏) */
export const ContextGaugeIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 16 16" {...base} strokeWidth="1.3" {...p}>
    <path d="M8 1.5l5.5 3v7L8 14.5l-5.5-3v-7L8 1.5z" />
    <path d="M8 5v3.5" />
    <circle cx="8" cy="10.2" r="0.6" />
  </svg>
);

/** token 消耗(数据库柱状,状态栏) */
export const TokenIcon = (p: P) => (
  <svg width="12" height="12" viewBox="0 0 16 16" {...base} strokeWidth="1.3" {...p}>
    <path d="M8 1.5l4.5 2.2v5L8 12.9l-4.5-4.2v-5L8 1.5z" />
    <path d="M3.5 3.7L8 5.9l4.5-2.2M8 5.9v7" />
  </svg>
);

/** 压缩上下文(双向箭头 + 减号,状态栏) */
export const CompressIcon = (p: P) => (
  <svg width="11" height="11" viewBox="0 0 16 16" {...base} strokeWidth="1.5" {...p}>
    <path d="M4 7.5h8M8 4v4" />
    <path d="M2.5 12.5h11" />
  </svg>
);
