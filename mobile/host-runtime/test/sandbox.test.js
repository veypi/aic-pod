import test from "node:test";
import assert from "node:assert/strict";
import { JSScriptSandbox } from "../src/sandbox.js";
import { FaultError } from "../src/errors.js";

function makeRunner(bridgeCall, timeoutMs = 2000) {
  return new JSScriptSandbox({
    bridgeCall,
    timeoutMs,
    identity: { userId: "u_test", sessionId: "s_test", stdin: "stdin-payload" },
  });
}

test("sandbox executes async script, phone calls and commands discovery", async () => {
  const calls = [];
  const sandbox = makeRunner(async (method, args) => {
    calls.push({ method, args });
    if (method === "battery") return { level: 0.8, charging: false, state: "unplugged" };
    if (method === "calendar_events") return { events: [{ id: "e1", title: "Standup" }] };
    throw new Error("unexpected " + method);
  });
  const out = await sandbox.run(`
    const b = await phone.battery();
    const ev = await phone.calendarEvents({startMs: 1, endMs: 2});
    const list = await commands();
    return { level: b.level, title: ev[0].title, hasCmd: list.some(c => c.name === "phone.battery"), uid: AIC_USERID, stdin: AIC_STDIN };
  `);
  assert.equal(out.attrs.exit_code, "0");
  assert.deepEqual(JSON.parse(out.content), {
    level: 0.8, title: "Standup", hasCmd: true, uid: "u_test", stdin: "stdin-payload",
  });
  assert.deepEqual(calls.map((c) => c.method), ["battery", "calendar_events"]);
});

test("sandbox returns plain string return and truncates large output", async () => {
  const s1 = makeRunner();
  const r1 = await s1.run(`return "plain text";`);
  assert.equal(r1.content, "plain text");

  const s2 = makeRunner();
  const r2 = await s2.run(`return "x".repeat(100000);`);
  assert.equal(r2.attrs.truncated, "true");
  assert.ok(r2.content.length <= 65536);
});

test("sandbox isolates host globals and native errors surface cleanly", async () => {
  const s = makeRunner(async () => {
    const e = new Error("Calendar permission denied");
    e.code = "permission_denied";
    throw e;
  });
  const out = await s.run(`
    try {
      await phone.battery();
      return "should not reach";
    } catch (e) {
      return { msg: e.message, code: e.code, hasFetch: typeof fetch, hasDOM: typeof document };
    }
  `);
  assert.deepEqual(JSON.parse(out.content), {
    msg: "Calendar permission denied", code: "permission_denied", hasFetch: "undefined", hasDOM: "undefined",
  });

  const s2 = makeRunner(async () => { throw new Error("boom"); });
  const out2 = await s2.run(`return await phone.info();`);
  assert.equal(out2.attrs.exit_code, "1");
  assert.match(out2.content, /boom/);
});

test("sandbox interrupt stops infinite loops on timeout and explicit abort", async () => {
  const t0 = Date.now();
  const s1 = makeRunner(undefined, 400);
  await assert.rejects(s1.run(`while (true) {}`), (e) => e instanceof FaultError && e.code === "deadline_exceeded");
  assert.ok(Date.now() - t0 < 3000);

  const s2 = makeRunner(async () => ({ level: 0.5 }), 5000);
  const p = s2.run(`while (true) { await phone.battery(); }`);
  setTimeout(() => s2.abort("cancelled"), 100);
  await assert.rejects(p, (e) => e instanceof FaultError && e.code === "cancelled");
});

test("sandbox timeout while awaiting slow native promise", async () => {
  const s = makeRunner(() => new Promise(() => {}), 300);
  await assert.rejects(s.run(`return await phone.battery();`), (e) => e.code === "deadline_exceeded");
});

test("two sandboxes do not share state", async () => {
  const a = makeRunner();
  await a.run(`globalThis.__leak = 42; return 1;`);
  const b = makeRunner();
  const out = await b.run(`return typeof globalThis.__leak;`);
  assert.equal(out.content, "undefined");
});
