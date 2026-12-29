// 隐藏 WebView 与原生壳之间的请求/回包桥。只允许 JSON 可序列化参数与返回值。
import { FaultError } from "./errors.js";

export function createBrowserPoster(globalObj = globalThis) {
  return (envelope) => {
    const handler = globalObj.webkit?.messageHandlers?.aicMobileHost;
    if (handler) {
      handler.postMessage(envelope);
      return;
    }
    if (globalObj.aicMobileHostBridge && typeof globalObj.aicMobileHostBridge.post === "function") {
      globalObj.aicMobileHostBridge.post(JSON.stringify(envelope));
      return;
    }
    throw new FaultError("unavailable", "native host bridge is unavailable in this WebView");
  };
}

export class NativeBridge {
  constructor({ poster, defaultTimeoutMs = 60000, onStatus, onLog } = {}) {
    this.poster = poster || createBrowserPoster();
    this.defaultTimeoutMs = defaultTimeoutMs;
    this.onStatus = onStatus || (() => {});
    this.onLog = onLog || (() => {});
    this.pending = new Map();
    this.seq = 0;
    this.closed = false;
  }

  invoke(method, params = {}, options = {}) {
    if (this.closed) return Promise.reject(new FaultError("cancelled", "native bridge is closed"));
    const id = `c_${++this.seq}_${Date.now().toString(36)}`;
    const timeoutMs = Math.max(500, Number(options.timeoutMs || this.defaultTimeoutMs));
    const signal = options.signal;
    return new Promise((resolve, reject) => {
      const entry = { resolve, reject, timer: null, onAbort: null };
      entry.timer = setTimeout(() => {
        this.pending.delete(id);
        signal?.removeEventListener("abort", entry.onAbort);
        reject(new FaultError("deadline_exceeded", `native ${method} timed out`));
      }, timeoutMs);
      entry.onAbort = () => {
        if (!this.pending.has(id)) return;
        this.pending.delete(id);
        clearTimeout(entry.timer);
        reject(new FaultError("cancelled", `native ${method} cancelled`));
      };
      this.pending.set(id, entry);
      if (signal) {
        if (signal.aborted) { entry.onAbort(); return; }
        signal.addEventListener("abort", entry.onAbort, { once: true });
      }
      try {
        this.poster({ type: "invoke", id, method, params: params ?? {} });
      } catch (err) {
        clearTimeout(entry.timer);
        this.pending.delete(id);
        signal?.removeEventListener("abort", entry.onAbort);
        reject(err instanceof FaultError ? err : new FaultError("unavailable", String(err?.message || err)));
      }
    });
  }

  // 处理来自原生 __aicMobileHostReceive 的消息；返回是否消费。
  receive(raw) {
    let msg = raw;
    if (typeof msg === "string") {
      try { msg = JSON.parse(msg); } catch { return false; }
    }
    if (!msg || typeof msg !== "object") return false;
    if (msg.type === "reply" && typeof msg.id === "string") {
      const entry = this.pending.get(msg.id);
      if (!entry) return true; // 迟到回复：请求已超时/取消，安全丢弃
      this.pending.delete(msg.id);
      clearTimeout(entry.timer);
      // signal 引用不在 entry 上单独解绑影响极小（abort once 后由 GC 回收）
      if (msg.ok) entry.resolve(msg.result);
      else {
        const err = new FaultError(msg.error?.code || "internal", msg.error?.message || "native call failed");
        entry.reject(err);
      }
      return true;
    }
    if (msg.type === "status") {
      this.onStatus(msg.status || {});
      return true;
    }
    return false;
  }

  close(message = "native bridge closed") {
    if (this.closed) return;
    this.closed = true;
    for (const [id, entry] of this.pending) {
      clearTimeout(entry.timer);
      entry.reject(new FaultError("cancelled", message));
      this.pending.delete(id);
    }
  }
}
