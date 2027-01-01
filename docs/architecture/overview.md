# AIC Pod 架构

本文描述现行架构与职责边界。执行/工具调用契约见 [../reference/hosts-tools.md](../reference/hosts-tools.md)，权限与沙箱见 [../reference/host-sandbox.md](../reference/host-sandbox.md)，客户端分层与凭据见 [interaction-exec.md](interaction-exec.md)，跨平台实机待办见 [../development/todo.md](../development/todo.md)。

## 1. Pod 是总集成方

Pod 是设备执行端三个核心职责的唯一集成点：

1. **统一管理配置与授权**：读取、校验、保存分层配置，维护会话授权和永久授权，为每次调用提供不可被脚本修改的策略快照。
2. **统一管理调度**：建立执行上下文，组装命令表，管理会话、工作目录、环境、取消、超时、日志和后台任务。
3. **统一注册命令实现**：向 vsh 注册平台命令、技能包/服务命令与由 vbox 支撑的原生程序命令，并负责准入判定。

| 组件 | 职责 | 是否做命令准入 |
| --- | --- | --- |
| **aic-pod** | 配置、授权、准入、调度、命令注册与命令实现、设备身份与凭证生命周期 | **是（Pod 自己判定）** |
| **vsh** | 虚拟 shell：脚本解析、命令解析与调用、执行预算与脚本语义 | 否（去授权化，纯 shell 运行时） |
| **vbox** | 原生进程 FS/NET 沙箱与进程托管 | 否（按调用方给的规则快照落地内核隔离） |

三者边界互不越层：vsh 不做授权，vbox 不做 shell 或命令注册，Pod 不替 vbox 实现平台沙箱机制。

## 2. 客户端形态与接入协议

Pod 仓同时承载四类真实 Host 形态（平台均视为顶级 Host，各自 36 位 `host_id`、独立 Key 与自己的 NATS 连接）：

| 形态 | 代码位置 | `exec_lang` / 命令执行模型 | 特点 |
| --- | --- | --- | --- |
| Go CLI / Docker / 服务 | `cmd/aic` + `exec/pod` + `exec/host` | `vsh`（完整虚拟 shell） | 无 GUI 后台或前台执行层，`-foreground` 供服务管理器与 Docker |
| MyGo Desktop | `gui/` + 同进程 `exec/pod` | `vsh`（完整虚拟 shell） | 原生登录/设置/托盘 + 平台 WebView，内嵌预装 browser/cua 二进制与原生 BLE |
| iOS / HarmonyOS App | `mobile/`（壳）+ `mobile/host-runtime`（隐藏 WebView JS 运行时） | `js`（QuickJS WASM 沙箱 async JS 脚本） | 与 App 同进程同生命周期；`fs` 走原生受管文件原语，契约见 [../reference/mobile-host.md](../reference/mobile-host.md) |
| ESP32-S3 固件 | `esp/`（纯 C11 `aic_core` + ESP-IDF 组件） | 单条内置嵌入式命令（不支持 shell 管道/重定向），声明 `fs.actions:[]` | NimBLE `aic_nearby/1` 外层配网协议 + NATS 执行通道 + Realtime 语音，见 `esp/README.md` |

**协议命名与接入版本门禁（架构原则，精确字段与常量表见 [../reference/hosts-tools.md](../reference/hosts-tools.md)）**：

三个线上标识各司其职，不互相替代：

1. **接入版本标签 `ConnectProtocolVersion`**：完整标签字符串（当前 `"aic/1"`，后续抬最低要求写更高完整标签如 `"aic/1.1"`）。客户端 CONNECT `name` 线上格式为 `"<版本标签>/<instance>"`（当前 `aic/1/<host_id>`），服务端在 `natsauth` 查库前剥 `aic/` 前缀做点分数字段数值比较，要求 `client >= min`——`min="aic/1.1"` 时 `aic/1` 客户端拒连，`aic/1.1`/`aic/1.2` 放行。软件版本 `client_version` 只做展示，`MinPodVersion` 已删除。
2. **工具信封协议标签分层**：`ToolProtocol`（`"aic/" + major`，当前 `"aic/1"`）用于 **NATS `tools.req` 与 HTTP proxy** 的 `Request.protocol`/`Response.protocol` 以及 NATS HMAC 前缀（`ToolProtocol + "\n"`）；WebRTC host ↔ host 工具通道用独立的 **`RtcToolProtocol = "aic_rtc/1"` 与 DataChannel 标签 `RtcChannel = "aic_rtc/1"`**（对应 `caps.mgmt.transports.rtc.protocol`），RTC 票据改平台 Ed25519 签名。NATS subject 统一为上行 `u.{uid}.hup.{host_id}.*`、下行 `u.{uid}.hdn.{host_id}.tools.req`（精确订阅）、RTC 信令走对端 `u.{uid}.hdn.{peer}.rtc.in`。之所以不随小版本变，是因为 `client >= min` 会放行同族更新客户端。旧 `hosts_nats/3`、`hosts_rtc/3`、`aic-tools` 与旧 `h.host_*` 主题均已删除，无兼容层。
3. **近场 BLE 外层配置协议 `NearbyProtocol = "aic_nearby/1"`**：只用于本地 BLE 外层 `hello`/`apply`/`relay` 帧的 `protocol`（外层协议版本，平台不解析）。近场 `relay` 请求内层 `nats_request` 与外层响应里 `response` 字段装的工具 `Response` 仍使用 `ToolProtocol`；外层 `protocol` 与内层 `protocol` 不混用同一字段含义。

**版本发现与升级提示闭环**：NATS broker 会把 auth callout 的自定义拒因抹成统一的 `Authorization Violation`，客户端拿不到服务端最低版本文本。因此平台提供公开免登录 `GET /api/link/protocol`（`Cache-Control: no-store`，返回 `{"min_protocol_version":"aic/1"}` 完整标签）。客户端在鉴权失败后查询它并在本地按 `client >= min` 比对，确认过旧才进入升级提示：Go Pod 置 `protocolBlocked` 停连并写 `state.json` 的 `last_error`（重启进程解除）、移动 JS Host 置 `upgrade_required=true` 停连（重新 `start()` 解除）、ESP32 进 `AIC_CLIENT_UPGRADE_REQUIRED` 做 60s 低频退避重探。移动原生壳当前只保存/回调该状态并打日志，专门的 `upgrade_required` 原生弹窗尚未接线（见 `todo.md`）。

**设备凭证与 Ensure / Issue**：

- 凭证形状为复合串 `<36位host_id>.<四段 credential>`；NATS CONNECT `auth_token` 与 HTTP Bearer 只上线凭证中 JWT 前三段，第 4 段 `client_secret` 永不上 wire，只用于本地 HKDF 派生 K_tool（工具请求签名）与 RTC 密钥材料。
- `/api/link/ensure` 只解析/创建 Host（返回 `{host_id, host_ref, uid}`）；`/api/link/issue` 为顶级 Host 签发/续期**独立稳定 Key**（返回完整 composite，重复 Issue 不换 key_id/version/secret）。本地已有同 Host 且 JWT `exp` 未过期的凭证直接复用；过期、平台 Reset 或明确鉴权失败时才强制重新 Issue。
- `core/creds` 管 Go 侧设备凭证，iOS/鸿蒙壳与 ESP 在各自安全存储/NVS 持久化凭证（ESP 存 NVS）。用户登录 access token 只用于 Ensure/Issue 的授权请求，不作为长期设备凭证写配置。

**近场发现与 direct 配置**：`core/nearby` 与 iOS Nearby 支持经 BLE 扫描并明确选择设备，在同一加密通道完成 `hello → ensure → issue → apply` 下发服务器地址、Wi-Fi 与设备凭证，DTO 返回给页面的配置结果不含 Credential。attached 附属配置当前明确拒绝。契约见 [../reference/nearby.md](../reference/nearby.md)。

## 3. 统一命令模型

### 3.1 vsh 只看见命令实例

脚本经 vsh 解析成命令实例后，由 Pod 的两个准入点按**同一份 exec 规则**判定：

```text
脚本文本
  → vsh 解析并得到一个命令实例
  → 调用命令实现
        → 注册命令：guardedRegistry 装饰器在 Run 时按 exec 规则判定
            → 拒绝：命令实现不被调用（execution.DeniedError）
            → 允许：调用命令实现
        → 物理命令：resolveFileCommand adapter 在执行时按 exec 规则判定
            → 拒绝：退出码 126，不启动进程
            → 允许：当次创建并配置 vbox.Cmd 后启动原生进程
        → 命令实现落实自身封装的策略（FS/NET/SSH 等）
```

- 注册命令准入在 `exec/execution` 的 `guardedRegistry`（`EngineConfig.ExecPolicy` / `AllowExec`）；内建命令 spec 与 help/version 渲染不受破坏。
- 物理命令在 `exec/host` 的 `resolveFileCommand` 里判定：解析期不执行、不按名字特判，执行时过 `perms.AllowExec`。
- shell 语言内建（管道、重定向、eval/source 等）不是外部可授权能力，不单独过 exec 准入表；但它们内部启动的命令实例仍走各自准入。
- `cloud` 端与 Pod 共用核心 vsh 命令装配（`execution.NewRegistry()`），但 cloud 不传 `ExecPolicy`（nil = 不做准入）且不注册物理文件命令。

不再有例外：SSH 族、`grant`、`bg`、`commands` 等注册命令无免门通道；不按 basename 对 SSH/Git/curl 设置专门准入豁免。

### 3.2 物理命令与 vbox 支撑

“物理/vbox 支撑命令”不是 vsh 的另一种类别，而是命令实现内部启动原生进程的方式：

```text
物理命令实现 = 原生程序解析路径与参数
             + 本次 fs_policy / net_policy 快照
             + vbox CommandContext / Cmd
             + 输出、取消、超时与退出码处理
```

- 所有物理命令一视同仁：不在 `/usr/bin/git` 中插入 `gitx`，不把 `/bin/ssh` 重定向到 `sshx`，不因程序名叫 `ssh/git/curl/ls/rm` 改变 exec 或沙箱语义。
- `NoSandbox` 是请求级显式选项，只有物理 host 支持并需可信审批事实；不豁免 exec 准入与身份校验，也不承诺进程继续服从 fs/net 沙箱规则。

## 4. 配置归属与策略分发

| 配置域 | 消费者 | 作用范围 |
| --- | --- | --- |
| `exec_policy` / `exec_rules` | Pod 准入点：`guardedRegistry` 与 `resolveFileCommand` | 所有可授权命令的统一准入 |
| `fs_policy` / `fs_rules` | vbox 支撑命令（传给 vbox）与 `inv.FS` / hostfs 权限检查 | 文件访问与原生进程文件沙箱 |
| `net_policy` / `net_rules` | vbox 支撑命令（传 vbox）和 Pod `curl` 命令（在自身请求路径落实） | 网络出站立场；同一规则集两个消费者各自完整消费，不用 `tool:` 分流 |
| `ssh_policy` / `ssh_rules` | Pod `ssh` / `scp` / `sftp` 命令（以及 `gitx` 托管 SSH 传输） | 虚拟 SSH 命令的目标 `host:port`；不约束 `/bin/ssh` |

原则：

- 配置语法校验与平台能力校验分开：解析失败归属于对应域错误，不回退为 open；某域配置错误只拒绝依赖它的命令，不拖垮无关命令。
- vbox 当前平台无法完整落实某项策略时，依赖该能力的命令在启动前明确报“不支持”，不过滤规则、不改走另一个命令实现。能独立落实 `net_policy` 的虚拟 `curl` 不受 vbox 能力缺口影响。
- `net_upstream_proxy` 只进入 net 快照/代理选择（如 darwin deny 出站代理的显式上游），不从环境变量隐式挑选上游，也不进 SSH 快照。

## 5. 同名命令与绝对路径

普通名称与绝对路径可解析为不同命令实例；两者用同一份 exec 规则判定，但内部策略不同，失败不互相 fallback：

| 调用 | Pod 提供的命令实现 | exec 判定 | 实现内部策略 |
| --- | --- | --- | --- |
| `ssh ...` | Pod `ssh` 虚拟命令（`sshx`） | `guardedRegistry` | `ssh_policy` + 固定 OpenSSH 安全选项 |
| `/bin/ssh ...` | 物理文件命令（vbox 支撑） | `resolveFileCommand` | vbox `fs_policy + net_policy` |
| `curl ...` | Pod `curl` 虚拟命令 | `guardedRegistry` | `net_policy`（自身 HTTP 请求） |
| `/usr/bin/curl ...` | 物理文件命令（vbox 支撑） | `resolveFileCommand` | vbox `fs_policy + net_policy` |
| `git ...` | Pod `git` 命令（`gitx` 托管传输或 vbox 内受信 git） | `guardedRegistry` | 见 §6.3 |
| `/usr/bin/git ...` | 物理文件命令（vbox 支撑） | `resolveFileCommand` | vbox `fs_policy + net_policy` |

`ssh_policy` 不是对 `/bin/ssh` 的全局约束；`/bin/ssh` 获得 vbox 支撑命令是按路径解析的自然结果，不绕过统一 exec 规则。

## 6. 关键命令实现边界

### 6.1 SSH 族（`exec/sshx`）

1. `guardedRegistry` 先按 exec 规则准入；2. 冻结目标 host/port/user/身份文件引用；3. 按 `ssh_policy` 判目标；4. 本地文件走 `inv.FS` 权限；5. 内部固定系统 OpenSSH 路径与 `-F none` 等安全参数（内部 `NoSandbox` 是实现细节，不改变外层准入与 `ssh_policy`）。细节见 [../guides/managed-ssh.md](../guides/managed-ssh.md)。

### 6.2 curl

Pod 虚拟 `curl` 在自身请求路径中执行完整 `net_policy` 快照（含显式上游代理策略），不依赖 vbox 平台网络后端，也不替物理 `curl` 做网络隔离。host 虚拟 `curl` 对同 origin 且路径命中 `/skills/cloud/`、`/fs/cloud/` 的请求自动附带设备 Bearer（前 3 段 JWT），因此可直接 `curl -o x /fs/cloud/u/{uid}/x`；其余平台路径与跨 origin 请求不注入。物理 `/usr/bin/curl` 不经过此注入。

### 6.3 git（`exec/gitx`）

系统存在受信 git 二进制（`gitx.TrustedBinary()`）时，Pod 注册显式虚拟 `git` 命令（`exec/host/native.go` `registerManagedGit`）。调用 `git` 时内部有两条路径，**都在同一个 `git` 虚拟命令实例内**，不存在改走用户 PATH 中任意 `git` 的行为：

- `gitx.Managed` 接管的 SSH 传输子命令（白名单参数 + ssh URL）：在 Pod 侧落实 `ssh_policy`、一次性 SSH wrapper 钉扎目标、禁 hooks/交互提示/危险参数，以内部 `NoSandbox` 运行受信 git。
- 未被 `Managed` 接管的参数/子命令：`native.go` 用同一个受信 `git` 路径调用 `runFileCommand`，即在 **vbox `fs_policy + net_policy` 沙箱**中运行该物理 git（不读 `ssh_policy`）。

绝对路径 `/usr/bin/git` 从不进入 `gitx`。细节与平台边界见 [../guides/managed-git.md](../guides/managed-git.md)。

## 7. 审批、准入与策略正交

- `exec_policy`：Pod 是否允许调用这个命令实例（注册与物理命令同规则）。
- `grant_approved`：可信信封携带的本次整单人工批准事实，只放行脚本中的 `grant` 规则修改与请求显式指定的 `nosandbox`；由批准触发的整单标记在超时转后台时继承，后续独立请求不继承。
- 资源策略：命令拿到调用权后，FS/NET/SSH 规则仍独立生效。一次整单审批通过本身**不修改任何规则**，未请求 `nosandbox` 时进程仍在沙箱内。

## 8. 模块职责表（现行目录）

| 模块路径 | 现行职责 |
| --- | --- |
| `cmd/aic` | 唯一 Go `main`：`config`/`bind`/`unbind`/`version` 设置面，`start`/`stop`/`restart`/`status` 生命周期，`agent` 交互入口 |
| `interact/` | CLI 终端交互层（平台 API + SSE + Bubble Tea v2 inline TUI；非 TTY 纯文本；不本地执行、不转发本地命令） |
| `gui/` | MyGo 原生登录/设置/托盘、工作区 WebView、`window.aicHost` / `window.aicDesktop` 桥、Nearby GUI 入口 |
| `core/cfg` | 分层配置模型、字段归属（global vs server）、原子保存、`AIC_STATE_DIR` 状态根、锁事务 |
| `core/creds` | 设备凭证 Ensure/Issue/Refresh 生命周期（按本地 JWT `exp` 复用或重签） |
| `core/protocol` | `ToolProtocol` 工具信封与 HMAC 契约、`ConnectProtocolVersion` 完整版本标签与比较、CONNECT name 解析、caps/presence、签名验签、设备凭证与 `NearbyProtocol` |
| `core/nearby` | `aic_nearby/1` 外层通道、BLE 分片、Desktop 三端 BLE transport、direct Ensure/Issue 配置 Service 与 reserved Relay 骨架（内层工具信封走 `ToolProtocol`） |
| `core/cuares` | Desktop 内嵌预装二进制与 cua-driver 的 embed 和按包白名单释放 |
| `exec/pod` | 组装设备 Host 会话（CLI/Docker/GUI 共用执行层入口） |
| `exec/host` | Host 连接与准入装配、身份、权限快照、物理命令 `resolveFileCommand`、预装包定版、`commands`/`pull`/`push`/`open`/`vhtml` 等平台命令 |
| `exec/execution` | vsh 引擎、注册命令 `guardedRegistry`、预算/并发容量闸、前台等待、bg 任务与日志；`NewRegistry()` 提供 `jq`/`awk`/`html-to-markdown`/`vhtml` 四个核心扩展命令（`vhtml` 在 `exec/execution/vhtmlcmd`） |
| `exec/sshx` / `exec/gitx` | 托管 SSH 族命令实现 / Pod 显式 `git` 命令的 SSH 托管传输实现 |
| `exec/mcpx` / `exec/vtools` | MCP SDK session 管理 / 把 MCP Provider 适配为 vsh 参数化根命令 |
| `exec/rtc` | DataChannel 标签 `aic_rtc/1` 上的 `RtcToolProtocol` 工具信封传输（Ed25519 票据验签）、主动外呼 `OpenTools`/`ToolConn`、流通道复用与取消 |
| `exec/hostfs` / `exec/fsx` | 原生 fs 请求处理、hostfs 规则/原子提交与公共文件工具 |
| `client-bridge/` | 跨端壳共享文案 `l10n.json` 及 OPAQUE/图标等打包辅助 |
| `mobile/` | iOS / HarmonyOS / Android 原生壳、`mobile/host-runtime` JS Host 单文件运行时与打包脚本 |
| `esp/` | ESP32-S3 C11 协议核心、NATS/Realtime/Nearby 固件组件与圆屏参考固件（独立于 Go module 构建） |

## 9. 架构验收要点

- 注册命令与物理命令分别过 `guardedRegistry` / `resolveFileCommand`，读同一份 exec 规则；拒绝时实现未调用、原生进程未启动。
- `ssh` 与 `/bin/ssh` 不互相同名拦截；`/usr/bin/git` 不被 `gitx` 拦截；虚拟 `git` 未接管参数只在受信 git 的 vbox 沙箱路径执行。
- 不存在 `tool:` / `ToolOnly` 分流、原生 SSH/Git 名称门或 pod 侧本地监听管理端口。
- CONNECT `name` 解析出的完整协议版本标签满足数值 `client >= ConnectProtocolVersion`（如 `min="aic/1.1"` 时 `aic/1` 拒、`aic/1.1` 与 `aic/1.2` 放）；工具信封 `protocol` 与 HMAC 前缀统一为族标签 `ToolProtocol`（当前 `"aic/1"`）。`client_version` 软件版本不参与门禁。
- macOS / Linux / Windows 的隔离结论必须由真实平台沙箱后端验证；交叉编译或 `go vet` 只证明可编译，不算实机隔离验收。
