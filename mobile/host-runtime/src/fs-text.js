// 实现协议 FSInvocation{method:"text"} 的五动作（read/write/edit/ls/rg），
// 底层调用原生 7 个受管文件原语（契约见 docs/reference/mobile-host.md）。返回 {content, attrs}，attrs 恒为 string map。
import { fsFault } from "./errors.js";
import { base64ToBytes, bytesToBase64 } from "./crypto.js";

const MAX_CONTENT_BYTES = 128 * 1024;
const NATIVE_CHUNK = 64 * 1024;
const WRITE_CHUNK = 256 * 1024;
const MAX_READ_BYTES = 8 * 1024 * 1024;
const MAX_EDIT_BYTES = 4 * 1024 * 1024;
const LS_MAX_NODES = 2000;
const SKIP_DIRS = new Set([
  "node_modules", "vendor", "__pycache__", "bower_components", "dist", "build",
  "target", ".next", ".nuxt", "coverage", ".turbo", ".output",
]);

const encoder = new TextEncoder();
const utf8Len = (s) => encoder.encode(s).length;

export function normalizeLogicalPath(rawPath, fallback = null) {
  let p = rawPath;
  if (p === undefined || p === null || p === "") {
    if (fallback !== null) return fallback;
    throw fsFault("invalid_argument", "path is required");
  }
  if (typeof p !== "string" || p.includes("\0") || !p.startsWith("/")) {
    throw fsFault("invalid_argument", "path must be an absolute logical path starting with /");
  }
  const out = [];
  for (const seg of p.split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") {
      if (!out.length) throw fsFault("invalid_argument", "path must not climb above mobile fs root /");
      out.pop();
      continue;
    }
    out.push(seg);
  }
  return "/" + out.join("/");
}

function joinPath(dir, name) {
  return dir === "/" ? "/" + name : dir + "/" + name;
}

function lineNumbersOf(text, needle) {
  const lines = [];
  const lineStarts = [0];
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") lineStarts.push(i + 1);
  let pos = 0;
  while (true) {
    const idx = text.indexOf(needle, pos);
    if (idx < 0) break;
    // 二分定位行号（1 基）
    let lo = 0, hi = lineStarts.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (lineStarts[mid] <= idx) lo = mid; else hi = mid - 1;
    }
    lines.push(lo + 1);
    pos = idx + Math.max(1, needle.length);
  }
  return lines;
}

function countLines(text) {
  if (!text) return 0;
  let n = 0;
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") n++;
  return text.endsWith("\n") ? n : n + 1;
}

function isTextBytes(bytes) {
  const n = Math.min(bytes.length, 512);
  if (n === 0) return true;
  let bad = 0;
  for (let i = 0; i < n; i++) {
    if (bytes[i] === 0) return false;
    if (bytes[i] < 9 || (bytes[i] > 13 && bytes[i] < 32)) bad++;
  }
  return bad / n < 0.1;
}

function imageMime(bytes) {
  if (bytes.length >= 4 && bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47) return "image/png";
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return "image/jpeg";
  if (bytes.length >= 4 && bytes[0] === 0x47 && bytes[1] === 0x49 && bytes[2] === 0x46 && bytes[3] === 0x38) return "image/gif";
  if (bytes.length >= 12 && String.fromCharCode(...bytes.subarray(0, 4)) === "RIFF" && String.fromCharCode(...bytes.subarray(8, 12)) === "WEBP") return "image/webp";
  return "";
}

function truncateContent(text, maxBytes) {
  const bytes = encoder.encode(text);
  if (bytes.length <= maxBytes) return { text, truncated: false };
  let cut = new TextDecoder("utf-8").decode(bytes.subarray(0, maxBytes)).replace(/\uFFFD+$/, "");
  const lastNl = cut.lastIndexOf("\n");
  if (lastNl >= 0) cut = cut.slice(0, lastNl + 1);
  return { text: cut, truncated: true };
}

function toBase64FromString(text) {
  return bytesToBase64(encoder.encode(text));
}

export class TextFS {
  constructor(nativeCall, options = {}) {
    this.native = nativeCall;
    this.defaultPath = normalizeLogicalPath(options.workdir || "/", "/");
  }

  async run(action, args = {}) {
    if (!args || typeof args !== "object" || Array.isArray(args)) throw fsFault("invalid_argument", "args must be an object");
    switch (action) {
      case "read": return this.read(args);
      case "write": return this.write(args);
      case "edit": return this.edit(args);
      case "ls": return this.ls(args);
      case "rg": return this.rg(args);
      default:
        throw fsFault("unsupported", `fs no longer supports ${action} on mobile JS hosts (supported: read, write, edit, ls, rg)`);
    }
  }

  async #stat(path) {
    return this.native("fs_stat", { path });
  }

  async #readChunk(path, offset, length) {
    return this.native("fs_read", { path, offset, length });
  }

  async #readRangeBytes(path, start, endExclusive) {
    const parts = [];
    let pos = Math.max(0, start);
    while (pos < endExclusive) {
      const want = Math.min(NATIVE_CHUNK, endExclusive - pos);
      const res = await this.#readChunk(path, pos, want);
      const bytes = base64ToBytes(res.dataBase64 || "");
      if (!bytes.length) break;
      parts.push(bytes);
      pos += bytes.length;
    }
    let total = 0;
    for (const p of parts) total += p.length;
    const out = new Uint8Array(total);
    let off = 0;
    for (const p of parts) { out.set(p, off); off += p.length; }
    return out;
  }

  async #readAllBytes(path, maxBytes) {
    const st = await this.#stat(path);
    if (st.kind === "none") throw fsFault("not_found", `file not found: ${path}`);
    if (st.kind !== "file") throw fsFault("invalid_argument", `not a file: ${path}`);
    if ((st.size || 0) > maxBytes) throw fsFault("invalid_argument", `file too large (${st.size} bytes, limit ${maxBytes}): ${path}`);
    return this.#readRangeBytes(path, 0, st.size || 0);
  }

  async #writeAllBytes(path, bytes) {
    if (!bytes.length) {
      await this.native("fs_write", { path, dataBase64: "", append: false });
      return;
    }
    let first = true;
    for (let off = 0; off < bytes.length; off += WRITE_CHUNK) {
      const chunk = bytes.subarray(off, Math.min(off + WRITE_CHUNK, bytes.length));
      await this.native("fs_write", { path, dataBase64: bytesToBase64(chunk), append: !first });
      first = false;
    }
  }

  async read(args) {
    const path = normalizeLogicalPath(args.path);
    const st = await this.#stat(path);
    if (st.kind === "none") throw fsFault("not_found", `file not found: ${path}`);
    if (st.kind === "directory") throw fsFault("invalid_argument", `is a directory (use ls): ${path}`);

    // 图片：整读（≤8MB）产出 image_data；其它二进制返回 mime/size。
    const headBytes = await this.#readRangeBytes(path, 0, Math.min(st.size || 0, 64));
    const imgMime = imageMime(headBytes);
    if (imgMime) {
      const all = (st.size || 0) <= MAX_READ_BYTES ? await this.#readAllBytes(path, MAX_READ_BYTES) : headBytes;
      const attrs = { mime: imgMime, size: String(st.size || 0) };
      if ((st.size || 0) <= MAX_READ_BYTES) attrs.image_data = `data:${imgMime};base64,${bytesToBase64(all)}`;
      return { content: "", attrs };
    }

    if (!isTextBytes(headBytes)) {
      return { content: "", attrs: { mime: "application/octet-stream", size: String(st.size || 0) } };
    }

    // 文本：流式切行（只保留未换行尾巴在 carry，末尾换行不产多余空行）。
    const lines = [];
    const decoder = new TextDecoder("utf-8");
    let pos = 0;
    const size = st.size || 0;
    let carry = "";
    while (pos < size && lines.length < 100000) {
      const want = Math.min(NATIVE_CHUNK, size - pos);
      const res = await this.#readChunk(path, pos, want);
      const chunk = base64ToBytes(res.dataBase64 || "");
      if (!chunk.length) break;
      pos += chunk.length;
      carry += decoder.decode(chunk, { stream: pos < size });
      const lastNl = carry.lastIndexOf("\n");
      if (lastNl >= 0) {
        for (const line of carry.slice(0, lastNl).split("\n")) lines.push(line.replace(/\r$/, ""));
        carry = carry.slice(lastNl + 1);
      }
    }
    if (pos >= size || lines.length < 100000) {
      carry += decoder.decode();
      if (carry.length > 0 && lines.length < 100000) lines.push(carry.replace(/\r$/, ""));
    }

    const total = lines.length;
    let offset = 1, limit = 1000;
    if (args.offset !== undefined && args.offset !== null) offset = Number(args.offset);
    if (args.limit !== undefined && args.limit !== null) {
      const lim = Number(args.limit);
      if (Number.isInteger(lim) && lim >= 1 && lim < 1000) limit = lim;
    }
    const notes = [];
    if (!Number.isInteger(offset) || offset < 1) { notes.push(`offset ${args.offset} must be >= 1`); offset = 1; }
    let start = offset, end;
    if (total === 0) { start = 0; end = 0; }
    else if (offset > total) {
      start = Math.max(1, total - 99);
      end = total;
      notes.push(`offset ${offset} exceeds ${total} lines; showing last ${end - start + 1} lines`);
    } else {
      end = Math.min(total, start + limit - 1);
    }

    let body = "";
    if (total > 0) {
      const buf = [];
      for (let i = start - 1; i < end; i++) buf.push(`${i + 1}\t${lines[i]}\n`);
      body = buf.join("");
    }
    const cut = truncateContent(body, MAX_CONTENT_BYTES);
    if (cut.truncated && total > 0) {
      end = start - 1 + cut.text.split("\n").length - 1;
    }
    const attrs = { total_lines: String(total), range: `${total === 0 ? "0" : start}-${end}` };
    if (notes.length) attrs.note = notes.join("; ");
    return { content: cut.text, attrs };
  }

  async write(args) {
    const path = normalizeLogicalPath(args.path);
    if (typeof args.content !== "string") throw fsFault("invalid_argument", "content is required");
    const bytes = encoder.encode(args.content);
    await this.#writeAllBytes(path, bytes);
    return { content: JSON.stringify({ ok: true, lines: countLines(args.content), bytes: bytes.length }) };
  }

  async edit(args) {
    const path = normalizeLogicalPath(args.path);
    if (!Array.isArray(args.edits) || args.edits.length === 0) throw fsFault("invalid_argument", "edits is required");
    const bytes = await this.#readAllBytes(path, MAX_EDIT_BYTES);
    if (!isTextBytes(bytes)) throw fsFault("invalid_argument", `${path} is not a text file`);
    let content = new TextDecoder("utf-8").decode(bytes);
    const failures = [];
    let applied = 0;

    for (let idx = 0; idx < args.edits.length; idx++) {
      const e = args.edits[idx] || {};
      const i = idx + 1;
      const oldText = typeof e.oldText === "string" ? e.oldText : "";
      const newText = typeof e.newText === "string" ? e.newText : "";
      if (!oldText) { failures.push({ i, reason: "empty-oldText" }); continue; }
      if (oldText === newText) { failures.push({ i, reason: "identical-old-new" }); continue; }
      const matches = lineNumbersOf(content, oldText);
      if (matches.length === 0) {
        failures.push({ i, reason: "not-found" });
      } else if (matches.length > 1) {
        failures.push({ i, reason: "ambiguous", matches });
      } else {
        content = content.replace(oldText, () => newText);
        applied++;
      }
    }

    if (applied > 0) await this.#writeAllBytes(path, encoder.encode(content));
    const out = { ok: failures.length === 0, applied };
    if (failures.length) out.errors = failures;
    return { content: JSON.stringify(out) };
  }

  #matchesGlob(name, glob) {
    // 基础 glob：*（不跨 /，basename 匹配本就不跨目录）、?、[abc]
    let re = "^";
    for (let i = 0; i < glob.length; i++) {
      const ch = glob[i];
      if (ch === "*") re += ".*";
      else if (ch === "?") re += ".";
      else if (ch === "[") {
        const close = glob.indexOf("]", i + 1);
        if (close < 0) { re += "\\["; continue; }
        let cls = glob.slice(i + 1, close);
        if (cls.startsWith("!")) cls = "^" + cls.slice(1);
        re += "[" + cls.replace(/\\/g, "\\\\") + "]";
        i = close;
      } else re += ch.replace(/[.+^${}()|\\]/g, "\\$&");
    }
    re += "$";
    return new RegExp(re).test(name);
  }

  #globAllows(name, globs) {
    if (!Array.isArray(globs) || globs.length === 0) return true;
    let included = false;
    for (const g of globs) {
      if (typeof g !== "string" || !g) continue;
      if (g.startsWith("!")) {
        if (this.#matchesGlob(name, g.slice(1))) return false;
      } else if (this.#matchesGlob(name, g)) {
        included = true;
      }
    }
    return included;
  }

  async ls(args) {
    let depth = 1;
    if (args.depth !== undefined && args.depth !== null) {
      depth = Math.trunc(Number(args.depth));
      if (!Number.isFinite(depth) || depth < 1) depth = 1;
      if (depth > 5) depth = 5;
    }
    const all = args.all === true;
    const rootPath = normalizeLogicalPath(args.path, this.defaultPath);
    const st = await this.#stat(rootPath);
    if (st.kind === "none") throw fsFault("not_found", `path not found: ${rootPath}`);
    if (st.kind !== "directory") {
      return { content: JSON.stringify({ dir: false, name: rootPath.split("/").pop() || "", size: st.size || 0, mod_time: Math.trunc((st.mtimeMs || 0) / 1000) }) };
    }

    const state = { count: 0, truncated: false };
    const build = async (dirPath, level) => {
      const res = await this.native("fs_list", { path: dirPath });
      let entries = (res.entries || []).filter((e) => all || !String(e.name).startsWith("."));
      entries = entries.map((e) => ({ e, path: joinPath(dirPath, e.name) }));
      for (const item of entries) {
        if (item.e.kind === "directory" && SKIP_DIRS.has(item.e.name)) item.skip = true;
      }
      entries.sort((a, b) => ((b.e.mtimeMs || 0) - (a.e.mtimeMs || 0)) || a.e.name.localeCompare(b.e.name));
      const out = [];
      for (const item of entries) {
        if (state.count >= LS_MAX_NODES) { state.truncated = true; break; }
        state.count++;
        const { e } = item;
        const node = {
          name: e.name,
          dir: e.kind === "directory",
          size: e.size || 0,
          mod_time: Math.trunc((e.mtimeMs || 0) / 1000),
        };
        if (node.dir && !item.skip && level < depth) {
          node.items = await build(item.path, level + 1);
        }
        out.push(node);
      }
      return out;
    };

    const items = await build(rootPath, 1);
    return { content: JSON.stringify({ cwd: rootPath, dir: true, items, truncated: state.truncated }) };
  }

  async #walkFiles(rootPath, { maxDepth, all, globs }) {
    const st = await this.#stat(rootPath);
    if (st.kind === "none") throw fsFault("not_found", `path not found: ${rootPath}`);
    if (st.kind !== "directory") return [rootPath];

    const files = [];
    const maxNodes = 20000;
    const walk = async (dir, level) => {
      if (files.length >= maxNodes) return;
      const res = await this.native("fs_list", { path: dir });
      const entries = (res.entries || []).slice().sort((a, b) => a.name.localeCompare(b.name));
      for (const e of entries) {
        if (files.length >= maxNodes) return;
        if (!all && String(e.name).startsWith(".")) continue;
        const full = joinPath(dir, e.name);
        if (e.kind === "directory") {
          if (SKIP_DIRS.has(e.name)) continue;
          if (maxDepth > 0 && level >= maxDepth) continue;
          await walk(full, level + 1);
        } else if (e.kind === "file") {
          if (this.#globAllows(e.name, globs)) files.push(full);
        }
      }
    };
    await walk(rootPath, 0);
    return files;
  }

  async rg(args) {
    const limit = Math.min(200, Math.max(1, Math.trunc(Number(args.limit) || 50)));
    const rgCtx = Math.min(10, Math.max(0, Math.trunc(Number(args.context) || 0)));
    const pattern = typeof args.pattern === "string" ? args.pattern : "";
    const listing = pattern === "";
    if (listing && rgCtx > 0) throw fsFault("invalid_argument", "context is only valid for content search (pattern is required)");
    let re = null;
    if (!listing) {
      let pat = pattern;
      if (!/[A-Z]/.test(pat)) pat = pat; // JS RegExp flag 控制大小写，无需内联 (?i)
      try { re = new RegExp(pat, /[A-Z]/.test(pattern) ? "u" : "iu"); }
      catch (err) { throw fsFault("invalid_argument", `invalid pattern: ${err?.message || err}`); }
    }
    const rootPath = normalizeLogicalPath(args.path, this.defaultPath);
    const maxDepth = args.depth !== undefined && args.depth !== null && Number(args.depth) > 0 ? Math.trunc(Number(args.depth)) : 0;
    const files = await this.#walkFiles(rootPath, { maxDepth, all: args.all === true, globs: args.glob });

    const outFiles = [];
    let rows = 0;
    let truncated = false;
    if (listing) {
      for (const f of files) {
        if (rows >= limit) { truncated = true; break; }
        outFiles.push(f);
        rows++;
      }
      return { content: JSON.stringify({ files: outFiles }), ...(truncated ? { attrs: { truncated: "true" } } : {}) };
    }

    const searchFiles = files.length > 2000 ? files.slice(0, 2000) : files;
    if (files.length > 2000) truncated = true;
    for (const filePath of searchFiles) {
      if (rows >= limit) { truncated = true; break; }
      try {
        const st = await this.#stat(filePath);
        if (!st || st.kind !== "file" || (st.size || 0) > MAX_EDIT_BYTES) continue;
        const bytes = await this.#readAllBytes(filePath, MAX_EDIT_BYTES);
        if (!isTextBytes(bytes)) continue;
        const text = new TextDecoder("utf-8").decode(bytes);
        const lines = text.split("\n");
        const hitIdx = new Set();
        for (let i = 0; i < lines.length; i++) {
          re.lastIndex = 0;
          if (re.test(lines[i])) {
            for (let k = Math.max(0, i - rgCtx); k <= Math.min(lines.length - 1, i + rgCtx); k++) hitIdx.add(k);
          }
        }
        if (!hitIdx.size) continue;
        const sorted = [...hitIdx].sort((a, b) => a - b);
        const matches = [];
        for (const idx of sorted) {
          if (rows >= limit) { truncated = true; break; }
          re.lastIndex = 0;
          const selfHit = re.test(lines[idx]);
          const entry = { line: idx + 1, text: lines[idx].replace(/\r$/, "") };
          if (!selfHit) entry.ctx = true;
          matches.push(entry);
          rows++;
        }
        if (matches.length) outFiles.push({ path: filePath, matches });
        if (truncated) break;
      } catch {
        // 单个文件读取失败跳过（与 rg 忽略权限错误文件一致），不中断整次搜索。
      }
    }
    const content = JSON.stringify({ files: outFiles });
    const attrs = {};
    if (truncated) attrs.truncated = "true";
    if (utf8Len(content) > MAX_CONTENT_BYTES) {
      // 行上限已限制体量，兜底再截一次保证契约上限。
      return { content: truncateContent(content, MAX_CONTENT_BYTES).text, attrs: { ...attrs, truncated: "true" } };
    }
    return { content, ...(Object.keys(attrs).length ? { attrs } : {}) };
  }
}

export function contentBase64ForText(text) {
  return toBase64FromString(text);
}
