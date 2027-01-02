# Browser / CUA / Blender 设备包与画面通道

本文规定官方 browser、CUA 与 blender 在设备侧的包形态、预装分发、内嵌 CUA 运行时和 RTC 画面通道。

跨仓分工：包内容与工具手册归 **aic-skills**（`browser/`、`cua/`、`blender/`）；本文只规定 **Pod 怎么装载、释放资源、接入命令与传输流**，不把包的内部业务逻辑复制进 Pod。

通用契约唯一源（本文链接而不重复）：

- 服务配置、`idle_timeout` 回收、参数 flag、`--image-preview` 与图片字节脱离：[hosts-tools.md](../reference/hosts-tools.md) 与 [host-vtools.md](../reference/host-vtools.md)
- 命令准入与沙箱：[host-sandbox.md](../reference/host-sandbox.md)
- 跨仓画面端契约：[`aic/docs/reference/remote-screen.md`](../../../aic/docs/reference/remote-screen.md)

## 1. 包与命令/流模型

| manifest `host` 条目 | 可执行程序 / 形态 | 说明 | 产生的主要表面 |
| --- | --- | --- | --- |
| `browser`（在 browser 包内） | `bin/browser`，`protocol: mcp`，`idle_timeout: 30m` | 包内 Go 服务，CDP 驱动 Chrome（Launch 或 `BROWSER_CDP_URL` attach） | vsh 根命令 `browser`；流标签 `browser:view`；包自带 UI 页面 |
| `cua`（在 cua 包内） | `bin/cua`，`protocol: mcp`，`idle_timeout: 30m` | 包内启动器包装官方 `cua-driver` MCP / embedded daemon | vsh 根命令 `cua` |
| `cua_cast`（在 cua 包内） | `bin/cua_cast`（普通 `run` 程序命令，`idle_timeout: 30m`） | 常驻推流/控制桥进程，不是 MCP Provider | 两条流标签：`cua_cast:view`、`cua_cast:control`（manifest `host.cua_cast.streams` 声明） |
| blender（blender 包内） | 包声明的程序（上游 `uvx blender-mcp`） | 直接运行现成 blender-mcp，无 Pod 专属桥 | vsh 服务根命令（按包 `manifest.json` alias） |

规则：

- **browser 与 cua 随 Pod 启动定版预装**（`cfg.PreinstalledCommandPackages = ["browser", "cua"]`），包内容来自 `go.mod` 锁定的 `aic-skills` 内嵌 FS。Desktop 发行包内嵌预编译设备二进制；纯 CLI 只预装包内容、**不附带**预编译二进制。blender 与第三方包通过 `commands install <id>` 安装。
- `cua` 包在 manifest 中同时声明 `cua`（MCP 工具）与 `cua_cast`（普通进程 + 两条流）两个 `host` 条目。设备侧流通道由 `host.<alias>.streams` 生成 `<alias>:<stream>` RTC DataChannel 标签——所以 CUA 的两条流标签是 **`cua_cast:view`** 与 **`cua_cast:control`**，不是 `cua:control`。
- 字节流是不透明双向字节中继：Pod 负责 `<alias>:<stream>` 标签解析、权限复查与分片传输，不解析包应用层帧；各包流协议与 UI 编解码由对应技能包定义。历史内置标签 `aic-browser`（`protocol.RtcBrowserChannel`）不是包流标签，包流只查统一 command hub。

## 2. 生命周期与回收

- 服务根命令（如 `browser`）第一次工具调用时懒启动 MCP session 并复用；`cua_cast` 等带流程序进程按 command hub 的生命周期启动与管理。
- `idle_timeout` 到期只回收对应条目的连接与受管进程；在途请求算活跃并续期，单次取消不销毁整个服务。具体回收判定见 [host-vtools.md](../reference/host-vtools.md)。
- 上游资源（Chrome 实例、CuaDriver daemon、Blender 进程）由各技能包自管，Pod 不代管上游 daemon 的内部生命周期。

## 3. CUA 采集、控制流与输入路径

- **macOS 原生采集**：Desktop 的 `make skill-bin-darwin-<arch>` 用 `xcrun clang` 编译 `cua/native/cua_sck.m`（ScreenCaptureKit 采集 + VideoToolbox H.264/HEVC 硬编，支持按需关键帧与空闲保活）为 `bin/cua_sck`，并以 `CGO_ENABLED=1` 构建 `cua_cast`。缺少 `xcrun` 或原生编译失败时回退包内 FFmpeg / MCP 路径。
- **双向控制流 `cua_cast:control`**：承载流内控制与状态消息（画质档位、显示器/Agent 虚拟屏切换、输入与帧控制）。画质档位（`saver`/`balanced`/`sharp`）等语义由 `cua` 包定义。
- **输入**：macOS 支持包内原生 CGEvent 直投（鼠标、物理键、快捷键与 Unicode/IME 文本），非原生环境回退 CuaDriver MCP 输入并按上游 `tools/list` schema 过滤参数。
- **权限诊断**：CUA 权限检查只读（如 `check_permissions({prompt:false})`），只报告辅助功能/屏幕录制状态，不替用户改系统权限。

## 4. Desktop 内嵌资源与 CUA embedded 运行时

### 内嵌资源布局与释放

Desktop 构建通过 `core/cuares`（`-tags=aic_desktop`）`go:embed` 以下内容（纯 CLI 不带 `-tags=aic_desktop`，不含这些二进制）：

```text
core/cuares/embed/<os>-<arch>/
  bin/browser[.exe]          # browser 包专用
  bin/cua[.exe]              # 以下属于 cua 包
  bin/cua_cast[.exe]
  bin/cua_sck[.exe]          # macOS 原生采集二进制（cua 包原生路径使用）
  aic_cua/                   # cua-driver 固定版本二进制、辅助组件、许可证与声明（仅 cua 包）
```

- `core/cuares` 按包名严格过滤释放目标：browser 只接收 `bin/browser`，不会拿到任何 CUA 文件；cua 接收自己的启动器、`cua_cast`、`cua_sck` 和 `aic_cua/`。
- Pod 启动定版时将内嵌包内容铺到包目录（默认 `<状态根>/packages/<id>/`），`core/cuares.Release` 把对应平台的二进制释放到包内；可执行文件落盘权限为 `0755`，重复定版也会修正旧的只读权限。
- 开发/手工覆盖可用 `AIC_SKILL_BIN_DIR` 指定预编译程序来源；正常 Desktop 发行无需 `commands install` 或本机 Go 工具链。

### CUA embedded 运行模型

`cua` 包内 `bin/cua` 启动器检测到包根存在 `aic_cua/` 时进入 embedded 模式：

1. 启动 `cua-driver serve --embedded --socket <私有 socket>`；
2. 启动 `cua-driver mcp --embedded --socket <同一 socket>`，stdio 对接到 Pod 的 MCP 通道；
3. 设置 `CUA_DRIVER_EMBEDDED=1` 与 `CUA_DRIVER_HOST_BUNDLE_ID=com.ivec.ai`，关闭上游自动更新与遥测；
4. 代理退出时回收 daemon 与私有 socket。

显式 `AIC_CUA_DRIVER_PATH`、PATH 中的驱动或 macOS 系统 CuaDriver.app 走 standalone `mcp`，不套用桌面宿主的 embedded 身份。

**macOS 权限归因隔离**：embedded 模式让辅助功能与屏幕录制授权归到宿主 `com.ivec.ai`（`mygo.json` `identifier`），用户只需给 ivec 桌面版授权，不与系统 `com.trycua.driver` 的独立 TCC 条目混淆。私有 socket 按启动器实例区分，避免与系统 daemon 或多实例冲突。

## 5. 权限与沙箱边界

- 所有统一服务根命令的调用门都是 **alias 本身**（如 `grant cmd cua` 放行 `cua` 工具面）；流标签权限同样按所属 alias 复查。
- 技能包 manifest **不能声明**沙箱姿态；默认受沙箱约束，免沙箱只能由设备所有者配置或批准（`commands config <alias> --no-sandbox`）。browser / CUA 访问 Chrome 私有 profile 或系统桌面通常需要免沙箱。
- 服务免沙箱不等于绕过 macOS 辅助功能/屏幕录制等系统 TCC 授权，也不让原生 `fs` 规则获得约束另一个 GUI 应用内部行为的能力。通用准入与沙箱公式见 [host-sandbox.md](../reference/host-sandbox.md)。
- 桌面设置页「系统权限」分组用 MyGo `permissionflow` 检查宿主进程的辅助功能、屏幕录制与麦克风 TCC 状态，与 embedded CUA 归到宿主 `com.ivec.ai` 一致；裸 `go run` 开发态权限可能归到终端或临时二进制名下。辅助功能/屏幕录制「去授权」先触发系统申请写入 TCC 列表再打开对应设置页；窗口重新激活自动刷新。macOS 权限缓存未生效时需 ⌘Q 完全退出后重开（**需重新构建 Desktop 生效**）。

## 6. 构建与验证

CUA 上游版本与资产 SHA-256 由 `build/cua.json` 唯一固定（当前为 `0.88.0`；上游 `cua-driver-rs` 系列的 GitHub release 统一带 prerelease 标记，属正式版本线）。下载器 `build/scripts/sync-cua.mjs` 校验 SHA-256、按 `keep` 只拷运行必需文件（darwin 仅 `cua-driver`；win32 为 `cua-driver.exe` + `cua-driver-uia.exe`；linux 为 `cua-driver` + `wayland-helper/`，0.88.0 起不再附带已退役的 `cua-cursor-theme` 独立光标主题进程），并从固定 tag 拉取 LICENSE 与第三方声明；受限网络可用 `node build/scripts/sync-cua.mjs --asset <本地资产>`。0.88.0 的 embedded MCP 工具面为 37 个核心工具（独立 `browser_*` 页面工具已收敛为 `get_browser_state`+`browser_prepare`+`browser_cdp`，光标主题相关工具合并为 `set_agent_cursor`），对应契约手册由随包 `cua` 技能的 `SKILL.md` 维护。

```bash
# 生成桌面内嵌资源（从 go.mod 锁定的 aic-skills 构建程序并拉取固定 cua-driver）
GOWORK=off make mygo-resources-darwin-arm64
GOWORK=off go test -tags=aic_desktop ./core/cuares ./exec/host ./gui

# 单独构建预装包程序（darwin 含 cua_sck）
make skill-bin-darwin-arm64
```

实机验收需确认：CUA 权限归因在宿主 `com.ivec.ai`、CUA 原生采集与控制流画质/多屏切换正常、browser `browser:view` 画面与键鼠交互正常、退出后无残留孤儿进程。
