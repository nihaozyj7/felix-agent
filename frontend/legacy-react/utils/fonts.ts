/** 内容字体映射:字体名直接作为 font-family(带引号防空格);
 * 'system'/空 → 系统默认字体栈 */
export function fontCss(key: string): string {
  if (!key || key === 'system') {
    return 'ui-sans-serif, system-ui, "Segoe UI", "Microsoft YaHei", "PingFang SC", sans-serif';
  }
  return `"${key}", "Microsoft YaHei", sans-serif`;
}
