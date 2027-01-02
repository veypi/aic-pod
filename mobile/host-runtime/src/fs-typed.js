// 移动 JS Host 的 typed fs 数据面（与 Go hostfs 线上方法/返回结构一致）。
// 与 Method="text" 的 AI 五动作 facade 共用底层 7 个受管原生 fs 原语，不维护第二套文件权限。
// 字节源与上传只放在有界内存表中（TTL 5 分钟、最多 64 项），按 owner 请求方隔离由协议层 Scope/uid 保证。
import { fsFault } from "./errors.js";
import { normalizeLogicalPath } from "./fs-text.js";
import { base64ToBytes, bytesToBase64 } from "./crypto.js";

export const MOBILE_FS_ROOT_ID = "mobile";
const RANGE_BYTES = 24 * 1024;
const NATIVE_READ_MAX = 256 * 1024; // 原生 fs_read 单次返回上限（iOS/鸿蒙均钳到 256KiB）
const WRITE_CHUNK = 256 * 1024;
const MAX_UPLOAD_BYTES = 128 * 1024 * 1024;
const MAX_SOURCES = 64;
const SOURCE_TTL_MS = 5 * 60 * 1000;

const encoder = new TextEncoder();

const EXT_MIME = {
  html: "text/html", htm: "text/html", css: "text/css", js: "text/javascript", mjs: "text/javascript",
  json: "application/json", txt: "text/plain", md: "text/markdown", csv: "text/csv", xml: "application/xml",
  png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", svg: "image/svg+xml",
  pdf: "application/pdf", zip: "application/zip", mp3: "audio/mpeg", mp4: "video/mp4", wav: "audio/wav",
};

function mimeOf(name) {
  const ext = String(name || "").split(".").pop().toLowerCase();
  return EXT_MIME[ext] || "application/octet-stream";
}

// 与 Go protocol.FSCondition.Validate 一致：absent/hash/any 恰一个。
function validateCondition(condition, allowHash) {
  if (!condition || typeof condition !== "object" || Array.isArray(condition)) {
    throw fsFault("invalid_argument", "Exactly one write condition is required");
  }
  const hash = typeof condition.hash === "string" ? condition.hash : "";
  const n = (condition.absent === true ? 1 : 0) + (hash ? 1 : 0) + (condition.any === true ? 1 : 0);
  if (n !== 1) throw fsFault("invalid_argument", "Exactly one write condition is required");
  if (hash) {
    if (!/^sha256:[0-9a-f]{64}$/.test(hash)) throw fsFault("invalid_file_hash", "Content hash must be sha256:<64 lowercase hex>");
    if (!allowHash) throw fsFault("unsupported", "Content-hash conditions are only supported for write");
  }
}

function joinPath(dir, name) {
  return dir === "/" ? "/" + name : dir + "/" + name;
}

function baseName(p) {
  const s = String(p || "/").replace(/\/+$/, "");
  return s.slice(s.lastIndexOf("/") + 1);
}

function globRegExp(glob) {
  const g = String(glob || "*");
  if (/[/\\[\]{}]/.test(g)) throw fsFault("invalid_argument", "glob must be a basename pattern (* and ? only)");
  const body = [...g].map((c) => (c === "*" ? ".*" : c === "?" ? "." : c.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))).join("");
  return new RegExp("^" + body + "$", "u");
}

function randomHex(bytes = 16) {
  const out = new Uint8Array(bytes);
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(out);
  else for (let i = 0; i < out.length; i++) out[i] = Math.floor(Math.random() * 256);
  return [...out].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function concatParts(parts, total) {
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }
  return out;
}

async function sha256Tag(bytes) {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) throw fsFault("unsupported", "SHA-256 condition requires WebCrypto");
  const digest = new Uint8Array(await subtle.digest("SHA-256", bytes));
  return "sha256:" + [...digest].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export class TypedFS {
  constructor(nativeCall, options = {}) {
    this.native = nativeCall;
    this.defaultPath = normalizeLogicalPath(options.workdir || "/", "/");
    this.sources = new Map(); // id -> {ref, bytes|null, path|null, size, mediaType, createdAt, upload?:bool}
    this.epoch = randomHex(8);
  }

  roots() {
    return {
      roots: [{
        id: MOBILE_FS_ROOT_ID,
        name: "Mobile",
        default: true,
        native_path: "/",
        path_style: "posix",
        features: { read: true, write: true, atomic_replace: false, conditional_write: "sha256" },
        limits: { directory_entries: 10000 },
      }],
    };
  }

  toFSPath(logical) {
    const abs = normalizeLogicalPath(logical, "/");
    return { root_id: MOBILE_FS_ROOT_ID, segments: abs === "/" ? [] : abs.slice(1).split("/") };
  }

  toLogical(p) {
    if (!p || typeof p !== "object" || Array.isArray(p)) throw fsFault("invalid_argument", "FSPath object required");
    if (p.root_id !== MOBILE_FS_ROOT_ID || !Array.isArray(p.segments)) throw fsFault("invalid_argument", "Unknown fs root_id");
    if (p.segments.some((s) => typeof s !== "string" || !s || s === "." || s === ".." || s.includes("/") || s.includes("\0"))) {
      throw fsFault("invalid_argument", "Invalid FSPath segments");
    }
    return normalizeLogicalPath(p.segments.length ? "/" + p.segments.join("/") : "/");
  }

  toEntry(logicalPath, name, st) {
    const abs = normalizeLogicalPath(logicalPath, "/");
    const dir = st.kind === "directory";
    return {
      path: this.toFSPath(abs),
      name: name || baseName(abs),
      kind: dir ? "directory" : "file",
      size: dir ? 0 : Number(st.size || 0),
      ...(st.mtimeMs ? { modified_at: new Date(st.mtimeMs).toISOString() } : {}),
      media_type: dir ? "" : mimeOf(name || abs),
    };
  }

  async #statRaw(logical) {
    return await this.native("fs_stat", { path: logical });
  }

  async #statFile(logical) {
    const st = await this.#statRaw(logical);
    if (st.kind === "none") throw fsFault("not_found", `path not found: ${logical}`);
    if (st.kind !== "file") throw fsFault("invalid_argument", `not a file: ${logical}`);
    return st;
  }

  async #readRange(logical, offset, length) {
    const parts = [];
    let total = 0;
    while (total < length) {
      const want = Math.min(NATIVE_READ_MAX, length - total);
      const res = await this.native("fs_read", { path: logical, offset: offset + total, length: want });
      const chunk = base64ToBytes(res.dataBase64 || "");
      if (!chunk.length) break; // EOF
      parts.push(chunk);
      total += chunk.length;
    }
    return concatParts(parts, total);
  }

  async #writeAll(logical, bytes) {
    if (!bytes.length) {
      await this.native("fs_write", { path: logical, dataBase64: "", append: false });
      return;
    }
    let first = true;
    for (let off = 0; off < bytes.length; off += WRITE_CHUNK) {
      const chunk = bytes.subarray(off, Math.min(off + WRITE_CHUNK, bytes.length));
      await this.native("fs_write", { path: logical, dataBase64: bytesToBase64(chunk), append: !first });
      first = false;
    }
  }

  #prune() {
    const now = Date.now();
    for (const [id, entry] of this.sources) {
      if (now - entry.createdAt > SOURCE_TTL_MS) this.sources.delete(id);
    }
    while (this.sources.size >= MAX_SOURCES) {
      const oldest = this.sources.keys().next().value;
      if (oldest === undefined) break;
      this.sources.delete(oldest);
    }
  }

  #descriptor(entry) {
    return {
      ref: entry.ref,
      size: entry.size,
      media_type: entry.mediaType,
      seekable: true,
      immutable: !!entry.immutable,
      lifetime: "fs_source",
      ...(entry.sha256 ? { sha256: entry.sha256 } : {}),
    };
  }

  #lookupSource(ref) {
    if (!ref || typeof ref !== "object" || typeof ref.id !== "string") throw fsFault("invalid_argument", "Invalid byte source ref");
    const entry = this.sources.get(ref.id);
    if (!entry || entry.ref.epoch !== ref.epoch || entry.ref.kind !== ref.kind) throw fsFault("expired", "Byte source released or unknown");
    entry.createdAt = Date.now();
    return entry;
  }

  async #checkCondition(logical, condition) {
    if (condition.any) return;
    const st = await this.#statRaw(logical);
    if (condition.absent && st.kind !== "none") throw fsFault("already_exists", `target already exists: ${logical}`);
    if (condition.hash) {
      if (st.kind !== "file") throw fsFault("file_hash_conflict", `hash condition target missing: ${logical}`);
      const bytes = await this.#readRange(logical, 0, st.size || 0);
      if ((await sha256Tag(bytes)) !== condition.hash) throw fsFault("file_hash_conflict", `hash mismatch: ${logical}`);
    }
  }

  async run(method, args = {}) {
    if (!args || typeof args !== "object" || Array.isArray(args)) throw fsFault("invalid_argument", "args must be an object");
    switch (method) {
      case "roots":
      case "home": return method === "roots" ? this.roots() : this.toFSPath(this.defaultPath);
      case "os_home": return this.toFSPath(this.defaultPath);
      case "stat": {
        const logical = this.toLogical(args.path);
        const st = await this.#statRaw(logical);
        if (st.kind === "none") throw fsFault("not_found", `path not found: ${logical}`);
        return this.toEntry(logical, baseName(logical), st);
      }
      case "list": {
        const logical = this.toLogical(args.path);
        await this.#statFileOrDir(logical);
        const res = await this.native("fs_list", { path: logical });
        const all = args.hidden === true || args.all === true;
        const rows = (res.entries || [])
          .filter((e) => all || !String(e.name).startsWith("."))
          .sort((a, b) => String(a.name).localeCompare(String(b.name)));
        const limit = Math.max(1, Number(args.limit) || 100);
        const offset = Math.max(0, Number.parseInt(String(args.cursor || "0"), 10) || 0);
        const slice = rows.slice(offset, offset + limit);
        return {
          entries: slice.map((e) => this.toEntry(joinPath(logical, e.name), e.name, e)),
          next_cursor: offset + limit < rows.length ? String(offset + limit) : "",
          revision: "",
        };
      }
      case "find": {
        const root = this.toLogical(args.path);
        const re = globRegExp(args.glob || "*");
        const maxDepth = Math.max(1, Number(args.depth) || 3);
        const limit = Math.max(1, Number(args.limit) || 200);
        const entries = [];
        let truncated = false;
        const walk = async (dir, depth) => {
          if (truncated || depth > maxDepth) return;
          const res = await this.native("fs_list", { path: dir });
          for (const e of res.entries || []) {
            if (entries.length >= limit) { truncated = true; return; }
            if (String(e.name).startsWith(".") || e.kind === "symlink") continue;
            const child = joinPath(dir, e.name);
            if (e.kind === "directory") {
              if (depth < maxDepth) await walk(child, depth + 1);
            } else if (re.test(e.name)) {
              entries.push(this.toEntry(child, e.name, e));
            }
          }
        };
        await walk(root, 1);
        return { entries, truncated };
      }
      case "read": {
        this.#prune();
        const logical = this.toLogical(args.path);
        const st = await this.#statFile(logical);
        const entry = {
          ref: { id: "src_" + randomHex(12), epoch: this.epoch, kind: "bytes" },
          path: logical, size: Number(st.size || 0), mediaType: mimeOf(logical),
          immutable: true, createdAt: Date.now(),
        };
        this.sources.set(entry.ref.id, entry);
        return this.#descriptor(entry);
      }
      case "source.describe": {
        const entry = this.#lookupSource(args.ref);
        return this.#descriptor(entry);
      }
      case "source.read": {
        const entry = this.#lookupSource(args.ref);
        const offset = Number(args.offset || 0), length = Number(args.length || 0);
        if (offset < 0 || length < 0 || length > RANGE_BYTES) throw fsFault("invalid_argument", "Invalid source range");
        const count = Math.min(length, Math.max(0, entry.size - offset));
        let data = "";
        if (count > 0) {
          const bytes = entry.bytes
            ? entry.bytes.subarray(offset, offset + count)
            : await this.#readRange(entry.path, offset, count);
          data = bytesToBase64(bytes);
        }
        return { data, offset };
      }
      case "source.release": {
        const ref = args.ref || {};
        this.sources.delete(ref.id);
        return { released: true };
      }
      case "upload.open": {
        this.#prune();
        const size = Number(args.size);
        if (!Number.isSafeInteger(size) || size < 0 || size > MAX_UPLOAD_BYTES) throw fsFault("overloaded", "Upload exceeds byte quota");
        const entry = {
          ref: { id: "up_" + randomHex(12), epoch: this.epoch, kind: "bytes" },
          size, received: 0, parts: [], bytes: null, mediaType: args.media_type || "application/octet-stream",
          immutable: true, createdAt: Date.now(), upload: true,
        };
        this.sources.set(entry.ref.id, entry);
        return this.#descriptor(entry);
      }
      case "upload.write": {
        const entry = this.#lookupSource(args.ref);
        if (!entry.upload || entry.bytes) throw fsFault("invalid_argument", "Upload already sealed");
        const bytes = base64ToBytes(String(args.data || ""));
        const offset = Number(args.offset || 0);
        if (offset !== entry.received || offset + bytes.length > entry.size) {
          throw fsFault("invalid_argument", "Upload offset or size mismatch");
        }
        if (bytes.length) entry.parts.push(bytes);
        entry.received += bytes.length;
        return { offset: entry.received };
      }
      case "upload.seal": {
        const entry = this.#lookupSource(args.ref);
        if (entry.received !== entry.size) throw fsFault("invalid_argument", "Upload size incomplete");
        entry.bytes = entry.parts.length ? concatParts(entry.parts, entry.size) : new Uint8Array(0);
        entry.parts = null;
        entry.upload = false;
        if (args.sha256) {
          const tag = await sha256Tag(entry.bytes);
          if (tag !== "sha256:" + String(args.sha256).toLowerCase()) throw fsFault("file_hash_conflict", "Upload SHA-256 mismatch");
        }
        return this.#descriptor(entry);
      }
      case "write": {
        validateCondition(args.condition, true);
        const logical = this.toLogical(args.path);
        await this.#checkCondition(logical, args.condition);
        const entry = this.#lookupSource(args.source);
        if (entry.upload) throw fsFault("invalid_argument", "Upload not sealed");
        let bytes;
        if (entry.bytes) bytes = entry.bytes;
        else {
          const st = await this.#statFile(entry.path);
          bytes = st.size ? await this.#readRange(entry.path, 0, st.size) : new Uint8Array(0);
        }
        await this.#writeAll(logical, bytes);
        const st = await this.#statRaw(logical);
        return this.toEntry(logical, baseName(logical), st);
      }
      case "mkdir": {
        const logical = this.toLogical(args.path);
        const st = await this.#statRaw(logical);
        if (st.kind !== "none") {
          if (st.kind === "directory" && args.exist_ok) return this.toEntry(logical, baseName(logical), st);
          throw fsFault("already_exists", `path already exists: ${logical}`);
        }
        await this.native("fs_mkdir", { path: logical });
        return this.toEntry(logical, baseName(logical), await this.#statRaw(logical));
      }
      case "remove": {
        const logical = this.toLogical(args.path);
        const st = await this.#statRaw(logical);
        if (st.kind === "none") {
          if (args.missing_ok) return { removed: false, path: args.path };
          throw fsFault("not_found", `path not found: ${logical}`);
        }
        if (st.kind === "directory" && !args.recursive) {
          // 非递归删除非空目录交给原生拒绝；空目录允许删
        }
        await this.native("fs_remove", { path: logical, recursive: !!args.recursive });
        return { removed: true, path: args.path };
      }
      case "move": {
        validateCondition(args.condition, false);
        const src = this.toLogical(args.src), dst = this.toLogical(args.dst);
        if (src === "/" || dst === "/") throw fsFault("permission_denied", "Cannot move or replace a root");
        const srcStat = await this.#statRaw(src);
        if (srcStat.kind === "none") throw fsFault("not_found", `path not found: ${src}`);
        const dstStat = await this.#statRaw(dst);
        if (args.condition.absent && dstStat.kind !== "none") throw fsFault("already_exists", `destination already exists: ${dst}`);
        if (args.condition.any && dstStat.kind !== "none") {
          if (src === dst) return this.toEntry(dst, baseName(dst), dstStat);
          const srcDir = srcStat.kind === "directory", dstDir = dstStat.kind === "directory";
          if (srcDir !== dstDir) {
            throw fsFault("invalid_argument", `Cannot overwrite ${dstDir ? "directory" : "file"} with ${srcDir ? "directory" : "file"}: ${dst}`);
          }
          // 原生 fs_move 不覆盖已有目标：先验源存在与同类；目录只用非递归删（非空目录安全失败，绝不递归删光目标）。
          await this.native("fs_remove", { path: dst, recursive: false });
        }
        await this.native("fs_move", { src, dst });
        const st = await this.#statRaw(dst);
        if (st.kind === "none") throw fsFault("internal", "move target missing after move");
        return this.toEntry(dst, baseName(dst), st);
      }
      case "copy": {
        validateCondition(args.condition, false);
        const src = this.toLogical(args.src), dst = this.toLogical(args.dst);
        if (dst === "/") throw fsFault("permission_denied", "Cannot replace a root");
        if (src === "/" || src === dst || dst.startsWith(src + "/")) {
          throw fsFault("invalid_argument", "Cannot copy into the source subtree");
        }
        const srcStat = await this.#statRaw(src);
        if (srcStat.kind === "directory" && !args.condition.absent) {
          throw fsFault("unsupported", "Directory copy requires an absent destination");
        }
        await this.#checkCondition(dst, args.condition);
        const copied = await this.#copyTree(src, dst);
        return { entry: this.toEntry(dst, baseName(dst), await this.#statRaw(dst)), completed: copied };
      }
      default:
        throw fsFault("unsupported", `Unknown typed fs method: ${method}`);
    }
  }

  async #statFileOrDir(logical) {
    const st = await this.#statRaw(logical);
    if (st.kind === "none") throw fsFault("not_found", `path not found: ${logical}`);
    if (st.kind !== "directory") throw fsFault("invalid_argument", `not a directory: ${logical}`);
    return st;
  }

  async #copyTree(src, dst) {
    const st = await this.#statRaw(src);
    if (st.kind === "directory") {
      await this.native("fs_mkdir", { path: dst });
      const res = await this.native("fs_list", { path: src });
      let count = 0;
      for (const e of res.entries || []) {
        if (e.kind === "symlink") continue;
        count += await this.#copyTree(joinPath(src, e.name), joinPath(dst, e.name));
      }
      return count + 1;
    }
    const stF = await this.#statFile(src);
    await this.#writeAll(dst, await this.#readRange(src, 0, stF.size || 0));
    return 1;
  }
}
