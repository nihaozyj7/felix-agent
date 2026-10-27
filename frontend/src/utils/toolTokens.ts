/** 内联工具条占位符:控制字符保证不参与 markdown 语法解析。
 * 渲染时(markdown 解析)用 stripToolTokens 清理。 */
export const TOOL_TOKEN_RE = /\u0001tool:[^\u0001]*\u0001/g;

/** 清理文本中的工具占位符(代码块等不宜内联插入的场景) */
export function stripToolTokens(text: string): string {
  return text.replace(TOOL_TOKEN_RE, '');
}
