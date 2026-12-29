// 将共享 JS Host 运行时打包为单个离线 HTML（内联 IIFE JS，不引用外部脚本/模块/WASM 文件）。
// 默认同步到两端原生资源目录；--no-sync 只写本包 dist/。
import { build } from "esbuild";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const pkgRoot = resolve(here, "..");
const repoRoot = resolve(pkgRoot, "../..");
const noSync = process.argv.includes("--no-sync");

export async function bundleHostHTML() {
  const result = await build({
    entryPoints: [join(pkgRoot, "src/browser-entry.js")],
    bundle: true,
    format: "iife",
    platform: "browser",
    target: ["safari15", "chrome100"],
    minify: true,
    legalComments: "none",
    splitting: false,
    write: false,
  });
  const js = result.outputFiles[0].text.replaceAll("</script", "<\\/script");
  // 本地离线执行器专用页：无外部资源、无 CSP 阻断 WASM 编译。脚本只能来自本安装包。
  const html = `<!doctype html>\n<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>ivec mobile host runtime</title></head><body>\n<script>${js}</script>\n</body></html>\n`;
  return html;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const html = await bundleHostHTML();
  mkdirSync(join(pkgRoot, "dist"), { recursive: true });
  writeFileSync(join(pkgRoot, "dist/mobile-host.html"), html);

  if (!noSync) {
    const targets = [
      join(repoRoot, "mobile/ios/IvecAI/Resources/mobile-host.html"),
      join(repoRoot, "mobile/harmonyos/entry/src/main/resources/rawfile/mobile_host.html"),
    ];
    for (const t of targets) {
      mkdirSync(dirname(t), { recursive: true });
      writeFileSync(t, html);
      console.log("synced", t);
    }
  }
  console.log(`built mobile-host.html (${Buffer.byteLength(html)} bytes)`);
}
