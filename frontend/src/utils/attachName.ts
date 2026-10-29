/** 附件名的中间省略。
 *
 * CSS 的 text-overflow 只能截掉结尾,而文件名最需要保留的恰恰是结尾(扩展名)
 * 和开头(辨识前缀),所以这里在 JS 里先算出中间省略的短名,再由固定宽度的
 * chip 兜底(走到 CSS 尾部省略说明估算偏小,属降级)。
 *
 * 宽度按「半角单位」加权估算:中日韩文字与全角符号算 2,其余算 1。
 * 11.5px 字号下一个半角字符约 6.2px,所以 1 单位 ≈ 6.2px。
 */

/** 全角/宽字符判定(只求近似,不引入字体度量) */
const isWide = (code: number): boolean =>
  (code >= 0x1100 && code <= 0x115f) ||
  (code >= 0x2e80 && code <= 0xa4cf) ||
  (code >= 0xac00 && code <= 0xd7a3) ||
  (code >= 0xf900 && code <= 0xfaff) ||
  (code >= 0xfe30 && code <= 0xfe6f) ||
  (code >= 0xff00 && code <= 0xff60) ||
  (code >= 0xffe0 && code <= 0xffe6) ||
  code >= 0x1f300;

/** 字符串的半角宽度单位数 */
export const unitsOf = (s: string): number => {
  let n = 0;
  for (const ch of s) n += isWide(ch.codePointAt(0) ?? 0) ? 2 : 1;
  return n;
};

/** 从头截取不超过 units 个单位(遇到宽字符放不下就停,不留半个字) */
const cutHead = (s: string, units: number): string => {
  let used = 0;
  let out = '';
  for (const ch of s) {
    const w = isWide(ch.codePointAt(0) ?? 0) ? 2 : 1;
    if (used + w > units) break;
    used += w;
    out += ch;
  }
  return out;
};

/** 从尾截取不超过 units 个单位 */
const cutTail = (s: string, units: number): string => {
  let used = 0;
  let out = '';
  const chars = Array.from(s);
  for (let i = chars.length - 1; i >= 0; i--) {
    const w = isWide(chars[i].codePointAt(0) ?? 0) ? 2 : 1;
    if (used + w > units) break;
    used += w;
    out = chars[i] + out;
  }
  return out;
};

/** 拆出扩展名(只认最后一段,且不该长得离谱);返回空串表示按无扩展名处理 */
const extOf = (name: string): string => {
  const dot = name.lastIndexOf('.');
  if (dot <= 0 || dot === name.length - 1) return '';
  const ext = name.slice(dot);
  if (ext.length > 9 || ext.includes('/') || ext.includes('\\')) return '';
  return ext;
};

/** 中间省略:按 maxUnits 半角宽度截断,保留开头与扩展名;无扩展名时保留结尾一小段 */
export function middleEllipsis(name: string, maxUnits = 14): string {
  if (unitsOf(name) <= maxUnits) return name;
  const ext = extOf(name);
  const base = ext ? name.slice(0, name.length - ext.length) : name;
  // 省略号本身占 1 个单位
  const budget = Math.max(3, maxUnits - 1);
  const extU = unitsOf(ext);
  if (ext && extU + 3 <= budget) {
    const head = cutHead(base, budget - extU);
    if (head) return head + '…' + ext;
  }
  // 无扩展名或扩展名吃掉太多预算:开头 2/3、结尾 1/3,两头都留可辨识信息
  const headU = Math.max(1, Math.round(budget * 0.62));
  const tailU = Math.max(1, budget - headU);
  const head = cutHead(base, headU);
  const tail = cutTail(base, tailU);
  if (head + '…' + tail === base) return name;
  return head + '…' + tail;
}
