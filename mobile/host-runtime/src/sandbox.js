// 每次 exec 在全新 QuickJS Runtime + Context 中执行 async 函数体。
// 沙箱内无 fetch/WebSocket/DOM/网络或宿主对象引用，只有 JSON 字符串跨界的受控桥函数。
import { newQuickJSWASMModuleFromVariant } from "quickjs-emscripten-core";
import quickjsVariant from "@jitl/quickjs-singlefile-browser-release-sync";
import { FaultError } from "./errors.js";

export const EXEC_RESULT_LIMIT = 64 * 1024;
export const DEFAULT_MEMORY_LIMIT = 64 * 1024 * 1024;
export const DEFAULT_STACK_LIMIT = 512 * 1024;

export const PHONE_METHODS = [
  { name: "phone.info", fn: "info", nativeMethod: "device_info", desc: "Get phone OS, model, name, app version and locale." },
  { name: "phone.battery", fn: "battery", nativeMethod: "battery", desc: "Get battery level (0..1 or -1 unknown), charging flag and state." },
  { name: "phone.calendars", fn: "calendars", nativeMethod: "calendar_calendars", desc: "List calendars ({id,title,color,read_only,source}[]) after OS calendar permission.", unwrap: "calendars" },
  { name: "phone.calendarEvents", fn: "calendarEvents", nativeMethod: "calendar_events", desc: "List events in {startMs,endMs,calendarId?,limit?} (Unix ms). Returns array sorted by startMs.", unwrap: "events" },
  { name: "phone.calendarCreate", fn: "calendarCreate", nativeMethod: "calendar_create", desc: "Create event {title,startMs,endMs,calendarId?,allDay?,location?,notes?}; returns {id}." },
  { name: "phone.calendarUpdate", fn: "calendarUpdate", nativeMethod: "calendar_update", desc: "Update event by {id,...changed fields}; omitted fields unchanged, explicit empty location/notes clears." },
  { name: "phone.calendarDelete", fn: "calendarDelete", nativeMethod: "calendar_delete", desc: "Delete event by {id}." },
];

// 统一界面控制入口：与 Web webjs 同形的全局 tabs(tab_id?) / ui(tab_id, script)，经原生桥转发到工作区页面。
export const UI_HOST_COMMANDS = [
  { name: "tabs", desc: "tabs(tab_id?): without arg returns tabs [{tab_id,title,url,active,windows}]; with tab_id returns that tab's windows [{id,title,url,mode,minimized}]." },
  { name: "ui", desc: "ui(tab_id, script): run UI JavaScript in the given tab (0 = active tab); script uses that page's commands()/open/win() and returns content string." },
];

let sharedEnginePromise;
export function getQuickJSEngine() {
  if (!sharedEnginePromise) sharedEnginePromise = newQuickJSWASMModuleFromVariant(quickjsVariant);
  return sharedEnginePromise;
}

function buildBootstrap(identity = {}) {
  const lines = PHONE_METHODS.map((m) => {
    const call = `__call(${JSON.stringify(m.nativeMethod)}, args)`;
    const body = m.unwrap
      ? `${call}.then(function(r){ return r && r.${m.unwrap} !== undefined ? r.${m.unwrap} : []; })`
      : call;
    return `phone.${m.fn} = function(args) { return ${body}; };`;
  });
  return `
(function() {
  "use strict";
  var descriptors = ${JSON.stringify([...PHONE_METHODS, ...UI_HOST_COMMANDS].map((m) => ({ name: m.name, desc: m.desc })))};
  var uiCallCtx = ${JSON.stringify({ userId: String(identity.userId ?? ""), sessionId: String(identity.sessionId ?? ""), agentId: String(identity.agentId ?? "") })};
  var __call = function(method, args) {
    return __aicNativeInvoke(method, JSON.stringify(args === undefined ? {} : args)).then(function(text) {
      var envelope = JSON.parse(text);
      if (envelope.ok) return envelope.value;
      var err = new Error(envelope.message || "native call failed");
      err.code = envelope.code || "internal";
      throw err;
    });
  };
  var phone = {};
  ${lines.join("\n  ")}
  globalThis.phone = phone;
  globalThis.tabs = function(tab_id) {
    return __call("ui_tabs", { tab_id: Number(tab_id) || 0 }).then(function(r) {
      return r && r.value_json ? JSON.parse(r.value_json) : [];
    });
  };
  globalThis.ui = function(tab_id, script) {
    if (typeof script !== "string" || !script.trim()) {
      return Promise.reject(Object.assign(new Error('ui: script must be a non-empty string'), { code: 'invalid_argument' }));
    }
    return __call("ui_script", { tab_id: Number(tab_id) || 0, script: script, user_id: uiCallCtx.userId, session_id: uiCallCtx.sessionId, agent_id: uiCallCtx.agentId }).then(function(r) {
      return r && r.value_json ? JSON.parse(r.value_json) : '';
    });
  };
  globalThis.commands = function() { return descriptors.slice(); };
  globalThis.console = {
    log: function() { __aicGuestLog("log", Array.prototype.map.call(arguments, String).join(" ")); },
    warn: function() { __aicGuestLog("warn", Array.prototype.map.call(arguments, String).join(" ")); },
    error: function() { __aicGuestLog("error", Array.prototype.map.call(arguments, String).join(" ")); }
  };
})();
`;
}

function truncateUtf8(text, maxBytes) {
  const bytes = new TextEncoder().encode(text);
  if (bytes.length <= maxBytes) return { text, truncated: false };
  const cut = new TextDecoder("utf-8").decode(bytes.subarray(0, maxBytes)).replace(/\uFFFD+$/, "");
  return { text: cut, truncated: true };
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function formatDumpedError(vm, handle) {
  let detail;
  try { detail = vm.dump(handle); } catch { detail = null; }
  if (detail && typeof detail === "object" && (detail.message || detail.name)) {
    return `${detail.name || "Error"}: ${detail.message || ""}`.trim();
  }
  if (detail !== undefined && detail !== null) return typeof detail === "string" ? detail : JSON.stringify(detail);
  return "script error";
}

export class JSScriptSandbox {
  constructor({ bridgeCall, identity, timeoutMs, memoryLimit = DEFAULT_MEMORY_LIMIT, stackLimit = DEFAULT_STACK_LIMIT }) {
    this.bridgeCall = bridgeCall;
    this.identity = identity || {};
    this.timeoutMs = Math.max(100, timeoutMs || 30000);
    this.memoryLimit = memoryLimit;
    this.stackLimit = stackLimit;
    this.deadline = 0;
    this.abortKind = "";
    this.logs = [];
    this.deferreds = new Set();
    this.disposed = false;
  }

  abort(kind = "cancelled") {
    if (!this.abortKind) this.abortKind = kind;
  }

  #take(vm, result) {
    if (result.error) {
      const message = formatDumpedError(vm, result.error);
      result.error.dispose();
      const err = new Error(message);
      err.isGuestError = true;
      throw err;
    }
    return result.value;
  }

  async run(script) {
    if (typeof script !== "string" || !script.trim()) {
      throw new FaultError("invalid_argument", "exec: script is required");
    }
    if (script.includes("\0")) {
      return { content: "SyntaxError: script must not contain NUL characters", attrs: { exit_code: "1" } };
    }
    const engine = await getQuickJSEngine();
    const rt = engine.newRuntime({ memoryLimitBytes: this.memoryLimit, maxStackSizeBytes: this.stackLimit });
    let vm = null;
    this.deadline = Date.now() + this.timeoutMs;
    rt.setInterruptHandler(() => this.disposed || !!this.abortKind || Date.now() > this.deadline);

    try {
      vm = rt.newContext();
      for (const [name, value] of [
        ["AIC_USERID", String(this.identity.userId ?? "")],
        ["AIC_SESSIONID", String(this.identity.sessionId ?? "")],
        ["AIC_AGENTID", String(this.identity.agentId ?? "")],
        ["AIC_STDIN", String(this.identity.stdin ?? "")],
      ]) {
        const h = vm.newString(value);
        vm.setProp(vm.global, name, h);
        h.dispose();
      }

      const invokeFn = vm.newFunction("__aicNativeInvoke", (methodHandle, argsHandle) => {
        const method = vm.getString(methodHandle);
        let args = {};
        try { args = JSON.parse(vm.getString(argsHandle) || "{}"); } catch { args = {}; }
        const d = vm.newPromise();
        const out = d.handle.dup();
        if (this.disposed || this.abortKind) {
          // 中止/清理期立即同步回错（不经过宿主 Promise 微任务），让脚本尽快抛错 unwind。
          this.#settleDeferred(vm, d, { ok: false, code: "cancelled", message: "execution aborted" });
          return out;
        }
        this.deferreds.add(d);
        Promise.resolve().then(() => this.bridgeCall(method, args)).then(
          (value) => this.#settleDeferred(vm, d, { ok: true, value: value === undefined ? null : value }),
          (err) => this.#settleDeferred(vm, d, { ok: false, code: err?.code || "internal", message: String(err?.message || err || "native call failed") }),
        );
        return out;
      });
      vm.setProp(vm.global, "__aicNativeInvoke", invokeFn);
      invokeFn.dispose();

      const logFn = vm.newFunction("__aicGuestLog", (levelHandle, textHandle) => {
        if (this.logs.length < 200) this.logs.push(`${vm.getString(levelHandle)}: ${vm.getString(textHandle)}`);
      });
      vm.setProp(vm.global, "__aicGuestLog", logFn);
      logFn.dispose();

      const bootHandle = this.#take(vm, vm.evalCode(buildBootstrap(this.identity), "aic-bootstrap.js"));
      bootHandle.dispose();

      const wrapped = `(async function() {\n"use strict";\n${script}\n})()`;
      const promiseHandle = this.#take(vm, vm.evalCode(wrapped, "aic-mobile-exec.js"));

      let content;
      try {
        while (true) {
          if (this.abortKind === "cancelled") throw new FaultError("cancelled", "Call cancelled; effects may already have occurred");
          if (this.abortKind === "timeout" || Date.now() > this.deadline) {
            throw new FaultError("deadline_exceeded", `Script timed out after ${Math.round(this.timeoutMs / 1000)}s; effects may already have occurred`);
          }
          const state = vm.getPromiseState(promiseHandle);
          if (state.type === "fulfilled") {
            try {
              content = this.#stringifyResult(vm, state.value);
            } finally {
              if (!state.notAPromise) state.value.dispose();
            }
            break;
          }
          if (state.type === "rejected") {
            let msg;
            try { msg = formatDumpedError(vm, state.error); } finally { state.error.dispose(); }
            throw new Error(msg);
          }
          if (rt.hasPendingJob()) {
            const jobResult = rt.executePendingJobs(32);
            if (jobResult.error) {
              const message = formatDumpedError(jobResult.error.context || vm, jobResult.error);
              jobResult.dispose();
              throw new Error(message);
            }
            jobResult.dispose();
          }
          await sleep(10);
        }
      } catch (err) {
        if (err instanceof FaultError) throw err;
        return this.#scriptErrorResult(err);
      } finally {
        if (promiseHandle.alive) promiseHandle.dispose();
      }

      const cut = truncateUtf8(content ?? "", EXEC_RESULT_LIMIT);
      const attrs = { exit_code: "0" };
      if (cut.truncated) attrs.truncated = "true";
      return { content: cut.text, attrs };
    } catch (err) {
      if (err instanceof FaultError) throw err;
      return this.#scriptErrorResult(err);
    } finally {
      this.disposed = true;
      // 先给挂起的 deferred 回错（桥调用方已因 disposed 立即回错，不会再去原生层）。
      for (const d of [...this.deferreds]) {
        if (vm && d.alive) this.#settleDeferred(vm, d, { ok: false, code: "cancelled", message: "execution aborted" });
      }
      this.deferreds.clear();
      // 关掉中断让已排队的 Promise 栈帧正常 unwind（限时 150ms，防止收尾代码再写死循环）；
      // 队列清空后再释放 Context/Runtime，避免栈上残留 JSValue 引用触发 JS_FreeRuntime 断言。
      if (vm && rt.alive) {
        try {
          const cleanupEnd = Date.now() + 150;
          rt.setInterruptHandler(() => Date.now() > cleanupEnd);
          let rounds = 0;
          while (rt.hasPendingJob() && rounds++ < 100) {
            rt.executePendingJobs(64).dispose();
          }
        } catch { /* best effort */ }
      }
      try { vm?.dispose(); } catch { /* best effort */ }
      try { rt.dispose(); } catch { /* best effort */ }
    }
  }

  #stringifyResult(vm, valueHandle) {
    if (vm.typeof(valueHandle) === "string") return vm.getString(valueHandle);
    const jsonObj = vm.getProp(vm.global, "JSON");
    const stringifyFn = vm.getProp(jsonObj, "stringify");
    let resultHandle;
    try {
      resultHandle = this.#take(vm, vm.callFunction(stringifyFn, jsonObj, valueHandle));
      if (vm.typeof(resultHandle) === "undefined") return "";
      return vm.getString(resultHandle);
    } finally {
      if (resultHandle?.alive) resultHandle.dispose();
      stringifyFn.dispose();
      jsonObj.dispose();
    }
  }

  #settleDeferred(vm, d, payload) {
    this.deferreds.delete(d);
    if (!d.alive || !vm?.alive) return;
    const h = vm.newString(JSON.stringify(payload));
    try { d.resolve(h); } finally {
      h.dispose();
      try { d.dispose(); } catch { /* already disposed */ }
    }
  }

  #scriptErrorResult(err) {
    const message = String(err?.message || err || "Error");
    const stderr = this.logs.length ? this.logs.join("\n") + "\n" : "";
    const cut = truncateUtf8(stderr + message, EXEC_RESULT_LIMIT);
    const attrs = { exit_code: "1" };
    if (this.logs.length) attrs.stderr = truncateUtf8(this.logs.join("\n"), 2048).text;
    if (cut.truncated) attrs.truncated = "true";
    return { content: cut.text, attrs };
  }
}
