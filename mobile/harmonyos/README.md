# HarmonyOS 端（ivec ai）

ivec ai 的 HarmonyOS 原生壳。工作区复用平台 Web，原生层负责登录 / 注册（含协议勾选）、设置、账户、安全凭据和系统能力；不承载后台常驻 Pod。

> 状态（2026-12-04）：P0 工程与功能已落地。使用 DevEco Studio 26.0.0、HarmonyOS SDK 26.0.0.105 完成 Debug 与 Release 两种模式的 `assembleHap` 构建，均生成未签名 HAP。**尚未做模拟器 / 真机流程验收，也尚未生成上架用 signed.app。** ArkTS 编译零错误，仍有系统 API 异常处理与 `getContext` 弃用静态检查警告。
> 三端统一设计与验收矩阵见 [docs/development/mobile.md](../../docs/development/mobile.md)。

密码登录与注册使用安装包 `rawfile/opaque` 内的 OPAQUE WASM。ArkWeb 只做本地密码学计算，原生网络层调用 `/vb/api/auth/password/login/begin|finish` 与 `/password/register/begin|finish`，不向服务器发送明文密码，也不下载 WASM 或桥接代码。

| 项 | 值 |
| --- | --- |
| 应用名 | `ivec ai` |
| bundleName | `com.ivec.ai` |
| 工程模型 | Stage + ArkTS / ArkUI / ArkWeb |
| compile / compatible / target SDK | `26.0.0` |
| 默认工作区 | `https://ivec-ai.com/u` |
| 凭据存储 | Asset Store，按服务器 + uid 分档案；每档拆元数据 / access / refresh 三条（单条 SECRET 上限 1024 字节，整份 JSON 会超限） |
| 非秘密偏好 | Preferences（服务器、主题、语言、协议同意时间）；主题取 `auto` / `light` / `dark`，语言取 `system` / `zh-CN` / `en-US` |

## 已实现

- 首启用户协议 / 隐私政策；登录页再次确认协议。
- 密码登录、邮箱 / 短信验证码登录、按后端注册要求收集邮箱 / 手机验证码。
- 后端配置的 `redirect` 第三方授权；授权回到平台 origin 后由原生层接管 Cookie。
- 华为账号原生登录（Account Kit，`exchange` 流程）：nonce → 系统授权页拿 ID Token → 服务端验签；未绑定身份进入绑定态，随后的登录 / 注册自动携带 `temp_token` 完成绑定，可取消。用户取消授权静默处理；错误经 `error.<业务码>` 键双语（原生码 1001502xxx 与本地 9000x），未收录的码显示通用文案 + 原始码。第三方按钮使用本地品牌图标（`media/provider_*`），单色图标随前景色反白。
- access / refresh token 仅由原生认证管理器持有；只接受 `type=access`、`mod=inherit` 的动态 Web token，校验 refresh 与 access 的 uid 一致。
- Asset Store 持久化、冷启动恢复、刷新 singleflight、刷新后 ArkWeb Cookie 镜像。原生请求统一带与服务器一致的 `Origin`（平台对 refresh 强制同源，缺失会被 `same-origin request required` 拒绝）。
- 登出、注销、切服清理当前会话；按认证代次取消过期的登录 / 刷新响应，防止旧请求跨服务器或跨账户写回。
- 设置：最近 8 个服务器一键切换、主题、语言、当前账户、登出、隐私与关于；服务器按完整 origin 规范化并保留各自登录档案。
- 冷启动、切服和回到前台时先检查 access；临期或过期则先 refresh 再加载工作区，网络错误保留档案并显示原生重试页。切服后旧 refresh 响应不得写回新服务器，常规刷新不再先清空全部 Cookie。
- 设备级偏好（主题 / 语言）：壳是唯一事实源，原生设置页与网页设置完全等价、双向同步；`window.aicHost.preferences` 快照随文档开始注入，首帧即可读到当前值。
- 工作区 ArkWeb 容器、主框架加载错误与重试、站外链接交系统浏览器。
- 统一 `window.aicHost`，`platform = harmonyos`；方法：`app_info`、`auth_state`、`auth_refresh`、`auth_sign_out`、`auth_open_login`、`account_delete`、`settings_open`、`screenshot`、`theme_get`、`theme_set`、`locale_get`、`locale_set`、`page_error`；事件：`auth.changed`、`server.changed`、`theme.changed`、`locale.changed`。
- 原生截图：`getSurfaceId()` → `image.createPixelMapFromSurface()` → PNG data URL；不需要 `getDisplayMedia` 或屏幕共享权限，PixelMap 与 ImagePacker 用后释放。
- 桥同时使用 JavaScriptProxy URL 白名单和实际调用 frame origin 校验；token 不通过桥暴露。
- 共享文案来自 `client-bridge/l10n.json`，品牌资源来自现有移动端资产，不维护第二份文案表。
- 原生页面视觉与 iOS 端一致：色板集中在 `resources/base/element/color.json` 与 `resources/dark/element/color.json`（数值对齐 iOS `Theme.swift`，无壳内第二份配色）；深色随 `setColorMode` 走 dark 资源目录自动切换。

文件、分享、剪贴板、通知、`external_open`、深链桥能力仍声明为 `false`。主题和语言已在原生壳设置中生效，阶段 6 的 `theme_*` / `locale_*` 网页桥方法已开放。第三方登录展示 `redirect` 提供商与华为（`exchange`）；其余 `exchange` 提供商（如 Apple）不属于 HarmonyOS 第一版。

## 目录

```text
mobile/harmonyos/
├── AppScope/                       # bundleName、版本、应用名与图标
├── build-profile.json5             # API 26 产品、模块与签名入口
├── entry/
│   └── src/main/
│       ├── module.json5            # EntryAbility 与 INTERNET 权限
│       ├── ets/entryability/       # Ability 入口
│       ├── ets/pages/Index.ets     # 应用总接线与生命周期代次
│       ├── ets/features/           # 协议、登录、授权、设置、工作区
│       ├── ets/shared/             # HTTP、认证、Asset Store、Cookie、偏好、文案
│       ├── ets/bridge/             # window.aicHost 与来源校验
│       └── resources/              # 共享文案和品牌资源
├── tests/                          # 偏好纯逻辑与注入脚本的 node 测试
└── scripts/
    ├── sync-shared.sh              # 同步统一文案与品牌资产
    ├── build.sh                    # 使用 DevEco 随包 Node / JBR / hvigor 构建
    └── test.sh                     # 跑 tests/ 下的 node 测试
```

## 构建

前置：DevEco Studio 26.0.0+ 与 HarmonyOS API 26 SDK。脚本默认使用
`/Applications/DevEco-Studio.app/Contents`；其他安装位置通过 `DEVECO_HOME` 和 `DEVECO_SDK_HOME` 指定。
hvigor 依赖解析使用 DevEco 的正常用户配置，不在仓库写入机器路径或 npm 口令。

hvigor 依赖使用华为 npm 仓库：`@ohos/hvigor-ohos-plugin` 只发布在 `https://repo.harmonyos.com/npm/`，npmjs 与 npmmirror 都没有该包。构建脚本默认导出 `npm_config_@ohos:registry` 指向该仓库（同时保留 `npm_config_registry` 默认值），无需改动全局 `~/.npmrc`。

```bash
cd mobile/harmonyos
bash scripts/build.sh debug
bash scripts/build.sh release
```

产物：

```text
entry/build/default/outputs/default/entry-default-unsigned.hap
```

`sync-shared.sh` 会被构建脚本自动执行。它更新：
`entry/src/main/resources/rawfile/l10n.json`、模块 / AppScope 图标和 `brand_logo.svg`。

本次验证结果：Debug、Release 均 `BUILD SUCCESSFUL`。这只证明源码、资源和 HAP 打包通过，不代表登录、Cookie、ArkWeb 桥或生命周期已通过设备验收。

## 测试

偏好规则与注入脚本是纯逻辑，用 node 直接跑仓库里的真实源码（`tests/` 把 `.ets` 复制成 `.ts` 后用 node 的类型擦除加载）：

```bash
cd mobile/harmonyos
bash scripts/test.sh
```

覆盖：存储值归一（旧的 `system` 主题 → `auto`）、非法值拒绝、同值 no-op、注入脚本的偏好快照与能力位、`aicHost.call` 路由、快照推送与事件订阅。

ArkTS 侧无法用 node 覆盖的部分靠模拟器 / 真机验收（见下）。

## 设备偏好与网页的同步

- 壳是唯一事实源：`theme_get` / `locale_get` 直接读原生当前值，`theme_set` / `locale_set` 由原生落库、刷新原生界面并广播 `theme.changed` / `locale.changed`（`{value}`）。
- 值域是白名单：主题 `auto` / `light` / `dark`，语言 `system` / `zh-CN` / `en-US`；非法值报错，同值不写盘不广播，落库失败不假装成功。
- 快照注入用 `javaScriptOnDocumentStart`（SDK API 11+）：脚本在网页自身脚本之前执行，`window.aicHost.preferences` 在首帧就可读；`onPageBegin` / `onPageEnd` 的运行时补注保留作为兜底。

## 华为账号登录配置

链路：`POST /vb/api/auth/thirdparty/nonce` 取一次性 nonce → Account Kit 系统授权页（`scopes=['openid']`、`permissions=['idtoken']`、PS256）→ `POST /vb/api/auth/thirdparty/exchange` 服务端验签（发行方 `https://accounts.huawei.com`，JWKS `https://oauth-login.cloud.huawei.com/oauth2/v3/certs`，接受 RS256/PS256）。只要 openid + idtoken，不申请手机号 / 一键登录（企业开发者权限），不换授权码、无 Client Secret。

需要两处配置一致：

1. **AGC**：开放能力管理里勾选「华为账号」（一键登录子能力不需要）。应用 Client ID（AGC「常规 > 应用 > OAuth 2.0客户端ID（凭据）」）**必须显式配置**在 `entry/src/main/module.json5` 的 module 级 `metadata: [{name: "client_id", value: "<应用 Client ID>"}]`——实测即使 Client ID 与 APP ID 相同，不配也会报 1001502003（参数无效）。当前已配置为 `6917620993145745936`。同时确认 SHA256 签名指纹与测试包签名一致。
2. **服务端**：身份源管理里启用内置 `huawei`（`client_type=app`）模板，Client ID 填同一个 AGC 应用 Client ID，无需 Client Secret。模板随 vbase 启动自动落库，需重启后端生效。

### 排障（2026-12-05 真机跑通后的完整清单）

华为账号登录报 `1001502003 Invalid clientId or profile` / `1001500001 fingerprint` 时按此顺序查，**全部用实证，不要靠猜**：

1. **金标准：设备上包的真实签名身份**。
   ```bash
   HDC=/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc
   $HDC -t <设备> shell bm dump -n com.ivec.ai | grep -E 'appId|appIdentifier|appProvisionType'
   ```
   `appIdentifier` 必须等于 AGC 应用的 APP ID（当前 `6917620993145745936`）。**不等于它，后面全白搭**。
2. **包内 client_id**：解 HAP 的 `module.json`，`metadata.client_id` = AGC「基础信息 → OAuth 2.0客户端ID（凭据）→ Client ID」（本项目与 APP ID 相同）。
3. **Profile 类型**：发布 Profile 签的包**不能侧载**（安装报 `9568322 not trusted app source`），真机调试必须用「调试」类型 Profile。
4. **AGC 指纹**：当前签包证书的 SHA256 指纹必须登记在 AGC「基础信息 → SHA256证书/公钥指纹」（调试用哪本证书就登记哪本；指纹变更后等约 5 分钟同步）。
5. **DevEco Run 会覆盖手动安装的包**：自动签名会把 Profile 关联到同包名的另一 AGC 应用记录（`appIdentifier=6918749487764430323`，DevEco 自动创建，与 ivec ai 同包名），且「项目结构 → 确定」会把 `build-profile.json5` 改写回自动签名材料、勾选状态静默回退。**必须按「调试包签名安装」配置手动签名，或只用 `scripts/sign-install.sh` 装包**。
6. **换签名身份后覆盖安装报 `9568332 sign info inconsistent`**：先 `hdc uninstall com.ivec.ai` 再装（会清应用数据）。
7. 全部对齐后仍报错：等 5–10 分钟（AGC 网关同步）+ 重启手机再试；AGC「华为账号服务 → 服务设置」的回调地址填上平台地址（如 `https://ivec-ai.com`）。

其他实测结论：AGC 自动生成的 `auto_debug` 证书可能与本机 keystore 私钥**不匹配**（自动签名反复执行会重建密钥对），表现为 hap-sign-tool 报 `Certificates error / check keyAlias`；改用 `app-release.csr` 申请调试证书（与上架同私钥）后解决。调试 Profile 的 `bundle-info.development-certificate` 内含叶子证书，可直接提取（`openssl smime -verify -inform DER -in x.p7b -noverify`）。

## 调试包签名安装

**不要用 DevEco 自动签名**（原因见上）。两条等价路径：

**路径一：命令行（推荐）**

```bash
cd mobile/harmonyos
bash scripts/sign-install.sh   # 构建 → hap-sign-tool 签名 → hdc 安装 → 验证 appIdentifier
```

**路径二：DevEco Run**。项目结构 → 签名配置：取消勾选「自动生成签名文件」「关联已注册应用」，手动填：

| 项 | 值 |
| --- | --- |
| 密钥库文件 | `signing/harmonyos/app-release.p12` |
| 密钥库 / 密钥密码 | 见 `signing/PASSWORDS.md` → HarmonyOS 段 |
| 密钥别名 | `ivec AI` |
| Profile 文件 | `signing/harmonyos/debug-ivec.p7b` |
| 证书文件 | `signing/harmonyos/debug-ivec.cer` |

DevEco 确定时会把密码加密写入 `build-profile.json5`（hvigor 的 SignHap 只接受密文，明文会**静默失败只产 unsigned HAP，BUILD SUCCESSFUL 是假象**——构建日志务必确认 `SignHap` 成功）。

调试材料三件套（仓库根 `signing/harmonyos/`，gitignore）：

- `app-release.p12`：与上架备案同一把私钥；
- `debug-ivec.cer`：用 `app-release.csr` 在 AGC 申请的**调试证书**链（叶子 + 中间CA + 根CA）；
- `debug-ivec.p7b`：AGC「调试」Profile（应用 ivec ai + 该调试证书 + 已注册设备 UDID）。

重建流程：AGC 证书管理新建调试证书（上传 `app-release.csr`）→ Profile 管理新建调试 Profile（选该证书、勾选设备）→ 下载替换上述两个文件。证书指纹变化后记得在 AGC 登记新指纹。

## 签名与上架

签名私钥、证书、Profile 和口令一律不入库。本机材料位于仓库根 `signing/harmonyos/`（已被 gitignore）：

- `app-release.p12`
- `app-release.cer`
- `app-release.p7b`
- `debug-ivec.cer` / `debug-ivec.p7b`（真机调试专用，见「调试包签名安装」）

在 DevEco 的 `build-profile.json5` 签名设置中选择上述三项并输入本机口令；不要把口令写进仓库。
当前命令行脚本只验证未签名 HAP，不替代发布签名。上架时通过 DevEco 执行 Release **assembleApp**，产物必须是 `build/outputs/default/` 下的 **`-signed.app`**；`-unsigned.app` 或本脚本的 HAP 不能作为 AGC 上架包。

AGC 上架「使用场景」选「测试和正式上架」。备案 / 证书取值用：

```bash
bash mobile/scripts/sign-fingerprints.sh
```

鸿蒙签名密钥为 **EC secp256r1**，公钥填 EC 点 hex；「证书 MD5 指纹」取与私钥配对的 `.cer` **叶子证书**，不是 RSA 公钥，也不能误取证书链根证书。详细材料见 [mobile-signing.md](../../docs/development/mobile-signing.md)。

## 待验收 / 待做

1. 模拟器或真机验证登录页协议勾选、密码 / 验证码 / 第三方登录（含华为账号的新用户绑定与取消绑定）、刷新、强杀恢复、登出、注销与切服。
2. 验证 A → B → A 不串 Cookie / 凭据，站外页面与 iframe 无桥能力。
3. 验证横竖屏、深色、动态字体、断网恢复和前后台切换。
4. 配置本机签名并生成 signed.app，完成 AGC 发布检查。
5. 跟随三端阶段 6 接文件、分享、剪贴板、外部链接、通知与深链。
