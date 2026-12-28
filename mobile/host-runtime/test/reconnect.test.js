import test from "node:test";
import assert from "node:assert/strict";
import { MobileHostClient } from "../src/host-client.js";

const UID = "0123456789abcdef0123456789abcdef";
const HOST_ID = UID + "0007";

function b64obj(value) { return Buffer.from(JSON.stringify(value)).toString("base64url"); }
function makeComposite() {
  const jwt = `${b64obj({alg:"HS256",typ:"JWT"})}.${b64obj({uid:UID,sub:UID,ver:4,type:"static"})}.sig`;
  return `${HOST_ID}.${jwt}.secret`;
}

function fakeNats() {
  let resolveClosed;
  let closed = false;
  const closedPromise = new Promise(resolve => { resolveClosed = resolve; });
  return {
    published: [],
    subscribe() { return { unsubscribe() {} }; },
    publish(subject, data) { this.published.push({subject, data}); },
    closed() { return closedPromise; },
    close() { closed = true; resolveClosed(); },
    isClosed() { return closed; },
  };
}

test("online 后重连失败仍发出 typed error 并继续退避恢复", async () => {
  const first = fakeNats();
  const second = fakeNats();
  const statuses = [];
  let calls = 0;
  const client = new MobileHostClient({
    bridge: { async invoke(method) {
      if (method === "server_time") return {server_ms: Date.now()};
      if (method === "nearby_attached") return [];
      throw new Error("unsupported " + method);
    }},
    connectFn: async () => {
      calls++;
      if (calls === 1) return first;
      if (calls === 2) throw new Error("Authorization Violation");
      return second;
    },
    onStatus: status => statuses.push(status),
  });
  await client.start({serverOrigin:"https://example.com", credential:makeComposite(), deviceType:"ios"});
  assert.equal(client.connected, true);

  first.close();
  await Promise.resolve();
  await Promise.resolve();
  client.nextConnectAt = 0;
  await client.ensureConnected();
  assert.equal(calls, 2);
  assert.equal(client.connected, false);
  assert.ok(client.nextConnectAt > Date.now());
  const failure = statuses.find(status => status.state === "error" && status.credential_invalid === true);
  assert.ok(failure, "重连鉴权失败必须向原生发出 typed error");
  assert.ok(statuses.some(status => status.state === "retrying"));

  client.nextConnectAt = 0;
  await client.ensureConnected();
  assert.equal(calls, 3);
  assert.equal(client.connected, true);
  await client.stop();
});
