import assert from "node:assert/strict";
import test from "node:test";
import {
  CHUNK_RELOAD_COOLDOWN_MS,
  CHUNK_RELOAD_KEY,
  isChunkLoadError,
  isChunkLoadMessage,
  requestChunkReload,
} from "./chunk-recovery.ts";

function fakeStorage() {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, String(v)),
  };
}

test("识别 ChunkLoadError 与常见懒加载错误文案", () => {
  assert.equal(isChunkLoadError({ name: "ChunkLoadError", message: "Loading chunk 382 failed." }), true);
  assert.equal(isChunkLoadError(new Error("Loading chunk 382 failed.\n(error: https://x/_next/static/chunks/382.js)")), true);
  assert.equal(isChunkLoadError(new Error("Failed to fetch dynamically imported module: https://x/a.js")), true);
  assert.equal(isChunkLoadError(new Error("Loading CSS chunk 12 failed.")), true);
  assert.equal(isChunkLoadError(new Error("普通渲染错误")), false);
  assert.equal(isChunkLoadError(null), false);
  assert.equal(isChunkLoadMessage("ChunkLoadError", ""), true);
});

test("自动刷新写入冷却时间，冷却期内不重复", () => {
  const st = fakeStorage();
  const t0 = 1_000_000;
  assert.equal(requestChunkReload(st, t0), true);
  assert.equal(st.getItem(CHUNK_RELOAD_KEY), String(t0));
  assert.equal(requestChunkReload(st, t0 + 1000), false);
  assert.equal(requestChunkReload(st, t0 + CHUNK_RELOAD_COOLDOWN_MS - 1), false);
  assert.equal(requestChunkReload(st, t0 + CHUNK_RELOAD_COOLDOWN_MS), true);
});

test("存储不可用时 fail-closed（不自动刷新，交给手动按钮）", () => {
  assert.equal(requestChunkReload(null, 1), false);
  const broken = {
    getItem: () => {
      throw new Error("blocked");
    },
    setItem: () => {
      throw new Error("blocked");
    },
  };
  assert.equal(requestChunkReload(broken, 1), false);
});
