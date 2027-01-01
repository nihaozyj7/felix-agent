// 只扫描 Markdown 解析后的文本节点，不改写原始 Markdown 或 HTML。
const file = /\.(?:mdx?|txt|log|csv|tsv|jsonl?|ya?ml|toml|ini|xml|html?|css|scss|vue|tsx?|jsx?|mjs|cjs|go|py|rs|java|cpp|c|h|cs|sh|ps1|bat|cmd|exe|sql|pdf|docx?|xlsx?|pptx?|zip|7z|rar|png|jpe?g|gif|svg|webp|mp[34]|wav|mov)$/i;
const prefix = /^(?:[a-z]:[\\/]|\.{1,2}[\\/]|\/(?!\/)|[\w.\-\p{Script=Han}]+[\\/])/iu;
const web = /^(?:https?:\/\/|www\.)/i;
const token = /(?<![\w.:/\\])(?:https?:\/\/|www\.|[a-z]:[\\/]|\.{1,2}[\\/]|\/(?!\/)|[\w.\-\p{Script=Han}]+[\\/]|[\w.\-\p{Script=Han}]+\.)[^\s<>"'`，。；：！？、（）【】“”‘’]+/giu;

export function messageLinks(text: string, inline: boolean) {
  const links: { start: number; label: string; target: string }[] = [];
  function add(label: string, start: number) {
    let target = label;
    if (/^www\./i.test(label)) target = 'https://' + label;
    if (!web.test(target)) {
      target = label.replace(/:\d+(?::\d+)?$/, '');
      if (!prefix.test(target) && !file.test(target)) return;
      // 普通正文中的 A/B、1/2 等不当作文件夹。
      if (!inline && /^[\w.\-\p{Script=Han}]+[\\/]/u.test(target) && !target.startsWith('.') && !/[\\/].*[\\/.]/.test(target) && !target.endsWith('/') && !/^(?:src|docs|build|assets|frontend|backend|dist|lib|public|test|tests)[\\/]/i.test(target)) return;
    }
    links.push({ start, label, target });
  }
  const whole = text.trim();
  if (inline && /\s/.test(whole) && (prefix.test(whole) || (file.test(whole) && !/[\\/]/.test(whole) && !/^(?:git|cat|node|python|go|npm|cd|type|code)\s/i.test(whole))) && !/[<>|"*?=]/.test(whole) && !/^\S+\s+-/.test(whole)) {
    add(whole, text.indexOf(whole));
  } else {
    for (const match of text.matchAll(token)) add(match[0].replace(/[.,;:!?\]}）)]+$/, ''), match.index!);
  }
  return links;
}
