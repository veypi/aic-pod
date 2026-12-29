# 构建、签名与发行

本文是 Pod 桌面 / CLI / Docker 构建发行、macOS 签名公证、移动端签名备案与商店上架的统一操作指南。各端架构契约见 [../index.md](../index.md)。

## 1. 发版流程与分支纪律

本仓与其他主仓统一：`main` 稳定线、`dev` 日常开发。一次正式发版按以下顺序完整执行（不得停在只推 `dev`）：

1. 在 `dev` 跑绿测试，更新 `CHANGELOG.md` 版本节、版本号三处对齐和受影响文档：
   - `core/cfg/config.go` 的 `Version`（带 `v` 前缀，如 `v0.14.0`）
   - `mygo.json` 的 `version`（不带 `v` 前缀，如 `0.14.0`；开发回退用，保持与版本节一致）
   - `CHANGELOG.md`：把 `## 未发布` 改写为 `## vX.Y.Z（YYYY-MM-DD）`，**破坏性变更条目放在最前**，每条注明生效条件（重启执行层 / 重建 Desktop / 重装移动端 App / 刷 ESP 固件）。
2. 提交并推送 `dev`：`git push origin dev:refs/heads/dev`（只 `git add` 本次文件，不用 `add -A`）。本仓有 `build.yml` 只由 tag 或手动触发，分支 CI 不自动跑，所以发版前必须本地跑完第 6 节验证。
3. 切到 `main`，合并 `dev` 并推 `main`（`git merge dev` / 必要时 `--no-ff`；`git push origin main:refs/heads/main`）。
4. 在 `main` 上打附注 tag 并**只推这一个 tag**：
   ```bash
   git tag -a vX.Y.Z -m "vX.Y.Z"
   git push origin refs/tags/vX.Y.Z:refs/tags/vX.Y.Z
   ```
5. 切回 `dev` 继续开发（`git switch dev`）。严禁 force push `main`/`dev`、严禁重写已发布 tag、严禁 `--tags` 全推。

**已知本地 tag 特例**：mbp 本地残留历史 tag `v0.10.2` 与远端不同对象（都在 main 历史中），不要删改或强推它；日常同步分支用 `git fetch --no-tags origin`，避免 `fetch --tags` 因 clobber 报错中断。

### 0.x 版本号规则与协议升级协调

- 本仓 `0.x` 阶段遵循 SemVer：**破坏性变更进位 minor**。v0.14.0 同时变更工具信封 `protocol` 标签（统一为 `ToolProtocol = "aic/1"`、HMAC 前缀 `"aic/1\n"`，废除 `hosts_nats/3`/`hosts_rtc/3`）与 CONNECT 版本门禁（完整标签常量 + 数值 `>=` 比较），因此进位 `v0.14.0` 而非 patch。线上命名唯一契约见 [../reference/hosts-tools.md](../reference/hosts-tools.md)「协议版本、信封标签与升级发现」。
- **接入协议与信封硬门槛（先规划客户端升级）**：工具信封 `Request/Response.protocol` 与 HMAC 前缀不再接受旧的 `hosts_*` 标签；CONNECT `name` 要求数值版本 `>= ConnectProtocolVersion`（完整版本标签如 `"aic/1"`，未来 `"aic/1.1"` 时旧 `"aic/1"` 被拒，符合 `>=` 的同族新客户端继续用 `"aic/1"` 信封互签）。官方 `v0.13.4` 及更早 Pod 连上新后端会拒连或验签失败；升级提示由客户端被拒后查询公开 `GET /api/nc/protocol`（返回完整标签 `min_protocol_version`）本地比对触发。
- tag CI **只构建桌面（3 目标）和 CLI（5 目标）并建 GitHub Release**；**不构建 iOS / HarmonyOS App，也不刷 ESP32 固件**。近场外层协议本次改为 `aic_nearby/1` 且 `relay` 外层响应改用嵌套 `response` 字段，ESP 固件和 iOS App 必须同步重刷/重装。

### 跨仓发布顺序与不可复用已发版本规则（本版强约束）

`v0.14.0` 协议标签改动横跨 `aic-skills`（如 `browser` UI 的 RTC `protocol` 检查）、`aic-pod`、`aic` 三仓，必须严格按下面拓扑推进，不能跳步：

1. **先解决 `aic-skills` 的内嵌内容版本**（若 `browser` / `cua` 包内有任何 JS/Go 改动）：
   - 已发布的 `aic-skills` 模块 tag（例如已发出的 `v0.4.17`）**绝不能复用或重写**；必须发**新的模块 tag**（patch 即可，如 `v0.4.18`）。
   - 改了哪个技能包内容，必须**递增该技能 `SKILL.md` frontmatter 的 `version`**（例如 `browser` 版本高于当前值）并在 `CHANGELOG` 写明。原因：`skills.builtin` 闸指纹 `BuiltinFingerprint` 由各内嵌包的「包名 + frontmatter 版本」计算——只发模块 tag 而技能版本不变，平台维护事件不会重刷内嵌包内容，平台会继续用旧 browser UI（仍检查旧 `protocol`），导致画面打不开。
2. **再发 `aic-pod` 模块 tag `v0.14.0`**：在推 tag 前把 `go.mod` 的依赖 tag（`vhtml`、`aic-skills` 等）对齐到已推上 GitHub 的目标版本并跑 `GOWORK=off go mod tidy`（保证 `go mod tidy -diff` 为空），完成本仓 `dev` 全量测试后按第 1 节流程合 main、打附注 tag、单推 tag 并切回 `dev`。等 tag CI 的桌面 3 + CLI 5 与 GitHub Release 全部产出。
3. **平台 `aic` 最后升 `go.mod` pin 并发布**：`aic` 直接 import `aic-pod/core/protocol`（`ToolProtocol` 等）和内嵌 `aic-skills` 包——`go.mod` 若仍指旧 `aic-pod` tag 会因缺新符号编译失败（`go.work` 本地构建会掩盖这点），若指旧 `aic-skills` tag 会内嵌旧技能 UI。所以上游 tag 推上 GitHub 后，在 `aic` 把 `aic-pod` 升为新 tag、`aic-skills` 升为新模块 tag（同时对齐 `vbase`/`vhtml` 等），执行 `GOWORK=off go mod tidy` 并确认 `GOWORK=off go mod tidy -diff` 干净、在干净提交上 `GOWORK=off go build/vet/test ./...` 全绿后才发 `aic` 版本 tag。

### 上线顺序与缓存刷新检查

- **建议切流顺序**：先发布客户端/固件安装载体并让管理员升级关键 Desktop / CLI 设备、刷好 ESP 固件、分发新版移动 App（或明确接受升级窗口内离线）→ 部署新版 `aic` 后端（含新 `/api/nc/protocol` 路由与 `natsauth` 版本门禁）→ 同步刷新前端静态与技能包资源。
- **缓存刷新必测**：`ui/hosts/protocol.js` 等工具协议代码变了 `TOOL_PROTOCOL`。后端上线后必须按 `aic` 平台发布纪律刷新 ESA/CDN 边缘缓存，并用 `--resolve` 抽样验证多地边缘节点返回的入口 JS 与工具模块图一致指向新版本；同时清理或重新发布内嵌技能包以覆盖数据库里的旧 browser UI（触发 `skills.builtin` 指纹更新或后台手动重跑维护事件），并提醒仍在旧标签页的浏览器强刷。
- **健康验证**：新后端起来后，抽查公开端点 `curl -i https://<平台域名>/api/nc/protocol` 返回 200、`Cache-Control: no-store` 和正确的完整标签 `min_protocol_version`（如 `"aic/1"`）；检查新版客户端上线 `caps.tool_protocols == ["aic/1"]` 且不再出现 `Authorization Violation` 循环。

### CI 构建与 Release 触发

`.github/workflows/build.yml`：

- 触发：`push` 标签 `v*`，或手动 `workflow_dispatch`（手动可填版本号并选是否公证）。
- `desktop` 矩阵：macOS arm64（Developer ID 签名 + Apple 公证 + DMG staple）、Windows amd64、Linux amd64（tar.gz / deb / rpm）。
- `cli` 矩阵：Linux amd64/arm64、Darwin amd64/arm64、Windows amd64（Linux 产物检查静态链接，CI 同步检查 `go mod tidy -diff`）。
- `release` job：等 `desktop` 与 `cli` 全部成功后下载产物、生成 `sha256sums.txt` 并执行 `gh release create "$VERSION" --generate-notes`。

> **禁止用本地 `make release` 预建同名 GitHub Release**：`Makefile` 的 `release` 目标会本地执行 `gh release create $(VERSION)`；而 CI 的 `release` job 开头若发现同名 Release 已存在会直接 `exit 1`，导致正式 tag 产物无法发布。正式发布只走推 tag 让 CI 建 Release。CI 失败用 `gh run view <run-id> --repo veypi/aic-pod --log-failed` 定位；已推 tag 的构建问题发新 patch 修复，不删 tag 重推。

## 2. 构建产物与入口

| 产物 | 构建入口 | 内容与说明 |
| --- | --- | --- |
| Pod CLI | `make build`（当前平台）、`make cli-<os>-<arch>`、`make cli-all` | 输出 `dist/aic-cli-<os>-<arch>[.exe]`。`cli-all` 共 **5** 个目标：linux amd64/arm64、darwin amd64/arm64、windows amd64 |
| 预装包程序 | `make skill-bin-<os>-<arch>` / `make skill-bin-all` | 从 `go.mod` 锁定的 `aic-skills` 构建 browser/cua/cua_cast（darwin 另用 `xcrun clang` 编译 `cua_sck`），供 Desktop 内嵌，不单独打 tar 发布 |
| macOS Desktop | `make mygo-darwin-arm64` | `dist/darwin-arm64/ivec ai.app` + DMG（默认 ad-hoc 开发签名，不公证） |
| Windows Desktop | `make mygo-windows-amd64` | 纯 GUI 单 exe；CLI 是独立 console 子系统 exe，两者不混 |
| Linux Desktop | `make mygo-linux-amd64` | MyGo tar.gz / deb / rpm |
| Docker | `make docker-build` / `make docker-build-arm64` | 构建 CLI 并打 Docker 镜像（ENTRYPOINT 用显式 `aic start -foreground` 形式） |
| ESP32 固件 | `cd esp && idf.py set-target esp32s3 build` | C/C++ ESP-IDF 工程，不走 Go tag CI；刷机与主机测试见 `esp/README.md` |
| iOS / HarmonyOS App | 见 `mobile/ios/README.md` 与 `mobile/harmonyos/README.md` | 原生工程各自工具链构建，上架前需重跑 `mobile/host-runtime` 打包并签名 |

**版本来源**：构建产物版本以 `git describe` 为准——CLI 通过 `Makefile` LDFLAGS 的 `-X github.com/veypi/aic-pod/core/cfg.Version=...` 注入，Desktop 通过 `mygo build -version` 注入。`core/cfg/config.go` 的 `Version` 与 `mygo.json` 是源码开发回退值，发版时按第 1 节三处对齐。

**`GOWORK=off` 硬要求**：本地 `go.work` 会用兄弟目录源码，掩盖 `go.mod` 中未发布/过旧的依赖版本。发布前所有资源构建和测试都必须在 `GOWORK=off` 下跑通；若跨仓新 API 依赖刚推 tag，先确认 tag 已在 GitHub 可见再 `GOWORK=off go mod tidy` 更新 `go.mod`/`go.sum`。

## 3. Desktop 内嵌资源

`core/cuares` 用 `go:embed` 打进 `-tags=aic_desktop` 二进制，目录为：

```text
core/cuares/embed/<os>-<arch>/
  bin/browser[.exe]
  bin/cua[.exe]
  bin/cua_cast[.exe]
  bin/cua_sck[.exe]        # darwin 原生采集程序（有生成时释放）
  aic_cua/                 # cua-driver 纯二进制、辅助程序、许可证与 THIRD_PARTY_NOTICES
```

`make mygo-resources-<os>-<arch>` 做三件事：

1. 按 `go.mod` 锁定的 `aic-skills` 构建 browser/cua/cua_cast（darwin 额外编译 `cua_sck`；`cua_cast` 在 darwin 需 `CGO_ENABLED=1` 支持原生输入）；
2. 按 `build/cua.json` 的固定 `version` 与每平台 `sha256` 下载 cua-driver `-binary` 资产，校验后解包并附许可证与第三方声明；
3. 生成 `core/cuares/embed/`（已 gitignore，不进 Git）。

启动定版按包白名单释放：`browser` 只拿 `bin/browser`；`cua` 拿自己的 `bin/cua`、`bin/cua_cast`、`bin/cua_sck` 和 `aic_cua/`（`core/cuares` 有单测防串包）。落盘可执行权限统一修正为 `0755`。`AIC_SKILL_BIN_DIR` 只用于开发/手工覆盖。

验证命令（**必须带 `GOWORK=off`**）：

```bash
GOWORK=off go mod tidy -diff
GOWORK=off go build ./...
GOWORK=off go vet ./...
GOWORK=off go test -count=1 ./...

GOWORK=off make mygo-resources-darwin-arm64
GOWORK=off go test -tags=aic_desktop ./core/cuares ./exec/host ./gui
GOWORK=off make mygo-darwin-arm64
codesign --verify --deep --strict 'dist/darwin-arm64/ivec ai.app'
```

## 4. macOS 分发签名与公证

`mygo.json` 声明 `identifier: com.ivec.ai`、entitlements `build/entitlements.mac.plist` 和 `macos.notarize.keychainProfile: aic-notary`。

- 本地 `make mygo-darwin-arm64` 默认 `MYGO_SIGN=-`、`MYGO_NOTARIZE=0`（ad-hoc 签名、跳过公证），用于本地开发验证。
- 正式 tag CI 传入 Developer ID 身份并设 `MYGO_NOTARIZE=1`：MyGo 从内向外签名 app、Go 可执行文件及资源中的 Mach-O，启用强化运行时，提交 Apple 公证并 staple，再对 DMG 签名、公证并 staple。
- CI 把公开 CA 证书装入钥匙串：G2 中间证书 `build/certs/DeveloperIDG2CA.cer` 放进实际签名钥匙串（**不设为信任根**），`AppleRootCA.cer` 导入系统钥匙串作信任锚。不要拿 G2 根替代这条链的锚。
- Apple 公证排队超过 CI 作业上限时未完成的产物不会进入 Release；重跑失败的 job 或重试该 tag 的 CI 任务，不使用未公证包冒充正式包（也不复用已废弃的 Electron `notarize-finalize` 流程）。

GitHub Secrets（正式 tag 缺任一必需项直接失败）：

| Secret | 用途 |
| --- | --- |
| `CSC_LINK` | Developer ID Application p12（base64） |
| `CSC_KEY_PASSWORD` | p12 密码（ASCII） |
| `APPLE_API_KEY` | App Store Connect API 私钥（CI 导入 keychain profile） |
| `APPLE_API_KEY_ID` | Key ID |
| `APPLE_API_ISSUER` | Issuer ID |

CI 用 `xcrun notarytool store-credentials aic-notary` 把 API Key 存进临时构建钥匙串供 MyGo 调用；正式包 CI 会执行 `codesign --verify --deep --strict`、`stapler validate` 与 `spctl -a -vvv -t install` 验证。签名主体：`Beijing Qiongju Technology Co., Ltd.`（Team ID `CC6VQMAF97`）。

## 5. 移动端签名、命名与 APP 备案

### 5.1 命名与不可逆项

| 项 | 定稿值 | 说明 |
| --- | --- | --- |
| 应用名（商店 = APP 备案 = 软著锚点） | **`ivec ai`**（全小写 `ai`） | 三处必须一致；`ivec.ai` 作 APP 名曾被备案驳回，品牌展示才用 `ivec.ai` |
| 包名（Android applicationId / iOS Bundle ID / 鸿蒙 bundleName） | `com.ivec.ai` | 备案与商店创建后不换 |
| 服务与备案域名 | `ivec-ai.com` | 已 ICP 备案 |
| 品牌域名 | `ivec.ai` | 品牌/商标使用，非备案服务域名 |
| keystore / keytool 别名 | **`ivec AI`**（以 `scripts/sign-install.sh` 和现有 p12 为准） | **这是签名材料别名，不是应用展示名**，两个值故意不同，别混改 |

### 5.2 签名材料与脚本（私钥不入库）

私钥、证书、Profile 和口令文件都在仓库根 `signing/`（`.gitignore` 已排除）和本机密码管理器中，**绝不提交 Git**，也不在命令日志里打印口令。典型文件布局（以本地实际文件为准）：

```text
signing/
  PASSWORDS.md                       # 本地口令备忘（gitignored；建议同步存密码管理器）
  android/  *.p12 / *.cer            # Android PKCS#12（alias ivec-release）
  ios/      *.p12 / *.cer / *.csr    # Apple Distribution 材料
  harmonyos/                         # app-release.p12 / app-release.cer（证书链）/ app-release.p7b
                                     # 以及调试 debug-ivec.cer / debug-ivec.p7b
```

**备案后换私钥 = 备案失效**：优先复用 `signing/` 现有私钥和已申请的证书，不要为了重跑命令覆盖生产 keystore。新建 CSR / p12 时只用 `.p12` / `.cer` / `.csr` / `.p7b` 扩展名（避免 `*.key`/`*.pem` 触发设备沙箱写硬拒），macOS 自带 LibreSSL 做 `openssl pkcs12 -export` 必须同时给 `-inkey` 与 `-in <cert>`，`-subj` 每个字段不超过 64 字节。

鸿蒙 CSR 必须用 **EC secp256r1**（RSA 会被 AGC 判 CSR 无效）；需要重新生成时 JDK 路径用环境变量 `JAVA_HOME` 或 DevEco 自带 JBR（不要写死个人机器路径），alias 沿用现有材料：

```bash
# 仅在需要新建鸿蒙密钥材料时执行；已有私钥不要重跑覆盖
KT="${JAVA_HOME:-/path/to/jdk17}/bin/keytool"
"$KT" -genkeypair -alias "ivec AI" -keyalg EC -groupname secp256r1 -sigalg SHA256withECDSA \
  -dname 'CN="ivec AI", OU=CC6VQMAF97, O="Beijing Qiongju Technology Co., Ltd.", C=CN' \
  -validity 7300 -keystore app-release.p12 -storetype PKCS12 -storepass "$PW" -keypass "$PW"
"$KT" -certreq -alias "ivec AI" -file app-release.csr -keystore app-release.p12 -storepass "$PW"
```

### 5.3 APP 备案与指纹取值

**状态**：工信部三端 APP 备案已于 **2026-11-17 下号**，应用名 `ivec ai`、包名 `com.ivec.ai`。上架前需确认 Apple Developer / App Store Connect / 华为 AGC 后台的 App 名称与备案名称一致并回填备案号；主体/证件/包名在备案、上架与软著间保持一致（核对时防 `5/S`、`1/I`、`0/O` 混淆）。

公钥与证书指纹**统一用脚本实时取值**，不在文档复制大段 hex（避免抄错或换证后过期）：

```bash
bash mobile/scripts/sign-fingerprints.sh   # 只输出公开证书信息，不读私钥口令明文
```

填表格式要点：

- Android（RSA）：公钥 modulus hex；「证书MD5指纹」填证书 MD5（32 位）。
- iOS：「证书MD5指纹」栏按苹果备案规范填**证书 SHA-1**（40 位），公钥填 RSA modulus hex。
- HarmonyOS（EC P-256）：公钥填 **EC 公钥点 hex**（`04‖X‖Y`，130 字符）；指纹填与私钥配对的**叶子证书 MD5**。
- AGC 下发的 `.cer` 常为三张 PEM 证书链（根 → 中间 → 叶子）；直接 `openssl x509` 会取到**根证书**而填错，`sign-fingerprints.sh` 已按 CSR 公钥自动匹配叶子。换任何证书前重跑脚本核对。

### 5.4 HarmonyOS Profile、签名与上架包

- **发布 Profile**：类型选「发布」（全量设备，非指定设备调试发布），证书选发布证书 `ivec ai`。「受限 ACL 权限」默认不勾——悬浮窗、后台长时任务等受限权限须先在 AGC「ACL 权限」单独获批（审核约 3 个工作日），获批后再勾选重建 Profile。**Profile 是快照**：后续新增受限权限必须重建 Profile（不影响备案，备案只认证书指纹）。普通网络/通知/相机/麦克风/日历等权限写在 `module.json5` 的 `requestPermissions` 随包上架。
- **口令密文**：`build-profile.json5` 含密码密文，已 gitignore（仓库留 `build-profile.json5.template`）。hvigor 只接受 DevEco 的 AES-GCM 密文 hex，明文会报错或静默产 `-unsigned` 包；用 `scripts/gen-sign-material.js` 生成密文与 `material/` 目录（严格保持 `material/fd/<子目录>/<单文件>` 三层子目录结构、`material/ac/`、`material/ce/` 各单文件）。
- **上架包**：在 DevEco 对 Release 执行 **`assembleApp`**，产物必须是 `build/outputs/default/` 下的 **`-signed.app`**；`entry-default-unsigned.hap` 或调试签名 HAP 不能上架。上传 AGC 时「使用场景」选「测试和正式上架」，完成合法性检测、基础/隐私/**AI 功能声明**/资质/备案等表项后提交审核。
- 侧载真机调试不要用发布 Profile（会报 `9568322 not trusted app source`），用调试 Profile + `bash mobile/harmonyos/scripts/sign-install.sh`；DevEco 自动签名可能关联到同包名的另一 AGC 自动创建应用导致 `appIdentifier` 不一致，排障以 `hdc shell bm dump -n com.ivec.ai` 查到的真实 `appIdentifier` 为金标准（详细见 `mobile/harmonyos/README.md`）。

### 5.5 iOS App Store 上架清单

壳侧基础已具备：生成式 Xcode 工程（`mobile/ios/scripts/gen-project.py`）、原生登录/协议勾选、原生设置与平台账户注销、WKWebView 工作区、内嵌 JS Host 执行端、BLE Nearby 配置、Keychain 存储、`PrivacyInfo.xcprivacy`（required reason `CA92.1`）和 AppIcon。上架仍需账号持有人完成：

1. **开发者后台与 App Store Connect**
   - 确认 Bundle ID `com.ivec.ai`、正式 App Store Distribution Provisioning Profile 有效。
   - 创建 App Store Connect 应用记录并占名 `ivec ai`。
   - 核对 Apple Developer 账户的 D&B 地址与统一社会信用代码和营业执照完全一致（D&B 与执照不一致会卡卖家信息核对；公开统一社会信用代码 `91110114MAK7U7DK9L`）。
   - 回填中国区 **APP 备案号**（三端已下号）；准备审核用演示账号。
2. **合规问卷与法务链接**
   - App 隐私问卷与 `PrivacyInfo.xcprivacy` 及实际采集行为一致（注意内嵌 JS Host 会用到日历、蓝牙与麦克风，按系统实际权限声明如实填写）。
   - 出口合规：仅标准加密，`Info.plist` 已设 `ITSAppUsesNonExemptEncryption = false`，按豁免流程填。
   - 隐私政策 URL `https://ivec-ai.com/legal/privacy.html`、用户协议 URL `https://ivec-ai.com/legal/terms.html`（平台直接维护的静态 `.html` 页，已上线）。
3. **素材与元数据**：6.9" 与 6.5" 截图、描述、关键词、分类（工具 / 效率）、年龄分级。
4. **审核说明要点（回应 4.2 最低功能 / 4.7）**：本 App 不只是网页包装——原生登录与 Apple 登录、原生设置、标签会话恢复、原生截图，并内嵌同进程 JS Host 设备执行端（QuickJS 沙箱执行 AI 调度的 JS、日程增删改查、受管沙盒文件系统），以及 iOS 蓝牙发现/配置附近 ESP 等设备的能力；账号删除走 APP 内平台账户页（已实现并调 `DELETE /vb/api/auth/account`）。
5. **提交前本地检查**（在 `mobile/ios` 目录，按 `mobile/ios/README.md` 执行）：
   - `python3 scripts/gen-project.py` 后 `bash scripts/build.sh` 与 `bash scripts/build.sh run` 模拟器全流程跑通（登录 → 工作区 → 设置 → 注销/登出）。
   - 跑壳回归脚本：`scripts/test-security.sh`、`test-preferences.sh`、`test-watch.sh`、`test-nearby.sh`、`test-mobile-host.sh`、`test-tab-session.sh`、`test-apple-signin.sh`。
   - 确认深色模式、动态字体、横竖屏与无网络降级表现；确认仓库不含任何私钥、证书口令或 Provisioning Profile。

### 5.6 Android 与跨端 CI

- Android 当前仍是早期壳实现（无内嵌 JS Host），代码尚未在本机做过 Gradle 构建验证；在配置 Android SDK 跑通 `assembleDebug` 并完成认证/设置/全流程验收前，**不声明可上架**。Android 与 iOS/鸿蒙若共用备案包名，签名必须沿用备案时的同一把密钥，换钥即备案失效。
- 移动端商店签名目前以本地签名工程 / DevEco 手动配置为主；若后续接入 CI 自动签移动端，只注入受控 Secrets（Android keystore + alias + 口令；iOS Distribution 证书/Profile + `APPLE_API_KEY*`；HarmonyOS p12/cer/p7b 三件套 + 密文密码），不把材料文件提交进仓库。
