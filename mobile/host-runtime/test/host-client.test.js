import test from "node:test";
import assert from "node:assert/strict";
import { MobileHostClient } from "../src/host-client.js";
import { deriveKTool } from "../src/crypto.js";
import { natsSign, TOOL_PROTOCOL, parseDeviceCredential } from "../src/protocol.js";

const UID = "0123456789abcdef0123456789abcdef";
const HOST_ID = UID + "0007";

function b64obj(obj) { return Buffer.from(JSON.stringify(obj)).toString("base64url"); }
function makeComposite() {
  const jwt = `${b64obj({ alg: "HS256", typ: "JWT" })}.${b64obj({ uid: UID, sub: UID, ver: 4, type: "static" })}.sigpart`;
  return `${HOST_ID}.${jwt}.testSecret42`;
}

function makeFakeNats() {
  const published = [];
  const replies = [];
  let msgCallback = null;
  let closedFlag = false;
  let closeResolve = null;
  const closedPromise = new Promise((r) => { closeResolve = r; });
  const nc = {
    published, replies,
    subscribe(subject, opts) {
      nc.subscribedSubject = subject;
      msgCallback = opts.callback;
      return { unsubscribe() { msgCallback = null; } };
    },
    publish(subject, payload) { published.push({ subject, data: String(payload) }); },
    closed() { return closedPromise; },
    close() { closedFlag = true; closeResolve(); },
    isClosed() { return closedFlag; },
  };
  return {
    nc, published, replies,
    getConnectedInfo() { return { subject: nc.subscribedSubject, published, replies }; },
    async sendRequest(env, subject) {
      const bytes = JSON.stringify(env);
      return new Promise((resolve) => {
        msgCallback(null, {
          subject: subject || env.subject,
          reply: "_INBOX.reply." + env.request.request_id,
          string: () => bytes,
          respond: (payload) => resolve(JSON.parse(String(payload))),
        });
      });
    },
    resolve: closeResolve,
  };
}

function makeBridgeMock() {
  const calls = [];
  const files = new Map();
  const dirs = new Set(["/"]);
  const bridge = {
    calls,
    async invoke(method, params) {
      calls.push({ method, params });
      if (method === "server_time") return { server_ms: Date.now() };
      if (method === "battery") return { level: 0.66, charging: true, state: "charging" };
      if (method === "device_info") return { os: "ios", model: "iPhone", os_version: "18.0" };
      if (method === "fs_stat") {
        if (files.has(params.path)) return { kind: "file", size: files.get(params.path).length };
        if (dirs.has(params.path)) return { kind: "directory", size: 0 };
        return { kind: "none" };
      }
      if (method === "fs_mkdir") { dirs.add(params.path); return { ok: true }; }
      if (method === "fs_write") { files.set(params.path, Buffer.from(params.dataBase64, "base64").toString("utf8")); return { size: files.get(params.path).length }; }
      if (method === "fs_read") {
        const text = files.get(params.path) || "";
        const slice = Buffer.from(text).subarray(params.offset || 0, (params.offset || 0) + (params.length || 65536));
        return { dataBase64: slice.toString("base64"), size: text.length };
      }
      throw Object.assign(new Error("unknown method " + method), { code: "unsupported" });
    },
  };
  return bridge;
}

async function signedEnvelope(kTool, uid, origin, request, extra = {}) {
  const now = Date.now();
  const env = {
    host_id: HOST_ID,
    subject: `u.${uid}.hdn.${HOST_ID}.tools.req`,
    caller: uid,
    origin,
    authorization_until_ms: now + 30 * 60 * 1000,
    nonce: "n_" + Math.random().toString(36).slice(2) + Date.now(),
    deadline_ms: now + 4 * 60 * 1000,
    request: { protocol: TOOL_PROTOCOL, ...request },
    ...extra,
  };
  return natsSign(kTool, env);
}

test("MobileHostClient end-to-end NATS signed exec/fs/caps/presence/cancel", async () => {
  const fake = makeFakeNats();
  const bridge = makeBridgeMock();
  const statuses = [];
  const client = new MobileHostClient({
    bridge,
    connectFn: async (opts) => {
      assert.equal(opts.servers[0], "wss://ivec-ai.com/api/link");
      assert.equal(opts.token.split(".").length, 3);
      assert.equal(opts.name, `aic/1/${HOST_ID}`);
      return fake.nc;
    },
    onStatus: (s) => statuses.push(s),
  });

  await client.start({
    serverOrigin: "https://ivec-ai.com/",
    credential: makeComposite(),
    deviceType: "ios",
    deviceName: "My iPhone",
    hostname: "My-iPhone",
    version: "0.1.0",
    numCpu: 6,
    arch: "arm64",
  });

  assert.equal(client.connected, true);
  assert.equal(fake.nc.subscribedSubject, `u.${UID}.hdn.${HOST_ID}.tools.req`);
  const capsMsg = fake.published.find((p) => p.subject.endsWith(".caps"));
  const caps = JSON.parse(capsMsg.data);
  assert.equal(caps.exec_lang, "js");
  assert.equal(caps.device_type, "ios");
  assert.equal(caps.client_version, "v0.1.0");
  assert.equal(caps.agent_version, undefined);
  assert.equal(caps.credential_ver, 4);
  assert.deepEqual(caps.tool_protocols, ["aic/1"]);
  assert.equal(caps.mgmt, undefined);
  assert.ok(fake.published.some((p) => p.subject.endsWith(".presence")));

  const id = parseDeviceCredential(client.config.credential);
  const kTool = await deriveKTool(id.secret, HOST_ID);

  // 1. 正常 JS exec（真实 QuickJS 沙箱）
  const r1 = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_exec1", action: "exec", timeout_ms: 60000,
    exec: { script: "const b = await phone.battery(); return { lvl: b.level, sum: 20+22, uid: AIC_USERID, sid: AIC_SESSIONID };", wait_ms: 20000 },
  }));
  assert.equal(r1.protocol, TOOL_PROTOCOL);
  assert.equal(r1.request_id, "r_exec1");
  assert.equal(r1.error, undefined);
  assert.equal(r1.result.attrs.exit_code, "0");
  assert.deepEqual(JSON.parse(r1.result.content), { lvl: 0.66, sum: 42, uid: UID, sid: "sess_1" });

  // 2. nosandbox 拒绝且未触发任何桥调用
  const beforeCalls = bridge.calls.length;
  const r2 = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_ns", action: "exec", exec: { script: "return 1;", nosandbox: true },
  }));
  assert.equal(r2.error.code, "permission_denied");
  assert.equal(bridge.calls.length, beforeCalls);

  // 3. fs scope 不能执行脚本
  const r3 = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_scope", action: "exec", exec: { script: "return 1;" },
  }, { scope: "fs" }));
  assert.equal(r3.error.code, "permission_denied");

  // 4. 重放 nonce 拒绝 & 篡改签名拒绝
  const dup = await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_dup", action: "exec", exec: { script: "return 1;" },
  });
  await fake.sendRequest(dup);
  const dup2 = await fake.sendRequest(dup);
  assert.equal(dup2.error.code, "unauthorized");
  dup.request.exec.script = "return 2;";
  const tampered = await fake.sendRequest(dup);
  assert.equal(tampered.error.code, "unauthorized");

  // 5. fs text write + read
  const w = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_fsw", action: "fs",
    fs: { method: "text", action: "write", args: { path: "/a/hello.txt", content: "hi\nmobile\n" } },
  }));
  assert.equal(w.error, undefined);
  assert.deepEqual(JSON.parse(w.result.content), { ok: true, lines: 2, bytes: 10 });
  const r = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_1", {
    request_id: "r_fsr", action: "fs",
    fs: { method: "text", action: "read", args: { path: "/a/hello.txt" } },
  }));
  assert.equal(r.result.content, "1\thi\n2\tmobile\n");
  assert.equal(r.result.attrs.total_lines, "2");

  // 6. cancel 归属严格校验（同 session 可取消，不同 session 不可取消）
  // 用慢 native promise 让脚本 await 挂起
  let releaseSlow;
  const slowPromise = new Promise((res) => { releaseSlow = res; });
  bridge.invoke = (method, params) => {
    if (method === "battery" && params.slow) return slowPromise;
    return Promise.resolve({ level: 0.5, charging: false });
  };
  const runP = (async () => fake.sendRequest(await signedEnvelope(kTool, UID, "sess_A", {
    request_id: "r_cancelme", action: "exec",
    exec: { script: "return await phone.battery({ slow: true });", wait_ms: 10000 },
  })))();
  await new Promise((res) => setTimeout(res, 80));
  const wrongCancel = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_B", {
    request_id: "r_wrongc", action: "cancel", cancel_id: "r_cancelme",
  }));
  assert.equal(wrongCancel.error.code, "not_found");
  const rightCancel = await fake.sendRequest(await signedEnvelope(kTool, UID, "sess_A", {
    request_id: "r_rightc", action: "cancel", cancel_id: "r_cancelme",
  }));
  assert.equal(rightCancel.error, undefined);
  assert.deepEqual(rightCancel.result, { cancel_requested: true });
  releaseSlow({ level: 0.5 });
  await runP;

  await client.stop();
  assert.equal(fake.nc.isClosed(), true);
  assert.ok(statuses.some((s) => s.state === "online"));
});

test("protocol version gate: old client discovers server min version, reports upgrade_required and stops retrying", async (t) => {
  const originalFetch = globalThis.fetch;
  let fetchCalls = 0;
  globalThis.fetch = async (url) => {
    fetchCalls++;
    assert.equal(String(url), "https://ivec-ai.com/api/link/protocol");
    return { ok: true, async json() { return { min_protocol_version: "aic/1.2" }; } };
  };
  t.after(() => { globalThis.fetch = originalFetch; });

  let attempts = 0;
  const statuses = [];
  const client = new MobileHostClient({
    bridge: makeBridgeMock(),
    connectFn: async () => { attempts++; throw new Error("Authorization Violation"); },
    onStatus: (s) => statuses.push(s),
  });
  await client.start({
    serverOrigin: "https://ivec-ai.com",
    credential: makeComposite(),
    deviceType: "ios",
    deviceName: "iPhone",
    version: "0.1.0",
  });
  assert.equal(client.status().upgrade_required, true);
  assert.ok(statuses.some((s) => s.state === "error" && s.upgrade_required && /升级客户端/.test(s.last_error || "")));
  const upgradeStatus = statuses.find((s) => s.upgrade_required && s.last_error);
  assert.ok(upgradeStatus.last_error.includes(">= aic/1.2") && upgradeStatus.last_error.includes("当前客户端协议为 aic/1"));
  assert.ok(!upgradeStatus.last_error.includes("aic/aic/"));
  client.tick();
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(attempts, 1);
  assert.equal(fetchCalls, 1);
  await client.stop();
});

test("MobileHostClient typed fs method over signed envelope and scope=fs boundary", async () => {
  const fake = makeFakeNats();
  const bridge = makeBridgeMock();
  const client = new MobileHostClient({
    bridge,
    connectFn: async () => fake.nc,
    onStatus: () => {},
  });
  await client.start({
    serverOrigin: "https://ivec-ai.com",
    credential: makeComposite(),
    deviceType: "ios",
    deviceName: "My iPhone",
    hostname: "My-iPhone",
    version: "0.1.0",
  });
  try {
    const id = parseDeviceCredential(client.config.credential);
    const kTool = await deriveKTool(id.secret, HOST_ID);
    const mk = await fake.sendRequest(await signedEnvelope(kTool, UID, "", {
      request_id: "r_mk_typed", action: "fs", timeout_ms: 30000,
      fs: { method: "mkdir", args: { path: { root_id: "mobile", segments: ["typed-dir"] } } },
    }, { scope: "fs" }));
    assert.equal(mk.error, undefined);
    assert.equal(mk.result.kind, "directory");
    assert.deepEqual(mk.result.path, { root_id: "mobile", segments: ["typed-dir"] });

    const deniedExec = await fake.sendRequest(await signedEnvelope(kTool, UID, "", {
      request_id: "r_scope_exec", action: "exec", timeout_ms: 30000, exec: { script: "return 1;" },
    }, { scope: "fs" }));
    assert.equal(deniedExec.error?.code, "permission_denied");
  } finally {
    await client.stop();
  }
});
