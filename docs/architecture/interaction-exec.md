# 客户端分层：交互层与执行层

本文规定 Go 端（CLI / Desktop）的分层、配置与凭证归属、进程生命周期和桌面打包边界。移动端壳契约见 [../reference/mobile.md](../reference/mobile.md)，ESP32 固件说明见 `esp/README.md`。桌面为 MyGo 单进程应用，Electron 与私有 stdio RPC 已删除。

## 1. 分层边界

- **执行层**（`exec/`）：设备 NATS/WebRTC 连接、命令注册与准入、FS/NET/SSH 策略、MCP 与字节流。由 `exec/pod` 组装会话。
- **终端交互层**（`interact/` + `cmd/aic` 的 `agent`）：直接调平台 AI API（SSE + Bubble Tea v2 inline TUI），与执行层正交——**不启动本地 Pod、不做本地执行、不转发本地命令、不展示执行层后台状态**。只依赖 `core/cfg` 与 `core/protocol`。
- **桌面交互层**（`gui/`）：MyGo 原生登录/设置/托盘与平台 WebView，与执行层同进程共享状态根与锁；登录 ready 后通过 `core/creds` 完成 Ensure/Issue 设备凭证并启停同进程执行层。

```text
cmd/aic（唯一 Go main）
├─ interact/             终端 Agent TUI（bare aic 在交互式 TTY 进入；不起本地执行层）
├─ gui/                  MyGo 桌面界面（交互式桌面入口）
│  └─ exec/pod           同进程执行层
└─ exec/pod              CLI / systemd / launchd / Docker 的执行层
```

## 2. 配置、状态根与凭据

状态根默认 `~/.aic`，可用绝对路径环境变量 **`AIC_STATE_DIR`** 整体改根（同机多实例隔离；`aic status`/`stop` 操作多实例时也要带同一变量）。

| 文件 / 目录（相对状态根） | 内容与归属 |
| --- | --- |
| `global_config.yaml` | 本机项（`commands`、`command_config`、界面与本地运行参数等）与当前服务器 `host` 指针 |
| `servers/<key>/config.yaml` | 该服务器地址的 `key`（设备凭证）与授权域配置（`exec_policy/exec_rules`、`fs_*`、`net_*`、`ssh_*`）；`<key>` 由 scheme、非默认端口与路径部署哈希规范化生成，不同平台或同机不同端口/路径不串凭证 |
| `state.json` | 执行层运行状态与 pid/exe 核验信息（供 `start`/`stop`/`status` 判活） |
| `tab_sessions.json` | 按服务器 origin 与 uid 隔离的标签会话存档 |
| `page_storage/`、`packages/`、`browser/`、`sessions/` 等 | page 本地空间、预装包释放目录、浏览器状态与会话工作目录 |

规则：

- **读取优先级**：显式 flag > 环境变量 > 当前服务器层 > 全局层 > 结构体默认值（`vigo/flags` `ApplyCfg` 叠加）。容错读取：未知字段忽略、坏字段回退默认值、文件损坏仍能以默认值启动；读取不改写原文件，只有保存才经原子写与 `cfg.LockUpdate` 事务落盘。
- **字段按归属分流落盘**：`cfg.Save` 把本机项与 `host` 指针写 `global_config.yaml`，把身份与授权域字段写 `servers/<key>/config.yaml`；切服务器（`cfg.SwitchServer`）只改全局指针，不把旧服务器的授权写进新服务器存档。旧单文件 `config.yaml` 有启动迁移兼容，但新写入不再以它为唯一配置源。
- **设备凭证只在 `core/creds` 与授权配置写入面流转**，配置事务共用 `cfg.LockUpdate`。CLI/Docker 可用 `aic bind` 写入设备页获取的静态设备凭证；Desktop 登录后走 `/api/link/ensure` 解析 Host、按需 `/api/link/issue` 获取独立稳定 Key。用户 access token 只走请求头，不写设备配置。

## 3. 生命周期与入口语义

- **bare `aic`**：stdin/stdout 为交互式 TTY 时进入 `interact/` 内联 Agent TUI；非交互环境按 `start` 决策（不前台阻塞）。
- **`aic agent`**：显式进入终端 Agent TUI（支持 `-agent <id>`；斜杠命令 `/new`、`/agents`、`/sessions`、`/model`、`/help`、`/quit` 等，见 `interact/`）。TUI 采用 inline 模式（不开 AltScreen），已完成消息留在终端原生滚动历史；非 TTY 自动降级纯文本块输出，EOF 且队列清空后退出。
- **`aic start` / `start -foreground` / `stop` / `restart` / `status`**：
  - 前台运行必须显式 `aic start -foreground`；systemd unit、launchd plist 与 Docker `ENTRYPOINT` 必须使用显式前台形式，CLI 不提供 daemonize。
  - 服务管理器托管存在时，非前台 `start`/`stop`/`restart` 走 systemd/launchd 分派；无托管环境不自行后台化（前台参数缺失时明确报错并提示 `-foreground`）。
  - `start` 发现已有存活执行层实例（核验 `state.json` pid 存活与可执行身份）会拒绝并提示；`stop` 绝不对身份未核实的 pid 发信号。`status` 输出版本/托管/连接状态，**不打印设备 key**。
- **桌面入口**：Finder 打开 `.app` 或桌面形态启动进入 MyGo GUI，执行层同进程运行。关主窗只隐藏、托盘常驻，真正退出应用才停止执行层；切换服务器先停旧会话与 host，再按新服务器档案重建工作区。macOS `.app` 内二进制也支持作为 CLI 使用；Windows 桌面版是 GUI 子系统单 exe，命令行操作使用单独的 console CLI `aic-cli-windows-amd64.exe`。
- **自指风险**：通过本机 Pod 的 `exec` 工具调用 `stop`/`restart` 本机执行层会断开工具自身通道；应由外部终端或服务管理器执行升级重启。

## 4. 设置面与加载失败恢复

本机**不监听任何本地管理 HTTP 端口**。设置面只有三种：分层配置文件、`aic config get|set` / `aic bind|unbind`（stdin/stdout 传递 JSON 或凭证）、MyGo 原生设置窗。本机运行参数与授权保存后重启执行层生效（`commands` 配置段另有热加载监听，安全权限域不靠热加载绕过重启边界）。

主 WebView 在平台加载失败或前台 token 刷新遇到网络/5xx 错误时，不跳转旧 `aic-shell://` 等待页、不拆毁工作区实例：覆盖错误提示并按原失败地址退避重试（新导航或加载成功作废旧定时器）。冷启动标签恢复契约见 [../reference/client-bridge.md](../reference/client-bridge.md)「单标签会话与恢复」。

## 5. 桌面打包与预装包边界

- `mygo.json`、`build/`、`Makefile` 与 `core/cuares/` 负责桌面打包。browser/cua 包内容随 `aic-skills` Go module 内嵌，预编译二进制只随 Desktop 发行包内嵌并在启动定版时按包白名单释放；技能业务逻辑不进 Pod。
- 预装只是内容分发：Pod 只解释包根 `manifest.json` 的 `host` 段并把命令/流接入统一 command hub，不为 browser/cua/blender 写专属业务分支。
- 构建、内嵌资源、签名公证与发布顺序见 [../guides/release.md](../guides/release.md)；browser/CUA 运行与流契约见 [../guides/browser.md](../guides/browser.md)。
