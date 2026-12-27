// 活体集成测试客户端（被 aic/libs/host 的 Go 集成测试拉起）：
// 使用真实 wsconnect 连 NATS WebSocket、真实 K_tool 验签与真实 QuickJS 沙箱执行脚本。
import { MobileHostClient } from "../src/host-client.js";

const serverOrigin = process.env.AIC_SERVER_ORIGIN;
const credential = process.env.AIC_CREDENTIAL;

const files = new Map();
const nativeBridge = {
  async invoke(method, params) {
    if (method === "server_time") return { server_ms: Date.now() };
    if (method === "battery") return { level: 0.77, charging: false, state: "unplugged" };
    if (method === "device_info") return { os: "harmonyos", model: "LiveTest", os_version: "6.0" };
    if (method === "fs_stat") {
      const v = files.get(params.path);
      return v === undefined ? { kind: "none" } : { kind: "file", size: v.length, mtimeMs: 1 };
    }
    if (method === "fs_write") {
      files.set(params.path, Buffer.from(params.dataBase64, "base64").toString("utf8"));
      return { size: files.get(params.path).length, mtimeMs: 2 };
    }
    if (method === "fs_read") {
      const v = files.get(params.path);
      if (v === undefined) { const e = new Error("not found"); e.code = "not_found"; throw e; }
      const buf = Buffer.from(v).subarray(params.offset || 0, (params.offset || 0) + (params.length || 65536));
      return { dataBase64: buf.toString("base64"), size: v.length, mtimeMs: 1 };
    }
    const e = new Error("unsupported live method " + method);
    e.code = "unsupported";
    throw e;
  },
};

const client = new MobileHostClient({
  bridge: nativeBridge,
  onStatus: (s) => {
    process.stdout.write("STATUS " + JSON.stringify(s) + "\n");
  },
  log: (line) => {
    process.stdout.write("LOG " + line + "\n");
  },
});

client.start({
  serverOrigin,
  credential,
  deviceType: "harmonyos",
  deviceName: "Live-Node-Host",
  hostname: "live-node",
  version: "v0.1.0",
  numCpu: 4,
  arch: "arm64",
}).then(() => {
  process.stdout.write("STARTED\n");
}).catch((err) => {
  process.stdout.write("FATAL " + String(err?.stack || err) + "\n");
});

process.stdin.setEncoding("utf8");
process.stdin.on("end", async () => {
  await client.stop();
  process.exit(0);
});
process.on("SIGTERM", async () => { await client.stop(); process.exit(0); });
process.stdin.resume();
