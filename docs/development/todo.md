# aic-pod 未来开发计划

- 只记**未完成**事项；已完成事实写根目录 `CHANGELOG.md`，实施历史看 git 记录（已落地设计稿不留库）。
- 跨端契约变化同步 `aic/docs`；vsh / vbox 自身契约由各自仓库维护，本仓只写 Pod 集成侧。

## 待做

### 跨平台沙箱与托管命令实机验收

- **Linux / Windows 原生沙箱**：在真实目标平台验证 vbox 的 FS/NET 后端、`level + 原表序` 优先级、level 1 硬保护（含 `AIC_STATE_DIR` 自定义状态根下的配置文件）和命令行为。darwin 已在真实 Seatbelt 环境验收；交叉编译或 `go vet` 不算行为验证。
- **会话级临时授权驻留**：当前会话授权保存在内存表中，随进程重启失效；运行期内无按会话结束回收条目的清理点（sid 不复用、无跨会话越权，但长驻进程条目数会随会话数增长）。评估增加明确的会话终结清理点。

### Browser / CUA / 预装包收尾

- **真机验收**：Desktop 发行包内预装 browser/cua（含原生 `cua_sck`、控制流 `cua_cast:control` 与原生输入）在干净机器上的注册、权限归因、实时画面与退出回收；包形态 browser 在 Windows 真机的坐标缩放、权限诊断和通道恢复（旧内置 browser 结论不算数）。
- **CLI 无附带二进制路径**：源码构建/纯 CLI 下手动安装上游 browser/CUA 软件后的包发现与运行验收。
- **前端旧默认流标签**：历史内置 Browser UI 的 `aic-browser` 标签（`protocol.RtcBrowserChannel`）在前端宿主 UI 默认值中的残留是否彻底切到 `<alias>:<stream>`，与平台前端确认后清理（Pod 包流已只走 command hub）。

### Nearby / 附属设备（attached）

- **direct 配置收尾验收**：重新构建 Windows Desktop 后跑完整「页面发起 → 自动配对 → `hello → ensure/issue → apply`」闭环（当前已实测到 `Open` 与加密 `hello`）；Linux Desktop 原生 BLE（BlueZ）实机扫描与配置。
- **attached 真实能力开放**：`core/nearby` 与 presence 中保留了 Relay/attached 骨架，但当前明确未开放——`Configure(mode:"attached")` 直接返回 unavailable，平台不接收附属 ready presence。开放前需实现真实目标执行路由（不落到父本机）、断线重挂、删除同步、子设备凭证/权限模型评审，以及近场 `relay` 外层/内层真实子设备往返实测（外层 `protocol` 为 `aic_nearby/1`、内层工具回包在外层 `response` 字段且内层 `protocol` 为 `ToolProtocol`，三端嵌套结构已对齐但无实机流量）；ESP `relay` 目前明确返回内层 `unsupported` Fault。

### 移动端与 Watch

- **原生壳 `upgrade_required` 可见升级提示接线**：JS Host 在确认协议版本低于服务端 `min_protocol_version` 时已停止自动重连并发出 `upgrade_required: true` 与中文升级 `last_error` 的 status，但 iOS 原生壳目前只把状态存进 `lastStatus` 打日志、鸿蒙只存 `lastStatusJSON` 并触发 `onStatusChange` 回调，两端都还没有专门读取 `upgrade_required` 的原生弹窗或常驻提示页。需在原生壳 UI 接一条明确、可发现且不随普通断网误触的升级引导（并避免与 `credential_invalid` 重签路径混用）。

- **iOS**：真机完成登录/刷新/账户切换全流程、内嵌 JS Host（日程权限、受管 fs、强制 Issue 自愈）与 Nearby direct 配网真机验收；Watch 真机对话验收；App Store 后台资料、截图与提审（清单见 `../guides/release.md`）。
- **HarmonyOS**：真机完成认证（含华为账号绑定态）/切服/前后台/JS Host 验收；补齐剩余文件/分享/剪贴板/外部链接等网页桥能力（当前 `capabilities` 多为 false）；用 DevEco `assembleApp` 出 `-signed.app` 并完成 AGC 上架与备案号回填核对。
- **Android**：配置 Android SDK 跑通 `./gradlew assembleDebug`（含刚修正的 `client-bridge/l10n.json` 复制路径），再补协议同意、完整设置、验证码/第三方登录与真实能力实现；完成前保持非可发布定位。

### 托管能力与发布

- **远程 MCP 端点凭据**：URL 型服务目前只接受 `http/https` 且不支持自定义 header/token，不接收 env/cwd 注入。接需要鉴权的远程 MCP 前需设计 header/token 配置面与权限边界（同时确认网络代理规则）。
- **自有官方 Docker 镜像发布与 install 托管同步**：确认 `veypi/aic-pod` Docker Hub 镜像随版本构建推送，以及平台侧安装脚本（归 `aic` 仓维护）与新版服务管理器生命周期参数同步验收。
