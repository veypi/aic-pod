#!/usr/bin/env node
// 生成 hvigor 签名口令加密材料，并把口令密文输出到 stdout。
//
// 背景：hvigor 的 build-profile.json5 里 storePassword / keyPassword 不是明文，
// 而是 DevEco 用 AES-128-GCM 加密后的 hex 串；解密密钥由 storeFile 同级的
// material/ 目录派生（fd/ac/ce 三个子目录）。DevEco IDE 在配置签名时自动生成
// 这套材料，命令行构建没有，所以这里按同一算法生成一次。
//
// 用法：
//   SIGN_PASSWORD='<明文口令>' node scripts/gen-sign-material.js [材料根目录]
// 材料根目录默认为 <repo>/signing/harmonyos（即 storeFile 所在目录）。
//
// 输出：两行，第一行 storePassword 密文，第二行 keyPassword 密文。

const crypto = require("crypto");
const fs = require("fs");
const path = require("path");

const COMPONENT = Buffer.from([49, 243, 9, 115, 214, 175, 91, 184, 211, 190, 177, 88, 101, 131, 192, 119]);
const IV_LEN = 12;
const TAG_LEN = 16;

function encrypt(key, plain) {
  const iv = crypto.randomBytes(IV_LEN);
  const cipher = crypto.createCipheriv("aes-128-gcm", key, iv);
  const ct = Buffer.concat([cipher.update(plain), cipher.final()]);
  const tag = cipher.getAuthTag();
  const header = Buffer.alloc(4);
  header.writeInt32BE(4 + IV_LEN + ct.length, 0);
  return Buffer.concat([header, iv, ct, tag]);
}

function decrypt(key, buf) {
  const e = buf.readInt32BE(0);
  const i = buf.length - 4 - e;
  const iv = buf.subarray(4, 4 + i);
  const ct = buf.subarray(4 + i, buf.length - TAG_LEN);
  const tag = buf.subarray(buf.length - TAG_LEN);
  const decipher = crypto.createDecipheriv("aes-128-gcm", key, iv);
  decipher.setAuthTag(tag);
  return Buffer.concat([decipher.update(ct), decipher.final()]);
}

// 目录层级必须与 hvigor 的读取方式一致：
//   material/fd/<子目录>/<单个文件>   三个子目录，每个恰好一个文件（fd 分量）
//   material/ac/<单个文件>            盐值
//   material/ce/<单个文件>            加密后的工作材料
function writeBlobDir(dir, name, bytes) {
  const target = path.join(dir, name);
  fs.mkdirSync(target, { recursive: true });
  fs.writeFileSync(path.join(target, "blob"), bytes);
}

function writeBlobFile(dir, bytes) {
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(path.join(dir, "blob"), bytes);
}

function main() {
  const password = process.env.SIGN_PASSWORD;
  if (!password) {
    console.error("SIGN_PASSWORD 未设置");
    process.exit(1);
  }
  const root = path.resolve(process.argv[2] || path.join(__dirname, "..", "..", "..", "signing", "harmonyos"));
  const material = path.join(root, "material");

  const fd = [crypto.randomBytes(16), crypto.randomBytes(16), crypto.randomBytes(16)];
  const salt = crypto.randomBytes(16);
  const aesKey = crypto.randomBytes(16);

  const mixed = Buffer.alloc(16);
  for (let i = 0; i < 16; i++) mixed[i] = fd[0][i] ^ fd[1][i] ^ fd[2][i] ^ COMPONENT[i];
  const rootKey = crypto.pbkdf2Sync(mixed.toString(), salt, 10000, 16, "sha256");

  writeBlobDir(path.join(material, "fd"), "1", fd[0]);
  writeBlobDir(path.join(material, "fd"), "2", fd[1]);
  writeBlobDir(path.join(material, "fd"), "3", fd[2]);
  writeBlobFile(path.join(material, "ac"), salt);
  writeBlobFile(path.join(material, "ce"), encrypt(rootKey, aesKey));

  const cipher = encrypt(aesKey, Buffer.from(password, "utf8")).toString("hex");

  // 自检：按插件的解密路径回读一遍，确认能还原出明文。
  const check = decrypt(aesKey, Buffer.from(cipher, "hex")).toString("utf8");
  if (check !== password) {
    console.error("自检失败：解密结果与明文不一致");
    process.exit(1);
  }
  console.log(cipher);
}

main();
