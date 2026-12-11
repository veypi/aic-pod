# 交互层与执行层（客户端分层设计）

状态：2026-12-06 设计稿 → 2026-12-10 **已实施**（凭据统一 `core/creds`、四层目录搬迁、生命周期命令、CLI 交互层 REPL、桌面打包带 `aic` 入 PATH；实施计划见 [../development/interaction-exec-plan.md](../development/interaction-exec-plan.md)）。
现行架构见 [overview.md](overview.md)；设备执行与工具服务契约见 [../reference/hosts-tools.md](../reference/hosts-tools.md)。

## 1. 问题与目标

### 1.1 改造前的四个耦合点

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
    cfg/                一份配置 ~/.aic/config.yaml + Version
    creds/              设备凭据的派生（Ensure）与落盘（config.yaml 的 key）
    protocol/           线上契约（tool / fs / hosts_nats / hosts_rtc / sign / subject / RTC 票据）
  exec/                 执行层（可选）：设备执行面
    pod/                host 会话装配与 wake（原根包 init.go / wake.go）
    host/               总装配、身份、权限快照、命令注册、调度
    execution/ fsx/ hostfs/ mcpx/ vtools/ rtc/ indexer/ gitx/ sshx/ imageutil/ walkrules/
  interact/             交互层内核：会话客户端 + SSE + 终端 REPL（不含本地执行与命令转发）
  cmd/aic/              唯一 Go 二进制：交互层入口 + 生命周期命令 + 设置面
  desktop/              Electron 壳（GUI 交互层），spawn `aic start -foreground`
  mobile/               移动端（交互层；附属设备）
  client-bridge/        壳与移动端的共享文案（l10n.json）
```

**依赖方向（硬约束）**：`interact → core ← exec`，**interact 与 exec 互不依赖**，只共享 `core`。
执行层可选，且与交互层**正交**：两者互不感知、互不依赖；只装执行层可行（服务器场景），只装交互层也可行；平台侧按设备能力决定命令下发到哪。

## 3. 身份与凭据

| 前端 | 凭据 | 可访问面 |
| --- | --- | --- |
| 桌面版 GUI / 移动端 | 会话凭据（登录态） | 全部平台能力 |
| CLI 交互层（`aic` / `aic agent`） | **设备凭据**（`config.yaml` 的 `key`，前 3 段 JWT 当 Bearer） | **仅 AI 能力**：`/api/ai/agents`、`/api/ai/sessions`、`/api/llm_proxy`；其余一律不开放 |
| 执行层（pod） | 同一份设备凭据 | NATS + 现有 HTTP 面（`/skills/cloud/` 等） |

- 设备凭证来源两种：从登录会话 `POST /api/nc/ensure` 派生，或设备页手工创建的静态凭证（`aic bind`）。
- **CLI 不需要登录流程**：`aic login` / `logout` 不在设计内；`aic agent` 的前置条件是设备已 `bind`。
- `core/creds` 只负责设备凭据的派生与落盘；会话凭据（登录态）只服务桌面 / 移动端，仍由壳的 `safeStorage` 保管（`~/.aic/desktop`），CLI 不读取。

### 3.1 平台侧依赖（设备凭证的 AI 能力面）

平台契约（2026-12-10 实施）：设备凭证动态生成 `ai:{user_id}:6` 与 `infer:{user_id}:2` policies，可访问 `/api/ai/**` 与 `/api/llm_proxy/**`，且不得触达账号 / 支付 / 设置 / 管理面。`aic:llm_proxy` 是独立的纯推理凭证，只有 `infer:{user_id}:2`，不能进入 AI 业务面。CLI 交互层遇到 403 时明确提示「设备凭证尚未开通 AI 能力接口」。

## 4. 桌面版与 CLI 的关系：同一个安装

- **装桌面版即带 `aic`**：桌面壳（GUI 交互层）与 `aic`（终端交互层 + 生命周期命令）是同一个安装的两种前端，**控制同一个执行层、同一份配置与凭据**。
- **打包要求（已实施）**：桌面安装包把 `aic` 与 `cua-driver` 软链进统一安装 bin 目录 `~/.aic/bin` 并加入用户 PATH（macOS `~/.zprofile`、Linux `~/.profile`、Windows 用户 Path；只在打包好的 app 里执行，dev 不装）；壳内后端与 `aic` 是**同一个二进制、同构建同版本**，更新时一起更新。实现见 `desktop/cli-install.cjs`。
- **互斥规则（修正）**：真正互斥的是**同一个执行层的多个实例** —— 桌面壳 spawn 的后端 / 托管服务（systemd、launchd）/ 前台 `-foreground` 三者同时只能一个。交互层之间（GUI 与终端 REPL）**可并存**，REPL 不起 pod、不写 `state.json`、不占 NATS 设备槽位。

## 5. 命令面

```text
aic                       # 交互式 TTY = Agent REPL；非交互（管道/服务管理器/CI）= start
aic start [-foreground]
aic stop
aic restart [-foreground]
aic status
aic agent                 # 显式进入 Agent REPL（设备凭据 + AI 能力面）
aic gui                   # 拉起/聚焦桌面窗口（GUI 交互层；与终端 REPL 可并存）
aic ensure                # 从登录会话派生设备凭据并写回 config.yaml（stdin JSON，凭证不回显）
aic config get|set · bind · unbind · version · wake
aic upgrade               # 规划：调 install.sh，不在 Go 里重写下载/校验/回滚
```

| 目标 | `start` | `start -foreground` | `stop` | `restart` |
| --- | --- | --- | --- | --- |
| 执行层 · 有托管 | 服务管理器 start 后退出 | 本进程前台跑（互斥照旧） | 服务管理器 stop | 服务管理器 restart |
| 执行层 · 无托管 | **报错**：前台运行用 `-foreground`，或用 install.sh `AIC_SERVICE=1` / launchd 托管 | 前台运行（Docker 走这条） | 按 `state.json` 的 pid 发 SIGTERM（先校验进程名） | 报错，提示加 `-foreground` |

- **桌面窗口**：`aic gui` 拉起/聚焦；退出由用户在应用内完成（Cmd+Q / 托盘退出）。它是同一安装的 GUI 前端，不是另一个客户端，`start/stop/restart/status` 不管它。
- **bare `aic`（已实施）**：stdin 是交互式 TTY → Agent REPL；非交互（管道 / 被服务管理器拉起 / CI）→ `start`（非前台）。**所有自动化路径一律写显式命令**：
  - systemd unit / launchd plist：`<bin> start -foreground`
  - Dockerfile：`ENTRYPOINT ["aic", "start", "-foreground"]`
  - 桌面壳：`spawn(aic, ["start", "-foreground"], { env: { AIC_DEVICE_TYPE: "desktop" } })`
  - install.sh 升级时把老 unit 里裸的 `ExecStart=<bin>` 改写成显式形式（只改这一行，其余自定义项保留）。
- **桌面壳不再有私有 stdio RPC**：`desktop-host` 子命令与 `host-rpc.cjs` 已删除。凭证由 `aic ensure` 写进 `config.yaml`，子进程自己读——不存在第二条凭证通路。
- 无托管的 CLI **不做后台化**（不引入 daemonize / pid 文件）。
- 已有执行层实例在跑时 `start` 拒绝并提示（校验 pid 存活 + 进程名；stale 的 `state.json` 不算）。
- `status` 输出纯文本 `key: value`，不打印 key：version / installed / running（pid + 形态）/ managed（systemd、launchd、unmanaged）/ connected（`state.json`）/ last_error / host / work_dir / bound（只显示 host_id）。它属于生命周期命令面，与交互层正交 —— REPL 内不展示执行层状态。

## 6. 迁移阶段

| 阶段 | 内容 | 风险 |
| --- | --- | --- |
| 1 凭据统一 | 抽 `core/creds`：设备凭据唯一落盘 `config.yaml` | **已实施**：壳改调 `aic ensure`，不再自己存设备凭证；会话凭据仍由壳的 safeStorage 保管 |
| 2 交互层 | 新增 `interact/`（会话客户端 + 终端 REPL）；`aic` 变交互层入口；生命周期命令落地 | **已实施** |
| 3 搬目录 | `libs/* → exec/*`、`cfg + protocol → core/*`、`cli → cmd/aic`、`init.go` 装配移入 `exec` | **已实施**（CI 包路径 / Makefile / 文档同批改） |
| 4 桌面解耦与打包 | 壳不再经私有 RPC 给子进程下发凭证；安装包把 `aic` 放进 PATH，壳内后端与 `aic` 同构建 | **已实施**：壳统一 spawn `aic start -foreground`；PATH 安装见 `desktop/cli-install.cjs` |

顺序约束：**平台侧设备凭证 AI 能力面**（§3.1）是 CLI 交互层的前置；阶段 1、3、4 与它无依赖，可先行。

## 7. 已定与待确认

已定（2026-12-06）：

1. 桌面窗口便利命令 = `aic gui`（拉起/聚焦；退出走应用内）。
2. 桌面安装把 `aic` **加入 PATH**；壳内后端与 `aic` 同构建同版本（各 OS 实现要点见 §4）。
3. 权限机制不在本设计内 —— 新权限系统正在实施；只要求设备凭证可访问三条 AI 能力接口（§3.1）。
4. **交互层不做本地执行、不转发本地命令、不感知执行层** —— 本地执行由执行层承担，平台侧 AI 自己把命令下发到执行层；**交互层与执行层正交**，交互层不查询也不展示执行层状态（桌面端同理）。
5. `aic upgrade` **暂不实现** —— 等 install.sh 测试通过后由需求方通知再做（下载脚本 → `sh` 执行，透传 `AIC_*`；自触发时由 install.sh 的 `systemd-run` 逻辑脱离）。

待确认：无（实现细节在做的时候再定）。
