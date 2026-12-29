import test from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import { webcrypto } from "node:crypto";
import { build } from "esbuild";
import { bundleHostHTML } from "../scripts/build.mjs";

function makeWebViewLikeContext() {
  const ctx = {
    console,
    TextEncoder,
    TextDecoder,
    Uint8Array,
    ArrayBuffer,
    DataView,
    Date,
    Math,
    JSON,
    crypto: webcrypto,
    btoa: (s) => Buffer.from(s, "binary").toString("base64"),
    atob: (s) => Buffer.from(s, "base64").toString("binary"),
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
    queueMicrotask,
    performance,
    URL,
    AbortController,
    AbortSignal,
    WebSocket: class {},
    location: { href: "file:///mobile-host.html", protocol: "file:", host: "" },
    navigator: { userAgent: "NodeBundleSmoke", hardwareConcurrency: 8 },
  };
  ctx.window = ctx;
  ctx.self = ctx;
  ctx.globalThis = ctx;
  return vm.createContext(ctx);
}

test("bundled mobile-host.html evaluates offline and exposes native API", async () => {
  const html = await bundleHostHTML();
  assert.ok(!/<script[^>]+src=/.test(html), "must not reference external scripts");
  assert.ok(!/type="module"/.test(html), "must be classic inline script for file:// WebView");
  const m = html.match(/<script>([\s\S]*)<\/script>/);
  assert.ok(m);
  const ctx = makeWebViewLikeContext();
  vm.runInContext(m[1], ctx, { filename: "mobile-host.html" });
  assert.equal(ctx.__aicMobileHostReady, true);
  assert.equal(typeof ctx.aicMobileHost.start, "function");
  assert.equal(typeof ctx.aicMobileHost.tick, "function");
  assert.equal(typeof ctx.aicMobileHost.stop, "function");
});

test("bundled QuickJS WASM sandbox instantiates offline and runs async bridge calls", async () => {
  const esmEntry = `
    import { JSScriptSandbox } from "./src/sandbox.js";
    globalThis.__bundleSmokeRun = async (method) => {
      const s = new JSScriptSandbox({
        bridgeCall: async (m, args) => ({ okBridge: m, args }),
        identity: { userId: "u_bundle", sessionId: "s_bundle", stdin: "" },
        timeoutMs: 3000,
      });
      return await s.run("const r = await phone.battery(); return {okBridge: r.okBridge, v: AIC_USERID};");
    };
  `;
  const out = await build({
    stdin: { contents: esmEntry, resolveDir: process.cwd(), loader: "js" },
    bundle: true,
    format: "iife",
    platform: "browser",
    target: ["safari15"],
    minify: true,
    write: false,
  });
  const ctx = makeWebViewLikeContext();
  vm.runInContext(out.outputFiles[0].text, ctx);
  const res = await ctx.__bundleSmokeRun();
  assert.equal(res.attrs.exit_code, "0");
  assert.deepEqual(JSON.parse(res.content), { okBridge: "battery", v: "u_bundle" });
});
