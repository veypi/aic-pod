// 打包进 mobile-host.html 的入口：把 MobileHostClient 挂到 window.aicMobileHost。
import { MobileHostClient } from "./host-client.js";
import { NativeBridge } from "./native-bridge.js";

const root = globalThis;
let current = null;
let nativeBridge = null;
let lastStatus = { state: "idle", online: false, exec_lang: "js" };

function postStatusToNative(status) {
  lastStatus = status;
  try {
    nativeBridge?.poster({ type: "status", status });
  } catch {
    // 原生桥尚未注入时静默只保留本地 lastStatus。
  }
}

const api = {
  // 立即返回 "ok"，后台异步启动；原生侧负责日志与观察 status 消息。
  start(configJSON) {
    try {
      if (current) void current.stop();
      if (nativeBridge) nativeBridge.close("replaced by new runtime start");
      nativeBridge = new NativeBridge();
      const bridgeForClient = nativeBridge;
      const config = typeof configJSON === "string" ? JSON.parse(configJSON) : configJSON;
      const client = new MobileHostClient({
        bridge: bridgeForClient,
        onStatus: postStatusToNative,
        log: (line) => { try { root.console?.log("[aic-mobile-host]", line); } catch {} },
      });
      current = client;
      void client.start(config).catch((err) => {
        postStatusToNative({ ...lastStatus, state: "error", online: false, last_error: String(err?.message || err) });
      });
      return "ok";
    } catch (err) {
      postStatusToNative({ ...lastStatus, state: "error", online: false, last_error: String(err?.message || err) });
      return "error: " + String(err?.message || err);
    }
  },
  stop() {
    if (nativeBridge) nativeBridge.close("host runtime stopped");
    if (current) { void current.stop(); current = null; }
    lastStatus = { state: "offline", online: false, exec_lang: "js" };
    return "ok";
  },
  tick() {
    if (current) current.tick();
    return "ok";
  },
  bridgeInvoke(callId, method, paramsJSON) {
    void (async () => {
      let ok = true;
      let result = {};
      let error = "";
      try {
        const params = typeof paramsJSON === "string" ? JSON.parse(paramsJSON || "{}") : (paramsJSON || {});
        if (!current) throw new Error("mobile host is not running");
        if (method === "host_status") result = current.bridgeStatus();
        else if (method === "host_sub") result = await current.bridgeSub(String(params.sub_id || ""), String(params.suffix || ""));
        else if (method === "host_unsub") result = await current.bridgeUnsub(String(params.sub_id || ""));
        else if (method === "host_pub") result = await current.bridgePub(String(params.suffix || ""), String(params.data || ""));
        else if (method === "host_request") result = await current.bridgeRequest(String(params.suffix || ""), String(params.data || ""), Number(params.timeout_ms || 0));
        else throw new Error("unsupported host bridge method: " + method);
      } catch (err) {
        ok = false;
        error = String(err?.message || err);
      }
      try {
        nativeBridge?.poster({
          type: "invoke",
          id: "hb_res_" + String(callId),
          method: "host_bridge_result",
          params: { call_id: String(callId), ok, result, error },
        });
      } catch { /* native bridge gone */ }
    })();
    return "ok";
  },
  statusJSON() {
    const s = current ? current.status() : lastStatus;
    return JSON.stringify({ ...lastStatus, ...s });
  },
};

root.aicMobileHost = api;
root.__aicMobileHostReceive = (envelope) => {
  if (typeof envelope === "string") {
    try { envelope = JSON.parse(envelope); } catch { return false; }
  }
  if (!envelope || typeof envelope !== "object") return false;
  if (envelope.type === "stop") {
    api.stop();
    return true;
  }
  return nativeBridge ? nativeBridge.receive(envelope) : false;
};

root.__aicMobileHostReady = true;
