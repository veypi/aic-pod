# aic-pod 文档地图

统一布局：

- 根目录文档只放 `README.md` / `README.en.md` / `CHANGELOG.md` / `AGENTS.md`（`LICENSE` 等开源标准文件除外）；子工程（`mobile/*`、`esp/`）的 README 只写本端构建、测试与目录入口，不写第二份跨端契约。
- 其余文档集中在 `docs/`：`architecture/`（架构与模块分层）、`reference/`（现行契约唯一源）、`guides/`（构建、使用与发行操作）、`development/`（只放未来计划 `todo.md`，不留已落地设计稿与实施计划快照）。

## 入口

| 文档 | 内容 | 何时读 |
| --- | --- | --- |
| [README.md](../README.md) / [README.en.md](../README.en.md) | 定位、客户端形态、安装配置与快速开始 | 部署或使用 Pod 前 |
| [AGENTS.md](../AGENTS.md) | 工程约定、目录布局、测试、安全不变式与发版纪律 | 在本仓写代码前必读 |
| [CHANGELOG.md](../CHANGELOG.md) | 已完成变更（含破坏性说明与生效条件） | 升级与发版时 |

## architecture（架构与模块分层）

| 文档 | 内容 | 何时读 |
| --- | --- | --- |
| [architecture/overview.md](architecture/overview.md) | 现行总架构：客户端形态、接入协议与 Ensure/Issue、统一命令与策略归属、模块表 | 改执行/权限/接入边界前建立整体图景 |
| [architecture/interaction-exec.md](architecture/interaction-exec.md) | Go 客户端分层（终端 TUI / 桌面 GUI / 执行层）、分层配置、生命周期与桌面打包边界 | 改客户端分层、配置归属或进程生命周期前 |

## reference（现行契约唯一源）

| 文档 | 内容 | 何时读 |
| --- | --- | --- |
| [reference/hosts-tools.md](reference/hosts-tools.md) | 设备 exec/fs 与工具契约唯一源：协议三标签（`ConnectProtocolVersion` / `ToolProtocol` / `NearbyProtocol`）、数值门禁、`/api/link/protocol` 升级发现、NATS/RTC 信封、`commands` 管理面 | 改协议命名、exec/fs/线协议或接入调用方前必读 |
| [reference/host-sandbox.md](reference/host-sandbox.md) | Host 权限与原生沙箱：`exec_policy` 准入、grant 审批、level 规则、vbox 沙箱 | 改权限/沙箱前必读 |
| [reference/host-vtools.md](reference/host-vtools.md) | 服务注册与 MCP 调用面：`vtools` 参数映射、`commands` 子命令、技能 `host` manifest 与 RTC 流 | 新增设备服务或改注册/flag 映射前 |
| [reference/client-bridge.md](reference/client-bridge.md) | 工作区 `window.aicHost` v1 契约（分端 capabilities 真值、方法、fs、事件、标签会话、`window.aicDesktop`） | 改壳桥、网页原生适配或标签恢复前必读 |
| [reference/mobile.md](reference/mobile.md) | 移动端原生壳产品契约：命名、登录认证、设置、加载态、生命周期与验收基线 | 改 iOS / HarmonyOS / Android 壳流程前 |
| [reference/mobile-host.md](reference/mobile-host.md) | 移动端内嵌 JS Host 执行端契约（隐藏 WebView、QuickJS、`phone.*` 与受管文件原语） | 改移动端 `exec_lang="js"` 或原生方法前必读 |
| [reference/nearby.md](reference/nearby.md) | 近场发现与 direct 配置（外层协议 `aic_nearby/1`）：外层/内层帧结构、BLE GATT 分片、配对、Ensure/Issue 交付与安全边界 | 改 BLE 配网、ESP 配网或 Nearby 桥前必读 |
| [reference/brand-assets.md](reference/brand-assets.md) | 品牌命名、单色图标视觉规格、图标资产与生成脚本 | 改图标、应用名或商店素材前 |

## guides（使用与操作）

| 文档 | 内容 | 何时读 |
| --- | --- | --- |
| [guides/browser.md](guides/browser.md) | Browser / CUA / Blender 设备包模型、预装分发、内嵌 CUA 运行时、采集与流通道 | 排查浏览器/CUA 运行、构建或画面问题前 |
| [guides/managed-ssh.md](guides/managed-ssh.md) | 托管 SSH / scp / sftp：参数与批语法、静态 ssh_config、授权与文件边界 | 使用或改 SSH 能力前 |
| [guides/managed-git.md](guides/managed-git.md) | 托管 git：显式 `git` 虚拟命令、gitx 托管 SSH 传输与 vbox 内受信 git 两条路径 | 使用或改 git 命令时 |
| [guides/release.md](guides/release.md) | 完整发版流程、构建与 `GOWORK=off` 验证、macOS 签名公证、移动端签名/备案/App Store/AGC 上架 | 发版、签名或上架前必读 |

## development（仅未来计划）

| 文档 | 内容 | 何时读 |
| --- | --- | --- |
| [development/todo.md](development/todo.md) | 未完成的实机验收、附属设备开放与后续设计工作 | 评估后续工作时 |

子工程入口 README（仅构建/测试/端内目录说明）：`mobile/README.md`、`mobile/ios/README.md`、`mobile/harmonyos/README.md`、`mobile/android/README.md`、`mobile/host-runtime/README.md`、`esp/README.md`。

## 维护纪律

- **契约真相只有一份**：工具/协议看 `reference/hosts-tools.md`，权限看 `reference/host-sandbox.md`，MCP 参数与注册看 `reference/host-vtools.md`，工作区桥看 `reference/client-bridge.md`，移动端 JS 执行端看 `reference/mobile-host.md`，近场配置看 `reference/nearby.md`。其他文档引用而不复述。
- 移动或重命名文档时，同轮更新代码注释、Markdown 链接、各端 README、`AGENTS.md`、`docs/index.md` 以及跨仓指针；`CHANGELOG.md` 历史版本节保留当时记录不改。
- 已完成变更写 `CHANGELOG.md` 版本节（注明重启/重建/刷机生效条件），未来计划只写 `development/todo.md`。
