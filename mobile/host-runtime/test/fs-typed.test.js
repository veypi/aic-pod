import test from "node:test";
import { createHash } from "node:crypto";
import assert from "node:assert/strict";
import { TypedFS, MOBILE_FS_ROOT_ID } from "../src/fs-typed.js";

function makeNativeFS() {
  const dirs = new Set(["/"]);
  const files = new Map(); // path -> Buffer
  const ensureParents = (p) => {
    const parts = p.split("/").filter(Boolean).slice(0, -1);
    let cur = "";
    for (const part of parts) { cur += "/" + part; dirs.add(cur); }
  };
  const native = async (method, p) => {
    switch (method) {
      case "fs_stat":
        if (files.has(p.path)) return { kind: "file", size: files.get(p.path).length, mtimeMs: 1700000000000 };
        if (dirs.has(p.path)) return { kind: "directory", size: 0, mtimeMs: 1700000000000 };
        return { kind: "none" };
      case "fs_write": {
        ensureParents(p.path);
        const chunk = Buffer.from(p.dataBase64, "base64");
        const next = p.append && files.has(p.path) ? Buffer.concat([files.get(p.path), chunk]) : chunk;
        files.set(p.path, next);
        return { size: next.length };
      }
      case "fs_read": {
        const b = files.get(p.path);
        if (!b) throw Object.assign(new Error("not found"), { code: "not_found" });
        // 与真实原生一致：单次最多返回 256KiB。
        const want = Math.min(256 * 1024, p.length == null ? 256 * 1024 : p.length);
        const end = Math.min(b.length, p.offset + want);
        return { dataBase64: b.subarray(p.offset, end).toString("base64"), size: b.length };
      }
      case "fs_list": {
        if (!dirs.has(p.path)) throw Object.assign(new Error("dir not found"), { code: "not_found" });
        const prefix = p.path === "/" ? "/" : p.path + "/";
        const out = new Map();
        for (const d of dirs) {
          if (d !== "/" && d.startsWith(prefix) && !d.slice(prefix.length).includes("/")) {
            out.set(d.slice(prefix.length), { name: d.slice(prefix.length), kind: "directory", size: 0, mtimeMs: 1700000000000 });
          }
        }
        for (const [f, buf] of files) {
          if (f.startsWith(prefix) && !f.slice(prefix.length).includes("/")) {
            const name = f.slice(prefix.length);
            out.set(name, { name, kind: "file", size: buf.length, mtimeMs: 1700000000000 });
          }
        }
        return { entries: [...out.values()] };
      }
      case "fs_mkdir": {
        const parts = p.path.split("/").filter(Boolean);
        let cur = "";
        for (const part of parts) { cur += "/" + part; dirs.add(cur); }
        return { ok: true };
      }
      case "fs_remove": {
        if (!files.has(p.path) && !dirs.has(p.path)) throw Object.assign(new Error("missing"), { code: "not_found" });
        if (!p.recursive && dirs.has(p.path)) {
          const prefix = p.path + "/";
          for (const d of dirs) if (d.startsWith(prefix)) throw new Error("directory not empty");
          for (const f of files.keys()) if (f.startsWith(prefix)) throw new Error("directory not empty");
        }
        for (const f of [...files.keys()]) if (f === p.path || f.startsWith(p.path + "/")) files.delete(f);
        for (const d of [...dirs]) if (d !== "/" && (d === p.path || d.startsWith(p.path + "/"))) dirs.delete(d);
        return { ok: true };
      }
      case "fs_move": {
        if (files.has(p.dst) || dirs.has(p.dst)) throw new Error("destination exists");
        if (files.has(p.src)) { files.set(p.dst, files.get(p.src)); files.delete(p.src); return { ok: true }; }
        for (const d of [...dirs]) if (d === p.src || d.startsWith(p.src + "/")) { dirs.add(p.dst + d.slice(p.src.length)); dirs.delete(d); }
        for (const [f, buf] of [...files]) if (f.startsWith(p.src + "/")) { files.set(p.dst + f.slice(p.src.length), buf); files.delete(f); }
        return { ok: true };
      }
      default: throw new Error("unexpected native method " + method);
    }
  };
  return { native, files, dirs };
}

const fp = (segments) => ({ root_id: MOBILE_FS_ROOT_ID, segments });

test("TypedFS binary upload/write/read/source chunk roundtrip and release", async () => {
  const { native } = makeNativeFS();
  const fs = new TypedFS(native);
  const roots = fs.roots();
  assert.equal(roots.roots[0].path_style, "posix");
  assert.equal(roots.roots[0].features.atomic_replace, false);
  assert.deepEqual(await fs.run("home", {}), fp([]));

  const raw = new Uint8Array(60 * 1024 + 123);
  for (let i = 0; i < raw.length; i++) raw[i] = (i * 37) % 256; // 非 UTF-8 二进制
  const up = await fs.run("upload.open", { size: raw.length, media_type: "application/octet-stream" });
  let off = 0;
  while (off < raw.length) {
    const chunk = raw.subarray(off, off + 24 * 1024);
    const r = await fs.run("upload.write", { ref: up.ref, offset: off, data: Buffer.from(chunk).toString("base64") });
    off = r.offset;
  }
  const sealed = await fs.run("upload.seal", { ref: up.ref });
  const written = await fs.run("write", { path: fp(["dir", "blob.bin"]), source: sealed.ref, condition: { absent: true } });
  assert.equal(written.size, raw.length);
  assert.equal(written.path.root_id, MOBILE_FS_ROOT_ID);
  await fs.run("source.release", { ref: sealed.ref });

  await assert.rejects(() => fs.run("write", { path: fp(["dir", "blob.bin"]), source: sealed.ref, condition: { absent: true } }));

  const src = await fs.run("read", { path: fp(["dir", "blob.bin"]) });
  const got = [];
  for (let at = 0; at < src.size; at += 24 * 1024) {
    const len = Math.min(24 * 1024, src.size - at);
    const r = await fs.run("source.read", { ref: src.ref, offset: at, length: len });
    got.push(Buffer.from(r.data, "base64"));
  }
  assert.deepEqual(Buffer.concat(got), Buffer.from(raw));
  await fs.run("source.release", { ref: src.ref });
  await assert.rejects(() => fs.run("source.read", { ref: src.ref, offset: 0, length: 10 }));
});

test("TypedFS mkdir/list pagination/find hidden/move/remove and path safety", async () => {
  const { native } = makeNativeFS();
  const fs = new TypedFS(native);
  await fs.run("mkdir", { path: fp(["work", "sub"]), parents: true });
  await fs.run("mkdir", { path: fp(["work", "sub"]), exist_ok: true });

  const writeText = async (segs, text) => {
    const up = await fs.run("upload.open", { size: Buffer.byteLength(text) });
    await fs.run("upload.write", { ref: up.ref, offset: 0, data: Buffer.from(text).toString("base64") });
    const s = await fs.run("upload.seal", { ref: up.ref });
    const e = await fs.run("write", { path: fp(segs), source: s.ref, condition: { absent: true } });
    await fs.run("source.release", { ref: s.ref });
    return e;
  };
  await writeText(["work", "b.txt"], "b");
  await writeText(["work", "a.txt"], "a");
  await writeText(["work", ".hidden.txt"], "h");
  await writeText(["work", "sub", "c.txt"], "c");

  const page1 = await fs.run("list", { path: fp(["work"]), limit: 2 });
  assert.deepEqual(page1.entries.map((e) => e.name), ["a.txt", "b.txt"]);
  assert.ok(page1.next_cursor);
  const page2 = await fs.run("list", { path: fp(["work"]), limit: 2, cursor: page1.next_cursor });
  assert.deepEqual(page2.entries.map((e) => e.name), ["sub"]);

  const found = await fs.run("find", { path: fp(["work"]), glob: "*.txt", depth: 3 });
  assert.deepEqual(found.entries.map((e) => e.name).sort(), ["a.txt", "b.txt", "c.txt"]);

  await assert.rejects(() => fs.run("move", { src: fp(["work", "a.txt"]), dst: fp(["work", "b.txt"]), condition: { absent: true } }), /already exists/);
  await fs.run("move", { src: fp(["work", "a.txt"]), dst: fp(["work", "a2.txt"]), condition: { absent: true } });
  await assert.rejects(() => fs.run("remove", { path: fp(["work", "sub"]), recursive: false }), /not empty/);
  await fs.run("remove", { path: fp(["work", "sub"]), recursive: true });
  assert.throws(() => fs.toLogical(fp(["..", "x"])), /Invalid FSPath|climb above/);
});

test("TypedFS large file-backed sources read past 256KiB without truncation for write/copy/hash", async () => {
  const { native, files } = makeNativeFS();
  const fs = new TypedFS(native);
  const raw = new Uint8Array(600 * 1024 + 17);
  for (let i = 0; i < raw.length; i++) raw[i] = (i * 13 + 7) % 256;
  files.set("/big.bin", Buffer.from(raw));

  const src = await fs.run("read", { path: fp(["big.bin"]) });
  const written = await fs.run("write", { path: fp(["copy.bin"]), source: src.ref, condition: { absent: true } });
  assert.equal(written.size, raw.length);
  assert.deepEqual(files.get("/copy.bin"), Buffer.from(raw));

  const copied = await fs.run("copy", { src: fp(["big.bin"]), dst: fp(["copy2.bin"]), condition: { any: true } });
  assert.equal(copied.completed, 1);
  assert.deepEqual(files.get("/copy2.bin"), Buffer.from(raw));

  const hex = createHash("sha256").update(raw).digest("hex");
  await fs.run("write", { path: fp(["copy.bin"]), source: src.ref, condition: { hash: "sha256:" + hex } });
  await assert.rejects(
    fs.run("write", { path: fp(["copy.bin"]), source: src.ref, condition: { hash: "sha256:" + "0".repeat(64) } }),
    (e) => e.code === "file_hash_conflict"
  );
});

test("TypedFS strict write conditions, move overwrite and copy guards match Go contract", async () => {
  const { native, files, dirs } = makeNativeFS();
  const fs = new TypedFS(native);
  // 构造两个已存在文件
  const mk = async (segs, text) => {
    const up = await fs.run("upload.open", { size: Buffer.byteLength(text) });
    await fs.run("upload.write", { ref: up.ref, offset: 0, data: Buffer.from(text).toString("base64") });
    const s = await fs.run("upload.seal", { ref: up.ref });
    await fs.run("write", { path: fp(segs), source: s.ref, condition: { any: true } });
  };
  await mk(["src.txt"], "new-content");
  await mk(["dst.txt"], "old");
  await fs.run("mkdir", { path: fp(["adir"]) });
  await fs.run("mkdir", { path: fp(["adir", "inner"]) });

  // 缺 condition / 多字段组合均拒绝
  await assert.rejects(fs.run("write", { path: fp(["src.txt"]), source: { id: "x" } }), (e) => e.code === "invalid_argument");
  await assert.rejects(
    fs.run("write", { path: fp(["src.txt"]), source: { id: "x" }, condition: { absent: true, any: true } }),
    (e) => e.code === "invalid_argument"
  );

  // move: hash 条件 unsupported；{any:true} 覆盖已存在目标；src==dst 不误删
  await assert.rejects(
    fs.run("move", { src: fp(["src.txt"]), dst: fp(["dst.txt"]), condition: { hash: "sha256:" + "0".repeat(64) } }),
    (e) => e.code === "unsupported"
  );
  await fs.run("move", { src: fp(["src.txt"]), dst: fp(["dst.txt"]), condition: { any: true } });
  assert.equal(files.get("/dst.txt").toString(), "new-content");
  assert.equal(files.has("/src.txt"), false);
  await fs.run("move", { src: fp(["dst.txt"]), dst: fp(["dst.txt"]), condition: { any: true } });
  assert.equal(files.get("/dst.txt").toString(), "new-content");

  // copy: 自子树拒绝且不创建目标；根目标拒绝；目录拷贝要求 absent 目标
  await assert.rejects(fs.run("copy", { src: fp(["adir"]), dst: fp(["adir", "sub"]), condition: { absent: true } }), (e) => e.code === "invalid_argument");
  assert.equal(dirs.has("/adir/sub"), false);
  await assert.rejects(fs.run("copy", { src: fp(["adir"]), dst: fp([]), condition: { absent: true } }), (e) => e.code === "permission_denied");
  await assert.rejects(fs.run("copy", { src: fp(["adir"]), dst: fp(["adir2"]), condition: { any: true } }), (e) => e.code === "unsupported");
});

test("TypedFS move {any:true} never deletes destination when source missing or kind mismatched", async () => {
  const { native, files, dirs } = makeNativeFS();
  const fs = new TypedFS(native);
  const mk = async (segs, text) => {
    const up = await fs.run("upload.open", { size: Buffer.byteLength(text) });
    await fs.run("upload.write", { ref: up.ref, offset: 0, data: Buffer.from(text).toString("base64") });
    const s = await fs.run("upload.seal", { ref: up.ref });
    await fs.run("write", { path: fp(segs), source: s.ref, condition: { any: true } });
  };
  await mk(["keep.txt"], "keep-me");
  await mk(["fileSrc.txt"], "src-file");
  await fs.run("mkdir", { path: fp(["nonempty"]) });
  await mk(["nonempty", "child.txt"], "child-data");
  await fs.run("mkdir", { path: fp(["emptyDst"]) });
  await fs.run("mkdir", { path: fp(["dirSrc"]) });
  await mk(["dirSrc", "inside.txt"], "inside-data");

  // src 不存在：dst 必须原样保留
  await assert.rejects(
    fs.run("move", { src: fp(["missing-src"]), dst: fp(["keep.txt"]), condition: { any: true } }),
    (e) => e.code === "not_found"
  );
  assert.equal(files.get("/keep.txt").toString(), "keep-me");

  // 文件覆盖目录 / 目录覆盖文件：拒绝且不碰 dst
  await assert.rejects(
    fs.run("move", { src: fp(["fileSrc.txt"]), dst: fp(["nonempty"]), condition: { any: true } }),
    (e) => e.code === "invalid_argument"
  );
  assert.equal(files.get("/nonempty/child.txt").toString(), "child-data");
  await assert.rejects(
    fs.run("move", { src: fp(["dirSrc"]), dst: fp(["keep.txt"]), condition: { any: true } }),
    (e) => e.code === "invalid_argument"
  );
  assert.equal(files.get("/keep.txt").toString(), "keep-me");

  // 目录覆盖非空目录：非递归删除安全失败，目标子树不丢
  await assert.rejects(
    fs.run("move", { src: fp(["dirSrc"]), dst: fp(["nonempty"]), condition: { any: true } })
  );
  assert.equal(files.get("/nonempty/child.txt").toString(), "child-data");
  assert.equal(files.has("/dirSrc/inside.txt"), true);

  // 目录覆盖空目录、文件覆盖文件：允许成功
  await fs.run("move", { src: fp(["dirSrc"]), dst: fp(["emptyDst"]), condition: { any: true } });
  assert.equal(files.get("/emptyDst/inside.txt").toString(), "inside-data");
  assert.equal(dirs.has("/dirSrc"), false);
  await fs.run("move", { src: fp(["fileSrc.txt"]), dst: fp(["keep.txt"]), condition: { any: true } });
  assert.equal(files.get("/keep.txt").toString(), "src-file");
});
