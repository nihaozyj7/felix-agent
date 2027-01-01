/**
 * 前端 UI 状态存储(localStorage 的后端替代)
 *
 * 为什么不再直接用 localStorage:
 * WebView2 的用户数据目录按「exe 文件名」隔离(%AppData%\<exe名>\EBWebView\...),
 * 应用改名(bee.exe → felix.exe)或换 exe 名后,前端读到的是全新空目录,
 * 存在 localStorage 里的对话索引(wrc-chat-index-v1)、界面偏好(wrc-*)全部「消失」。
 * 改为走后端 Go 的键值存储后,数据落在 %AppData%\Felix\uistate\,与 exe 名无关。
 *
 * 工作方式:
 *  - 应用挂载前 initUIStore() 一次性把后端全部键值读入内存镜像 → 之后 getItem 仍是同步调用,
 *    调用点(组件 setup、index.html 之外的初始化逻辑)零改动;
 *  - setItem 先更新镜像,再 debounce 写后端(流式输出期间状态每帧变化,不会每帧写盘);
 *  - 首次升级:后端还没有的键,从旧 localStorage 迁移过来(后端已有则以后端为准);
 *  - 无 Go(纯浏览器预览 npm run dev)、或后端读取失败:回退 localStorage,行为与旧版一致。
 */

/** 需要从旧 localStorage 迁移的键前缀(应用自身的键统一为 wrc-*) */
const MIGRATE_PREFIX = 'wrc-';
/** 写后端节流(ms):界面偏好这类高频键(侧栏宽度、对话索引)连续变化时
 *  只需落最后一次。原先 200ms 会把拖动宽度时的多次写盘放大成 RPC 洪水,
 *  后端每次都要写文件;400ms 仍在「用户停手后立刻生效」的感知范围内。 */
const SAVE_DELAY = 400;

/** 内存镜像:同步读的权威来源 */
const mem = new Map<string, string>();
/** 待写后端的键 */
const dirty = new Set<string>();
/** 后端存储是否可用(读取成功) */
let backend = false;
let initialized = false;
let timer: number | undefined;

/** 安全取 localStorage(纯浏览器预览/禁用存储时可能抛错) */
function ls(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** 后端绑定(未注入 window.go 时为 undefined) */
function api() {
  return window.go?.main?.App;
}

/** 把待写键同步落盘(后端可用走 Go,否则回退 localStorage)。
 *  返回后端写入 Promise 的聚合:退出前要等索引真的写完再放行(宿主一退进程就没了),
 *  其它调用点不关心返回值。 */
function flush(): Promise<void> {
  timer = undefined;
  if (dirty.size === 0) return Promise.resolve();
  if (!backend) {
    const store = ls();
    for (const key of dirty) {
      const value = mem.get(key);
      if (value != null && store) {
        try {
          store.setItem(key, value);
        } catch {
          /* 存储满/不可用:忽略 */
        }
      }
    }
    dirty.clear();
    return Promise.resolve();
  }
  const a = api();
  if (!a?.UIStateSave) return Promise.resolve();
  const jobs: Promise<void>[] = [];
  for (const key of Array.from(dirty)) {
    const value = mem.get(key);
    if (value == null) {
      dirty.delete(key);
      continue;
    }
    dirty.delete(key);
    jobs.push(
      Promise.resolve(a.UIStateSave(key, value))
        .then(() => undefined)
        .catch(() => {
          dirty.add(key); // 失败下次 flush 重试
        })
    );
  }
  return Promise.all(jobs).then(() => undefined);
}

function schedule(): void {
  if (timer != null) window.clearTimeout(timer);
  timer = window.setTimeout(flush, SAVE_DELAY);
}

/**
 * 首次升级迁移:把旧 localStorage 里前缀 MIGRATE_PREFIX 的键灌入后端。
 * 后端已有的键保持不动(后端为权威),避免旧镜像覆盖新数据。
 */
function migrateFromLegacy(): void {
  const store = ls();
  if (!store) return;
  const keys: string[] = [];
  for (let i = 0; i < store.length; i += 1) {
    const key = store.key(i);
    if (key && key.startsWith(MIGRATE_PREFIX) && !mem.has(key)) keys.push(key);
  }
  for (const key of keys) {
    const value = store.getItem(key);
    if (value == null) continue;
    mem.set(key, value);
    dirty.add(key);
  }
  if (dirty.size > 0) flush(); // 迁移是低频一次性动作,立即写后端
}

/**
 * 初始化(必须在 createApp().mount() 之前 await 一次):
 * 读取后端全部键值 → 迁移旧 localStorage → 注册关闭前 flush。
 * 任何失败都不抛出:后端不可用时自动回退 localStorage。
 */
export async function initUIStore(): Promise<void> {
  if (initialized) return;
  initialized = true;

  const a = api();
  if (!a?.UIStateLoad) return; // 无 Go:保持 localStorage 回退

  try {
    const snap = await a.UIStateLoad();
    const values = (snap?.values ?? {}) as Record<string, unknown>;
    for (const [key, value] of Object.entries(values)) {
      if (typeof value === 'string') mem.set(key, value);
    }
    backend = true;
  } catch {
    backend = false;
    return;
  }

  migrateFromLegacy();

  /* 关闭窗口/切到后台时尽量把待写数据落盘(best-effort) */
  window.addEventListener('pagehide', flush);
  window.addEventListener('beforeunload', flush);
}

/** 同步读取(与 localStorage.getItem 语义一致);后端可用时以后端为准,不回退 */
export function getItem(key: string): string | null {
  const cached = mem.get(key);
  if (cached != null) return cached;
  if (backend) return null;
  try {
    return ls()?.getItem(key) ?? null;
  } catch {
    return null;
  }
}

/** 写入(内存即时生效,后端 debounce 落盘) */
export function setItem(key: string, value: string): void {
  mem.set(key, value);
  dirty.add(key);
  if (!backend) {
    try {
      ls()?.setItem(key, value);
    } catch {
      /* 忽略 */
    }
    return;
  }
  schedule();
}

/** 删除一个键 */
export function removeItem(key: string): void {
  mem.delete(key);
  dirty.delete(key);
  if (!backend) {
    try {
      ls()?.removeItem(key);
    } catch {
      /* 忽略 */
    }
    return;
  }
  const a = api();
  if (a?.UIStateDelete) void Promise.resolve(a.UIStateDelete(key)).catch(() => undefined);
}

/** 立即落盘(测试/退出前调用);返回写后端 Promise 的聚合可 await */
export function flushUIStore(): Promise<void> {
  if (timer != null) {
    window.clearTimeout(timer);
    timer = undefined;
  }
  return flush();
}

/** 后端存储是否生效(调试/测试用) */
export function uiStoreBackendActive(): boolean {
  return backend;
}

/** 内存镜像快照(调试用) */
export function uiStoreSnapshot(): Record<string, string> {
  return Object.fromEntries(mem);
}

/** 清空内存镜像(仅测试用) */
export function __resetUIStoreForTest(): void {
  mem.clear();
  dirty.clear();
  backend = false;
  initialized = false;
  if (timer != null) window.clearTimeout(timer);
  timer = undefined;
}
