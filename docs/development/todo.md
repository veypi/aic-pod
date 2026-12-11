# aic-pod 未来开发计划

- 文档状态：未来规划（只记未完成项）
- 说明：已完成的事实在 `CHANGELOG.md`；已落地设计稿不留库（git 历史可查，如统一 commands 设计稿于 2026-11-02 删除）。已归档的历史 todo 随 2026-10-23 文档整理删除。

## 待做

### 统一移动端（2026-12-03）

统一设计见 [mobile.md](mobile.md)。软著已下证，应用名 `ivec ai` 与包名 `com.ivec.ai` 继续冻结。

- **iOS**：完整 Xcode Debug 构建与模拟器安装启动已通过（2026-12-05）；协议同意由登录页勾选承接；待模拟器登录 / 刷新 / 账户切换全流程与真机验收；文件 / 分享 / 剪贴板 / 外部链接等阶段 6 能力；TestFlight / App Store 发布收尾。
- **Android**：先配置 SDK 并跑通 `assembleDebug`，再补协议同意、完整设置、验证码 / 第三方登录；随后与 iOS 同步完成阶段 6。
- **HarmonyOS**：P0 工程与未签名 HAP 构建已完成并于 2026-12-05 复验；待模拟器 / 真机全流程、阶段 6 能力、签名 signed.app 与 AGC 发布验收。
- **三端共同**：按 [mobile.md](mobile.md) 的验收矩阵验证登录持久化、单一刷新、登出 / 注销 / 账户切换、受信任 origin、生命周期与无网络降级。

### macOS 分发签名与公证（2026-11-05）

Desktop 的 mac 产物改为 Developer ID 签名 + Apple 公证（代码已落地）：afterPack 钩子按可用
证书分流真签名/ad-hoc，并给 `Contents/Resources` 下的裸 Mach-O 补签（osx-sign 不签
Resources，不补会被公证拒）；`electron-builder.yml` 置 hardenedRuntime + entitlements +
notarize；2025 起的 G2 签发链证书随仓库（`desktop/build/certs/`）带走；CI 已接入
G2 链导入、公证凭据与验签步骤。完整方案见 [macos-signing.md](macos-signing.md)。

待办：CI 首次跑通验证（本地 mbp 钥匙串信任库异常，签名改由 runner 执行）；GitHub Secrets
配置与推送许可；notary 是否接受混编 Team ID 的嵌套第三方 app（Chrome for Testing /
CuaDriver）实测；p12 口令轮换。

### 官方包预装后的收尾（2026-11-02）

browser/cua 已改为 pod 启动定版预装 + 发行包附带预编译 `bin/<name>`（见
`exec/host/command_preinstall.go`、`make skill-bin-*`），不再要求用户装 Go 工具链。尚待：

- **实机验收**：Desktop 安装包与 CLI 的 `skill-bin` 解包布局、预装命令注册与画面流；
  源码运行 pod（无附带二进制）的手动构建回退路径。
- **平台侧画面入口**：历史内置 Browser UI 的 `aic-browser` 标签生产零登记，前端默认
  值是否切换到 `<alias>:<stream>`（browser:view）需与前端确认。

### 远程 MCP 端点凭据（下一阶段）

URL 型命令目前不能携带自定义 header/token：mcpx 没有 HTTP 头注入口，manifest/配置也
刻意不接收 env/cwd（`validateHostCommand` 直接拒绝，不静默丢弃）。要接需要鉴权的远程
MCP 服务，需先设计 header/token 的配置面与权限边界。

### 统一命令与策略架构 —— 核心迁移已完成（2026-10-26）

现行契约见 [../architecture/overview.md](../architecture/overview.md) 与 [../reference/host-sandbox.md](../reference/host-sandbox.md)。统一 exec、按域配置快照、level/hard protection、普通名称与绝对路径、vbox 支撑命令、SSH/curl/git 内部策略及核心验收已经落地。

剩余工作：

- Linux / Windows 实机验证 FS/NET 后端、level 优先级、终局写根和命令行为；跨平台编译或 vet 不算行为验证。darwin 已在 mbp 的非嵌套沙箱环境完成真实 Seatbelt、双代理和工作区/hard protection 验收。

### 附属设备（attached device）—— 设计草案，未实现

2026-10-08 的草案（不持平台凭证、经主设备 SSH 中继接入的执行端）尚未落地：pod 代码里没有 `aic slave` 模式。草案已移出 `docs/`，归档在 `/Users/veypi/ivec/artifacts/hosts-attached/hosts-attached.md`；开工前需重新评审（依赖关系、凭证与 SSH 授权模型、平台侧 subject 与租约、平台侧落地时同步 `aic/docs/reference/nats.md`）。

### 真实环境验收

- browser / CUA Windows 真机联调：画面通道、坐标缩放、权限诊断、退出清理。mbp 的 browser 画面与人工操作曾在 v0.9.6-dirty 的**内置 browser 形态**下验收过；包形态（`commands install browser` + `browser:view` 通道）需重新验收，旧结论不算数。
- quota_provider 额度查询在真实账号上的余额 / 套餐语义核对。

### 待拍板 / 待确认（继承自 v0.18 大版本审查）

- 坏消息计数告警：gateway `next_cursor` 语义变更后坏消息被静默丢弃，无计数无告警（归属：平台侧 aic）。
- 部署环境是否设 `HTTP_PROXY`（web_search 行为变更的实际影响面；归属：运维）。
- `libs/endpoint` init() 双向校验 panic 在多副本滚动发布时的取舍：已定 fail-fast（起不来优于运行期故障），需写进运维文档。

## 维护纪律

- `docs/` 的目标设计与现行实现状态必须显式区分；实现完成后及时更新状态并删除 TODO 已完成项。
- Pod 文档负责总集成和跨仓接线；vsh/vbox 文档只描述各自契约，不在三个仓库重复写对方职责。
- 跨端契约改动要同步 `aic/docs`（反之亦然）。
- 发版顺序与版本闸见 `CHANGELOG.md` 版本节；设备凭证迁移见对应版本说明。
