# aic-pod

**把一台真实的机器接到模型后面。**

[![Release](https://img.shields.io/github/v/release/veypi/aic-pod?color=blue)](https://github.com/veypi/aic-pod/releases)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8)](go.mod)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-lightgrey)](#)

<!-- 演示位：录好的 30 秒 GIF 替换这一行 -->

aic-pod 是 AIC 平台的设备端客户端：它通过 NATS WebSocket 主动连出去，把本机能力
（命令执行 / 文件操作 / 浏览器自动化 / 原生 GUI 自动化 / ssh·scp 转发）注册为 LLM
可调用的工具。**本机不监听任何端口。**

它让模型在你自己的机器上**动手**——真的执行命令、真的读写文件、真的操作浏览器和原生界面。
所以这个项目相当一部分代码，花在「怎么保证它不乱来」上：

- **只有出站连接**：不接受入站连接，不需要公网 IP，不用开防火墙。
- **沙箱 fail-closed**：macOS Seatbelt / Linux bubblewrap / Windows 受限令牌；没有可用后端时**拒绝执行，绝不裸跑**。
- **统一 exec 准入 + 命令策略 + 人工审批**：所有注册命令先过 `exec_policy`，随后由命令实现落实 FS/NET/SSH 等自身策略；免沙箱请求单独提级人工审批。

**中文** | [English](README.en.md)

| 客户端 | 形态 | 核心能力 |
| --- | --- | --- |
| **desktop**（主产品） | MyGo 单进程原生界面 + 平台 WebView + 执行层 | exec（统一准入 + 命令策略 + 原生沙箱）、fs、browser、cua（原生 GUI 自动化） |
| **cli** | 单二进制 `aic` | exec（统一准入 + 命令策略 + 原生沙箱，含 browser/cua/ssh/scp）、fs |

设备 fs/exec 直接调用执行器和文件服务；独立服务使用 [MCP 连接](docs/reference/hosts-tools.md)。
技能是云端静态内容；设备侧的 browser/cua/blender 与第三方包同形态——browser/cua 随 pod 启动预装（Desktop 发行包内嵌预编译设备程序，纯 CLI 只预装包内容、不带设备程序），其余包 `commands install <id>` 装好后按需启动。

本文描述 2026-10-26 的现行统一命令与策略模型，核心迁移已完成；缓存、darwin 代理和
实机收尾见 [docs/development/todo.md](docs/development/todo.md)。

Browser 由技能包内的服务驱动真实 Chrome，统一实际版本的 UA、Client Hints、自动化标记和窗口尺寸，
并持续复用独立 profile；具体行为见 [Browser 运行环境](docs/guides/browser.md)。

## 快速开始

```bash
# 1) 在 https://ivec.ai 的设备页获取绑定凭证（KEY，仅展示一次）
# 2) 从 Releases 下载对应平台的客户端（desktop 安装包，或 CLI 单二进制）
echo "<你的 KEY>" | aic bind   # 绑定凭证（写入 ~/.aic/config.yaml）
aic start -foreground         # 前台启动执行层：连接平台并开始接受任务
# 另开一个终端：交互式 TTY 下 bare `aic` 进入内联 Agent 终端界面（TUI）
```

```bash
# 或者用 Docker 把一台服务器变成执行节点
docker run -d --name aic-pod -e KEY="<你的 KEY>" veypi/aic-pod:latest
```

## 延伸阅读

- 文档地图：[docs/index.md](docs/index.md)
- 安全模型：[docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)
- 架构：[docs/architecture/overview.md](docs/architecture/overview.md)（2026-10-26 现行统一命令模型；剩余工作见 [docs/development/todo.md](docs/development/todo.md)）
- 工具与 MCP：[docs/reference/hosts-tools.md](docs/reference/hosts-tools.md)
- Browser/CUA 接入：[docs/guides/browser.md](docs/guides/browser.md)
- 托管 SSH / git：[docs/guides/managed-ssh.md](docs/guides/managed-ssh.md)、[docs/guides/managed-git.md](docs/guides/managed-git.md)
- 构建与发行：[docs/guides/release.md](docs/guides/release.md)
- 版本变更：[CHANGELOG.md](CHANGELOG.md)

## 配置

CLI 与 Desktop 共享状态根 `~/.aic`。配置分为 `global_config.yaml`（本机项与当前服务器）
和 `servers/<key>/config.yaml`（该平台地址的 host、设备凭证与授权）；切换服务器不会串用
另一台平台的凭证或权限。旧单文件 `config.yaml` 启动时自动迁移。

解析由 vigo/flags 承担：`LoadCfg` 读全局层，`ApplyCfg` 叠加服务器层，`Parse` 再合并环境与
命令行，优先级：**显式 flag > 环境变量 > 服务器配置 > 全局配置 > 结构体默认**。

配置读取允许容错：未知字段忽略，错误字段使用默认值并保留其他有效字段；文件无法读取或
YAML 整体损坏时使用默认配置启动，仍可用 `aic config get|set` 修复。读取时不覆盖原文件，
只有保存配置时才写回。设置面（`aic config`）与启动读取共用 `flags` 的解析/原子写，
只负责设备参数的业务校验。

| 环境变量 | CLI flag | 配置键 | 默认值 | 说明 |
|---|---|---|---|---|
| `KEY` | `-key` | `key` | | 绑定凭证（必填），从 AIC 平台获取 |
| `HOST` | `-host` | `host` | `https://ivec-ai.com` | 平台地址（可带路径前缀，如 `http://127.0.0.1:4000/rses/aiv`；NATS 端点由此推断） |
| `WORK_DIR` | `-work_dir` | `work_dir` | 系统临时目录 | 命令执行工作目录 |
| `EXEC_TIMEOUT` | `-exec_timeout` | `exec_timeout` | `30m` | 后台执行超时 |
| `HOME_PATH` | `-home_path` | `home_path` | `/` | 桌面端默认打开地址（host 后的路径，如 `/`、`/a`） |
| `EXEC_POLICY` | `-exec_policy` | `exec_policy` | `open` | 所有注册命令的统一准入立场；拒绝时命令实现不调用 |
| `FS_POLICY` | `-fs_policy` | `fs_policy` | `deny` | vbox 支撑命令的文件写默认立场：`deny`（仅内置根 + `fs_allow`）\| `open`（除 `fs_deny` 全放） |
| `FS_DENY` / `FS_ALLOW` | `-fs_deny` / `-fs_allow` | `fs_deny` / `fs_allow` | — | 路径 glob 拒绝 / 显式允许（允许可覆盖拒绝；裸路径覆盖子树，glob 精确匹配） |
| `NET_POLICY` | `-net_policy` | `net_policy` | `open` | vbox 支撑命令与 Pod `curl` 的网络立场：`open` \| `deny`；两个执行路径分别落实，不使用 `tool:` |
| `NET_DENY` / `NET_ALLOW` | `-net_deny` / `-net_allow` | `net_deny` / `net_allow` | — | 出站目标 `host:port` 拒绝 / 允许（目标按 level + 原表序匹配；内建 localhost:*） |
| `NET_UPSTREAM_PROXY` | `-net_upstream_proxy` | `net_upstream_proxy` | — | darwin deny 出站代理的显式 `http://` / `socks5://` / `socks5h://` 上游；进入 netKey，不继承宿主代理环境 |
| `SSH_POLICY` | `-ssh_policy` | `ssh_policy` | `deny` | Pod `ssh/scp/sftp` 命令的目标立场：`deny` \| `open`；不约束 `/bin/ssh` |
| `SSH_DENY` / `SSH_ALLOW` | `-ssh_deny` / `-ssh_allow` | `ssh_deny` / `ssh_allow` | — | Pod SSH 命令目标 `host[:port]` 拒绝 / 允许；匹配语义见权限文档 |
| `NO_SANDBOX` | `-no_sandbox` | `no_sandbox` | `false` | 隐藏项：全局跳过 exec 沙箱（等同放弃进程级隔离，慎用；仅配置文件/flag/env 可改） |

> 统一 exec 准入、fs/net/ssh 配置归属、内置根与会话级临时 grant 语义见
> [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)。

本机不监听任何端口：CLI 用 `aic config get|set` / `aic bind|unbind` 读写分层配置
（JSON/凭证走 stdin/stdout），Desktop 使用同一份配置的原生 MyGo 设置窗；本机设置保存后
重启执行层生效。

## 安全模型

本机能力按三层边界控制：

- **统一命令准入**：所有注册命令都先经过 vsh 的 `exec_policy`，拒绝时不调用命令实现。
- **命令内部策略**：vbox 支撑命令使用 FS/NET，Pod `curl` 使用 NET，Pod SSH 族使用 SSH；
  另有三类内置根（工作区、会话目录、系统临时目录）与会话级临时 grant。
- **原生进程沙箱**：vbox 支撑命令由 darwin Seatbelt / linux bubblewrap / windows 受限令牌
  落实 FS/NET，叠加环境清洗与资源限制。无可用后端或策略暂不支持时 **fail-closed**，
  对应命令不执行，不过滤规则、不改道，也不影响无关命令。

请求级 `nosandbox` 必须显式申请并经人工审批；普通审批通过本身不豁免沙箱。统一 exec
准入与命令内部策略仍然有效，不为 SSH/Git 等程序设置例外。

## CLI

### 安装

从 [Releases](https://github.com/veypi/aic-pod/releases) 下载对应平台二进制，放入 `PATH` 即可。

### 用法

```bash
aic                                  # 交互式终端 = 内联 Agent TUI；非交互 = start（非前台）
aic agent [-agent <id>]              # 终端 Agent（内联 TUI；设备凭证 + /api/ai + SSE 流式）
aic start [-foreground]       # 启动执行层（有托管走 systemd/launchd；无托管需 -foreground）
aic stop                       # 停止执行层（托管走服务管理器，否则按 state.json 的 pid 发 SIGTERM）
aic restart [-foreground]     # 重启执行层
aic status                           # 执行层状态（版本/托管/连接/工作目录，不打印凭证）
aic config get | config set          # 读写本机设置（JSON 走 stdin/stdout）
aic bind | unbind                    # 绑定/解绑平台凭证（凭证走 stdin）
aic version                          # 客户端版本
aic -key "<key>"                     # 临时参数覆盖
# 查看全部参数：aic -h
```

内联 Agent TUI 使用 Bubble Tea v2（无全屏 AltScreen，对话保留在终端原生滚动历史中）：
`Enter` 发送，`Shift+Enter` / `Ctrl+J` / `Alt+Enter` 换行，支持多行粘贴进输入框与 `↑/↓` 输入历史；
`/agents`、`/sessions` 无参数弹出方向键/关键字过滤选择器，`/model` 设置模型，`/help` 查看全部命令；
`Ctrl-C` 运行中停止本轮、空闲退出（`Esc` 运行中停止本轮）。stdout/stdin 非 TTY（管道/重定向）时自动走纯文本输出并在输入 EOF 且队列清空后退出。

**bare `aic` 不再前台阻塞**。托管单元（systemd unit / launchd plist）与 Docker 必须用显式
`aic start -foreground`（服务主进程必须是前台进程）；install.sh 升级时会把老 unit 里裸的
`ExecStart=<bin>` 自动改写成显式形式。已有执行层实例在跑时 `start` 会拒绝（校验 pid 存活与可执行名），
`stop` 绝不对身份未核实的 pid 发信号。

临时参数（-host / -key / -work_dir / -exec_timeout / -home_path，或对应环境变量）只影响本次运行；
**永久生效请编辑 `~/.aic/global_config.yaml` 或对应服务器配置**（也可用 `aic config set` /
desktop 设置窗，保存后重启执行层生效）。

### 后台运行 (macOS/Linux)

推荐用 install.sh 托管（Linux `AIC_SERVICE=1` → systemd；macOS → launchd LaunchAgent）。
手动后台：`nohup aic start -foreground > aic.log 2>&1 &`（CLI 自身不提供 daemonize）。

## Docker

### 构建并推送

```bash
make docker-build        # 编译 linux/amd64 并构建镜像 → veypi/aic-pod:latest
make docker-build-arm64  # 编译 linux/arm64 并构建镜像
make docker-push         # 推送到 Docker Hub
```

### 运行

```bash
# 最小启动
docker run -d --name aic-pod -e KEY="<key>" veypi/aic-pod:latest

# 完整参数
docker run -d \
  --name aic-pod \
  --restart unless-stopped \
  -e KEY="<key>" \
  -e WORK_DIR=/workspace \
  -e EXEC_TIMEOUT=30m \
  -e HOST=https://ivec-ai.com \
  -v /host/workspace:/workspace \
  veypi/aic-pod:latest
```

| Docker 参数 | 说明 |
|---|---|
| `--restart unless-stopped` | 容器退出后自动重启 |
| `-v /host:/workspace` | 将宿主机目录挂载为命令执行工作目录 |
| `-e KEY` | 必填，从 AIC 平台获取的绑定凭证 |

### 查看日志

```bash
docker logs -f aic-pod
```

## Browser / CUA

browser 与 cua 是普通技能包（与第三方包同形态），由 Pod 启动定版预装：Desktop 发行包内嵌预编译的
`bin/<name>`（纯 CLI 不带），无需 `commands install` 与 Go 工具链；登记为 vsh 根命令，首次调用懒启动、后续共享连接。

- `browser`——包内 Go 服务，自带 Chrome 并用 CDP 驱动；工具面为
  `targets` / `attach` / `navigate` / `snapshot` / `click` / `fill` / `screenshot` 等，
  实时画面走包声明的 `browser:view` 流通道。
- `cua`——包内启动器拉起官方 `cua-driver mcp`，负责权限与输入；独立的 `cua_cast`
  通过 `cua_cast:view` 提供主桌面 H.264 实时流。Windows 使用 DXGI `ddagrab`，macOS 使用
  `avfoundation`，浏览器以 WebCodecs 硬解；不再使用截图轮询。测试期 FFmpeg 需在 PATH 中。

Desktop 发行包内嵌 browser/cua/cua_cast 与 CUA 官方驱动；纯 CLI 不带预编译设备程序。
browser 的 Chrome 发现与运行环境见包内手册。

```sh
browser                            # 工具目录
browser targets --json
browser navigate --url https://example.com --json
cua                                # 工具目录
```

## 构建

普通 `go build ./cli` / `go run ./cli` 包含原生执行、文件服务与 MCP 服务注册。
Pod 只内嵌官方预装包（browser/cua）的包内容，启动时定版到设备并铺入随发行预编译的
`bin/<name>`；其余技能包的清单与程序源码都在 aic-skills 仓，设备侧 `commands install <id>` 后运行。
Desktop 构建时把 CUA 启动器和官方驱动嵌入单进程应用，供技能包使用。

产物：desktop 是 MyGo 应用，cli 是 `aic-cli-*`。

```bash
make                            # cli 当前平台 → dist/aic-cli-<os>-<arch>
make cli-all                    # cli 全平台（linux/darwin/windows × amd64/arm64）
make mygo-darwin-arm64          # desktop macOS → .app + DMG
make mygo-windows-amd64         # desktop Windows 纯 GUI 单 exe
make mygo-linux-amd64           # desktop Linux tar.gz / deb / rpm
make docker-build               # 编译 cli + Docker 镜像
make docker-push                # 推送镜像
make release                    # 本地全量构建 + gh release create（需各平台工具链）
make clean                      # 清理
```

desktop 打包前自动构建 CUA 启动器并同步 cua-driver（`build/cua.json` 固定版本 + sha256），
生成物进入 `core/cuares/embed/<平台>` 后由 go:embed 打进应用；离线/受限网络用
`node build/scripts/sync-cua.mjs --asset <已下载资产>`。

**发版流程**：推送 tag `v*` 触发 CI（`.github/workflows/build.yml`）构建 desktop 全平台 +
cli 全平台并创建 GitHub Release；版本来自 git describe，分别注入 CLI 和 `mygo build -version`，
`core/cfg/config.go` 与 `mygo.json` 只是开发回退值。

依赖：Go、Node 22+（同步 CUA 资源）、`go-winres`（Windows CLI 资源）。

## 许可

MIT（[LICENSE](LICENSE)）。
