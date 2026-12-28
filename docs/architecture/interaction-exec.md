# 客户端分层：交互层与执行层

状态：2026-12-16 现行结构。桌面端已切换为 MyGo 单进程，Electron 与私有 stdio RPC 已删除。

## 边界

- **执行层**：`exec/` 负责设备连接、命令注册、权限、FS/NET/SSH、MCP 与传输。
- **终端交互层**：`interact/` + `aic agent` 调平台 AI API（Bubble Tea v2 inline TUI：多行输入、历史、Markdown、
  `/agents` `/sessions` 选择器；非 TTY 自动降级纯文本），不做本地执行、不转发本地命令。
- **桌面交互层**：`gui/` 提供 MyGo 原生登录/设置/托盘与平台 WebView；登录后由
  `core/creds` 统一 ensure 自动派生设备凭证，再启停同进程执行层。
- **共享内核**：`core/cfg` 管分层配置，`core/creds` 独占设备凭证，`core/protocol` 管线上契约。

```text
cmd/aic                 唯一 Go main
├─ interact/            终端 Agent（不起 pod）
├─ gui/                 MyGo 桌面界面
│  └─ exec/pod          同进程执行层
└─ exec/pod             无 GUI 的 CLI / 服务 / Docker 执行层
```

## 配置与凭据

状态根统一为 `~/.aic`（可用绝对路径 `AIC_STATE_DIR` 隔离实例）：

- `global_config.yaml`：本机项与当前服务器指针；
- `servers/<key>/config.yaml`：该服务器的 host、设备凭证与授权；
- Web 登录 cookie 由 MyGo 具名 session 持久化，按服务器隔离；
- `tab_sessions.json` 按服务器 origin + uid 保存标签会话（最后站内地址与
  `aic.profile.session` 工作副本），供新 WebView 冷启动等价恢复浏览器旧标签；登出清除。
- 设备凭证只在 `core/creds` 中读写，所有配置事务共用 `cfg.LockUpdate`。

服务器 key 包含 scheme、非默认端口和路径部署哈希，防止不同平台或同主机不同产品路径串用
凭证与权限。读取链为 defaults → global → server → env → flags。

CLI/Docker 可继续用 `aic bind` 写静态设备凭证；桌面登录通过 `/api/nc/ensure` + 按需 `/api/nc/issue` 获取独立设备凭证，
access token 只走请求头，不写设备配置。

## 生命周期

- bare `aic`：交互式 TTY 进入内联 Agent TUI；非交互进入 start 决策。
- `aic start -foreground`：显式无界面前台执行层，systemd/launchd/Docker 使用这一形态。
- 桌面终端 `aic start` 或 Finder 启动 `.app`：进入 MyGo GUI，执行层同进程启动。
- `state.json` 记录 pid/exe/UI/连接状态；start/stop/restart 核验进程身份，绝不向未核实 pid
  发信号。
- 关主窗只隐藏，托盘常驻；真正退出才停止执行层。切换服务器先停旧对账与 host，再按新
  session 重建工作区。
- 主 WebView 在平台加载失败时不跳 `aic-shell://` 等待页、不拆实例，按原失败地址退避重试
  （新导航或加载成功作废旧定时器）；新窗口启动有标签存档则直接打开上次地址并在
  documentStart 恢复 `sessionStorage` 工作副本。

macOS `.app` 内二进制也可作 CLI，GUI 启动时在 `~/.aic/bin/aic` 建软链。Windows 桌面版是
GUI 子系统单 exe，命令行使用单独的 console 子系统 `aic-cli-windows-amd64.exe`。

## 设置与本地面

不监听本地管理端口。设置入口是分层配置文件、`aic config get|set`、MyGo 原生设置窗；
本机运行参数与授权保存后重启执行层生效。命令段可经现有热加载机制生效，安全权限域不靠
热加载绕过重启边界。

## 桌面打包与预装包

`build/` + `core/cuares/` + `mygo.json` 负责打包。browser/cua 启动器与 CUA 驱动在构建期生成
并 go:embed；pod 启动定版时按包释放，不把技能逻辑写进 pod。细节见
[构建与发行](../guides/release.md) 和 [CUA embedded](../development/cua-embedded.md)。
