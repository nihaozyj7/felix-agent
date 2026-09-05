/**
 * 活力主题极光背景(Canvas 渲染)
 * - 四色径向渐变叠加 + 噪点纹理 + CSS blur/saturate,替换原 CSS 双光晕渐变
 * - 预制深色 / 浅色两套参数,按当前 data-theme 自动套用
 * - 用户可覆盖各参数,持久化到 localStorage(wrc-aurora-bg)
 * - 动态模式下四色中心缓慢漂移(节流 ~30fps,静态模式只在尺寸/配置变化时重绘)
 */

export interface AuroraConfig {
  /** 四个渐变色(hex,不含 alpha) */
  colors: [string, string, string, string];
  /** 深色基底色(渐变之下的底色) */
  base: string;
  /** 模糊强度 (px) */
  blur: number;
  /** 饱和度 (0.5 - 2.5) */
  saturation: number;
  /** 噪点强度 (0 - 0.8) */
  noiseOpacity: number;
  /** 是否开启动态漂移 */
  animated: boolean;
  /** 漂移速度 (0.3 - 3.0) */
  speed: number;
  /** 渐变叠加模式:screen 提亮(配深色基底)/ multiply 加色(配浅色基底) */
  blend: 'screen' | 'multiply';
}

type PartialConfig = Partial<AuroraConfig>;
type ThemeName = 'dark' | 'light';

/* ============ 预制参数(深/浅各一套) ============ */

export const PRESETS: Record<ThemeName, AuroraConfig> = {
  /* 深色:高饱和暖冷撞色,深色基底 + screen 提亮,重噪点 */
  dark: {
    colors: ['#ff6b6b', '#4ecdc4', '#ffe66d', '#a29bfe'],
    base: '#0a0a12',
    blur: 48,
    saturation: 1.4,
    noiseOpacity: 0.3,
    animated: true,
    speed: 1.0,
    blend: 'screen',
  },
  /* 浅色:马卡龙粉蓝,浅灰基底 + multiply 加色(screen 在浅底上只会推向白色,不可见),
   * 轻噪点,慢速漂移 */
  light: {
    colors: ['#ffc4d6', '#9ed2ff', '#b7e0ff', '#cdb4f6'],
    base: '#eef1f8',
    blur: 60,
    saturation: 1.15,
    noiseOpacity: 0.18,
    animated: true,
    speed: 0.7,
    blend: 'multiply',
  },
};

/* ============ 用户覆盖参数(持久化) ============ */

const STORAGE_KEY = 'wrc-aurora-bg';

function loadOverrides(): Record<ThemeName, PartialConfig> {
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved) {
      const parsed = JSON.parse(saved) as Record<ThemeName, PartialConfig>;
      return { dark: parsed.dark || {}, light: parsed.light || {} };
    }
  } catch {
    /* 忽略坏数据,回退空覆盖 */
  }
  return { dark: {}, light: {} };
}

function saveOverrides(): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(overrides));
  } catch {
    /* 忽略 */
  }
}

let overrides = loadOverrides();

/** 合并后的完整配置 = 预制 + 用户覆盖 */
export function getConfig(theme: ThemeName): AuroraConfig {
  return { ...PRESETS[theme], ...(overrides[theme] || {}) };
}

/** 当前生效配置的主题(应用/移除时记录,设置面板据此写覆盖) */
let activeTheme: ThemeName | null = null;

/** 正生效主题同步一次:重绘 + 按配置启停动画(覆盖变更/重置时调用) */
function syncActive(theme: ThemeName): void {
  if (activeTheme !== theme || !container || !canvas) return;
  render();
  if (getConfig(theme).animated) startAnim();
  else stopAnim();
}

/** 更新某主题的用户覆盖参数(立即持久化;若该主题正生效则实时刷新) */
export function setOverride(theme: ThemeName, patch: PartialConfig): AuroraConfig {
  overrides = { ...overrides, [theme]: { ...(overrides[theme] || {}), ...patch } };
  saveOverrides();
  syncActive(theme);
  return getConfig(theme);
}

/** 清除某主题的覆盖,恢复预制参数(正生效则实时刷新) */
export function resetTheme(theme: ThemeName): AuroraConfig {
  overrides = { ...overrides, [theme]: {} };
  saveOverrides();
  syncActive(theme);
  return getConfig(theme);
}

/* ============ 渲染 ============ */

let container: HTMLElement | null = null;
let canvas: HTMLCanvasElement | null = null;
let noiseCanvas: HTMLCanvasElement | null = null;
let rafId: number | null = null;
let running = false;
let animTime = 0;
let lastFrame = 0;
let resizeObserver: ResizeObserver | null = null;

function generateNoiseTexture(size: number): HTMLCanvasElement {
  const c = document.createElement('canvas');
  c.width = size;
  c.height = size;
  const ctx = c.getContext('2d')!;
  const img = ctx.createImageData(size, size);
  const data = img.data;
  for (let i = 0; i < data.length; i += 4) {
    const v = Math.random() * 255;
    data[i] = v;
    data[i + 1] = v;
    data[i + 2] = v;
    data[i + 3] = 255;
  }
  ctx.putImageData(img, 0, 0);
  return c;
}

function getNoiseTexture(): HTMLCanvasElement {
  if (!noiseCanvas) noiseCanvas = generateNoiseTexture(64);
  return noiseCanvas;
}

/** 四色中心位置(静态 t=0;动态随时间漂移) */
function centersAt(t: number, colors: [string, string, string, string]) {
  return [
    { x: 0.2 + 0.15 * Math.sin(t * 0.7), y: 0.5 + 0.2 * Math.cos(t * 0.5), color: colors[0], r: 0.55 },
    { x: 0.8 + 0.12 * Math.cos(t * 0.6 + 1.2), y: 0.3 + 0.15 * Math.sin(t * 0.4 + 0.8), color: colors[1], r: 0.5 },
    { x: 0.4 + 0.18 * Math.sin(t * 0.5 + 2.0), y: 0.8 + 0.12 * Math.cos(t * 0.7 + 0.3), color: colors[2], r: 0.45 },
    { x: 0.7 + 0.1 * Math.cos(t * 0.8 + 0.5), y: 0.7 + 0.15 * Math.sin(t * 0.6 + 1.8), color: colors[3], r: 0.4 },
  ];
}

function render(): void {
  if (!container || !canvas) return;
  const rect = container.getBoundingClientRect();
  /* dpr 钳到 1.5:大窗口全屏重绘每帧成本高,1.5 已足够模糊背景下清晰 */
  const dpr = Math.min(window.devicePixelRatio || 1, 1.5);
  const w = Math.round(rect.width * dpr);
  const h = Math.round(rect.height * dpr);
  if (w === 0 || h === 0) return;

  if (canvas.width !== w || canvas.height !== h) {
    canvas.width = w;
    canvas.height = h;
    canvas.style.width = rect.width + 'px';
    canvas.style.height = rect.height + 'px';
  }

  const cfg = activeTheme ? getConfig(activeTheme) : PRESETS.dark;
  const ctx = canvas.getContext('2d')!;
  ctx.clearRect(0, 0, w, h);
  ctx.fillStyle = cfg.base;
  ctx.fillRect(0, 0, w, h);

  const t = cfg.animated ? animTime * 0.06 * cfg.speed : 0;
  ctx.globalCompositeOperation = cfg.blend;
  /* multiply 模式下多层渐变重叠会越乘越深,整体压低不透明度保持浅色主题可读性 */
  ctx.globalAlpha = cfg.blend === 'multiply' ? 0.55 : 1;
  for (const g of centersAt(t, cfg.colors)) {
    const grad = ctx.createRadialGradient(g.x * w, g.y * h, 0, g.x * w, g.y * h, g.r * Math.max(w, h) * 0.9);
    grad.addColorStop(0, g.color);
    grad.addColorStop(0.4, g.color + 'dd');
    grad.addColorStop(1, g.color + '00');
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, w, h);
  }
  ctx.globalCompositeOperation = 'source-over';
  ctx.globalAlpha = 1;

  if (cfg.noiseOpacity > 0.01) {
    const pattern = ctx.createPattern(getNoiseTexture(), 'repeat')!;
    ctx.globalAlpha = cfg.noiseOpacity * 0.6;
    ctx.globalCompositeOperation = 'overlay';
    ctx.fillStyle = pattern;
    ctx.fillRect(0, 0, w, h);
    ctx.globalCompositeOperation = 'source-over';
    ctx.globalAlpha = 1;
  }

  canvas.style.filter = `blur(${cfg.blur}px) saturate(${cfg.saturation})`;
}

/* 动态漂移:节流 ~30fps,静态模式不启动 */
function loop(ts: number): void {
  if (!running) return;
  if (!lastFrame) lastFrame = ts;
  if (ts - lastFrame >= 33) {
    animTime = ts / 1000;
    lastFrame = ts;
    render();
  }
  rafId = requestAnimationFrame(loop);
}

function startAnim(): void {
  if (running) return;
  running = true;
  lastFrame = 0;
  rafId = requestAnimationFrame(loop);
}

function stopAnim(): void {
  running = false;
  if (rafId) {
    cancelAnimationFrame(rafId);
    rafId = null;
  }
}

function setupObserver(): void {
  resizeObserver?.disconnect();
  if (!container) return;
  resizeObserver = new ResizeObserver(() => render());
  resizeObserver.observe(container);
}

/**
 * 在 body 上挂载/更新极光背景(按主题取参数)
 * 仅活力主题调用;专业主题请调用 remove()
 */
export function apply(theme: ThemeName): void {
  const host = document.body;
  if (!container || container !== host) {
    /* 先移除旧画布(remove 会重置 activeTheme),再登记新主题,保证随后的
     * render() 读到正确主题的配置;顺序反了会兜底成深色预制参数 */
    remove();
    container = host;
    activeTheme = theme;
    canvas = document.createElement('canvas');
    /* z-index:-1:垫在所有 in-flow 内容之下、body 背景色之上 */
    canvas.style.cssText =
      'position:absolute;inset:0;pointer-events:none;z-index:-1;display:block;';
    if (getComputedStyle(host).position === 'static') host.style.position = 'relative';
    host.prepend(canvas);
    setupObserver();
  } else {
    activeTheme = theme;
  }
  const cfg = getConfig(theme);
  render();
  if (cfg.animated) startAnim();
  else stopAnim();
}

/** 移除背景(专业主题 / 卸载时调用) */
export function remove(): void {
  stopAnim();
  resizeObserver?.disconnect();
  resizeObserver = null;
  canvas?.remove();
  canvas = null;
  container = null;
  activeTheme = null;
}

/** 聚合导出:供 App.vue 挂载/卸载与设置面板调节使用 */
export const auroraBg = { apply, remove, getConfig, setOverride, resetTheme, PRESETS };
