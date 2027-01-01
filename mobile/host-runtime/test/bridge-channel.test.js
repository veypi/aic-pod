import test from "node:test";
import assert from "node:assert/strict";
import { MobileHostClient } from "../src/host-client.js";

// 移动端宿主桥：host 在自己的 nc 上订阅/发布，事件经 bridge.invoke('host_bridge_event') 推给原生壳。

test("MobileHostClient bridgeSub/bridgePub/bridgeRequest run on host nc and push events", async () => {
  const pushed = [];
  const subs = [];
  const published = [];
  const fakeNc = {
    subs: [],
    closedFlag: false,
    subscribe(subject, opts) {
      const s = { subject, opts, unsubscribed: false, unsubscribe() { s.unsubscribed = true; } };
      subs.push(s);
      return s;
    },
    publish(subject, data) { published.push({ subject, data }); },
    async request(subject, data) { return { data: new TextEncoder().encode("reply:" + data) }; },
    async publishFlush() {},
    isClosed() { return this.closedFlag; },
    async close() { this.closedFlag = true; },
  };

  const bridge = {
    async invoke(method, params) {
      if (method === "host_bridge_event") pushed.push(params.payload);
      return {};
    },
  };

  const c = new MobileHostClient({ bridge });
  c.identity = { uid: "u123", hostID: "mobilehost1" };
  c.nc = fakeNc;
  c.connected = true;
  c.stopped = false;

  await c.bridgeSub("s1", "s.*");
  assert.equal(subs.length, 1);
  assert.equal(subs[0].subject, "u.u123.s.*");

  // 模拟 host 收到 NATS 消息
  subs[0].opts.callback(null, { subject: "u.u123.s.a", string: () => '{"wake":1}' });
  assert.equal(pushed.length, 1);
  assert.equal(pushed[0].sub_id, "s1");
  assert.equal(pushed[0].data, '{"wake":1}');

  // tools.req 控制面订阅必须拒绝，保护 host 工具请求不被网页截走
  await assert.rejects(c.bridgeSub("bad", "hdn.mobilehost1.tools.req"), /invalid bridge suffix/);

  await c.bridgePub("hdn.other.rtc.in", '{"kind":"offer"}');
  assert.equal(published[0].subject, "u.u123.hdn.other.rtc.in");

  const r = await c.bridgeRequest("s.ping", "ping", 2000);
  assert.equal(r.data, "reply:ping");

  assert.deepEqual(c.bridgeStatus(), { connected: true, host_id: "mobilehost1" });
  await c.bridgeUnsub("s1");
  assert.equal(subs[0].unsubscribed, true);

  await c.stop();
  assert.equal(c.bridgeSubs.size, 0);
});
