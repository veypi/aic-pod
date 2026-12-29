// 结构化 Fault 错误：与 core/protocol Fault 的 code/effect 对齐。
export class FaultError extends Error {
  constructor(code, message, options = {}) {
    super(String(message || code));
    this.name = "FaultError";
    this.code = String(code || "internal");
    if (options.effect) this.effect = options.effect;
    if (options.details !== undefined) this.details = options.details;
  }
}

export function asFault(err, fallbackCode = "internal") {
  if (err && typeof err.code === "string" && err.code && (err instanceof FaultError || err.isFault)) {
    const out = { code: err.code, message: String(err.message || err.code) };
    if (typeof err.effect === "string" && err.effect) out.effect = err.effect;
    return out;
  }
  const message = String(err?.message || err || fallbackCode);
  return { code: fallbackCode, message };
}

export function fsFault(code, message) {
  return new FaultError(code, message, { effect: "none" });
}
