# 移动端三端壳（ivec ai）

三端共用一套产品流程与 `window.aicHost` 契约，承载 aic 平台工作区（Agent 会话、技能、文件）。统一设计与验收标准见 [docs/development/mobile.md](../docs/development/mobile.md)，桥与认证协议见 [docs/development/client-bridge.md](../docs/development/client-bridge.md)。

| 端 | 目录 | 包名 / Bundle ID | 工具链 | 当前状态（2026-12-05） |
| --- | --- | --- | --- | --- |
| iOS | `mobile/ios/` | `com.ivec.ai` | Xcode + SwiftUI + WKWebView | 阶段 5 基本落地；完整 Debug 构建与模拟器安装启动已通过，协议同意由登录页勾选承接；登录全流程、真机验收与阶段 6 待做 |
| Android | `mobile/android/` | `com.ivec.ai` | Gradle + Kotlin + WebView | 阶段 5 第一版；尚未构建验证，协议 / 设置等需补齐 |
| HarmonyOS | `mobile/harmonyos/` | `com.ivec.ai` | DevEco Studio + ArkTS / ArkUI | P0 已落地，Debug / Release 未签名 HAP 构建通过（2026-12-05 复验）；真机、signed.app 与阶段 6 待做 |

## 命名约定（2026-11-05 定，软著已下证，继续冻结）

- **应用名**（商店名 = 备案名 = 软著名的锚）：`ivec ai`；品牌与域名使用 `ivec.ai`
- **包名**（三端统一）：`com.ivec.ai`
- **代码层标识**：`aic`（仓库 / 模块 / CLI / API 路径）。`aic` = 开源引擎代号，`ivec` = 官方品牌
- **服务域名**：`ivec-ai.com`（已 ICP 备案，APP 备案与后端访问用）

一句话对外表述：**aic 是开源的 AI agent 引擎；ivec.ai 是官方托管服务与应用。**

## 统一边界

- 工作区复用平台 Web；原生壳负责协议、登录、设置、账户和系统能力。
- 三端不引入跨端 UI 框架，不共享原生 UI 代码；共享桥协议、文案、品牌资产和验收矩阵。
- 原生壳持有 token 并统一刷新，Web Cookie 只是登录态镜像。
- 移动端不承诺后台常驻 Pod 或长连接，可靠任务由服务端调度兜底。
- 文件、分享、剪贴板、通知、深链、主题和语言按 `capabilities` 逐项接入。

## 签名材料

私钥与证书**一律不入库**，本地放在仓库根 `signing/`（已 gitignore），口令在 `signing/PASSWORDS.md`（本地私密，请转存密码管理器）。各端签名与发布准备见 [docs/development/mobile-signing.md](../docs/development/mobile-signing.md)。

取值脚本（输出可抄进备案表的三组值）：

```bash
bash mobile/scripts/sign-fingerprints.sh
```
