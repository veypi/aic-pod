#!/usr/bin/env node
/**
 * sync-cua.mjs — 把固定版本的 cua-driver 纯二进制（-binary 资产）同步到
 * resources/<mygo 平台>/aic_cua/，供 MyGo 桌面版内嵌（mygo build 打进产物资源目录）。
 *
 * 运行时由 cmd/aic 注入 AIC_CUA_BUNDLE_DIR，cua 启动器以 embedded 模式
 * （CUA_DRIVER_EMBEDDED=1）spawn 官方 cua-driver：macOS 的 TCC 授权归宿主
 * com.ivec.ai，与系统已装的 CuaDriver（com.trycua.driver）完全隔离。
 *
 * 版本固定 + sha256 校验：build/cua.json（升级 = 改 tag/sha256 后重跑；--force 强制重下）。
 * 平台：--platform <mygo 平台目录>（darwin/darwin-arm64/windows-amd64/linux-amd64），
 * 缺省按构建机；darwin 为 universal 纯二进制，输出 resources/darwin/aic_cua（全架构共享）。
 * 布局（resources/<平台>/ 的生成物已 gitignore，不进仓库；0.88.0 起光标主题已内置/退役）：
 *   darwin/aic_cua/cua-driver                       ← darwin-universal-binary.tar.gz
 *   windows-amd64/aic_cua/{cua-driver.exe, cua-driver-uia.exe} ← windows-x86_64-binary.zip
 *   linux-amd64/aic_cua/{cua-driver, wayland-helper/} ← linux-x86_64-binary.tar.gz
 *   仅复制 keep 集合与上游许可证、第三方声明（SDK dylib/node runtime 不需要，走 MCP stdio）。
 *
 * 幂等：resources/<平台>/.stamp-aic_cua 记录 tag+file+sha256，命中即跳过。
 */
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { extractTarGz, extractZip } from "./extract-archive.mjs";

const buildDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const rootDir = path.resolve(buildDir, "..");
const cfg = JSON.parse(fs.readFileSync(path.join(buildDir, "cua.json"), "utf8"));

// --platform <mygo 平台目录>：darwin / darwin-arm64 / windows-amd64 / linux-amd64。
// 缺省按构建机平台。cua.json 的资产按 darwin/win32/linux 索引；darwin 是 universal
// 纯二进制，统一输出到 resources/darwin/aic_cua（全 darwin 架构共享）。
const platformArg = process.argv.indexOf("--platform");
const mygoPlatform = platformArg > -1
  ? process.argv[platformArg + 1]
  : (process.platform === "darwin" ? "darwin" : process.platform === "win32" ? "windows-amd64" : "linux-amd64");
const platformKey = mygoPlatform.startsWith("darwin") ? "darwin" : mygoPlatform.startsWith("windows") ? "win32" : "linux";
const asset = cfg.assets[platformKey];
if (!asset) {
  console.error(`[sync-cua] build/cua.json 缺少 ${platformKey} 资产配置`);
  process.exit(1);
}

const resourcesRoot = path.join(rootDir, "resources");
const outPlatform = platformKey === "darwin" ? "darwin" : mygoPlatform;
const destDir = path.join(resourcesRoot, outPlatform, "aic_cua");
const stampPath = path.join(resourcesRoot, outPlatform, `.stamp-aic_cua`);
const stamp = `${cfg.tag} ${asset.file} ${asset.sha256}`;
const force = process.argv.includes("--force");

if (!force && fs.existsSync(stampPath) && fs.readFileSync(stampPath, "utf8").trim() === stamp &&
    [...asset.keep, "LICENSE", "THIRD_PARTY_NOTICES.md"].every(name => fs.existsSync(path.join(destDir, name)))) {
  console.log(`[sync-cua] up to date: cua-driver ${cfg.version} (${platformKey})`);
  process.exit(0);
}

const url = `https://github.com/${cfg.repo}/releases/download/${cfg.tag}/${asset.file}`;
const assetArgIdx = process.argv.indexOf("--asset");
const localAsset = assetArgIdx > -1 ? process.argv[assetArgIdx + 1] : process.env.CUA_DRIVER_ASSET || "";

const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "aic-cua-"));
try {
  const archive = path.join(tmp, asset.file);
  if (localAsset) {
    console.log(`[sync-cua] 本地资产: ${localAsset}`);
    fs.copyFileSync(localAsset, archive);
  } else {
    console.log(`[sync-cua] download cua-driver ${cfg.version}: ${asset.file}`);
    await download(archive, url);
  }
  const sha = crypto.createHash("sha256").update(fs.readFileSync(archive)).digest("hex");
  if (sha !== asset.sha256) {
    console.error(`[sync-cua] sha256 校验失败\n  got  ${sha}\n  want ${asset.sha256}`);
    process.exit(1);
  }

  const extractDir = path.join(tmp, "x");
  fs.mkdirSync(extractDir);
  if (asset.file.endsWith(".zip")) {
    extractZip(archive, extractDir);
  } else {
    extractTarGz(archive, extractDir);
  }

  const payloadRoot = findPayloadRoot(extractDir, asset.payload);
  if (!payloadRoot) {
    console.error(`[sync-cua] ${asset.file} 内找不到 ${asset.payload}`);
    process.exit(1);
  }

  fs.rmSync(destDir, { recursive: true, force: true });
  fs.mkdirSync(destDir, { recursive: true });
  // 只取运行必需的 keep 集合（cua.json）：0.88.0 的 -binary 发行包还带 SDK
  // dylib/dll/so、abi 头文件与 node runtime，纯 MCP stdio 运行不需要，不随包分发。
  // darwin 只需 cua-driver（光标主题已内置，独立 cua-cursor-theme 不再随上游发布）；
  // win32 保留 cua-driver-uia.exe（二进制内引用的高完整性 UIAccess worker）；
  // linux 保留 wayland-helper/（org.cua.WinRects GNOME Shell 扩展与安装脚本）。
  const keep = new Set(asset.keep || [asset.payload]);
  const missing = [...keep].filter((name) => !fs.existsSync(path.join(payloadRoot, name)));
  if (missing.length > 0) {
    console.error(`[sync-cua] ${asset.file} 内缺少：${missing.join(", ")}（上游布局变更？核对 cua.json keep）`);
    process.exit(1);
  }
  for (const name of fs.readdirSync(payloadRoot)) {
    if (keep.has(name) || /^(LICENSE|THIRD_PARTY_NOTICES)(\.|$)/i.test(name)) {
      copyEntry(path.join(payloadRoot, name), path.join(destDir, name));
    }
  }
  // -binary 资产不含合规文件，从上游仓库补（MIT 许可 + 第三方声明必须随二进制分发）。
  await downloadLicenses(destDir);
  fs.writeFileSync(stampPath, `${stamp}\n`);
  console.log(`[sync-cua] → ${path.relative(rootDir, destDir)} (${asset.payload})`);
} finally {
  fs.rmSync(tmp, { recursive: true, force: true });
}

// download 先试 curl（走系统 CA/代理），失败回退 Node fetch；两者都失败给出
// --asset 手动通道提示（受限环境 / 离线 CI 用 CUA_DRIVER_ASSET 或 --asset <file>）。
async function download(dest, url) {
  try {
    execFileSync("curl", ["-fsSL", "--retry", "3", "--retry-delay", "2", "-o", dest, url], {
      stdio: ["ignore", "inherit", "inherit"],
    });
    return;
  } catch (err) {
    console.warn(`[sync-cua] curl 下载失败（exit ${err.status ?? err.message}），回退 Node fetch…`);
  }
  try {
    const res = await fetch(url, { redirect: "follow" });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    fs.writeFileSync(dest, Buffer.from(await res.arrayBuffer()));
  } catch (err) {
    console.error(`[sync-cua] 下载失败：${err.message}\n  手动下载后重跑：node scripts/sync-cua.mjs --asset <下载的文件>\n  URL: ${url}`);
    process.exit(1);
  }
}

// downloadLicenses 补齐 -binary 资产不含的合规文件（固定到 cfg.tag 对应 tag，保证与
// 二进制版本严格一致）。下载失败即失败——合规文件必须随二进制分发。
async function downloadLicenses(destDir) {
  const files = [
    [`https://raw.githubusercontent.com/trycua/cua/${cfg.tag}/LICENSE.md`, "LICENSE"],
    [`https://raw.githubusercontent.com/trycua/cua/${cfg.tag}/libs/cua-driver/rust/THIRD_PARTY_NOTICES.md`, "THIRD_PARTY_NOTICES.md"],
  ];
  for (const [url, name] of files) {
    console.log(`[sync-cua] 合规文件: ${name}`);
    await download(path.join(destDir, name), url);
  }
}

// findPayloadRoot 递归查找含 payload 的目录（发行包顶层目录名随版本变化，最多下钻 3 层）。
function findPayloadRoot(root, payloadName, depth = 0) {
  if (fs.existsSync(path.join(root, payloadName))) return root;
  if (depth >= 3) return null;
  for (const ent of fs.readdirSync(root, { withFileTypes: true })) {
    if (!ent.isDirectory()) continue;
    const hit = findPayloadRoot(path.join(root, ent.name), payloadName, depth + 1);
    if (hit) return hit;
  }
  return null;
}

// copyEntry 保留可执行位/符号链接（macOS 用 ditto：签名/xattr 原样，codesign 不失效）。
function copyEntry(from, to) {
  if (process.platform === "darwin") {
    execFileSync("ditto", [from, to], { stdio: "inherit" });
    return;
  }
  if (process.platform === "win32") {
    // 同上：不走 PowerShell cmdlet，用 Node 自带的 fs.cpSync（Node ≥ 16.7）。
    fs.cpSync(from, to, { recursive: true, force: true });
    return;
  }
  execFileSync("cp", ["-a", from, to], { stdio: "inherit" });
}
