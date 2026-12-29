import test from "node:test";
import assert from "node:assert/strict";
import { TextFS, normalizeLogicalPath } from "../src/fs-text.js";
import { base64ToBytes, bytesToBase64 } from "../src/crypto.js";

function makeMemNative() {
  const files = new Map(); // path -> Uint8Array
  const dirs = new Set(["/"]);
  const keyDir = (p) => (p.endsWith("/") ? p.slice(0, -1) : p);
  const parent = (p) => { const i = p.lastIndexOf("/"); return i <= 0 ? "/" : p.slice(0, i); };
  const ensureDirs = (p) => {
    let cur = parent(p);
    const chain = [];
    while (!dirs.has(cur) && cur !== "/") { chain.push(cur); cur = parent(cur); }
    for (const d of chain.reverse()) dirs.add(d);
  };
  const native = async (method, p) => {
    if (method === "fs_stat") {
      if (dirs.has(keyDir(p.path))) return { kind: "directory", mtimeMs: 100 };
      if (files.has(p.path)) return { kind: "file", size: files.get(p.path).length, mtimeMs: 100 };
      return { kind: "none" };
    }
    if (method === "fs_read") {
      const b = files.get(p.path);
      if (!b) throw Object.assign(new Error("missing"), { code: "not_found" });
      return { dataBase64: bytesToBase64(b.subarray(p.offset || 0, (p.offset || 0) + (p.length || b.length))), size: b.length, mtimeMs: 100 };
    }
    if (method === "fs_write") {
      const bytes = base64ToBytes(p.dataBase64);
      ensureDirs(p.path);
      if (p.append && files.has(p.path)) {
        const prev = files.get(p.path);
        const next = new Uint8Array(prev.length + bytes.length);
        next.set(prev); next.set(bytes, prev.length);
        files.set(p.path, next);
      } else files.set(p.path, bytes);
      return { size: files.get(p.path).length, mtimeMs: 200 };
    }
    if (method === "fs_list") {
      const dir = keyDir(p.path);
      if (!dirs.has(dir)) throw Object.assign(new Error("no dir"), { code: "not_found" });
      const seen = new Map();
      for (const d of dirs) {
        if (d !== dir && parent(d) === dir) seen.set(d.slice(dir === "/" ? 1 : dir.length + 1), { name: d.slice(dir === "/" ? 1 : dir.length + 1), kind: "directory", mtimeMs: 100 });
      }
      for (const [fp, b] of files) {
        if (parent(fp) === dir) seen.set(fp.slice(dir === "/" ? 1 : dir.length + 1), { name: fp.slice(dir === "/" ? 1 : dir.length + 1), kind: "file", size: b.length, mtimeMs: 100 });
      }
      return { entries: [...seen.values()].sort((a, b) => a.name.localeCompare(b.name)) };
    }
    if (method === "fs_mkdir") { ensureDirs(p.path + "/x"); dirs.add(p.path); return { ok: true }; }
    throw new Error("unhandled " + method);
  };
  return { native, files, dirs };
}

test("logical path normalization rejects traversal above root", () => {
  assert.equal(normalizeLogicalPath("/a/./b/../c.txt"), "/a/c.txt");
  assert.equal(normalizeLogicalPath("", "/"), "/");
  assert.throws(() => normalizeLogicalPath("/../etc/passwd"));
  assert.throws(() => normalizeLogicalPath("../../x"));
  assert.throws(() => normalizeLogicalPath("relative.txt"));
  assert.throws(() => normalizeLogicalPath("/a\0b"));
});

test("fs read/write/edit/ls/rg round trip", async () => {
  const { native } = makeMemNative();
  const fs = new TextFS(native);

  const w = await fs.run("write", { path: "/notes/a.txt", content: "hello\nworld\n" });
  assert.deepEqual(JSON.parse(w.content), { ok: true, lines: 2, bytes: 12 });

  const r1 = await fs.run("read", { path: "/notes/a.txt" });
  assert.equal(r1.content, "1\thello\n2\tworld\n");
  assert.equal(r1.attrs.total_lines, "2");
  assert.equal(r1.attrs.range, "1-2");

  const r2 = await fs.run("read", { path: "/notes/a.txt", offset: 99 });
  assert.equal(r2.attrs.range, "1-2");
  assert.match(r2.attrs.note, /exceeds/);

  const ed = await fs.run("edit", { path: "/notes/a.txt", edits: [
    { oldText: "world", newText: "ivec" },
    { oldText: "missing", newText: "x" },
  ] });
  const edOut = JSON.parse(ed.content);
  assert.equal(edOut.ok, false);
  assert.equal(edOut.applied, 1);
  assert.equal(edOut.errors[0].reason, "not-found");
  const after = await fs.run("read", { path: "/notes/a.txt" });
  assert.equal(after.content, "1\thello\n2\tivec\n");

  await fs.run("write", { path: "/notes/sub/b.js", content: "const x = 1;\n// TODO mobile\n" });
  await fs.run("write", { path: "/notes/.hidden", content: "secret\n" });

  const ls = JSON.parse((await fs.run("ls", { path: "/notes", depth: 2 })).content);
  assert.equal(ls.dir, true);
  assert.equal(ls.items.some((i) => i.name === ".hidden"), false);
  assert.equal(ls.items.some((i) => i.name === "sub" && Array.isArray(i.items)), true);

  const rgFiles = JSON.parse((await fs.run("rg", { path: "/notes" })).content);
  assert.ok(rgFiles.files.includes("/notes/a.txt"));
  assert.equal(rgFiles.files.some((p) => p.includes(".hidden")), false);

  const rgHits = JSON.parse((await fs.run("rg", { path: "/notes", pattern: "todo" })).content);
  assert.equal(rgHits.files.length, 1);
  assert.equal(rgHits.files[0].path, "/notes/sub/b.js");
  assert.equal(rgHits.files[0].matches[0].line, 2);
});

test("large write chunks through 256KiB native limit without corruption", async () => {
  const { native, files } = makeMemNative();
  const fs = new TextFS(native);
  const big = "汉".repeat(200000); // 600KB UTF-8
  await fs.run("write", { path: "/big.txt", content: big });
  const stored = new TextDecoder().decode(files.get("/big.txt"));
  assert.equal(stored, big);
  const r = await fs.run("read", { path: "/big.txt" });
  assert.equal(r.attrs.total_lines, "1");
});
