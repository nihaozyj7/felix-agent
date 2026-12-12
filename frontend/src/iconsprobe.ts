/**
 * 图标清晰度探针的挂载入口(临时,配合 frontend/iconsprobe.html;
 * 只被 scripts/icons-crisp-probe.mjs 使用,不是应用入口)。
 *
 * 为什么需要它:「图标边缘发虚」靠肉眼争论没有结论。发虚的本质是**没有满覆盖的像素** ——
 * 一条有效线宽 1.5px 且中心落在半像素上的描边,会横跨 2~3 个像素各得 0.5~0.75 的覆盖度,
 * 每个像素都是半透明灰,整条笔画读起来就是「糊」。
 * 这里把每个图标按自己的声明尺寸光栅化到 canvas,统计 alpha 直方图,把这件事变成数字:
 *   - solid: alpha ≥ 248(满覆盖,笔画真正的「实」)
 *   - soft : 8 < alpha < 248(半覆盖,发虚的来源)
 *   - ghost: soft / ink(半覆盖像素占全部墨迹像素的比例,越高越糊)
 *   - cover: 全部 alpha 之和 / ink / 255(平均覆盖度,理想值 1.0)
 */
import { createApp, h } from 'vue';
import './styles/tailwind.css';
import './styles/theme.css';
import * as icons from './components/icons';

/** 图标组件表:icons.ts 里每个导出都是一个无 props 函数式组件 */
const entries = Object.entries(icons) as [string, any][];

const app = createApp({
  render: () =>
    h(
      'div',
      { class: 'p-3 flex flex-wrap gap-3' },
      entries.map(([name, Comp]) =>
        h('div', { class: 'cell flex flex-col items-center gap-1 p-2', 'data-name': name }, [
          h(Comp),
          h('span', { class: 'text-[10px] text-text-secondary' }, name),
        ]),
      ),
    ),
});
app.mount('#app');

/** 把 svg 元素克隆一份并显式着色(独立 Image 里没有继承上下文,currentColor 会失效) */
function cloneForRaster(svg: SVGSVGElement, color: string): SVGSVGElement {
  const c = svg.cloneNode(true) as SVGSVGElement;
  c.setAttribute('xmlns', 'http://www.w3.org/2000/svg');
  const walk = (el: Element) => {
    for (const attr of ['stroke', 'fill']) {
      const v = el.getAttribute(attr);
      if (v === 'currentColor') el.setAttribute(attr, color);
    }
    for (const child of Array.from(el.children)) walk(child);
  };
  walk(c);
  return c;
}

type Stat = {
  name: string;
  size: string;
  stroke: string;
  ink: number;
  solid: number;
  soft: number;
  ghost: number;
  cover: number;
};

/** 光栅化一个 svg 成 alpha 统计(1x,与桌面窗口的 devicePixelRatio=1 一致) */
async function measureSvg(svg: SVGSVGElement): Promise<Stat | null> {
  const w = Number(svg.getAttribute('width'));
  const h = Number(svg.getAttribute('height'));
  if (!w || !h) return null;
  const color = '#ffffff';
  const clone = cloneForRaster(svg, color);
  const xml = new XMLSerializer().serializeToString(clone);
  const url = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(xml);
  const img = new Image();
  img.width = w;
  img.height = h;
  await new Promise<void>((resolve, reject) => {
    img.onload = () => resolve();
    img.onerror = () => reject(new Error('光栅化失败'));
    img.src = url;
  });
  const canvas = document.createElement('canvas');
  canvas.width = w;
  canvas.height = h;
  const ctx = canvas.getContext('2d')!;
  ctx.clearRect(0, 0, w, h);
  ctx.drawImage(img, 0, 0, w, h);
  const data = ctx.getImageData(0, 0, w, h).data;
  let ink = 0;
  let solid = 0;
  let sumA = 0;
  for (let i = 3; i < data.length; i += 4) {
    const a = data[i];
    if (a <= 8) continue;
    ink++;
    sumA += a;
    if (a >= 248) solid++;
  }
  const soft = ink - solid;
  return {
    name: svg.parentElement?.getAttribute('data-name') || '?',
    size: `${w}x${h}`,
    stroke: svg.getAttribute('stroke-width') || '-',
    ink,
    solid,
    soft,
    ghost: ink ? soft / ink : 0,
    cover: ink ? sumA / ink / 255 : 0,
  };
}

declare global {
  interface Window {
    __probe: () => Promise<Stat[]>;
    __variants: (name: string, stroke: number, size: number) => Promise<Stat | null>;
  }
}

/** 全量测量:每个图标按自己的声明尺寸 */
window.__probe = async () => {
  const out: Stat[] = [];
  for (const cell of Array.from(document.querySelectorAll('.cell'))) {
    const svg = cell.querySelector('svg');
    if (!svg) continue;
    const s = await measureSvg(svg as SVGSVGElement);
    if (s) out.push(s);
  }
  return out;
};

/** 对照实验:同一个图标换成指定 strokeWidth / 显示尺寸,看 ghost 怎么变 */
window.__variants = async (name: string, stroke: number, size: number) => {
  const cell = document.querySelector(`.cell[data-name="${name}"]`);
  const svg = cell?.querySelector('svg') as SVGSVGElement | null;
  if (!svg) return null;
  const c = svg.cloneNode(true) as SVGSVGElement;
  c.setAttribute('stroke-width', String(stroke));
  c.setAttribute('width', String(size));
  c.setAttribute('height', String(size));
  const holder = document.createElement('div');
  holder.setAttribute('data-name', `${name}/${stroke}/${size}`);
  holder.style.cssText = 'position:fixed;left:0;top:0;opacity:0;pointer-events:none';
  holder.appendChild(c);
  document.body.appendChild(holder);
  const s = await measureSvg(c);
  holder.remove();
  return s;
};
