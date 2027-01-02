import test from "node:test";
import assert from "node:assert/strict";
import { MobileHostClient } from "../src/host-client.js";

// 移动端宿主桥：host 在自己的 nc 上订阅/发布信令，事件经 bridge.invoke('host_bridge_event') 推给原生壳。

function makeFixture() {
  const pushed = [];
  const subs = [];
  const published = [];
  let flushCalls = 0;
  let failFlush = false;
  const fakeNc = {
    subs: [],
    closedFlag: false,
    subscribe(subject, opts) {
      const s = { subject, opts, unsubscribed: false, unsubscribe() { s.unsubscribed = true; } };
      subs.push(s);
      return s;
    },
    publish(subject, data) { published.push({ subject, data }); },
    async flush() { flushCalls++; if (failFlush) throw new Error("flush failed"); },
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
  return {
    c, subs, pushed, published,
    flushCount: () => flushCalls,
    setFailFlush: (v) => { failFlush = v; },
  };
}

test("MobileHostClient bridgeSub/bridgePub run on host nc, flush and push events with owner", async () => {
  const f = makeFixture();
  await f.c.bridgeSub("s1", "s.*", "gen1");
  assert.equal(f.subs.length, 1);
  assert.equal(f.subs[0].subject, "u.u123.s.*");
  assert.equal(f.flushCount(), 1);

  f.subs[0].opts.callback(null, { subject: "u.u123.s.a", string: () => '{"wake":1}' });
  assert.equal(f.pushed.length, 1);
  assert.equal(f.pushed[0].sub_id, "s1");
  assert.equal(f.pushed[0].data, '{"wake":1}');

  // flush 失败必须让 bridgeSub 报错（不产生假成功）
  f.setFailFlush(true);
  await assert.rejects(f.c.bridgeSub("s2", "s.abc", "gen1"), /flush failed/);
  f.setFailFlush(false);

  // 后缀白名单与 JWT 对齐
  await f.c.bridgeSub("selfRtc", "hdn.mobilehost1.rtc.in", "gen1");
  for (const bad of ["hdn.mobilehost1.tools.req", "hdn.other.rtc.in", "hdn.*.rtc.in", "s.>", "hup.caps"]) {
    await assert.rejects(f.c.bridgeSub("bad", bad, "gen1"), /invalid bridge suffix/);
  }
  await assert.rejects(f.c.bridgeSub("noOwner", "s.*", ""), /invalid bridge sub_id or owner/);

  await f.c.bridgePub("hdn.other.rtc.in", '{"kind":"offer"}');
  assert.equal(f.published[0].subject, "u.u123.hdn.other.rtc.in");
  await assert.rejects(f.c.bridgePub("s.abc", "x"), /invalid bridge suffix/);
  await assert.rejects(f.c.bridgePub("hdn.*.rtc.in", "x"), /invalid bridge suffix/);

  assert.deepEqual(f.c.bridgeStatus(), { connected: true, host_id: "mobilehost1" });
  await f.c.bridgeUnsub("s1", "gen1");
  assert.equal(f.subs[0].unsubscribed, true);

  await f.c.stop();
  assert.equal(f.c.bridgeSubs.size, 0);
  assert.equal(f.c.bridgeOwner, "");
});

test("MobileHostClient bridge owner takeover, stale unsub isolation and token guard", async () => {
  const f = makeFixture();
  await f.c.bridgeSub("old1", "s.*", "gen1");
  const oldHandle = f.subs[0];

  // 新页面代次首次订阅：接管并退订上一代全部订阅
  await f.c.bridgeSub("new1", "s.abc", "gen2");
  assert.equal(oldHandle.unsubscribed, true);
  assert.deepEqual([...f.c.bridgeSubs.keys()], ["new1"]);
  assert.equal(f.c.bridgeOwner, "gen2");

  // 旧 owner 迟到的退订不得误删新 owner 订阅
  await f.c.bridgeUnsub("new1", "gen1");
  assert.equal(f.c.bridgeSubs.has("new1"), true);
  assert.equal(f.c.bridgeSubs.get("new1").sub.unsubscribed, false);

  // 同 owner 同 subId 换 suffix 重订：旧物理句柄的迟到回调被 token 拦截
  await f.c.bridgeSub("new1", "aigc.jobs", "gen2");
  const firstNewHandle = f.subs[1];
  assert.equal(firstNewHandle.unsubscribed, true);
  firstNewHandle.opts.callback(null, { subject: "u.u123.s.abc", string: () => "stale" });
  assert.equal(f.pushed.length, 0);
  const currentHandle = f.c.bridgeSubs.get("new1").sub;
  currentHandle.opts.callback(null, { subject: "u.u123.aigc.jobs", string: () => "fresh" });
  assert.equal(f.pushed.length, 1);
  assert.equal(f.pushed[0].data, "fresh");
});

test("MobileHostClient bridgeSub flush failure rolls back map entry and physical sub", async () => {
  const f = makeFixture();
  await f.c.bridgeSub("keep", "aigc.jobs", "gen1");
  assert.equal(f.c.bridgeSubs.size, 1);

  f.setFailFlush(true);
  await assert.rejects(f.c.bridgeSub("s2", "s.abc", "gen1"), /flush failed/);
  assert.equal(f.c.bridgeSubs.has("s2"), false);
  assert.equal(f.c.bridgeSubs.size, 1);
  const failedHandle = f.subs[f.subs.length - 1];
  assert.equal(failedHandle.unsubscribed, true);
  failedHandle.opts.callback(null, { subject: "u.u123.s.abc", string: () => "ghost" });
  assert.equal(f.pushed.length, 0);

  // 同 subId 重订时 flush 失败：旧句柄已退订，新句柄同样回滚，map 不留幽灵项
  await assert.rejects(f.c.bridgeSub("keep", "s.other", "gen1"), /flush failed/);
  assert.equal(f.c.bridgeSubs.has("keep"), false);
  assert.equal(f.c.bridgeSubs.size, 0);
  assert.equal(f.subs[f.subs.length - 1].unsubscribed, true);

  // owner 代次接管发生在 flush 之前：失败只回滚本次订阅，不复活上一代
  f.setFailFlush(false);
  await f.c.bridgeSub("g1", "s.*", "gen1");
  const oldOwnerSub = f.subs[f.subs.length - 1];
  f.setFailFlush(true);
  await assert.rejects(f.c.bridgeSub("g2", "s.a", "gen2"), /flush failed/);
  assert.equal(oldOwnerSub.unsubscribed, true);
  assert.equal(f.c.bridgeOwner, "gen2");
  assert.equal(f.c.bridgeSubs.size, 0);
});
