/**
 * 「文本有没有可见内容」的统一判定(全应用唯一口径)。
 *
 * 模型(尤其推理模型)会把 U+200B 零宽空格这类不可见字符当空白/占位输出。
 * 它们不属于 JS `trim()` / `\s` 认定的空白,只按 `length` 或 `trim()` 判空时
 * 一段空思考会被渲染成一张空白思考卡片(思考结束后还留一枚灯泡 / 一行「1 字」),
 * 一段空正文会被渲染成一行空气泡。
 *
 * 展示层凡是要问「这段思考/正文有没有内容」的地方一律用 `hasVisibleText`,
 * 别再写 `!!text.trim()`。
 */

/** 不可见字符:空白 + 零宽 / 方向控制 / 变体选择符 / 韩文填充符等 */
const INVISIBLE_RE =
  /[\s\u00ad\u034f\u061c\u115f\u1160\u17b4\u17b5\u180e\u200b-\u200f\u202a-\u202e\u2060-\u206f\u2800\u3164\ufe00-\ufe0f\ufeff\uffa0]/g;

/** 去掉不可见字符后是否还有内容 */
export function hasVisibleText(text: string | null | undefined): boolean {
  if (!text) return false;
  return text.replace(INVISIBLE_RE, '') !== '';
}
