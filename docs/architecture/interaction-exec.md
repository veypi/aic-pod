# 交互层与执行层（客户端分层设计）

状态：2026-12-06 设计稿，**尚未实现**。已定结论见各节；未定点集中在文末「待确认」。
现行架构见 [overview.md](overview.md)；设备执行与工具服务契约见 [../reference/hosts-tools.md](../reference/hosts-tools.md)。

## 1. 问题与目标

### 1.1 现状的四个耦合点

| 耦合点 | 事实 |
| --- | --- |
| CLI 定位错 | `aic` 现在是纯执行层（主命令 = 前台连接运行），没有交互层 |
| 桌面两层纠缠 | Electron 壳（交互层）spawn `aic-backend desktop-host`（执行层，stdio RPC），并 spawn `aic-backend config\|bind\|unbind` 读写配置 —— 交互层直接依赖执行层的命令面 |
| 凭据两套、落点分散 | 登录档案在 `~/.aic/desktop`（Electron `safeStorage` 加密，JS 侧）；设备凭证在 `~/.aic/config.yaml` 的 `key`（Go 侧） |
| 没有交互层内核 | pod 侧没有会话 API 客户端；交互能力散在 Electron 与三个移动端各写一遍 |

### 1.2 目标

- 客户端 = **交互层 + 可选执行层**；执行层是可选组件，不装/不起时交互层照常可用。
- **交互层不做本地执行、不转发本地命令、不感知执行层**：本地执行完全由执行层承担，平台侧 AI 自己把命令下发到执行层。**交互层与执行层正交** —— 交互层不查询、不展示执行层状态（桌面端同理，没有「本地执行层是否启动」这类标注）。
- **一份配置、一份凭据**：所有前端读同一份 `~/.aic/config.yaml`。
- **CLI 是终端交互层**（Claude Code 形态的命令行 Agent），不再只是执行层。
- **装桌面版即带 CLI**：桌面壳与 `aic` 是同一个安装的两种前端，控制同一个执行层。

## 2. 三层结构与依赖方向

```text
aic-pod/
  core/                 共享内核（无角色偏见）
    config/             一份配置 ~/.aic/config.yaml                （现 cfg/）
    creds/              凭据：会话凭据 + 设备凭据，统一落盘
    protocol/           线上契约                                   （现 protocol/）
    platform/           平台 HTTP/WS 客户端                        （现 libs/execution/platform_http.go 提炼）
  exec/                 执行层（可选）：设备执行面
    host/ runtime/ execution/ fsx/ hostfs/ mcpx/ vtools/ rtc/ indexer/ gitx/ sshx/ imageutil/ walkrules/
    sandbox/            vbox / vsh 集成
  interact/             交互层内核
    session/            会话客户端：创建/续聊/流式（不含本地执行与命令转发）
    term/               终端 REPL 渲染
    bridge/             桌面壳 / 移动端桥契约                       （现 client-bridge/）
  cmd/
    aic/                CLI 入口 = 交互层 + 生命周期命令 + 设置面   （现 cli/）
    aic-backend/        桌面壳拉起的执行层后端                      （现 desktop-host）
  desktop/              Electron 壳（GUI 交互层）
  mobile/               移动端（交互层；附属设备）
```

**依赖方向（硬约束）**：`interact → core ← exec`，**interact 与 exec 互不依赖**，只共享 `core`。
执行层可选，且与交互层**正交**：两者互不感知、互不依赖；只装执行层可行（服务器场景），只装交互层也可行；平台侧按设备能力决定命令下发到哪。

## 3. 身份与凭据

| 前端 | 凭据 | 可访问面 |
| --- | --- | --- |
| 桌面版 GUI / 移动端 | 会话凭据（登录态） | 全部平台能力 |
| CLI 交互层（`aic` / `aic agent`） | **设备凭据**（`config.yaml` 的 `key`，前 3 段 JWT 当 Bearer） | **仅 AI 能力**：`/api/agents`、`/api/sessions`、`/api/proxy`；其余一律不开放 |
| 执行层（pod） | 同一份设备凭据 | NATS + 现有 HTTP 面（`/skills/cloud/` 等） |

- 设备凭证来源两种：从登录会话 `POST /api/nc/ensure` 派生，或设备页手工创建的静态凭证（`aic bind`）。
- **CLI 不需要登录流程**：`aic login` / `logout` 不在设计内；`aic agent` 的前置条件是设备已 `bind`。
- `core/creds` 在 CLI 侧只需暴露设备凭据；会话凭据只服务桌面 / 移动端（桌面端现有的 `~/.aic/desktop` 登录档案归入 `core/creds`，`safeStorage` 降级为其加密后端之一）。

### 3.1 平台侧依赖（设备凭证的 AI 能力面）

现状（2026-12-06 核实）：**设备凭证进不了 `/api` 全树** —— `/api` 根路由统一 `Use(cfg.Auth.RequireLogin(), …)`，而 `RequireLogin` 只接受用户登录会话（`api/skills/auth.go` 注释：会把设备 key 一律挡在资源面之外；`fs/scope_gate.go` 同义）；设备 key 签发（`libs/host/device_key.go` 的 `NewDeviceKey` / `NewDerivedDeviceKey`）**不带任何 Policies**。

**权限机制不在本设计内**：新的权限系统正在实施，本设计不预设 permission code / policies 细节，只要求结果满足 —— 设备凭证可访问 `/api/agents`、`/api/sessions`、`/api/proxy`，且不得触达账号 / 支付 / 设置 / 管理面。CLI 交互层遇到 403 时明确提示「设备凭证尚未开通 AI 能力接口」。

## 4. 桌面版与 CLI 的关系：同一个安装

- **装桌面版即带 `aic`**：桌面壳（GUI 交互层）与 `aic`（终端交互层 + 生命周期命令）是同一个安装的两种前端，**控制同一个执行层、同一份配置与凭据**。
- 打包要求（现状不满足，需新增）：桌面安装包要把 `aic` **加入 PATH**（当前桌面只带 `resources/backend/aic-backend`，**不装 CLI 软链、不写 PATH**）；壳内后端与 `aic` 必须**同构建同版本**，更新时一起更新。实现要点：macOS 在 `/usr/local/bin/aic` 建软链指向 app 内二进制；Windows 安装目录写入用户 PATH；Linux AppImage 提供 `aic` 包装（软链或随包脚本）。
- **互斥规则（修正）**：真正互斥的是**同一个执行层的多个实例** —— 桌面壳 spawn 的后端 / 托管服务（systemd、launchd）/ 前台 `-foreground` 三者同时只能一个。交互层之间（GUI 与终端 REPL）**可并存**，REPL 不起 pod、不写 `state.json`、不占 NATS 设备槽位。

## 5. 命令面

```text
aic                       # 过渡期 = start；未来 = Agent REPL（仅交互式 TTY）
aic start   [exec] [-foreground]
aic stop    [exec]
aic restart [exec] [-foreground]
aic status
aic agent                 # 预留：显式进入 Agent REPL（设备凭据 + AI 能力面）
aic gui                   # 拉起/聚焦桌面窗口（GUI 交互层；与终端 REPL 可并存）
aic config get|set · bind · unbind · version · desktop-host · wake    # 不变
aic upgrade               # 规划：调 install.sh，不在 Go 里重写下载/校验/回滚
```

| 目标 | `start` | `start -foreground` | `stop` | `restart` |
| --- | --- | --- | --- | --- |
| 执行层 · 有托管 | 服务管理器 start 后退出 | 本进程前台跑（互斥照旧） | 服务管理器 stop | 服务管理器 restart |
| 执行层 · 无托管 | **报错**：前台运行用 `-foreground`，或用 install.sh `AIC_SERVICE=1` / launchd 托管 | 前台运行（Docker 走这条） | 按 `state.json` 的 pid 发 SIGTERM（先校验进程名） | 报错，提示加 `-foreground` |

- **桌面窗口**：`aic gui` 拉起/聚焦；退出由用户在应用内完成（Cmd+Q / 托盘退出）。它是同一安装的 GUI 前端，不是另一个客户端，`start/stop/restart/status` 不管它。
- **bare `aic` 演进**：今天 = `start`（永不前台阻塞）；未来 = Agent REPL，**仅当 stdin 是交互式 TTY**；非交互（管道 / 被服务管理器拉起 / CI）直接报错并提示显式命令。**所有自动化路径一律写显式命令**：
  - systemd unit / launchd plist：`<bin> start exec -foreground`
  - Dockerfile：`ENTRYPOINT ["aic", "start", "exec", "-foreground"]`
  - install.sh 升级时把老 unit 里裸的 `ExecStart=<bin>` 改写成显式形式（只改这一行，其余自定义项保留）。
- 无托管的 CLI **不做后台化**（不引入 daemonize / pid 文件）。
- 已有执行层实例在跑时 `start` 拒绝并提示（校验 pid 存活 + 进程名；stale 的 `state.json` 不算）。
- `status` 输出纯文本 `key: value`，不打印 key：version / installed / running（pid + 形态）/ managed（systemd、launchd、unmanaged）/ connected（`state.json`）/ last_error / host / work_dir / bound（只显示 host_id）。它属于生命周期命令面，与交互层正交 —— REPL 内不展示执行层状态。

## 6. 迁移阶段

| 阶段 | 内容 | 风险 |
| --- | --- | --- |
| 1 凭据统一 | 抽 `core/creds`：设备凭据（CLI 必需）+ 会话凭据（桌面/移动端）统一落盘；桌面登录档案迁入 | 桌面与移动端各自发版节奏；已有登录态的机器要有明确报错（测试版不做迁移） |
| 2 交互层 | 新增 `interact/`（会话客户端 + 终端 REPL）；`aic` 变交互层入口；生命周期命令落地 | bare `aic` 语义变化 → 必须先让所有自动化路径写显式 `start exec -foreground` |
| 3 搬目录 | `libs/* → exec/*`、`cfg + protocol → core/*`、`cli → cmd/aic`、`init.go` 装配移入 `exec` | 撞 CI 包路径、`electron-builder` 的 `files` 列表、Makefile（包名与步骤耦合）；必须同批改 |
| 4 桌面解耦与打包 | 壳只依赖 `interact` + `core`，不再 spawn 执行层的 `config/bind` 子命令；安装包把 `aic` 放进 PATH，壳内后端与 `aic` 同构建 | 桥契约（client-bridge）不能破 |

顺序约束：**平台侧设备凭证 AI 能力面**（§3.1）是 CLI 交互层的前置；阶段 1、3、4 与它无依赖，可先行。

## 7. 已定与待确认

已定（2026-12-06）：

1. 桌面窗口便利命令 = `aic gui`（拉起/聚焦；退出走应用内）。
2. 桌面安装把 `aic` **加入 PATH**；壳内后端与 `aic` 同构建同版本（各 OS 实现要点见 §4）。
3. 权限机制不在本设计内 —— 新权限系统正在实施；只要求设备凭证可访问三条 AI 能力接口（§3.1）。
4. **交互层不做本地执行、不转发本地命令、不感知执行层** —— 本地执行由执行层承担，平台侧 AI 自己把命令下发到执行层；**交互层与执行层正交**，交互层不查询也不展示执行层状态（桌面端同理）。
5. `aic upgrade` **暂不实现** —— 等 install.sh 测试通过后由需求方通知再做（下载脚本 → `sh` 执行，透传 `AIC_*`；自触发时由 install.sh 的 `systemd-run` 逻辑脱离）。

待确认：无（实现细节在做的时候再定）。
