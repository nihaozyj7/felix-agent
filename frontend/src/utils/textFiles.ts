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

/**
 * 图片扩展名白名单:这些文件给「预览」入口(宿主按路径读成 data URI)。
 * 只用于决定按钮文案与预览方式;真正的类型判定以文件头魔数为准(见 file_preview.go),
 * 所以不在名单里的文件也可能被识别成图片,只是入口按「查看/打开」呈现。
 */
const IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp|bmp|avif)$/i;

/** 是否为图片文件(按扩展名;用于选预览方式与按钮文案) */
export function isImageFile(name: string): boolean {
  return IMAGE_EXT_RE.test(name);
}
