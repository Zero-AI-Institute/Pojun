// ChunkLoadError 自动恢复（issue #100）。
//
// 静态导出部署在升级/重启后，旧标签页引用的 chunk 文件名会与新材料不一致；
// 或一次连接瞬断导致懒加载失败。浏览器之后不会自动重试，页面卡在错误边界。
// 这里只做一次“自愈刷新”，并用 sessionStorage 做冷却防循环：
//   - 第一次识别到 ChunkLoadError：记录时间戳并 reload；
//   - 冷却窗口内再次失败：不再 reload，由错误边界显示手动刷新按钮。
// 错误边界、全局未捕获错误和启动期内联脚本共用同一套判定与冷却键。

export const CHUNK_RELOAD_KEY = "pojun_chunk_reload_at";
export const CHUNK_RELOAD_COOLDOWN_MS = 60_000;

export function isChunkLoadError(error: unknown): boolean {
  if (error == null) return false;
  if (typeof error === "string") {
    return isChunkLoadMessage(undefined, error);
  }
  if (typeof error === "object") {
    const e = error as { name?: unknown; message?: unknown };
    return isChunkLoadMessage(typeof e.name === "string" ? e.name : undefined, typeof e.message === "string" ? e.message : undefined);
  }
  return false;
}

export function isChunkLoadMessage(name?: string, message?: string): boolean {
  if (name === "ChunkLoadError") return true;
  const text = message ?? "";
  return /Loading (CSS )?chunk [\w.-]+ failed|Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed/i.test(text);
}

type ReloadStorage = Pick<Storage, "getItem" | "setItem">;

// requestChunkReload 在冷却窗口外记录本次自动刷新并返回 true（调用方随后 reload）。
// 处于冷却窗口内或无法持久记录冷却状态时返回 false，避免无限刷新。
export function requestChunkReload(
  storage: ReloadStorage | null | undefined,
  now: number = Date.now(),
): boolean {
  if (!storage) return false;
  try {
    const last = Number(storage.getItem(CHUNK_RELOAD_KEY) ?? "0");
    if (Number.isFinite(last) && last > 0 && now - last < CHUNK_RELOAD_COOLDOWN_MS) return false;
    storage.setItem(CHUNK_RELOAD_KEY, String(now));
    return true;
  } catch {
    return false;
  }
}

export function safeSessionStorage(): ReloadStorage | null {
  if (typeof window === "undefined") return null;
  try {
    const s = window.sessionStorage;
    const probe = "__pojun_probe__";
    s.setItem(probe, "1");
    s.removeItem(probe);
    return s;
  } catch {
    return null;
  }
}

export function triggerChunkReload(): boolean {
  if (typeof window === "undefined") return false;
  if (!requestChunkReload(safeSessionStorage())) return false;
  window.location.reload();
  return true;
}

// installChunkErrorRecovery 安装全局监听，覆盖 error.tsx 接不住的懒加载错误。
// 返回清理函数；重复调用由调用方（模块级标志）保证只装一次。
export function installChunkErrorRecovery(): () => void {
  if (typeof window === "undefined") return () => {};
  const onError = (event: ErrorEvent) => {
    const target = event.target as HTMLScriptElement | null;
    if (isChunkLoadError(event.error) || isChunkLoadMessage(undefined, event.message)) {
      triggerChunkReload();
      return;
    }
    // 脚本标签 onerror 的 ErrorEvent.message 常为空，看 src 是否指向 _next/static。
    if (target && target.tagName === "SCRIPT" && target.src.includes("/_next/static/")) {
      triggerChunkReload();
    }
  };
  const onRejection = (event: PromiseRejectionEvent) => {
    if (isChunkLoadError(event.reason)) triggerChunkReload();
  };
  window.addEventListener("error", onError, true);
  window.addEventListener("unhandledrejection", onRejection);
  return () => {
    window.removeEventListener("error", onError, true);
    window.removeEventListener("unhandledrejection", onRejection);
  };
}

// 启动期内联脚本（layout <head> 注入）：在 React hydration 之前先兜住 chunk 错误。
// 与上面的 TS 实现保持同一冷却键与判定字符串；内联脚本无法 import 模块。
export const CHUNK_RECOVERY_BOOT_SCRIPT = `(function(){try{var KEY=${JSON.stringify(CHUNK_RELOAD_KEY)};var COOLDOWN=${CHUNK_RELOAD_COOLDOWN_MS};function isChunk(n,m){return n==="ChunkLoadError"||/Loading (CSS )?chunk [\\w.-]+ failed|Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed/i.test(m||"");}var reloaded=false;function attempt(){if(reloaded)return;try{var s=window.sessionStorage;var last=Number(s.getItem(KEY)||"0");if(last>0&&Date.now()-last<COOLDOWN)return;var probe="__pojun_probe__";s.setItem(probe,"1");s.removeItem(probe);s.setItem(KEY,String(Date.now()));reloaded=true;window.location.reload();}catch(e){}}window.addEventListener("error",function(e){var t=e&&e.target;if(isChunk(e&&e.error&&e.error.name,e&&e.error&&e.error.message)||isChunk(null,e&&e.message)||(t&&t.tagName==="SCRIPT"&&t.src&&t.src.indexOf("/_next/static/")>=0))attempt();},true);window.addEventListener("unhandledrejection",function(e){var r=e&&e.reason;if(isChunk(r&&r.name,r&&r.message))attempt();});}catch(e){}})();`;
