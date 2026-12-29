# 移动端原生壳（ivec ai）

`mobile/` 放三端原生壳与移动端内嵌 JS Host 运行时。本文件只给入口与构建导航；跨端产品契约、桥契约和签名上架流程只看 `docs/` 下的唯一源：

- 壳产品、认证、设置与生命周期：[../docs/reference/mobile.md](../docs/reference/mobile.md)
- 工作区 `window.aicHost` 桥契约：[../docs/reference/client-bridge.md](../docs/reference/client-bridge.md)
- 内嵌 JS Host 执行端契约（iOS / HarmonyOS）：[../docs/reference/mobile-host.md](../docs/reference/mobile-host.md)
- 近场蓝牙发现与 direct 配置：[../docs/reference/nearby.md](../docs/reference/nearby.md)
- 签名、APP 备案与商店上架：[../docs/guides/release.md](../docs/guides/release.md)

| 端 / 子工程 | 目录 | 包名 / Bundle ID | 工具链 | 当前状态摘要 |
| --- | --- | --- | --- | --- |
| iOS 壳（含 Watch 附属端） | `ios/` | `com.ivec.ai` | Xcode + SwiftUI + WKWebView | 原生壳 + 内嵌 JS Host（`exec_lang="js"`）+ 工作区 BLE Nearby 桥；构建与测试脚本在 `ios/scripts/` |
| HarmonyOS 壳 | `harmonyos/` | `com.ivec.ai` | DevEco Studio + ArkTS / ArkUI + ArkWeb（API 26） | 原生壳 + 内嵌 JS Host（日程/受管 fs 原生方法）；上架需 DevEco `assembleApp` 产出 `-signed.app` |
| Android 壳 | `android/` | `com.ivec.ai` | Gradle + Kotlin + WebView | 早期壳（无内嵌 JS Host）；尚未在本机配置 Android SDK 做 Gradle 构建验证，不视为可运行发布版 |
| JS Host 运行时 | `host-runtime/` | 纯 JS/WASM 单文件包 | Node 22+ / esbuild / QuickJS WASM | 打包出内联 `mobile-host.html` 同步进 iOS Bundle 与鸿蒙 rawfile，详见其 [README](host-runtime/README.md) |

## 统一命名（软著 / APP 备案 / 上架冻结）

- **应用名**：`ivec ai`（全小写 `ai`，软著、APP 备案、商店名称锚点）。
- **品牌与域名**：`ivec.ai`（App 内品牌展示标记）；**服务与备案域名**：`ivec-ai.com`（默认服务器 `https://ivec-ai.com`）。
- **包名**：`com.ivec.ai`；**代码层标识**：`aic`；**默认工作区路径**：`/`（三端 `WORKSPACE_PATH` 已统一为 `/`）。

一句话：**aic 是开源的 AI agent 引擎；ivec.ai 是官方托管服务与应用。**

## 共同边界

- 工作区复用平台 Web；原生壳负责登录协议勾选、认证 token 与 Cookie 镜像、原生设置、系统权限与桥入口。
- 原生壳持有 token 并单一执行者刷新；refresh token 不进 WebView。
- 移动端内嵌 JS Host 与 App 同进程同生命周期，退后台挂起即离线，不伪造常驻后台 Pod。
- 文案单一源在仓根 `client-bridge/l10n.json`；品牌图标生成器与规格见 [../docs/reference/brand-assets.md](../docs/reference/brand-assets.md)。

## 签名材料提醒

私钥、证书、Profile 与口令文件放在仓库根 `signing/`（已 gitignore，口令建议存密码管理器），**绝不提交 Git**。鸿蒙 keystore 的别名（脚本中为 `ivec AI`）是签名别名，与应用展示名 `ivec ai` 不是同一字段，详见 [../docs/guides/release.md](../docs/guides/release.md)。

```bash
bash mobile/scripts/sign-fingerprints.sh   # 输出备案填表用的公开指纹信息
```
