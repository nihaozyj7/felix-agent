import MarkdownIt from 'markdown-it';
import footnote from 'markdown-it-footnote';
import DOMPurify from 'dompurify';
import { stripToolTokens } from './toolTokens';

const md = new MarkdownIt('commonmark', { html: true, linkify: true })
  .enable(['table', 'strikethrough', 'linkify']).use(footnote);
md.linkify.set({ fuzzyLink: false, fuzzyEmail: false });
// 保留对齐信息，不接受正文提供的任意样式。
for (const tag of ['th', 'td']) {
  md.renderer.rules[`${tag}_open`] = (tokens, i) => {
    const align = String(tokens[i].attrGet('style')).split(':')[1];
    return align ? `<${tag} align="${align}">` : `<${tag}>`;
  };
}
// 以顶层块为折叠单位，引用和脚注仍按整篇解析。只为已展示的块生成 DOM。
export function chatBlocks(text: string) {
  const env = {};
  const tokens = md.parse(stripToolTokens(text), env);
  const blocks = [];
  for (let i = 0; i < tokens.length;) {
    const start = i++;
    let depth: number = tokens[start].nesting;
    while (i < tokens.length && depth > 0) depth += tokens[i++].nesting;
    const part = tokens.slice(start, i);
    const chars = part.reduce((sum, t) => sum + t.content.length, 0);
    blocks.push({ chars, html: () => md.renderer.render(part, md.options, env) });
  }
  return blocks;
}

export function cleanBlock(html: string) {
  return DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: 'p div span section a img br hr em i b strong s del ins u mark kbd sub sup small details summary h1 h2 h3 h4 h5 h6 ol ul li blockquote pre code table thead tbody tr th td'.split(' '),
    ALLOWED_ATTR: ['href','src','alt','title','align','start','id','class','open'],
    ALLOW_DATA_ATTR: false, ALLOW_ARIA_ATTR: false,
    /* 默认规则把 `C:/…` 当成未知协议,整个 src/href 属性会被删掉(气泡里的 Windows 绝对路径图片因此
     * 变成「打不开」)。这里在原有白名单基础上额外放行「盘符 + 斜杠」一种写法,其余规则不变。 */
    ALLOWED_URI_REGEXP: /^(?:(?:(?:f|ht)tps?|mailto|tel|callto|sms|cid|xmpp|matrix):|[a-z]:[\\/]|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i,
  });
}
