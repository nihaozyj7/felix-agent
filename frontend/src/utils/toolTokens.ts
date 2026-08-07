/** 内联工具条占位符:控制字符保证不参与 markdown 语法解析。
 * 由 buildDisplayText 插入正文,渲染时(markdown.ts 解析 + MessageList 渲染)替换为内联工具条。
 * 常量集中在此,供解析器与渲染层共用,避免两份定义漂移。 */
export const TOOL_TOKEN = '\u0001tool:';
export const TOOL_TOKEN_END = '\u0001';
export const TOOL_TOKEN_RE = /\u0001tool:[^\u0001]*\u0001/g;

/** 清理文本中的工具占位符(代码块等不宜内联插入的场景) */
export function stripToolTokens(text: string): string {
  return text.replace(TOOL_TOKEN_RE, '');
}
