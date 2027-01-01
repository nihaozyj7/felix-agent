import { defineComponent, h, type VNode } from 'vue';

/**
 * 图标集(React icons.tsx 的 Vue 版)。
 * 每个图标是一个无 props 函数式组件,attrs(class/style/事件)自动继承到根 <svg>,
 * 与 React 版 `(p) => <svg {...base} {...p}>` 行为一致。
 */

const base = {
  fill: 'none',
  stroke: 'currentColor',
  'stroke-linecap': 'round',
  'stroke-linejoin': 'round',
};

/* ============ 描边宽度口径(务必遵守,别按「看起来粗细合适」随手调)
 * 图标一律是「24 格 viewBox + stroke」,而页面按 1x(96 DPI)渲染:
 * 一条有效线宽 1.5px 的线若中心落在半像素上,会横跨 2~3 个像素、各得 0.5~0.75 的覆盖度 ——
 * 一个满覆盖像素都没有,整条笔画由半透明灰拼成,肉眼就是「边缘发虚、发淡」
 * (文字不糊是因为文字走 ClearType 子像素渲染,SVG 不参与,只有灰度抗锯齿)。
 *
 * 目标有效线宽 = **1.8px**,strokeWidth = 1.8 × 24 ÷ 显示尺寸:
 *   16px → 2.7   14px → 3.09   12px → 3.6    (16 格 viewBox 的按 16 算:12px → 2.4)
 *   内部还有一层 transform scale 的,要再除以该缩放(Sun/Settings 0.9 → 3;WorkspaceBoard 0.82 → 3.29)。
 * 为什么是 1.8 而不是更粗:实测(scripts/icons-crisp-probe.mjs,TrashIcon@16px)
 *   有效 1.5px → ghost 0.757 / cover 0.666(满覆盖像素 25/103)
 *   有效 1.8px → ghost 0.496 / cover 0.738(57/113)   ← 拐点,收益最大
 *   有效 2.0px → ghost 0.483 / cover 0.768(60/116)   ← 收益趋平,但明显更笨重
 * 注意:加粗只提高「平均覆盖度」,**半覆盖像素的数量几乎不变** —— 1.5px 时 soft 是 78/103,
 * 1.13px 时是 84/86。所以「调粗」不能代替「对齐」,别把线宽当成万能药。
 * 真正能让笔画变成满像素的只有两条:关闭抗锯齿(shape-rendering=crispEdges,代价是
 * 齿轮/太阳/箭头这类细节图标的齿与光芒会碎成块,不能全站启用)或把图标重绘到 1:1 像素网格。
 *
 * 尺寸一律取**偶数**:奇数尺寸在偶数高度的行里居中会落在半像素上(15px 在 h-7/28px 里偏移 6.5px),
 * 整个图形上下都糊。原来 17/13/11/10px 的图标已统一到 16/14/12,别再改回奇数。
 *
 * **CSS 里覆盖图标尺寸的地方必须同步写 stroke-width**(本文件算出的值会被 CSS 覆盖掉):
 * tailwind.css 的 .attach-chip-icon(14) / .step-icon(16) / .step.compact .step-icon(14) /
 * .round-tools-icon(14) / .proc-status-icon(14) / .round-tools-chevron(12) / .proc-status-chevron(12) /
 * .step-chevron(14) / .think-bulb svg(14) / .set-tab svg(14) / .skill-icon svg(14) /
 * .mm-combo-btn svg(12) / .nav-rail-btn .icon(14)。
 * 改完跑 `node scripts/icons-crisp-probe.mjs` 复核 ghost(应 ≤0.55、cover ≥0.7)。
 *
 * **SVG 属性名必须写成带连字符的字符串键**(`'stroke-width'` / `'stroke-linecap'`),不能写驼峰
 * (`strokeWidth`):`h('svg', {...})` 会把它原样 `setAttribute('strokeWidth', …)` 写到 DOM 上,
 * 而 SVG 属性名区分大小写、不认驼峰 —— 浏览器直接忽略,描边退回默认的 1 个 viewBox 单位,
 * 端头退回 butt。这一条曾让全部图标长期只有 0.667px 有效线宽(16px 下),且无论怎么调数值都毫无效果。
 * 自查:探针输出里 stroke 列不该是 `-`;或 `getComputedStyle(el).strokeWidth` 应为 2.7 而非 1px。
 */

/** 由工厂生成图标组件:统一 viewBox 尺寸与基础描边 */
function makeIcon(width: number, height: number, viewBox: string, attrs: Record<string, unknown>, children: VNode[]) {
  return defineComponent({
    name: 'AppIcon',
    render() {
      return h('svg', { width, height, viewBox, ...attrs }, children);
    },
  });
}

/* ============ 顶栏图标组(MoonIcon/SunIcon/SettingsIcon/MinIcon/MaxIcon/CloseIcon/SearchIcon)
 * 统一口径:声明尺寸一律偶数(现为 16/14/12,描边按有效线宽 1.8px 反算),路径墨迹在 24 格 viewBox 内尽量铺到大跨度(14~18 单位),
 * 使各图标可见笔画大小接近。改动其一请连同这组一起看,别单独调大/调小某一个。 */

/** 月亮:深色主题图标 */
export const MoonIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z' }),
]);

/** 太阳:浅色主题图标(光芒跨度 20 单位,比月亮大一圈,故整组缩到 0.9 → 18 单位,描边同步加粗抵消) */
export const SunIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 3 }, [
  h('g', { transform: 'translate(12 12) scale(0.9) translate(-12 -12)' }, [
    h('circle', { cx: 12, cy: 12, r: 4 }),
    h('path', { d: 'M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41' }),
  ]),
]);

/** 设置齿轮(齿轮几乎铺满 24 格,视觉上比同尺寸图标大一圈,缩到 0.9 → 18 单位,描边同步加粗抵消) */
export const SettingsIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 3 }, [
  h('g', { transform: 'translate(12 12) scale(0.9) translate(-12 -12)' }, [
    h('circle', { cx: 12, cy: 12, r: 3 }),
    h('path', { d: 'M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h.01a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z' }),
  ]),
]);

/** 最小化 */
export const MinIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M4 12h16' }),
]);

/** 最大化 */
export const MaxIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 4, y: 4, width: 16, height: 16, rx: 1 }),
]);

/** 全屏预览(四角向外箭头,预览弹层顶栏) */
export const ExpandIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M15 3h6v6' }),
  h('path', { d: 'M9 21H3v-6' }),
  h('path', { d: 'M21 3l-7 7' }),
  h('path', { d: 'M3 21l7-7' }),
]);

/** 退出全屏预览(四角向内箭头,与 ExpandIcon 成对) */
export const CollapseIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M4 14h6v6' }),
  h('path', { d: 'M20 10h-6V4' }),
  h('path', { d: 'M14 10l7-7' }),
  h('path', { d: 'M3 21l7-7' }),
]);

/** 关闭 */
export const CloseIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M5 5l14 14M19 5L5 19' }),
]);

/** 搜索 */
export const SearchIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('circle', { cx: 11, cy: 11, r: 7 }),
  h('path', { d: 'M21 21l-4.35-4.35' }),
]);

/** 删除(垃圾桶) */
export const TrashIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M3 6h18M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6' }),
]);

/** 用户头像：圆形底色即脸部轮廓 */
export const UserIcon = makeIcon(24, 24, '0 0 24 24', { ...base, 'stroke-width': 1.8 }, [
  h('path', { d: 'M8 7v3m8-3v3', 'stroke-width': 2.4 }),
  h('path', { d: 'M5.5 14c2.6 6 10.4 6 13 0' }),
]);

/** 附件(回形针)
 * 只画两圈(去掉了原路径末尾半径 2 的内环):16px 下三圈的回形针笔画互相粘连,
 * 缩略图里糊成一个实心块。14px 下两圈之间的空隙约 3px,回形针轮廓才看得清。 */
export const AttachIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19' }),
]);

/** 发送(纸飞机) */export const SendIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M22 2L11 13' }),
  h('path', { d: 'M22 2l-7 20-4-9-9-4 20-7z' }),
]);

/** 下拉箭头 */
export const ChevronDownIcon = makeIcon(12, 12, '0 0 24 24', { ...base, 'stroke-width': 3.6 }, [
  h('path', { d: 'M6 9l6 6 6-6' }),
]);

/* ============ 过程步骤卡片图标(参考 tool-call-reply-demo 的 step-icon) ============ */

/** 思考过程(灯泡):步骤卡片 · 思考段头部图标 */
export const ThinkIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M9 18h6M10.2 21h3.6' }),
  h('path', { d: 'M12 3.2a6.2 6.2 0 0 0-3.8 11.1c.7.6 1.1 1.2 1.1 2.2h5.4c0-1 .4-1.6 1.1-2.2A6.2 6.2 0 0 0 12 3.2Z' }),
]);

/** 正文内容(文本行):步骤卡片 · 正文段头部图标 */
export const BodyIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M4 6.5h16M4 12h10M4 17.5h7' }),
]);

/** 工具调用(箭头+线):步骤卡片 · 工具段/执行过程折叠块头部图标 */
export const ToolIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M5 7l4 4-4 4' }),
  h('path', { d: 'M12 17.5h7' }),
]);

/** 步骤卡片 chevron(展开箭头) */
export const StepChevronIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M6 9.5l6 6 6-6' }),
]);

/** 小号 X(清除按钮) */
export const XSmallIcon = makeIcon(12, 12, '0 0 24 24', { ...base, 'stroke-width': 3.6 }, [
  h('path', { d: 'M6 6l12 12M18 6L6 18' }),
]);

/** 成功对勾(Toast) */
export const CheckIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M20 6L9 17l-5-5' }),
]);

/** 眼睛(密钥显示切换) */
export const EyeIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M1 12s4-7 11-7 11 7 11 7-4 7-11 7-11-7-11-7z' }),
  h('circle', { cx: 12, cy: 12, r: 3 }),
]);

/** 眼睛斜杠(密钥隐藏) */
export const EyeOffIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24' }),
  h('path', { d: 'M1 1l22 22' }),
]);

/** 警告(三角 + 感叹号):回复异常中断的提示图标 */
export const AlertIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z' }),
  h('path', { d: 'M12 9v4' }),
  h('path', { d: 'M12 17h.01' }),
]);

/** 停止生成(方块) */
export const StopIcon = makeIcon(12, 12, '0 0 24 24', { fill: 'currentColor', stroke: 'none' }, [
  h('rect', { x: 5, y: 5, width: 14, height: 14, rx: 2 }),
]);

/** 复制(双框) */
export const CopyIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('rect', { x: 9, y: 9, width: 12, height: 12, rx: 2 }),
  h('path', { d: 'M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1' }),
]);

/** 重新生成(循环箭头) */
export const RefreshIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M21 12a9 9 0 1 1-2.64-6.36' }),
  h('path', { d: 'M21 3v6h-6' }),
]);

/** 分叉(git 分支) */
export const ForkIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('circle', { cx: 6, cy: 5, r: 2.2 }),
  h('circle', { cx: 18, cy: 5, r: 2.2 }),
  h('circle', { cx: 12, cy: 19, r: 2.2 }),
  h('path', { d: 'M6 7.5V9a3 3 0 0 0 3 3h6a3 3 0 0 0 3-3V7.5' }),
  h('path', { d: 'M12 12v4.5' }),
]);

/** 编辑(铅笔) */
export const EditIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M17 3a2.85 2.85 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3z' }),
]);

/** 上下文管理(列表) */
export const ContextIcon = makeIcon(12, 12, '0 0 24 24', { ...base, 'stroke-width': 3.6 }, [
  h('path', { d: 'M8 6h13M8 12h13M8 18h13' }),
  h('path', { d: 'M3 6h.01M3 12h.01M3 18h.01' }),
]);

/** 侧栏折叠(面板 + 左箭头,点击收起历史记录) */
export const PanelLeftCloseIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 3, y: 5, width: 18, height: 14, rx: 2 }),
  h('path', { d: 'M9.5 5v14' }),
  h('path', { d: 'M14 10l-2 2 2 2' }),
]);

/** 侧栏展开(面板 + 右箭头,点击展开历史记录) */
export const PanelLeftOpenIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 3, y: 5, width: 18, height: 14, rx: 2 }),
  h('path', { d: 'M9.5 5v14' }),
  h('path', { d: 'M14 10l2 2-2 2' }),
]);

/** 聊天气泡(新建对话) */
export const ChatBubbleIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z' }),
]);

/** 对话导航(消息索引) */
export const NavIcon = makeIcon(12, 12, '0 0 24 24', { ...base, 'stroke-width': 3.6 }, [
  h('rect', { x: 3, y: 4, width: 18, height: 16, rx: 2 }),
  h('path', { d: 'M7 9h10M7 13h10M7 17h6' }),
]);

/** 向下箭头(滚动到底部) */
export const ArrowDownIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M12 5v14M5 12l7 7 7-7' }),
]);

/** 运行(播放三角形,HTML 预览) */
export const RunIcon = makeIcon(12, 12, '0 0 24 24', { fill: 'currentColor', stroke: 'none' }, [
  h('path', { d: 'M6 4.5v15a1 1 0 0 0 1.52.86l12.5-7.5a1 1 0 0 0 0-1.72L7.52 3.64A1 1 0 0 0 6 4.5z' }),
]);

/** 打开文件夹(选择工作区) */
export const FolderIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z' }),
]);

/** 图片(相框 + 山峰,用于输入区的图片附件条目) */
export const ImageIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 3, y: 3, width: 18, height: 18, rx: 2 }),
  h('circle', { cx: 8.5, cy: 8.5, r: 1.5 }),
  h('path', { d: 'M21 15l-5-5L5 21' }),
]);

/** 文件(折角纸张,用于输入区的文件附件卡片) */
export const FileIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z' }),
  h('path', { d: 'M14 2v6h6' }),
]);

/** 临时对话组(闪电,区别于普通文件夹分组) */
export const SparkIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M13 2 3 14h9l-1 8 10-12h-9z' }),
]);

/** 在当前工作区新建对话(文件夹 + 加号) */
export const FolderPlusIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z' }),
  h('path', { d: 'M12 11v6M9 14h6' }),
]);

/** 回退到此回复(逆时针回旋箭头 + 竖线,回滚语义) */
export const RestoreIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M3 8h11a5.5 5.5 0 1 1 0 11H8' }),
  h('path', { d: 'M7 4L3 8l4 4' }),
  h('path', { d: 'M3 3v10' }),
]);

/** 机器人(agent 标识) */
export const BotIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('rect', { x: 4, y: 8, width: 16, height: 12, rx: 2 }),
  h('path', { d: 'M12 8V4M8 4h8' }),
  h('circle', { cx: 9, cy: 14, r: 1, fill: 'currentColor', stroke: 'none' }),
  h('circle', { cx: 15, cy: 14, r: 1, fill: 'currentColor', stroke: 'none' }),
  h('path', { d: 'M9 17.5h6' }),
]);

/** 上下文占用(六边形 + 感叹号,状态栏) */
export const ContextGaugeIcon = makeIcon(12, 12, '0 0 16 16', { ...base, 'stroke-width': 2.4 }, [
  h('path', { d: 'M8 1.5l5.5 3v7L8 14.5l-5.5-3v-7L8 1.5z' }),
  h('path', { d: 'M8 5v3.5' }),
  h('circle', { cx: 8, cy: 10.2, r: 0.6 }),
]);

/** token 消耗(数据库柱状,状态栏)
 *  ink 在 16 格视图里是 1.5~12.9(中心 7.2),比视图中心 8 高 0.8 单位 → 12px 下偏上 0.6px,
 *  与同排其它图标(几何居中)不一致,故整体下移 0.8 单位补正。 */
export const TokenIcon = makeIcon(12, 12, '0 0 16 16', { ...base, 'stroke-width': 2.4 }, [
  h('g', { transform: 'translate(0 0.8)' }, [
    h('path', { d: 'M8 1.5l4.5 2.2v5L8 12.9l-4.5-4.2v-5L8 1.5z' }),
    h('path', { d: 'M3.5 3.7L8 5.9l4.5-2.2M8 5.9v7' }),
  ]),
]);

/** 压缩上下文(双向箭头 + 减号,状态栏) */
export const CompressIcon = makeIcon(12, 12, '0 0 16 16', { ...base, 'stroke-width': 2.4 }, [
  h('path', { d: 'M4 7.5h8M8 4v4' }),
  h('path', { d: 'M2.5 12.5h11' }),
]);

/** 代码(尖括号,「打开工作区」下拉里的 IDE 项) */
export const CodeIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M16 18l6-6-6-6' }),
  h('path', { d: 'M8 6l-6 6 6 6' }),
]);

/** 工作区(圆角卡片框 + 框内两行内容 + 框下一条通栏底线):历史栏标题行的「分组模式」图标。
 *  与 ListBoxIcon 成对:两者只用于侧栏标题行的模式指示,不做通用图标。
 *  形状照用户给定 SVG(viewBox 1108×1024)等比换算进 24 格:换算后墨迹是 24×22.2(原图就是扁的),
 *  直接铺满会显得比旁边的 ListBoxIcon 大一圈,故整组缩到 0.82(与 SunIcon/SettingsIcon 同一手法),
 *  描边同步加粗抵消缩放(2.25/0.82≈2.74);纵向再补 0.91 让墨迹几何居中(原图 y 从 0 起,不补会贴顶)。 */
export const WorkspaceBoardIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 3.29 }, [
  h('g', { transform: 'translate(12 12) scale(0.82) translate(-12 -12)' }, [
    // 外框:原图是「外圆角矩形 + 内圆角矩形」双路径挖出的粗描边,这里等价换成 stroke
    //(描边宽 2.25/0.82≈2.74,缩放后视觉 2.25,与紧邻的 ListBoxIcon 完全同粗细)
    h('rect', { x: 0.91, y: 1.82, width: 22.17, height: 16.06, rx: 1.82 }),
    // 框内两行内容:实心胶囊(原图就是实心),上长下短、左端对齐
    //(原图两行左端差 42/1024,15px 下是 0.5px 的错位,看图只会觉得「没对齐」,故统一到较长那行的左沿)
    h('rect', { x: 5.95, y: 6.15, width: 12.12, height: 1.82, rx: 0.91, fill: 'currentColor', stroke: 'none' }),
    h('rect', { x: 5.95, y: 11.07, width: 7.61, height: 1.82, rx: 0.91, fill: 'currentColor', stroke: 'none' }),
    // 框下通栏底线(两端与框等距)
    h('rect', { x: 3.16, y: 21.26, width: 17.69, height: 1.82, rx: 0.91, fill: 'currentColor', stroke: 'none' }),
  ]),
]);

/** 带框列表(外框 + 左侧圆点 + 右侧三行):历史栏标题行的「列表模式」图标。
 *  外框描边、内部圆点实心:12px 级别的纯描边细圆点会被抗锯齿糊掉,点必须填充才看得见。 */
export const ListBoxIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 3, y: 3.4, width: 18, height: 17.2, rx: 2.4 }),
  h('circle', { cx: 7.2, cy: 7.2, r: 1.2, fill: 'currentColor', stroke: 'none' }),
  h('circle', { cx: 7.2, cy: 12, r: 1.2, fill: 'currentColor', stroke: 'none' }),
  h('circle', { cx: 7.2, cy: 16.8, r: 1.2, fill: 'currentColor', stroke: 'none' }),
  h('path', { d: 'M10.8 7.2h7.2M10.8 12h7.2M10.8 16.8h7.2' }),
]);

/** 列表(三横线):历史栏「列表模式」图标(尺寸与组头的新建图标同口径) */
export const ListIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M8 6h13M8 12h13M8 18h13' }),
  h('path', { d: 'M3 6h.01M3 12h.01M3 18h.01' }),
]);

/** 分组(层叠):历史栏「分组模式」图标 */
export const LayersIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M12 3l9 5-9 5-9-5 9-5z' }),
  h('path', { d: 'M3 13l9 5 9-5' }),
]);

/** 置顶(图钉):历史栏置顶分区标题与置顶操作按钮 */
export const PinIcon = makeIcon(14, 14, '0 0 24 24', { ...base, 'stroke-width': 3.09 }, [
  h('path', { d: 'M9 3h6l-1 5 3.5 3.5H5.5L9 8z' }),
  h('path', { d: 'M12 11.5V21' }),
]);

/* ============ 气泡右下角信息行图标组(SpeedIcon/ClockIcon)
 * 与状态栏那组同口径:16 格 viewBox + 12px 显示 + 描边 2.4(有效线宽 1.8px)。
 * 12px 下只放得下「一条主弧 + 一根指针」这种量级的图形,别再往里塞刻度线。
 * 两个墨迹都控制在 2.2~13.8 之间(纵向中心 ≈ 8),与紧邻的 10px 数字居中对得上。 */

/** 输出速率(速度表:上半弧 + 指针) */
export const SpeedIcon = makeIcon(12, 12, '0 0 16 16', { ...base, 'stroke-width': 2.4 }, [
  h('path', { d: 'M2.2 11.2a6.2 6.2 0 0 1 11.6 0' }),
  h('path', { d: 'M8 11.2L11.1 6.6' }),
  /* 圆心点必须填充:12px 下半径不足 1 单位(0.75px)的描边圆会被抗锯齿糊成灰 */
  h('circle', { cx: 8, cy: 11.2, r: 1.3, fill: 'currentColor', stroke: 'none' }),
]);

/** 设置分组：通知与手机访问 */
export const BellIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('path', { d: 'M18 9a6 6 0 0 0-12 0c0 4-1 6-2 8h16c-1-2-2-4-2-8M10 21h4' }),
]);
export const PhoneIcon = makeIcon(16, 16, '0 0 24 24', { ...base, 'stroke-width': 2.7 }, [
  h('rect', { x: 5, y: 2, width: 14, height: 20, rx: 3 }),
  h('path', { d: 'M11 18h2' }),
]);

/** 耗时(时钟:圆 + 时分针) */
export const ClockIcon = makeIcon(12, 12, '0 0 16 16', { ...base, 'stroke-width': 2.4 }, [
  h('circle', { cx: 8, cy: 8, r: 5.6 }),
  h('path', { d: 'M8 4.6V8.2l2.6 1.6' }),
]);
