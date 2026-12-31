# aic-pod

**把一台真实的机器接到模型后面。**

**中文** | [English](README.en.md)

[![Release](https://img.shields.io/github/v/release/veypi/aic-pod?color=blue)](https://github.com/veypi/aic-pod/releases)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8)](go.mod)

aic-pod 是 AIC 平台的设备端客户端仓：通过 NATS WebSocket（以及可选 WebRTC 直连）主动连出，把本机能力（命令执行、文件操作、浏览器自动化、原生 GUI 自动化、SSH/SCP）以及设备内置服务暴露给模型。**本机不监听任何管理端口。**

让模型在真实设备上动手意味着必须守住边界，这个仓库的核心设计围绕三条原则：

- **只做出站连接**：不接受入站管理连接，不需要公网 IP，不用改防火墙规则。
- **沙箱 fail-closed**：macOS Seatbelt / Linux bubblewrap / Windows 受限令牌与 ACL；无可用后端或策略无法完整落实时**拒绝启动进程，绝不裸跑**（仅 owner 级更高 level 规则可显式覆盖）。
- **统一 exec 准入 + 命令自身策略 + 人工审批**：所有注册命令先过 Pod 的 `exec_policy`，物理命令在执行时过同一规则；`fs` / `net` / `ssh` 策略由对应命令实现消费；脚本修改授权或请求 `nosandbox` 需可信审批事实。

## 客户端形态

| 客户端 / 形态 | 形态与构建来源 | 执行端模型与能力 |
| --- | --- | --- |
| **Desktop**（桌面主产品，macOS arm64 / Windows amd64 / Linux amd64） | MyGo 单进程原生登录/设置/托盘 + 平台 WebView + 同进程执行层 | `vsh` 完整脚本执行、`fs`、预装 `browser` / `cua`（Desktop 内嵌预编译程序与固定版本 cua-driver）、原生蓝牙 Nearby 发现配置 |
| **CLI / Docker / 后台服务** | 单二进制 `aic`（`cmd/aic`）或容器镜像 | `vsh` 执行、`fs`、MCP/设备包命令、SSH/curl 策略；纯 CLI 只内嵌预装包内容，**不带**预编译设备二进制 |
| **iOS / HarmonyOS App** | 原生壳（`mobile/`）+ 隐藏 WebView 共享 JS Host（`mobile/host-runtime`） | 独立顶级 Host（`exec_lang: "js"`）：QuickJS WASM 沙箱运行 async JS 脚本、原生日程能力、受管沙盒 `fs`（`Method="text"` 五动作）。与 App 同生命周期，不承诺后台常驻在线 |
| **ESP32-S3 固件** | `esp/`（纯 C11 协议核心 + ESP-IDF 组件，独立固件工程） | NimBLE BLE 配网（外层协议 `aic_nearby/1`）+ NATS 单命令执行（`sysinfo`、`board`、`voice` 等内置命令）+ Realtime 原生语音；不支持 shell 管道，声明 `fs.actions:[]` |

补充：

- 设备 `fs` / `exec` 直接走线协议请求执行器与文件服务；MCP 服务经统一 `commands` 适配成 vsh 根命令调用，没有独立的 `mcp` 根命令。
- 核心 vsh 命令面 = vsh 默认内建命令 + 四个纯 Go 扩展命令（`jq`、`awk`、`html-to-markdown`、`vhtml` 模板检查——后者内嵌 goja 编译核，无需 Node）。平台自定义命令如 `commands`、`ssh`/`scp`/`sftp`、`grant`、`bg`、`pull`、`push`、`open` 按端注册。

## 升级与协议兼容性（重要）

当前版本线（`v0.14.0`）**统一了协议标签命名且不含兼容层**，升级前务必理解三组互不混淆的标识（详细字段定义见 [docs/reference/hosts-tools.md](docs/reference/hosts-tools.md)）：

1. **工具信封协议标签统一为 `ToolProtocol`（当前 `"aic/1"`）**：NATS 内层 `Request.protocol` 与 `Response.protocol`、RTC 工具帧、HTTP proxy 与 Web 前端全部共用这个值，NATS HMAC 签名前缀同步变为 `"aic/1\n"`。旧的 `"hosts_nats/3"` / `"hosts_rtc/3"` 标签与常量已删除。RTC DataChannel 通道名仍叫 `aic-tools`（通道名不等于信封 `protocol` 字段值）。
2. **接入协议版本门禁（CONNECT `name` + 完整版本标签）**：版本常量 `ConnectProtocolVersion` 直接存完整标签（当前 `"aic/1"`），客户端 CONNECT `name` 为 `"aic/<数字版本>/<instance>"`（当前 `aic/1/<host_id>`）。服务端在鉴权阶段按点分数字段数值比较要求 `client >= min`——未来服务端最低要求改为 `"aic/1.1"` 时，旧 `aic/1` 客户端会被拒连，而 `aic/1.1` / `aic/1.2` 等 `>=` 客户端可接入并继续使用同族信封 `ToolProtocol = "aic/1"` 互签。`client_version` 软件版本只展示，`MinPodVersion` 已删除。
3. **近场 BLE 外层配置协议改名 `aic_nearby/1`**：本地蓝牙配网/中继外层帧的 `protocol` 用 `NearbyProtocol = "aic_nearby/1"`（原 `hosts_nearby/1`）；内层被转发的工具请求/响应仍用 `ToolProtocol`（`"aic/1"`）。

**升级提示与上线顺序要求**：

- **为什么升级客户端要放在切后端之前**：官方 `v0.13.4` 及更早 Pod 发的是旧 CONNECT `name` 和旧信封协议值，连上新后端会被拒或验签失败。**NATS broker 会把拒因抹成 `Authorization Violation`**，所以平台提供公开免登录 `GET /api/link/protocol` 返回 `{"min_protocol_version":"aic/1"}` 完整标签供客户端回查本地比对：确认过旧后，Go Pod 写入 `last_error` 并停止自动重连（重启进程解除），手机 JS Host 置 `upgrade_required` 停连（重新 `start()` 解除），ESP 固件进入升级状态做 60s 低频重探。
- **网页缓存也必须刷新**：Web 前端 `ui/hosts` 与 browser 技能包 UI 的工具协议检查已切到 `"aic/1"`。若浏览器或 ESA/CDN 节点缓存了旧前端 JS，会继续按旧协议调用而失败——发版部署后必须做缓存刷新测试并抽样验证边缘节点，同时提醒旧页面强刷。
- **各端升级载体不同**：Desktop / CLI 从 GitHub Releases 或源码升级；iOS / 鸿蒙必须重装 App 且内置 `mobile-host.html` 已同步；ESP32 必须重新编译并刷入固件。没有“旧设备自动过渡”兼容层。

## 技能包与预装模型

技能包的内容与手册在 [`aic-skills`](https://github.com/veypi/aic-skills) 仓维护；设备侧包根 `manifest.json` 通过 `host` 段声明命令与 RTC 字节流：

- `browser` 与 `cua` 随 Pod 启动**定版预装**：Desktop 发行包内嵌预编译 `bin/browser`、`bin/cua`、`bin/cua_cast`、macOS 原生采集 `bin/cua_sck` 以及固定版本 cua-driver（版本与 SHA-256 锁在 `build/cua.json`）；纯 CLI 只铺包内容，运行程序需按包手册自备或源码构建。
- `blender` 及第三方设备包用 `commands install <id>` 安装，服务懒启动、按 `idle_timeout` 回收。
- RTC 画面/控制字节流标签来自 manifest `<alias>:<stream>`：如 `browser:view`、`cua_cast:view`（H.264/HEVC 画面）和 `cua_cast:control`（画质/多屏/输入控制）。Pod 只做不透明字节传输，不解析包业务协议。

运行细节见 [Browser / CUA / Blender 设备包指南](docs/guides/browser.md)。

## 快速开始（CLI / Docker）

### 本机 CLI

```bash
# 1) 在平台设备页获取设备凭证 KEY（形如 <host_id>.<四段 credential>）
# 2) 从 Releases 下载 aic 二进制放入 PATH，或在仓内构建：go build -o aic ./cmd/aic
echo "<你的 KEY>" | ./aic bind      # 写入当前服务器层配置
./aic start -foreground            # 前台启动执行层并连接平台
```

另开一个终端运行 `./aic`（交互式 TTY 下 bare `aic` 进入内联 Agent TUI）或 `./aic agent` 使用终端对话；无 GUI 后台托管时按平台用 systemd/launchd 运行显式 `aic start -foreground`。

### Docker

```bash
# 本机构建镜像（或直接拉取已发布的对应 tag 镜像）
make docker-build
docker run -d --name aic-pod --restart unless-stopped \
  -e KEY="<你的 KEY>" \
  -e HOST="https://ivec-ai.com" \
  -e WORK_DIR=/workspace \
  -v /host/workspace:/workspace \
  veypi/aic-pod:latest
```

## 配置

CLI 与 Desktop 共用状态根（默认 `~/.aic`，可用绝对路径环境变量 `AIC_STATE_DIR` 覆盖以隔离多实例）：

- `global_config.yaml`：本机参数（`commands`、`command_config` 等）与当前服务器 `host` 指针。
- `servers/<key>/config.yaml`：该服务器地址的设备凭证 `key` 与 `exec/fs/net/ssh` 授权配置。服务器地址的 scheme、非默认端口和路径前缀参与 `<key>` 计算，不会跨平台串用凭证或权限。
- 旧单文件 `~/.aic/config.yaml` 只在启动时做迁移读取，新保存走上述分层文件。

优先级：**显式 flag > 环境变量 > 当前服务器配置 > 全局配置 > 结构体默认值**。读取容错（未知字段忽略、非法字段回退默认），读取不重写文件；保存经原子写与 `cfg.LockUpdate` 锁事务。

常用环境变量 / flag / 配置键（flag 名取字段 `json` tag）：

| 环境变量 | CLI flag | 默认值 | 说明 |
|---|---|---|---|
| `KEY` | `-key` | 空 | 设备凭证 `<host_id>.<四段 credential>`（CLI/Docker 绑定用；Desktop 登录走 Ensure/Issue） |
| `HOST` | `-host` | `https://ivec-ai.com` | 平台地址（可带路径前缀，NATS WSS 端点由此推导） |
| `WORK_DIR` | `-work_dir` | 系统临时目录 | 命令执行工作目录（`~` 可展开，保存为绝对路径） |
| `EXEC_TIMEOUT` | `-exec_timeout` | `30m` | 后台执行墙钟上限 |
| `HOME_PATH` | `-home_path` | `/` | Desktop 打开工作区的默认路径（必须以 `/` 开头） |
| `RTC` | `-rtc` | `true` | 是否应答 owner 页面发起的 WebRTC 直连 |
| `EXEC_POLICY` | `-exec_policy` | `open` | 命令统一准入默认立场：`open` / `deny` |
| `FS_POLICY` | `-fs_policy` | `deny` | 文件写默认立场：`deny`（仅允许规则与内置根可写，读除 deny 外默认开）或 `open` |
| `FS_RULES` | `-fs_rules` | 空 | 有序 FS 规则列表（如 `deny:...` / `ro:...` / `rw:...`，`level + 原表序` 匹配） |
| `NET_POLICY` | `-net_policy` | `open` | 网络出站默认立场：`open` / `deny`（`localhost:*` 内建规则见沙箱文档） |
| `NET_RULES` | `-net_rules` | 空 | 有序 NET 规则（`allow:` / `deny:` + `host[:port]`） |
| `NET_UPSTREAM_PROXY` | `-net_upstream_proxy` | 空 | darwin `net_policy=deny` 出站代理的显式上游（不继承环境代理变量） |
| `SSH_POLICY` | `-ssh_policy` | `deny` | Pod `ssh/scp/sftp` 目标立场（不约束 `/bin/ssh`） |
| `SSH_RULES` | `-ssh_rules` | 空 | 有序 SSH 目标规则（`allow:` / `deny:` + `host[:port]`） |
| `NO_SANDBOX` | `-no_sandbox` | `false` | 所有者本机级跳过进程沙箱开关（慎用；单次请求 `nosandbox` 仍需审批） |

设置入口：`aic config get|set`、`aic bind|unbind`（stdin/stdout 传 JSON 或凭证）或 Desktop 原生设置窗；修改后重启执行层生效（`commands` 段支持热加载）。**规则配置语法与 `level` 权限细节见 [host-sandbox.md](docs/reference/host-sandbox.md)，不要凭 `FS_RULES` 列表顺序猜测 level。**

## CLI 与终端 TUI

```bash
aic                                  # 交互式 TTY = 内联 Agent TUI；非交互 = start
aic agent [-agent <id>]              # 显式进入终端 Agent TUI
aic start [-foreground]              # 启动执行层（托管走 systemd/launchd；前台需 -foreground）
aic stop                             # 停止执行层（核验 state.json pid/进程身份，不误杀）
aic restart [-foreground]            # 重启执行层
aic status                           # 查看版本/托管/连接状态（不打印 key）
aic config get | config set          # 读写本机设置（JSON 走 stdin/stdout）
aic bind | unbind                    # 绑定 / 解绑设备凭证（凭证走 stdin）
aic version                          # 客户端版本
aic -host <url> -key <key> ...       # 单次参数覆盖（不写回配置）
```

内联 TUI 使用 Bubble Tea v2（不开全屏 AltScreen，已完成消息留在终端滚动历史）：`Enter` 发送，`Shift+Enter` / `Ctrl+J` / `Alt+Enter` 换行；常用斜杠命令 `/new`、`/agents`、`/sessions`、`/model`、`/help`、`/quit`（或 `/exit`）。`Ctrl-C` 运行中停止当前轮次、空闲退出。stdin/stdout 非 TTY 时自动纯文本输出，输入 EOF 且队列清空后退出。TUI 不做本地命令执行、也不转发命令到本地 Pod。

## 安全模型简述

- `exec_policy` 决定能否调用命令实例；`grant_approved`（可信信封内的一次整单人工批准标记）只允许本次脚本中的 `grant` 规则修改和显式请求的 `nosandbox`，本身不改规则。
- `ssh_policy` 只约束 Pod 的虚拟 `ssh/scp/sftp`（以及 `git` 的托管 SSH 传输），`/bin/ssh` 作为物理命令走 `exec_policy` + vbox `fs_policy/net_policy`。同理 `git` 虚拟命令内部区分托管 SSH 传输（gitx）与非托管参数的 vbox 受信 git 沙箱路径。
- 完整规则、level 优先级与硬保护清单见 [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)。

## 构建与开发

依赖：Go 1.27（`go.mod`）；Desktop 资源下载脚本需 Node 22+；Windows CLI 资源需 `go-winres`；移动端 `host-runtime` 测试/打包需 Node 22+（无需全局安装）；ESP32 固件需 ESP-IDF v5.5.x。

```bash
go build -o aic ./cmd/aic        # 构建当前平台二进制
go build ./... && go vet ./... && go test ./...

make                            # CLI 当前平台 → dist/aic-cli-<os>-<arch>
make cli-all                    # 5 个 CLI 目标（linux/darwin amd64+arm64、windows amd64）
make mygo-darwin-arm64          # Desktop macOS → .app + DMG（本地默认 ad-hoc 不公证）
make mygo-windows-amd64         # Desktop Windows GUI 单 exe
make mygo-linux-amd64           # Desktop Linux tar.gz / deb / rpm
make docker-build               # CLI + Docker 镜像
```

> **正式构建必须关闭工作区掩盖**：本地 `go.work` 会使用兄弟仓目录源码，发布前依赖验证和资源构建请运行 `GOWORK=off go build ./...`、`GOWORK=off go test ./...` 与 `GOWORK=off make mygo-resources-<平台>`。

正式发版走 `dev` 测绿 → 合 `main` 推 `main` → 在 `main` 打附注 `v*` tag 单推并触发 CI（3 桌面 + 5 CLI + GitHub Release）→ 切回 `dev`。**不要用本地 `make release` 预建同名 GitHub Release**（会让 CI 的 Release job 报已存在而失败）。完整步骤、签名公证与移动端上架见 [docs/guides/release.md](docs/guides/release.md)。

## 文档导航

- 文档地图：[docs/index.md](docs/index.md)
- 总架构：[docs/architecture/overview.md](docs/architecture/overview.md)；客户端分层：[docs/architecture/interaction-exec.md](docs/architecture/interaction-exec.md)
- 设备执行与工具协议：[docs/reference/hosts-tools.md](docs/reference/hosts-tools.md)；MCP 参数与注册：[docs/reference/host-vtools.md](docs/reference/host-vtools.md)
- 权限与沙箱：[docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)
- 工作区原生桥 `window.aicHost`：[docs/reference/client-bridge.md](docs/reference/client-bridge.md)
- 移动端：[docs/reference/mobile.md](docs/reference/mobile.md)（壳）、[docs/reference/mobile-host.md](docs/reference/mobile-host.md)（JS 执行端）
- 蓝牙近场配网：[docs/reference/nearby.md](docs/reference/nearby.md)；托管 SSH / git：[docs/guides/managed-ssh.md](docs/guides/managed-ssh.md)、[docs/guides/managed-git.md](docs/guides/managed-git.md)
- 子工程构建说明：[`mobile/README.md`](mobile/README.md)、[`mobile/host-runtime/README.md`](mobile/host-runtime/README.md)、[`esp/README.md`](esp/README.md)
- 版本历史与待办：[CHANGELOG.md](CHANGELOG.md)、[docs/development/todo.md](docs/development/todo.md)

## 许可

MIT（[LICENSE](LICENSE)）。
