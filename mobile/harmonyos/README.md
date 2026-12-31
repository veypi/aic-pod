# ivec ai · HarmonyOS 壳与内嵌执行端

HarmonyOS 原生壳（Stage + ArkTS / ArkUI / ArkWeb，API 26）。工作区复用平台 Web；原生层负责登录/注册（含协议勾选与华为账号登录）、设置、账户、Asset Store 凭据，以及与 App 同生命周期的**内嵌 JS Host 执行端**（隐藏 ArkWeb 运行 `mobile/host-runtime`）。

跨端契约唯一源：

- 壳流程与安全：[../../docs/reference/mobile.md](../../docs/reference/mobile.md)
- 内嵌 JS Host 与原生方法契约：[../../docs/reference/mobile-host.md](../../docs/reference/mobile-host.md)
- 工作区 `window.aicHost` 桥：[../../docs/reference/client-bridge.md](../../docs/reference/client-bridge.md)
- 签名、备案与 AGC 上架：[../../docs/guides/release.md](../../docs/guides/release.md)

| 项 | 值 |
| --- | --- |
| 应用名（展示字符串） | `ivec ai`（`AppScope` / 资源 label 保持该名称） |
| bundleName | `com.ivec.ai` |
| 工程模型与 SDK | Stage + ArkTS / ArkUI / ArkWeb；compile/compatible/target `26.0.0` |
| 默认服务器与工作区 | `https://ivec-ai.com`（`Models.ets` `DEFAULT_SERVER`）+ `WORKSPACE_PATH = '/'`（根路径） |
| 华为账号 Client ID | `6917620993145745936`（`module.json5` metadata `client_id` 显式配置数字串） |
| 凭据存储 | Asset Store（按服务器 + uid 分档案，元数据/access/refresh 拆三条，避免单条 SECRET 1024 字节上限） |
| 非秘密偏好 | Preferences（服务器、主题、语言、协议同意时间） |

## 工作区壳已实现能力

- 首启协议勾选、登录页协议确认；密码（OPAQUE WASM 本地计算，不发明文）、邮箱/短信验证码、`redirect` 第三方授权、**华为账号原生登录**（Account Kit `exchange`：nonce → ID Token → 服务端验签，支持新用户 `temp_token` 绑定态与取消）。
- 原生认证管理器持有 access/refresh token，校验 token 类型与 refresh/access 归属一致；singleflight 刷新并镜像 ArkWeb Cookie，原生请求统一带同源 `Origin`；切服/登出/注销按认证代次丢弃过期响应。
- 设置：最近服务器切换（保留各自档案）、主题（`auto/light/dark`）、语言（`system/zh-CN/en-US`）、当前账户与登出、系统权限（麦克风/日历状态检查与申请、跳系统设置）、隐私与关于；设备级偏好与网页双向同步，documentStart 同步注入 `window.aicHost.preferences`。
- 工作区 ArkWeb 容器、主框架错误与重试覆盖层、标签会话恢复（`tab_session_save`）、站外链接交系统浏览器。
- 内嵌 JS Host（契约见 `mobile-host.md`）：原生 `MobileHostController` 管理隐藏 ArkWeb 生命周期、Ensure/Issue 独立凭证与强制 Issue 自愈、15s `tick()` presence；原生 `invoke` 方法实现 `device_info`、`battery`、`server_time`（对时）与 5 项日历方法，受管文件 7 原语由 `MobileFsBridge` 提供。

## 工作区桥 `window.aicHost`（注意与隐藏桥区分）

iOS/鸿蒙**工作区**桥与**隐藏 WebView JS Host 桥**不同：

- `BridgeScript.ets` 注入的 `window.aicHost` `capabilities` 为：`auth: true, accountDelete: true, settings: true, screenshot: true, theme: true, locale: true`；`share/clipboard/files/notify/external/deeplink` 均为 `false`；**不包含** `pageStorage` 或 `nearby`（iOS 工作区才有 `nearby`）。
- `AicHostBridge.ets` 的 `call` switch 处理：`app_info`、`auth_state`、`auth_refresh`、`auth_sign_out`、`auth_open_login`（仍 signedIn 时先试 refresh）、`screenshot`（surface PixelMap → PNG data URL）、`account_delete`、`settings_open`、`theme_get/set`、`locale_get/set`、`page_error`、`tab_session_save`。token 不通过桥暴露给网页。
- 桥校验同时用 JavaScriptProxy 注入 URL 白名单与实际调用 frame 的 `sameOrigin(frameURL, server)`。

隐藏 JS Host 状态面带有 `upgrade_required` 布尔字段：服务端最低协议完整标签（`GET /api/link/protocol` 的 `min_protocol_version`，如 `"aic/1.1"`）高于本机 `CONNECT_PROTOCOL_VERSION`（如 `"aic/1"`）时，JS Host 停止自动重连并发 `state:"error"` 状态（文案为中文升级提示，不含凭证错误关键词，因此不会触发鸿蒙 `credential_invalid` 重签逻辑）。当前鸿蒙 `MobileHostController.ets` 将状态存入 `lastStatusJSON`、打日志并调用 `onStatusChange` 回调，**尚未专门根据 `upgrade_required` 弹原生升级提示页/弹窗**（待办见 `docs/development/todo.md`）。完整协议命名（`ConnectProtocolVersion` / `ToolProtocol` / `aic_nearby/1`）见 [`docs/reference/hosts-tools.md`](../../docs/reference/hosts-tools.md)。

## 系统权限（`entry/src/main/module.json5` 实际声明）

当前 `requestPermissions` 有四项：

1. `ohos.permission.INTERNET`
2. `ohos.permission.READ_CALENDAR`（附 reason 与 in-use 场景，运行时由日历能力通过 `abilityAccessCtrl` 请求授权）
3. `ohos.permission.WRITE_CALENDAR`（同上）
4. `ohos.permission.MICROPHONE`（附 reason 与 in-use 场景；工作区 ArkWeb `onPermissionRequest` 只对受信任平台 origin 放行 `TYPE_AUDIO_CAPTURE` 并在 App 级权限未授予时先走系统申请，摄像头未声明不放行）

设置页「系统权限」分组展示麦克风与日历授权状态：进入页面会对未授予权限发起一次系统申请，拒绝后不再自动重试，提供「申请」与「去设置」（跳系统设置应用详情页）；应用回前台时自动刷新状态。上架前需在 AGC 隐私问卷同步勾选麦克风权限用途。**蓝牙权限仍未声明**：若后续开放 Nearby 蓝牙，必须同轮补 `requestPermissions`、隐私理由文案与上架隐私问卷。

## 目录与构建

```text
mobile/harmonyos/
├── AppScope/                       # bundleName、版本、应用名与图标
├── build-profile.json5             # 本机签名配置（含密文口令，gitignored）
├── build-profile.json5.template    # 入库的空签名模板
├── entry/src/main/
│   ├── module.json5                # Ability、metadata.client_id 与权限声明
│   ├── ets/entryability/           # EntryAbility
│   ├── ets/features/               # 协议、登录、授权、设置、工作区与移动 Host 视图/接线
│   ├── ets/shared/                 # HTTP、AuthManager、Asset Store、Cookie、偏好、文案、Models
│   ├── ets/bridge/                 # AicHostBridge、MobileHostController、原生方法/文件桥
│   └── resources/                  # 文案、图标、rawfile/mobile_host.html、rawfile/opaque
├── scripts/                        # build.sh / test.sh / sync-shared.sh / sign-install.sh / gen-sign-material.js
└── tests/                          # node 逻辑测试
```

### 未签名 HAP 构建与逻辑测试

前置：DevEco Studio 26.0.0+ 与 HarmonyOS API 26 SDK（默认路径 `/Applications/DevEco-Studio.app/Contents`，可用 `DEVECO_HOME` / `DEVECO_SDK_HOME` 覆盖）。

```bash
cd mobile/harmonyos
bash scripts/build.sh debug       # 执行 sync-shared.sh + assembleHap，产 unsigned HAP
bash scripts/build.sh release     # 同上（buildMode=release），仍是不带签名的 HAP，不等于上架包
bash scripts/test.sh              # 跑 tests/ 下 node 测试（偏好、注入脚本、桥与 Host 逻辑）
```

`build.sh` 通过 `env` 给子进程传入 `'npm_config_@ohos:registry'=https://repo.harmonyos.com/npm/`（`@ohos/hvigor-ohos-plugin` 只发布在华为 npm 仓库，bash 本身不能 export 带 `@`/`:` 的变量名），不会修改全局 `~/.npmrc`。

## 华为账号登录配置与排障

链路：`POST /vb/api/auth/thirdparty/nonce` 取 nonce → Account Kit 系统授权（`openid` + `idtoken`，PS256）→ `POST /vb/api/auth/thirdparty/exchange` 服务端验签（issuer `https://accounts.huawei.com`，JWKS `https://oauth-login.cloud.huawei.com/oauth2/v3/certs`）。只要 openid + idtoken，不申请一键登录手机号权限。

必须同时满足两处配置一致：

1. **AGC**：开放能力勾选「华为账号」；`module.json5` module 级 `metadata: [{name: "client_id", value: "6917620993145745936"}]` **必须显式配置**（实测不配即使与 APP ID 相同也报 `1001502003` 参数无效；值写数字字符串，不能用 `$string`）；AGC 的「SHA256证书/公钥指纹」须包含当前测试包签名证书指纹。
2. **服务端**：vbase 身份源内置 `huawei`（`client_type=app`）模板 Client ID 填同一个 AGC Client ID（无需 Client Secret）；改动身份源配置后重启后端生效。

报错 `1001502003` / `1001500001 fingerprint` 按实证顺序排查：

1. **真实包签名身份（金标准）**：用 `hdc -t <设备> shell bm dump -n com.ivec.ai` 查看 `appIdentifier` / `appProvisionType`，`appIdentifier` 必须等于 AGC 应用 APP ID `6917620993145745936`（DevEco 自动签名常误关联到同包名自动创建的另一个 AGC 应用）。
2. **包内 client_id**：解 HAP `module.json` 确认 `metadata.client_id` 与 AGC OAuth Client ID 一致。
3. **Profile 类型**：发布 Profile 包不能侧载（安装报 `9568322 not trusted app source`），真机调试必须用「调试」Profile。
4. **签名指纹同步**：换证书后更新 AGC 指纹并等约 5 分钟同步。
5. **DevEco 自动签名覆盖**：DevEco Run 或「项目结构 → 确定」可能把 `build-profile.json5` 改写回自动签名材料、勾选状态静默回退。**不要用 DevEco 自动签名跑正式调试流程，统一用 `scripts/sign-install.sh`**。
6. **换身份覆盖安装报 `9568332 sign info inconsistent`**：先 `hdc uninstall com.ivec.ai`（会清应用数据）再装。
7. 参数全对齐后仍报错：等 5–10 分钟 AGC 网关同步并重启手机，检查 AGC 华为账号回调地址配置。`auto_debug` 证书可能与本机 keystore 私钥不匹配，调试证书应使用现有 `app-release.csr`（与上架同私钥）向 AGC 申请。叶子证书可从调试 Profile `bundle-info.development-certificate` 用 `openssl smime -verify -inform DER -noverify` 提取核对。

## 调试签名安装与发布签名

### 调试包安装（侧载）

```bash
cd mobile/harmonyos
bash scripts/sign-install.sh   # 内部先跑 build.sh release 产 HAP，再用 hap-sign-tool 以 debug-ivec.cer/p7b 签名并 hdc 安装
```

`sign-install.sh` 使用的 keystore 是 `signing/harmonyos/app-release.p12`，**keyAlias 为 `ivec AI`**（签名别名，注意与展示名 `ivec ai` 的大小写不同；具体以脚本和本机 keystore 为准）。口令从本机私密密码管理器 / `signing/PASSWORDS.md`（gitignored）提供，不写进仓库脚本。

DevEco 手动调试签名路径（「项目结构 → 签名配置」，取消自动签名）对应文件也在 `signing/harmonyos/`：`app-release.p12`、`debug-ivec.cer`（含叶子+中间+根链）、`debug-ivec.p7b`。重建流程：AGC 用现有 `app-release.csr` 新建调试证书 → 新建调试 Profile 勾设备 → 下载替换 `.cer`/`.p7b`。

### 上架签名与 `-signed.app`（不用 DevEco 明文密码框）

hvigor `SignHap` 只接受 **DevEco 密文密码 hex**，明文会报错或构建显示成功却只产 `-unsigned` 包：

- `build-profile.json5` 必须放在 `signingConfigs`（`app` 下）并由 product `signingConfig` 引用，字段 `storeFile/storePassword/keyAlias/keyPassword/signAlg/profile/certpath`（`signAlg` 为 `SHA256withECDSA`）。**该文件含密文，不入库**，入库只有 `build-profile.json5.template`。
- 密文与同级 `material/` 目录用脚本生成：

```bash
SIGN_PASSWORD='<p12 口令>' node scripts/gen-sign-material.js /path/to/signing/harmonyos
```

  `material/` 目录层级必须严格是：`material/fd/<子目录>/<单个文件>`（3 个并列子目录，每个恰好 1 个文件）、`material/ac/<单个文件>`、`material/ce/<单个文件>`（多嵌一层目录会报 `EISDIR`）。

生成有效签名后，在 DevEco 对 Release 执行 **`assembleApp`**，产出 `build/outputs/default/` 下的 **`-signed.app`** 才能上传 AGC（`build.sh` 的 `assembleHap` 和 `sign-install.sh` 的调试 HAP 都不是上架包）。AGC「使用场景」选「测试和正式上架」，完成合法性检测与备案/隐私/AI 声明表项。详细上架与备案指纹规则见 [../../docs/guides/release.md](../../docs/guides/release.md)。

## 当前未完成验收

- 真机验证完整登录/刷新/强杀恢复/登出/注销/切服 A→B→A 隔离与华为账号新用户绑定取消流程；内嵌 JS Host 的日历权限请求、受管 fs 与断网/凭证失效恢复；前后台挂起/杀进程后在线状态如实变离线。
- 核对鸿蒙包应用名与 APP 备案 `ivec ai`、备案号回填 AGC 一致，生成正式 `-signed.app` 并跑通 AGC 上架自检（上架清单见 `../../docs/guides/release.md`）。
- 工作区网页桥若需开放文件选择/分享/外部链接/剪贴板，先实现原生方法并把 `capabilities` 对应项改为 true，再更新 `client-bridge` 测试。
