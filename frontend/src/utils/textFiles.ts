/**
 * 文本文件判定(TextPreview 与附件列表共用)。
 */

/** 是否 markdown 文件(md 附件走渲染预览,其余文本走行号视图) */
export function isMarkdownFile(name: string): boolean {
  return /\.(md|markdown)$/i.test(name);
}

/** 文本文件扩展名白名单:这些文件的附件可提供文本预览 */
const TEXT_EXT_RE =
  /\.(md|markdown|txt|text|json|js|jsx|ts|tsx|css|scss|less|html?|xml|yml|yaml|toml|ini|cfg|conf|log|csv|tsv|sql|sh|bat|cmd|ps1|py|go|java|c|h|cpp|hpp|rs|rb|php|vue|svelte|env|properties|dockerfile|gradle|lock|gitignore)$/i;

/** 是否为可预览的文本文件(Dockerfile 等无扩展名特判) */
export function isTextFile(name: string): boolean {
  return TEXT_EXT_RE.test(name) || /^dockerfile$/i.test(name.trim());
}
