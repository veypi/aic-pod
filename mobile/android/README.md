# ivec ai · Android 壳

Android 原生壳（早期第一版），工作区（Agent 会话、技能、文件）复用平台 Web。

> **状态与边界**：代码尚未经过本机 Gradle 构建验证（整理环境无 Android SDK / Gradle）。当前**不含**内嵌 JS Host 执行端（`exec_lang` 能力未实现）；协议同意页、完整设置页、验证码/第三方登录和文件/分享/通知等系统桥能力也未补齐。在跑通构建与真机流程验收前，**不能视为可运行或可上架版本**。
> 统一壳契约见 [../../docs/reference/mobile.md](../../docs/reference/mobile.md)，桥契约见 [../../docs/reference/client-bridge.md](../../docs/reference/client-bridge.md)。

| 项 | 值 |
| --- | --- |
| 应用名 | `ivec ai` |
| `applicationId` / `namespace` | `com.ivec.ai` |
| `compileSdk` / `targetSdk` / `minSdk` | 34 / 34 / 26（JDK 17） |
| 默认服务器与工作区 | `https://ivec-ai.com` + `WORKSPACE_PATH = "/"`（`MainActivity.kt`，已与其他端统一为根路径） |

密码登录与注册使用安装包 `assets/opaque` 内的 OPAQUE WASM 本地计算，原生网络层只发协议消息到 `/vb/api/auth/password/login/begin|finish` 与 `/password/register/begin|finish`，不发送明文密码、不从服务器下载 WASM。登录档案由 `AuthManager` + `CredentialStore`（Keystore AES/GCM）保存，原生网络请求补同源 `Origin` 头。

## 目录结构

```text
mobile/android/
├── build.gradle.kts
├── settings.gradle.kts
└── app/
    ├── build.gradle.kts           # 含 syncL10n：从 ../../client-bridge/l10n.json 复制文案
    └── src/main/
        ├── AndroidManifest.xml
        └── java/com/ivec/ai/
            ├── MainActivity.kt    # 登录面板 ↔ 工作区 WebView、桥 call 分发
            ├── auth/              # AuthManager / AuthModels / CredentialStore / OpaqueClient
            ├── bridge/AicHostBridge.kt # window.aicHost 注入脚本与 JavascriptInterface 桥
            └── util/L10n.kt       # 读取 assets/l10n.json
```

## 桥契约实现现状

统一协议见 [`docs/reference/client-bridge.md`](../../docs/reference/client-bridge.md)。Android 当前注入：

- `window.aicHost`：`version: 1`、`platform: "android"`、`capabilities`（`auth: true, accountDelete: true`，`settings/share/clipboard/files/notify/external/deeplink/theme/locale` 均为 `false`；**不声明** `pageStorage`、`nearby`、`screenshot`）、`preferences`、`call(method, params)`、`on(event, handler)`、`off(event, handler)`。`window.aicHost.fs` / `nearby` 子对象不提供。
- 原生 `call` switch 实际处理：`app_info`、`auth_state`、`auth_refresh`、`auth_sign_out`、`auth_open_login`、`account_delete`、`page_error`（其它方法如 `settings_open` 明确返回 `unsupported aicHost method` 错误）。
- 事件通道支持 `on`/`off` 订阅；原生侧调用方在登录/切服等关键动作后应主动重读 `auth_state`（平台适配层也会刷新 Cookie）。

## 构建（需先配置 Android SDK 与 Gradle）

本目录未提交 `gradlew` wrapper，需使用本机安装的 `gradle` 或 Android Studio 导入后运行 Gradle：

```bash
# 先在 local.properties 配置 sdk.dir=/path/to/Android/sdk（或 export ANDROID_HOME）
cd mobile/android
gradle :app:assembleDebug
```

依赖 `androidx.webkit:webkit:1.11.0` 与 `kotlinx-coroutines-android:1.8.1`，从 Google Maven / Maven Central 解析。构建前 `preBuild` 会运行 `syncL10n` 把仓根 `client-bridge/l10n.json` 复制到 `app/src/main/assets/l10n.json`（该生成文件已 gitignore）。

若后续引入 JVM 单测或仪器测试，先补充 `testImplementation` 依赖与测试目录；不要把未运行过的 Gradle 构建写成“已通过”。
