/** 字体选项(设计规范 §3.1 内置字体)与 CSS font-family 映射 */
export const FONT_OPTIONS: { key: string; label: string; css: string }[] = [
  { key: 'system', label: '系统默认', css: 'ui-sans-serif, system-ui, "Segoe UI", "Microsoft YaHei", "PingFang SC", sans-serif' },
  { key: 'songti', label: '宋体', css: '"SimSun", "宋体", serif' },
  { key: 'heiti', label: '黑体', css: '"SimHei", "黑体", sans-serif' },
  { key: 'kaiti', label: '楷体', css: '"KaiTi", "楷体", serif' },
  { key: 'fangsong', label: '仿宋', css: '"FangSong", "仿宋", serif' },
  { key: 'yahei', label: '微软雅黑', css: '"Microsoft YaHei", "微软雅黑", sans-serif' },
  { key: 'dengxian', label: '等线', css: '"DengXian", "等线", sans-serif' },
  { key: 'source-han-serif', label: '思源宋体', css: '"Source Han Serif SC", "思源宋体", serif' },
  { key: 'source-han-sans', label: '思源黑体', css: '"Source Han Sans SC", "思源黑体", sans-serif' },
];

export function fontCss(key: string): string {
  const found = FONT_OPTIONS.find((f) => f.key === key);
  return found ? found.css : FONT_OPTIONS[0].css;
}

export const FONT_SIZE_MIN = 14;
export const FONT_SIZE_MAX = 24;
export const FONT_SIZE_DEFAULT = 14;

/** 可选字号列表(14–24,逐像素) */
export const FONT_SIZE_OPTIONS: number[] = (() => {
  const list: number[] = [];
  for (let n = FONT_SIZE_MIN; n <= FONT_SIZE_MAX; n++) list.push(n);
  return list;
})();
