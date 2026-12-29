# mobile-host-runtime

iOS 与 HarmonyOS 共用的 JS Host 运行时：在壳持有的隐藏 WebView 中运行 AIC 协议（`protocol = "aic/1"`，与 Go `ToolProtocol` 同源）的 Host 客户端（NATS `wsconnect` + WebCrypto K_tool 签名验签 + caps/presence），`exec` 用内嵌 QuickJS WASM 沙箱执行 async JS 脚本，`fs` 通过原生受管文件原语实现 `Method="text"` 五动作。

协议与原生桥契约唯一事实源：[`docs/reference/mobile-host.md`](../../docs/reference/mobile-host.md)。

## 开发与打包

```sh
npm install --no-audit --no-fund   # 按 package-lock.json 安装锁定依赖
npm test                           # node 单测 + 离线 HTML/QuickJS WASM 打包冒烟
npm run build                      # esbuild 打单文件 IIFE 内联 mobile-host.html 并同步到两端资源目录
```

`npm run build` 输出：
- `dist/mobile-host.html`（本包构建产物，gitignored）
- `../ios/IvecAI/Resources/mobile-host.html`（iOS Bundle 资源）
- `../harmonyos/entry/src/main/resources/rawfile/mobile_host.html`（鸿蒙 `$rawfile('mobile_host.html')`）

改动 `src/` 后需重新 `npm run build` 并重打对应 App 包；纯 JS 源码测试直接走 Node ESM，无需先 build。
