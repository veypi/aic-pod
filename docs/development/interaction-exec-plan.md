# 客户端分层实施计划（生命周期命令 + CLI 交互层）

状态：**全部阶段已实施**（2026-12-10）。本文是 2026-12-10 的计划时点快照，其中「阶段 3 搬目录」与「阶段 4 桌面解耦与打包」后来也已落地（实现见 [../architecture/interaction-exec.md](../architecture/interaction-exec.md) 与本仓 CHANGELOG「目录搬迁为四层」「core/creds 统一设备凭据」两节）。文中的旧路径（`cli/`、`libs/*`、`cfg/`、`protocol/`）按快照原样保留，不再逐一回改；现行结构以 interaction-exec.md §2 为准。

## 0. 依据（2026-12-10 已核实的现状）

| 项 | 事实 |
| --- | --- |
| 版本 | aic-pod v0.12.1（GitHub latest）、aic v0.20.3、vbase v1.8.9、vsh v0.3.7、vbox v0.4.0 |
| 认证管线 | `/api` 根 = `cfg.Auth.Authenticate()`；个人子树 = `RequireReadWrite("self:*")` |
| AI 业务面 | `/api/ai` = `RequireReadWrite("ai:{user_id@key}")`；子树 agents / sessions / aigc / voices / tts / tasks / models / endpoints / bindings / tools |
| 推理面 | `/api/llm_proxy` = `RequireRead("infer:{user_id@key}")`（OpenAI / Anthropic 兼容） |
| 设备凭证权限 | `libs/host/device_key.go` 动态授 `ai:{user_id}:6` + `infer:{user_id}:2`；`aic:llm_proxy` 是独立纯推理凭证（只有 infer，进不了 AI 业务面） |
| 会话提交协议 | `POST /api/ai/sessions`，`SubmitReq{session_id, agent_id, title, prompt, model, reasoning_level, grant_policy, tools, input, resources, stream}`；`stream=true` → SSE（`event: <TYPE>\ndata: <json>\n\n`），首帧 `session.accepted`（`AcceptedView{created, session_id, messages, model, …}`）；事件类型 `SESSION_STATE` / `MESSAGE_STATE` / `MESSAGE_DELTA` / `SESSION_REV` / `MESSAGE_RETRY`；心跳 `: keep-alive`；会话到边界（idle / waiting / error / stop）即结束流（v3：不再补尾快照，消费方需要最终态时调 `GET /api/ai/sessions/{sid}/changes` 收敛） |
| install.sh | aic 仓 `ui/install.sh`（408 行）：systemd 瞬态单元自升级（C）✅、`AIC_CLI_URL` 本地包 ✅、unit 归属修复 ✅、下载超时 ✅、HOME 修复 ✅。**未做**：`AIC_RESTART=0`（B）、macOS launchd、老 unit 裸 `ExecStart` 迁移 |
| CLI 子命令 | config get\|set / bind / unbind / version / desktop-host / wake；主命令 = 前台 `runCmd` |
| 托管与打包 | 仓库无任何服务/自启支持；桌面不带 `aic` 入 PATH |
| vigo flags | 子命令是独立 `FlagSet`，可 `AutoRegister` 自己的 flag（`-foreground`）；位置参数需 `AllowArgs()` 后经 `Args()` 读 |

**结论：CLI 交互层的平台前置已解除**（设备凭证 + `/api/ai` + SSE 都就绪）。

## 1. 范围

- 做：阶段 A、阶段 B。
- 不做（后续单独排）：`core/creds` 统一、四层目录搬迁、桌面打包带 `aic` 入 PATH。
- 不做：`aic upgrade`（等 install.sh 测试通过后由需求方通知）、平台权限细节（新权限系统实施中）。

## 2. 阶段 A：生命周期命令

### 2.1 命令面与解析

```text
aic                       # = aic start（非前台）
aic start [-foreground]
aic stop
aic restart [-foreground]
aic status
aic gui
```

- `start/stop/restart` 子命令 `AllowArgs()` 读位置参数：只接受 `exec`（缺省 = `exec`），其它值报错。
- `-foreground` 由子命令 `AutoRegister(&struct{ Foreground bool `json:"foreground"` })` 注册。
- 本阶段**不注册** `agent` 占位命令（避免空命令误导），仅在文档预留。

### 2.2 执行层实例发现与互斥（单一事实源）

- 状态来源：`~/.aic/state.json`（`libs/host.State{pid, connected, host_id, version, last_error, retrying, updated_at}`）；`libs/host` 新增导出 `ReadState() (State, bool)`。
- 存活校验：`pid > 0` 且进程存在且可执行名匹配（`aic` / `aic-cli-*` / `aic-backend`）；stale 一律视为未运行。
- **互斥**：`start` 时若已有存活实例 → 拒绝并提示（pid + 来源：desktop-host / 托管服务 / 前台）。互斥针对的是**同一个执行层的多个实例**，不是「桌面 vs CLI」。

### 2.3 托管探测与分派

| OS | 托管形态 | start / stop / restart |
| --- | --- | --- |
| Linux | systemd unit：`AIC_UNIT` 覆盖 → 当前进程 `/proc/self/cgroup` 里 `aic` 前缀的 `*.service` → 回落 `aic-pod.service`（非 aic 前缀的宿主 unit 不认，避免误伤无关服务） | `systemctl start/stop/restart`；非 root 被拒 → 提示 `sudo aic …` |
| macOS | launchd LaunchAgent `~/Library/LaunchAgents/ai.ivec.aic-pod.plist`（本阶段由 install.sh 写入） | `launchctl bootstrap/bootout gui/<uid>`、`launchctl kickstart -k` |
| Windows | 无托管 | 只支持 `-foreground` + pid 级 stop |
| Docker | 无服务管理器 | start / restart 报错提示用 `docker restart`；stop 同 |

分派语义：

| 情形 | start | start -foreground | stop | restart |
| --- | --- | --- | --- | --- |
| 有托管 | 服务管理器 start 后退出 | 本进程前台跑（互斥照旧） | 服务管理器 stop | 服务管理器 restart |
| 无托管 | **报错**：前台用 `-foreground`，或用 install.sh `AIC_SERVICE=1` / launchd 托管 | 前台运行（Docker 走这条） | 按 `state.json` 的 pid 发 SIGTERM（先校验进程名） | 报错，提示加 `-foreground` |
| 已有存活实例 | 拒绝并提示 | 拒绝并提示 | 正常停止 | 先停后启 |

无托管**不做后台化**（不引入 daemonize / pid 文件）。

### 2.4 `aic status`

纯文本 `key: value`，**不打印 key**：

```text
version: v0.12.1
running: yes (pid 1234, source=systemd)
managed: systemd aic-pod.service (active, enabled)
connected: true (host_id=…, since …)
last_error: -
host: https://ivec-ai.com
work_dir: /root/aic
bound: yes (host_id=…)
```

属于生命周期命令面，与交互层正交（REPL 内不展示执行层状态）。

### 2.5 `aic gui`

- macOS `open -a ivec`；Windows 启动 `ivec.exe`（`%LOCALAPPDATA%\Programs\ivec`、`%ProgramFiles%\ivec`）；Linux 查 `ivec.desktop`（`~/.local/share/applications`、`/usr/share/applications`）或 PATH `ivec`。
- 未安装 → 报错并给下载链接；已运行 → 聚焦/提示。
- 退出由用户在应用内完成（Cmd+Q / 托盘退出）；`start/stop/restart/status` 不管桌面窗口。

### 2.6 文件级改动

| 文件 | 改动 |
| --- | --- |
| `cli/lifecycle.go`（新） | start / stop / restart / status / gui + 实例发现 + 托管探测（runner 可注入） |
| `cli/lifecycle_test.go`（新） | cgroup 解析、存活判定、status 不泄漏 key、各 OS 分派 |
| `cli/main.go` | 注册子命令；主命令改为 `start` |
| `libs/host/state.go` | 导出 `ReadState()` |
| aic 仓 `ui/install.sh` | unit / plist 写 `<bin> start -foreground`；升级时改写老 unit 裸 `ExecStart`（只改这一行）；补 launchd |
| `Dockerfile` | `ENTRYPOINT ["aic", "start", "exec", "-foreground"]`（镜像需重建） |
| README / AGENTS.md / docs | 同步命令面与迁移说明 |

### 2.7 兼容与迁移

- 老 unit 裸 `ExecStart=<bin>`：install.sh 升级时改写为显式形式；未迁移的部署升级后会启动即退出（明确报错），文档写清。
- Docker ENTRYPOINT 变化只影响新镜像；旧镜像不受影响。
- `MinPodVersion` 当前 v0.12.0，本阶段不提高（无协议变化）。

## 3. 阶段 B：CLI 交互层（REPL）

### 3.1 入口

- `aic agent` 显式进入；**同批**把 bare `aic` 在**交互式 TTY** 时切到 REPL；非交互（管道 / 被服务管理器拉起 / CI）直接报错并提示显式命令。

### 3.2 凭据与平台客户端

- 设备凭证读取：`cfg.Global.Key` → **前 3 段 JWT** 作为 `Authorization: Bearer`。
- 落点：不依赖执行层 `libs/host/identity.go`（`bearerToken` 未导出）。在 `cfg` 或 `protocol` 增加 `BearerToken(key string) (string, error)`（= `ParseDeviceCredential` + 取前 3 段），交互层与执行层共用（执行层后续改调它）。
- 平台地址 = `cfg.Global.Host`；新增 `interact/platform`：轻量 HTTP 客户端（超时、错误、SSE 解码）。

### 3.3 会话流程

1. `GET /api/ai/agents` 列 agent → 选择：**记住上次选择**（落 `~/.aic/agent.json`，只存 agent id / session id，不含凭据）；`-agent <id>` 覆盖并更新记忆；无记忆 → 默认第一个，欢迎行提示 `/agents` 切换。
2. 提交：`POST /api/ai/sessions`，body = `{agent_id, input:[{type:"text", text:…}], stream:true}`；续聊带 `session_id`。
3. SSE 渲染：`session.accepted` 记录 `session_id`；`MESSAGE_DELTA` 追加输出；`MESSAGE_STATE` / `SESSION_STATE` 更新状态行；`SESSION_REV` / `MESSAGE_RETRY` 给提示；会话到边界后回到提示符。
4. 错误：401 → 凭证失效，提示 `aic bind`；403 → 「设备凭证尚未开通 AI 能力接口」；SSE 中断 → 提示重连/重发，**不自动重发**（避免重复提交）。
5. 斜杠命令（本阶段就这些）：`/new`（新会话）、`/agents`（切换 agent）、`/sessions`（列会话/续聊）、`/model <m>`、`/quit`。
6. 不做：本地执行、工具转发、执行层状态展示、语音 / realtime、文件上传。

### 3.4 终端渲染

- 纯文本流式（先不做 markdown 高亮）；状态行（agent 名 / session 短 id / 状态）。
- Ctrl-C：**运行中（有未完成的流/会话在执行）→ 调 `POST /api/ai/sessions/{id}/stop` 并中断当前 SSE**；非运行状态 → 退出 REPL。
- Windows 终端兼容：不依赖深色 Unicode / 颜色。

### 3.5 文件级改动

| 文件 | 改动 |
| --- | --- |
| `interact/`（新） | 会话客户端 + SSE 解码 + REPL |
| `cli/agent.go`（新） | `aic agent` 入口、TTY 判定 |
| `cfg` 或 `protocol` | `BearerToken(key)` |
| 测试 | SSE 解码（心跳 / 边界 / 错误帧）、Bearer 取法、401/403 提示、非 TTY 报错；httptest 假平台 |

## 4. 验证方案

- 单测：上述各点；`GOWORK=off go build ./... && GOWORK=off go test ./...`。
- install.sh：复用 `/Users/veypi/ivec/temps/aic-install-test/`（本机 8 条 + 容器 7 条），新增 launchd 与老 unit 改写用例。
- 真机：linux 设备（host 0002）跑 `status` / `start` / `stop` / `restart` —— 注意**自指**：经 pod exec 发 stop/restart 会断开自己的通道（systemd `KillMode=control-group` 连坐），需用户或 systemd 兜底；install.sh 自升级已走瞬态单元。
- REPL：真凭证跑一轮（需用户授权）。

## 5. 发版与部署顺序

1. 版号由需求方定；含 bare 语义变化 + Docker 入口变化属破坏性，0.x 进位 minor。
2. pod 发版 → aic 仓的 install.sh 同步改动需 aic 发版并重启/部署 → Docker 镜像重建。
3. `MinPodVersion` 本阶段不动。

## 6. 风险与回滚

| 风险 | 处理 |
| --- | --- |
| bare 语义变化打断老部署 | install.sh 改写老 unit + 文档；未迁移者启动即退出并明确报错 |
| Docker 入口变化 | 只影响新镜像；旧镜像不动 |
| REPL 重复提交 | 不自动重发；幂等由平台 middleware 负责 |
| 经 pod exec 自指 stop/restart | 警告 + 文档；install.sh 自升级走瞬态单元 |
| 设备凭证越权 | 只依赖 `/api/ai` + `/api/llm_proxy`；403 明确提示，不做降级 |

## 7. 已定补充与待确认

已定（2026-12-10）：

1. Ctrl-C：**运行中 → 调 `POST /api/ai/sessions/{id}/stop` 并中断当前 SSE**；非运行状态 → 退出 REPL。
2. agent 选择**记住上次选择**（`~/.aic/agent.json`，只存 agent id / session id，不含凭据）；`-agent <id>` 覆盖并更新记忆。
3. 斜杠命令本阶段就 `/new` `/agents` `/sessions` `/model` `/quit`。
4. B1（`aic agent`）与 B2（bare `aic` 在交互式 TTY 切 REPL）**同批**。

待确认：版号与发版时点（需求方定）。
