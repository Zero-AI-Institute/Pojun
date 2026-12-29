"use client";

import * as React from "react";

import { installChunkErrorRecovery } from "@/lib/chunk-recovery";

import { CHUNK_RECOVERY_BOOT_SCRIPT } from "@/lib/chunk-recovery";

// 客户端全局 chunk 错误监听（app/error.tsx 只覆盖渲染边界，覆盖不到
// unhandledrejection 与资源标签 onerror）。布局挂载一次即可。
export function ChunkErrorRecovery() {
  React.useEffect(() => installChunkErrorRecovery(), []);
  return null;
}

// 服务端渲染进 <head> 的内联脚本：在 hydration 之前先兜住启动期 chunk 失败。
export function ChunkRecoveryBootScript() {
  return <script dangerouslySetInnerHTML={{ __html: CHUNK_RECOVERY_BOOT_SCRIPT }} />;
}
