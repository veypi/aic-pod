import test from "node:test";
import assert from "node:assert/strict";
import { MobileHostClient } from "../src/host-client.js";

const UID = "0123456789abcdef0123456789abcdef";
const HOST_ID = UID + "0007";
const CHILD_ID = UID + "0008";

function b64obj(obj) { return Buffer.from(JSON.stringify(obj)).toString("base64url"); }
function makeComposite() {
  const jwt = `${b64obj({ alg: "HS256", typ: "JWT" })}.${b64obj({ uid: UID, sub: UID, ver: 4, type: "static" })}.sigpart`;
  return `${HOST_ID}.${jwt}.testSecret42`;
}

function makeFakeNats() {
  const published = [];
  let closedResolve;
  const closedPromise = new Promise((r) => { closedResolve = r; });
  return {
    published,
    subscribe() { return { unsubscribe() {} }; },
    publish(subject, payload) { published.push({ subject, data: String(payload) }); },
    closed() { return closedPromise; },
    close() { closedResolve(); },
    isClosed() { return false; },
  };
}

function baseBridge(nearbyImpl) {
  return {
    async invoke(method) {
      if (method === "server_time") return { server_ms: Date.now() };
      if (method === "nearby_attached") return nearbyImpl();
      throw Object.assign(new Error("unsupported " + method), { code: "unsupported" });
    },
  };
}

async function startWith(bridge) {
  const fake = makeFakeNats();
  const client = new MobileHostClient({ bridge, connectFn: async () => fake });
  await client.start({
    serverOrigin: "https://ivec-ai.com",
    credential: makeComposite(),
    deviceType: "ios",
    deviceName: "Phone",
    version: "1.2.3",
  });
  return { client, fake };
}

test("presence includes only real attached Relay items and never parent credential", async () => {
  const { client, fake } = await startWith(baseBridge(() => [
    { host_id: CHILD_ID, state: "ready", caps: { host_id: CHILD_ID, client_version: "v1.0.0", hostname: "Band" } },
    { host_id: HOST_ID, state: "ready", caps: { host_id: HOST_ID } }, // 自身不算附属
    { host_id: "", state: "ready" },
  ]));
  try {
    const msg = fake.published.find((p) => p.subject.endsWith(".presence"));
    const payload = JSON.parse(msg.data);
    assert.equal(payload.host_id, HOST_ID);
    assert.equal(payload.credential_ver, 4);
    assert.equal(payload.running, 1);
    assert.ok(payload.sent_at);
    assert.deepEqual(payload.attached, [
      { host_id: CHILD_ID, state: "ready", caps: { host_id: CHILD_ID, client_version: "v1.0.0", hostname: "Band" } },
    ]);
    assert.equal(payload.credential, undefined);
    assert.ok(!msg.data.includes("testSecret42"));
  } finally {
    await client.stop();
  }
});

test("presence still publishes without attached when native provider is empty or unsupported", async () => {
  const empty = await startWith(baseBridge(() => []));
  try {
    const p = JSON.parse(empty.fake.published.find((m) => m.subject.endsWith(".presence")).data);
    assert.equal("attached" in p, false);
  } finally {
    await empty.client.stop();
  }
  const unsupported = await startWith(baseBridge(() => { throw new Error("unsupported"); }));
  try {
    const p = JSON.parse(unsupported.fake.published.find((m) => m.subject.endsWith(".presence")).data);
    assert.equal(p.host_id, HOST_ID);
    assert.equal("attached" in p, false);
  } finally {
    await unsupported.client.stop();
  }
});
