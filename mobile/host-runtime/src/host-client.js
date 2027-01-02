// 移动端 JS Host 客户端：与壳同生命周期（由壳启动/停止/tick），实现 AIC 工具信封 + caps v2 + presence。
// 脚本解释器为 QuickJS WASM 沙箱（exec_lang = "js"），不跑 vsh、不跑系统命令。
import { wsconnect as defaultWsConnect } from "@nats-io/nats-core";
import {
  TOOL_PROTOCOL, ActionExec, ActionFS, ActionCancel,
  parseDeviceCredential, capsSubject, presenceSubject, natsSubject,
  decodeEnvelopeBytes, natsVerify, natsRelayVerify, replyOK, replyError, connectClientName, isProtocolUpgradeRequired,
  CONNECT_PROTOCOL_VERSION, protocolVersionAtLeast, isProtocolVersionLabel,
} from "./protocol.js";
import { deriveKTool } from "./crypto.js";
import { FaultError, asFault, fsFault } from "./errors.js";
import { JSScriptSandbox } from "./sandbox.js";
import { TextFS } from "./fs-text.js";
import { TypedFS } from "./fs-typed.js";

const PRESENCE_INTERVAL_MS = 15000;
const CLOCK_SYNC_INTERVAL_MS = 30 * 60 * 1000;
const MAX_NONCE_CACHE = 10000;

export function resolveNatsUrl(serverOrigin) {
  const u = new URL(serverOrigin);
  const proto = (u.protocol === "http:" || u.protocol === "ws:") ? "ws:" : "wss:";
  const prefix = u.pathname.replace(/\/+$/, "");
  return `${proto}//${u.host}${prefix}/api/link`;
}

function normalizeVersion(v) {
  let s = String(v || "0.1.0").trim().replace(/^v/, "");
  const parts = s.split(".").map((x) => parseInt(x, 10) || 0);
  while (parts.length < 3) parts.push(0);
  return `v${parts.slice(0, 3).join(".")}`;
}

function cleanOrigin(s) {
  return String(s || "").trim().replace(/\/+$/, "");
}

function isCredentialFailure(value) {
  const detail = String(value || "").toLowerCase();
  return detail.includes("authorization") || detail.includes("authentication") ||
    detail.includes("invalid credential") || detail.includes("expired") || detail.includes("unauthorized");
}

const validBridgeTokenList = (suffix, allowWild) => {
  if (typeof suffix !== "string" || !suffix || suffix.length > 512 || suffix !== suffix.trim()) return false;
  if (suffix.startsWith(".") || suffix.endsWith(".") || suffix.includes("..")) return false;
  if (suffix.includes("tools.req") || suffix === "hup" || suffix.startsWith("hup.") || suffix.includes(".hup.")) return false;
  const parts = suffix.split(".");
  for (const part of parts) {
    if (!part) return false;
    if (part === "*") {
      if (!allowWild) return false;
      continue;
    }
    for (const ch of part) {
      const ok = (ch >= "a" && ch <= "z") || (ch >= "A" && ch <= "Z") || (ch >= "0" && ch <= "9") || ch === "_" || ch === "-";
      if (!ok) return false;
    }
  }
  return true;
};

// 与 host JWT Sub.Allow 对齐：只放行 s./aigc. 通知流与自身精确 rtc.in，不支持 > 多级通配。
const validHostBridgeSubSuffix = (suffix, selfHostID) => {
  if (!validBridgeTokenList(suffix, true)) return false;
  if (suffix.startsWith("s.") || suffix.startsWith("aigc.")) return true;
  return !!selfHostID && suffix === `hdn.${selfHostID}.rtc.in`;
};

// 与 host JWT Pub.Allow 对齐：只放行 hdn.{targetHostID}.rtc.in 信令发布。
const validHostBridgePubSuffix = (suffix) => {
  if (!validBridgeTokenList(suffix, false)) return false;
  const parts = suffix.split(".");
  return parts.length === 4 && parts[0] === "hdn" && parts[1] !== "" && parts[2] === "rtc" && parts[3] === "in";
};

const validBridgeOwner = (owner) =>
  typeof owner === "string" && owner.length > 0 && owner.length <= 128 && owner.trim() === owner;

export class MobileHostClient {
  constructor(options) {
    // options: { bridge, connectFn, onStatus, log, fsEnabled }
    this.bridge = options.bridge;
    this.connectFn = options.connectFn || defaultWsConnect;
    this.onStatus = options.onStatus || (() => {});
    this.log = options.log || (() => {});
    this.fsEnabled = options.fsEnabled !== false;
    this.nc = null;
    this.sub = null;
    this.connected = false;
    this.connecting = null;
    this.connectTimer = null;
    this.retryMs = 2000;
    this.nextConnectAt = 0;
    this.stopped = false;
    this.identity = null;
    this.kTool = "";
    this.config = null;
    this.clockOffsetMs = 0;
    this.lastPresenceAt = 0;
    this.lastClockSync = 0;
    this.nonces = new Map();
    this.activeRuns = new Map();
    this.bridgeSubs = new Map(); // subId -> {suffix, sub, token}
    this.bridgeOwner = ""; // 当前桥订阅归属的页面代次（新 owner 订阅时接管清理上一代）
    this.sandboxFactory = options.sandboxFactory || ((cfg) => new JSScriptSandbox(cfg));
  }

  async start(config) {
    await this.stop();
    this.stopped = false;
    this.upgradeRequired = false;
    this.config = this.#normalizeConfig(config);
    this.identity = parseDeviceCredential(this.config.credential);
    this.kTool = await deriveKTool(this.identity.secret, this.identity.hostID);
    const nativeFS = (method, params) => this.bridge.invoke(method, params);
    this.textFS = new TextFS(nativeFS, { workdir: "/" });
    this.typedFS = new TypedFS(nativeFS, { workdir: "/" });
    this.retryMs = 2000;
    this.nextConnectAt = 0;
    this.#emitStatus("starting");
    this.#startTimers();
    await this.ensureConnected();
  }

  #normalizeConfig(raw) {
    if (!raw || typeof raw !== "object") throw new FaultError("invalid_argument", "config object required");
    const serverOrigin = cleanOrigin(raw.serverOrigin);
    if (!/^https?:\/\//.test(serverOrigin)) throw new FaultError("invalid_argument", "serverOrigin must be http(s)");
    const deviceType = raw.deviceType === "harmonyos" ? "harmonyos" : raw.deviceType === "ios" ? "ios" : "";
    if (!deviceType) throw new FaultError("invalid_argument", "deviceType must be ios or harmonyos");
    return {
      serverOrigin,
      credential: String(raw.credential || ""),
      deviceType,
      deviceName: String(raw.deviceName || raw.hostname || deviceType),
      hostname: String(raw.hostname || raw.deviceName || deviceType),
      version: normalizeVersion(raw.version),
      numCpu: Math.max(1, Number(raw.numCpu) || 8),
      arch: String(raw.arch || "arm64"),
    };
  }

  #startTimers() {
    if (this.timer) clearInterval(this.timer);
    // JS interval 是前台兜底；原生侧也每 15s 调 window.aicMobileHost.tick() 防隐藏节流。
    this.timer = setInterval(() => { try { this.tick(); } catch { /* noop */ } }, PRESENCE_INTERVAL_MS);
    if (this.timer.unref) this.timer.unref();
  }

  async ensureConnected() {
    if (this.stopped || this.upgradeRequired || (this.connected && this.nc && !this.nc.isClosed())) return;
    if (this.connecting) return this.connecting;
    const task = this.#connectOnce();
    this.connecting = task;
    try {
      await task;
    } catch (err) {
      // 协议版本过低被拒是终态：NATS 会把自定义拒因抹成 Authorization Violation，
      // 因此鉴权类失败时再查一次公开 /api/link/protocol 比对服务端最低版本；确认过旧则
      // 不重试，报明确升级客户端提示，由用户升级 App。
      const message = String(err?.message || err);
      let upgradeDetail = isProtocolUpgradeRequired(message) ? message : "";
      if (!upgradeDetail && isCredentialFailure(message)) {
        const minVer = await this.#fetchServerMinProtocol();
        if (minVer && !protocolVersionAtLeast(CONNECT_PROTOCOL_VERSION, minVer)) {
          upgradeDetail = `服务端要求协议 >= ${minVer}，当前客户端协议为 ${CONNECT_PROTOCOL_VERSION}`;
        }
      }
      if (upgradeDetail) {
        this.upgradeRequired = true;
        if (this.connectTimer) { clearTimeout(this.connectTimer); this.connectTimer = null; }
        this.#emitStatus("error", "客户端协议版本过旧，请升级客户端（" + upgradeDetail + "）");
        return;
      }
      // 所有运行期连接失败只在这里进入恢复状态机。调用方的定时器/tick 可以
      // 安全忽略返回，但不会丢掉最后一次失败或下一次退避。
      if (!this.stopped) {
        const message = String(err?.message || err);
        this.#emitStatus("error", message);
        this.#scheduleRetry(message);
      }
    } finally {
      if (this.connecting === task) this.connecting = null;
    }
  }

  async #fetchServerMinProtocol() {
    const base = String(this.config?.serverOrigin || "").replace(/\/+$/, "");
    if (!base || typeof fetch !== "function") return null;
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), 5000);
    try {
      const resp = await fetch(base + "/api/link/protocol", { signal: ctrl.signal, cache: "no-store" });
      if (!resp.ok) return null;
      const body = await resp.json();
      return isProtocolVersionLabel(body?.min_protocol_version) ? body.min_protocol_version : null;
    } catch {
      return null;
    } finally {
      clearTimeout(timer);
    }
  }

  #scheduleRetry(reason) {
    if (this.stopped) return;
    const delay = this.retryMs;
    this.retryMs = Math.min(30000, Math.round(this.retryMs * 1.8));
    this.nextConnectAt = Date.now() + delay;
    if (this.connectTimer) clearTimeout(this.connectTimer);
    this.connectTimer = setTimeout(() => {
      this.connectTimer = null;
      if (!this.stopped) void this.ensureConnected().catch(() => {});
    }, delay);
    if (this.connectTimer.unref) this.connectTimer.unref();
    this.#emitStatus("retrying", reason);
  }

  async #connectOnce() {
    const cfg = this.config;
    const id = this.identity;
    const now = Date.now();
    if (now < this.nextConnectAt && this.retryMs > 2000) {
      return;
    }
    const natsUrl = resolveNatsUrl(cfg.serverOrigin);
    this.#emitStatus("connecting");
    await this.syncClock();
    const nc = await this.connectFn({
      servers: [natsUrl],
      token: id.authToken,
      timeout: 10000,
      reconnect: false,
      name: connectClientName(id.hostID),
    });
    if (this.stopped) { try { nc.close(); } catch {} return; }

    // 每次连上即重建订阅，代次内单次发布 caps；closed 回调只接管仍指向当前 nc 的连接。
    const sub = nc.subscribe(natsSubject(id.uid, id.hostID), {
      queue: id.hostID,
      callback: (err, msg) => {
        if (err) { this.log("host inbox error: " + String(err?.message || err)); return; }
        void this.#handleMsg(nc, msg);
      },
    });

    this.nc = nc;
    this.sub = sub;
    this.connected = true;
    this.#resubscribeBridgeSubs(nc);
    this.retryMs = 2000;
    this.nextConnectAt = 0;
    if (this.connectTimer) { clearTimeout(this.connectTimer); this.connectTimer = null; }
    this.#publishCaps(nc);
    await this.#publishPresence(nc);
    void nc.closed().then(() => {
      if (this.nc !== nc) return;
      this.nc = null;
      this.sub = null;
      this.connected = false;
      this.#markBridgeSubsDetached();
      this.#pushBridgeEvent({ type: "state", state: "disconnected" });
      if (!this.stopped && !this.upgradeRequired) this.#scheduleRetry("nats connection closed");
    });
    this.#emitStatus("online");
    this.#pushBridgeEvent({ type: "state", state: "connected" });
    this.log(`mobile host online: ${id.hostID} (${cfg.deviceType})`);
  }

  tick() {
    if (this.stopped || this.upgradeRequired) return "ok";
    const now = Date.now();
    if (!this.connected || !this.nc || this.nc.isClosed()) {
      if (now >= this.nextConnectAt && !this.connecting) {
        void this.ensureConnected().catch(() => {});
      }
      return "ok";
    }
    if (now - this.lastPresenceAt >= PRESENCE_INTERVAL_MS) {
      void this.#publishPresence(this.nc);
      this.#pruneNonces(now);
    }
    if (now - this.lastClockSync >= CLOCK_SYNC_INTERVAL_MS) {
      void this.syncClock();
    }
    return "ok";
  }

  async syncClock() {
    if (!this.bridge) return;
    try {
      const t0 = Date.now();
      const res = await this.bridge.invoke("server_time", {}, { timeoutMs: 8000 });
      const t1 = Date.now();
      const serverMs = Number(res?.server_ms);
      if (Number.isFinite(serverMs) && serverMs > 0) {
        this.clockOffsetMs = serverMs - Math.round((t0 + t1) / 2);
        this.lastClockSync = t1;
      }
    } catch {
      // 与 pod 一致：对时失败保留旧偏移或系统时间，不阻断连接（窗口本身有 2min 容差）。
    }
  }

  #publishCaps(nc) {
    const id = this.identity;
    const cfg = this.config;
    const actions = ["read", "write", "edit", "ls", "rg"];
    const caps = {
      tool_protocols: [TOOL_PROTOCOL],
      host_id: id.hostID,
      credential_ver: id.credVer,
      client_version: cfg.version,
      device_type: cfg.deviceType,
      hostname: cfg.hostname,
      device_info: { os: cfg.deviceType, arch: cfg.arch, num_cpu: cfg.numCpu },
      exec_lang: "js",
      ui_bridge: cfg.uiBridge !== false,
      fs: { actions: this.fsEnabled ? actions : [] },
    };
    nc.publish(capsSubject(id.uid, id.hostID, id.credVer), JSON.stringify(caps));
  }

  async #publishPresence(nc) {
    this.lastPresenceAt = Date.now();
    const id = this.identity;
    const payload = {
      host_id: id.hostID,
      credential_ver: id.credVer,
      running: 1,
      sent_at: new Date(Date.now() + this.clockOffsetMs).toISOString(),
    };
    // 附属状态只取原生 Relay 表真实通道；查询失败或无附属时不阻塞自身心跳。
    try {
      const attached = await this.bridge.invoke("nearby_attached", {}, { timeoutMs: 3000 });
      if (Array.isArray(attached)) {
        const items = attached
          .filter((item) => item && typeof item.host_id === "string" && item.host_id && item.host_id !== id.hostID)
          .map((item) => ({
            host_id: item.host_id,
            state: typeof item.state === "string" && item.state ? item.state : "ready",
            caps: item.caps && typeof item.caps === "object" ? item.caps : {},
          }));
        if (items.length > 0) payload.attached = items;
      }
    } catch {
      // 不支持 Nearby/Relay 的壳（如 Harmony）照常发送自身 presence。
    }
    if (this.stopped || this.nc !== nc || nc.isClosed()) return;
    nc.publish(presenceSubject(id.uid, id.hostID, id.credVer), JSON.stringify(payload));
  }

  #pruneNonces(localNow) {
    for (const [nonce, exp] of this.nonces) {
      if (exp <= localNow) this.nonces.delete(nonce);
    }
    while (this.nonces.size > MAX_NONCE_CACHE) {
      const oldest = this.nonces.keys().next().value;
      this.nonces.delete(oldest);
    }
  }

  async #handleMsg(nc, msg) {
    const reply = (payloadObj) => {
      if (!msg.reply) return;
      try { msg.respond(JSON.stringify(payloadObj)); } catch (err) {
        try { nc.publish(msg.reply, JSON.stringify(payloadObj)); } catch { /* connection gone */ }
      }
    };
    let env;
    try {
      env = decodeEnvelopeBytes(msg.string());
    } catch (err) {
      reply(replyError("", asFault(err, "invalid_argument")));
      return;
    }
    const reqID = env.request?.request_id || "";
    const subject = msg.subject;
    const platformNow = Date.now() + this.clockOffsetMs;
    try {
      if (env.relay_host_id) {
        await natsRelayVerify(this.kTool, this.identity.hostID, subject, env, platformNow);
      } else {
        await natsVerify(this.kTool, this.identity.hostID, subject, env, platformNow);
      }
      if (env.caller !== this.identity.uid) {
        throw new FaultError("permission_denied", "Caller does not own this device");
      }
    } catch (err) {
      reply(replyError(reqID, asFault(err, "unauthorized")));
      return;
    }

    const localNow = Date.now();
    this.#pruneNonces(localNow);
    const nonceKey = "tools:" + env.nonce;
    if (this.nonces.has(nonceKey)) {
      reply(replyError(reqID, { code: "unauthorized", message: "Duplicate nonce" }));
      return;
    }
    const deadlineLocal = localNow + Math.max(0, env.deadline_ms - platformNow);
    this.nonces.set(nonceKey, Math.max(localNow + 30000, deadlineLocal));

    if (env.relay_host_id) {
      try {
        const response = await this.bridge.invoke("nearby_relay", { envelope: env }, {
          timeoutMs: Math.max(500, deadlineLocal - localNow),
        });
        if (!response || response.protocol !== TOOL_PROTOCOL || response.request_id !== reqID) {
          throw new FaultError("internal", "Nearby relay returned an invalid response identity");
        }
        reply(response);
      } catch (err) {
        reply(replyError(reqID, asFault(err, "internal")));
      }
      return;
    }

    const r = env.request;
    const scope = env.scope || "";
    const origin = env.origin || "";
    try {
      if (scope === "fs" && r.action !== ActionFS) {
        throw new FaultError("permission_denied", "File proxy only permits fs");
      }
      if (r.action === ActionExec) {
        const out = await this.#runExec(r, { uid: env.caller, origin, agentId: env.agent_id || "", grantApproved: !!env.grant_approved, deadlineLocal });
        reply(replyOK(reqID, out));
      } else if (r.action === ActionFS) {
        const result = await this.#runFS(r.fs);
        reply(replyOK(reqID, result));
      } else if (r.action === ActionCancel) {
        const result = this.#cancelRun(r.cancel_id, env.caller, origin);
        reply(replyOK(reqID, result));
      } else {
        throw new FaultError("unsupported", "Unknown transport action");
      }
    } catch (err) {
      reply(replyError(reqID, asFault(err, "internal")));
    }
  }

  async #runExec(r, caller) {
    const p = r.exec;
    if (p.nosandbox) {
      throw new FaultError("permission_denied", "nosandbox is not supported on JS script hosts");
    }
    if (this.activeRuns.size >= 8) {
      throw new FaultError("overloaded", "Too many concurrent script executions on mobile host");
    }
    const localRemaining = caller.deadlineLocal - Date.now();
    if (localRemaining <= 0) throw new FaultError("deadline_exceeded", "Call deadline already elapsed before execution");
    const requested = p.wait_ms > 0 ? p.wait_ms : localRemaining;
    const budget = Math.max(200, Math.min(requested, localRemaining));

    const bridgeCall = (method, params) => this.bridge.invoke(method, params, { timeoutMs: budget });
    const sandbox = this.sandboxFactory({
      bridgeCall,
      identity: { userId: caller.uid, sessionId: caller.origin, agentId: caller.agentId || "", stdin: p.stdin || "" },
      timeoutMs: budget,
    });
    this.activeRuns.set(r.request_id, { sandbox, uid: caller.uid, origin: caller.origin });
    try {
      return await sandbox.run(p.script);
    } catch (err) {
      if (err instanceof FaultError && err.code === "deadline_exceeded") {
        // 前台超时按 exit 124 返回普通工具结果（脚本副作用不回滚，模型可直接处理输出）。
        return { content: err.message, attrs: { exit_code: "124" } };
      }
      throw err;
    } finally {
      if (this.activeRuns.get(r.request_id)?.sandbox === sandbox) this.activeRuns.delete(r.request_id);
    }
  }

  async #runFS(f) {
    if (!this.fsEnabled) throw fsFault("unsupported", "mobile fs capability is disabled");
    if (f.method !== "text") {
      return await this.typedFS.run(f.method, f.args);
    }
    const res = await this.textFS.run(f.action, f.args);
    const attrs = {};
    for (const [k, v] of Object.entries(res.attrs || {})) attrs[k] = String(v);
    return Object.keys(attrs).length ? { content: String(res.content ?? ""), attrs } : { content: String(res.content ?? "") };
  }

  // ---- 宿主通知桥（供同壳工作区 WebView 经原生 aicHost.call 调用） ----
  // 只操作 host 自己的 nc 连接，网页不建任何 NATS 连接；suffix 拼 host 自身 uid 前缀。

  bridgeStatus() {
    return { connected: !!(this.connected && this.nc && !this.nc.isClosed()), host_id: this.identity?.hostID || "" };
  }

  async bridgeSub(subId, suffix, owner) {
    if (typeof subId !== "string" || !subId || subId.length > 128 || subId.trim() !== subId || !validBridgeOwner(owner)) {
      throw new FaultError("invalid_argument", "invalid bridge sub_id or owner");
    }
    if (!validHostBridgeSubSuffix(suffix, this.identity?.hostID || "")) {
      throw new FaultError("invalid_argument", "invalid bridge suffix");
    }
    const nc = this.nc;
    if (!nc || !this.connected || nc.isClosed()) throw new FaultError("unavailable", "host NATS is not connected");
    if (this.bridgeOwner !== owner) {
      // 页面代次接管：整体回收上一代页面的桥订阅，不依赖旧页面卸载时的异步退订。
      for (const id of [...this.bridgeSubs.keys()]) this.#unsubBridgeHandle(id);
      this.bridgeSubs.clear();
      this.bridgeOwner = owner;
    }
    this.#unsubBridgeHandle(subId);
    const token = {};
    const entry = { suffix, token, sub: null };
    entry.sub = this.#bridgeSubOn(nc, subId, suffix, token);
    this.bridgeSubs.set(subId, entry);
    // 确认 SUB 到达服务端后再回成功，页面收到 sub_ready 时订阅已生效。
    // flush 失败时回滚本次订阅（本地退订 + 按 token 删 map 项），避免页面认为失败却仍收到推送；
    // owner 代次接管已生效，保留新 owner 不复活上一代订阅。
    try {
      if (typeof nc.flush === "function") await nc.flush();
    } catch (err) {
      try { entry.sub?.unsubscribe(); } catch { /* best effort */ }
      if (this.bridgeSubs.get(subId)?.token === token) this.bridgeSubs.delete(subId);
      throw err;
    }
    return { ok: true };
  }

  async bridgeUnsub(subId, owner) {
    // 旧页面代次迟到的退订不得误删新代次刚建立的订阅。
    if (this.bridgeOwner !== owner) return { ok: true };
    this.#unsubBridgeHandle(subId);
    this.bridgeSubs.delete(subId);
    return { ok: true };
  }

  async bridgePub(suffix, data) {
    if (!validHostBridgePubSuffix(suffix)) throw new FaultError("invalid_argument", "invalid bridge suffix");
    if (!this.nc || !this.connected || this.nc.isClosed()) throw new FaultError("unavailable", "host NATS is not connected");
    this.nc.publish(`u.${this.identity.uid}.${suffix}`, String(data ?? ""));
    return { ok: true };
  }

  #bridgeSubOn(nc, subId, suffix, token) {
    const full = `u.${this.identity.uid}.${suffix}`;
    return nc.subscribe(full, {
      callback: (err, msg) => {
        if (err || this.bridgeSubs.get(subId)?.token !== token) return;
        const data = typeof msg.string === "function" ? msg.string() : new TextDecoder().decode(msg.data);
        this.#pushBridgeEvent({ type: "msg", sub_id: subId, subject: msg.subject, data });
      },
    });
  }

  #unsubBridgeHandle(subId) {
    const entry = this.bridgeSubs.get(subId);
    if (entry?.sub) {
      try { entry.sub.unsubscribe(); } catch { /* best effort */ }
      entry.sub = null;
    }
  }

  #markBridgeSubsDetached() {
    for (const entry of this.bridgeSubs.values()) entry.sub = null;
  }

  #resubscribeBridgeSubs(nc) {
    for (const [subId, entry] of this.bridgeSubs) {
      if (entry.sub) { try { entry.sub.unsubscribe(); } catch { /* ignore */ } }
      const token = {};
      entry.token = token;
      try { entry.sub = this.#bridgeSubOn(nc, subId, entry.suffix, token); }
      catch { entry.sub = null; }
    }
  }

  #pushBridgeEvent(payload) {
    if (!this.bridge?.invoke) return;
    try { void this.bridge.invoke("host_bridge_event", { payload }, { timeoutMs: 10000 }).catch(() => {}); }
    catch { /* native bridge unavailable */ }
  }

  #cancelRun(cancelID, uid, origin) {
    const run = this.activeRuns.get(cancelID);
    if (!run || run.uid !== uid || run.origin !== origin) {
      throw new FaultError("not_found", "No active execution");
    }
    run.sandbox.abort("cancelled");
    return { cancel_requested: true };
  }

  async stop() {
    this.stopped = true;
    this.connected = false;
    if (this.timer) { clearInterval(this.timer); this.timer = null; }
    if (this.connectTimer) { clearTimeout(this.connectTimer); this.connectTimer = null; }
    for (const run of this.activeRuns.values()) {
      try { run.sandbox.abort("cancelled"); } catch { /* best effort */ }
    }
    for (const id of [...this.bridgeSubs.keys()]) {
      this.#unsubBridgeHandle(id);
    }
    this.bridgeSubs.clear();
    this.bridgeOwner = "";
    if (this.nc) this.#pushBridgeEvent({ type: "state", state: "disconnected" });
    const sub = this.sub, nc = this.nc;
    this.sub = null;
    this.nc = null;
    try { sub?.unsubscribe(); } catch { /* best effort */ }
    if (nc) { try { await nc.close(); } catch { try { nc.close(); } catch {} } }
    this.#emitStatus("offline");
  }

  status() {
    return {
      state: this.connected ? "online" : (this.stopped ? "stopped" : "connecting"),
      host_id: this.identity?.hostID || "",
      online: this.connected && !!this.nc && !this.nc.isClosed(),
      exec_lang: "js",
      active_runs: this.activeRuns.size,
      upgrade_required: this.upgradeRequired,
    };
  }

  #emitStatus(state, lastError) {
    const s = this.status();
    s.state = state;
    if (lastError) {
      s.last_error = String(lastError);
      s.credential_invalid = isCredentialFailure(lastError);
    }
    this.onStatus(s);
  }
}
