# MyGo 桌面版内嵌 CUA

状态：2026-12-16 已落地。依赖 `aic-skills v0.4.13`（技能 `cua 1.4.0`）与 cua-driver 0.76.3。

## 运行模型

MyGo 的 GUI 与 pod 执行层同进程。桌面构建把以下内容嵌进应用：

```text
core/cuares/embed/<平台>/
  bin/{cua,cua_cast}[.exe]
  aic_cua/{cua-driver[.exe],...}
```

pod 启动定版 aic-skills 内嵌包时，`core/cuares.Release(pkgRoot, "cua")` 把资源释放到
`~/.aic/packages/cua/`。启动器位于 `bin/`，驱动位于包根 `aic_cua/`；可执行文件权限为
`0755`，重复定版会修复旧的只读权限。browser 走同一嵌入机制但只接收 `bin/browser`，
不会得到 CUA 文件。

`cua/src` 启动器检测到包内 `aic_cua/` 时：

1. 启动 `cua-driver serve --embedded --socket <私有 socket>`；
2. 启动 `cua-driver mcp --embedded --socket <同一 socket>`，stdio 直通 pod 的 MCP 通道；
3. 设置 `CUA_DRIVER_EMBEDDED=1` 与 `CUA_DRIVER_HOST_BUNDLE_ID=com.ivec.ai`，关闭上游更新检查
   和遥测；
4. 代理退出后回收 daemon 与 socket。

显式 `AIC_CUA_DRIVER_PATH`、PATH 中的驱动和 macOS 系统 CuaDriver.app 仍走 standalone `mcp`，
不会把桌面宿主身份错套到 CLI。

## 权限与隔离

macOS embedded 模式把辅助功能与屏幕录制授权归到宿主 `com.ivec.ai`：用户只授权 AIC 桌面版，
没有第二个 CuaDriver 设置项，与系统 `com.trycua.driver` 隔离。私有 socket 按启动器实例区分，
避免多实例或系统 daemon 冲突。

## 构建

- `build/cua.json` 固定上游 0.76.3 的 `-binary` 资产与 SHA-256；
- `build/scripts/sync-cua.mjs` 下载、校验、解包并补 LICENSE / THIRD_PARTY_NOTICES；
- `make mygo-resources-<平台>` 构建启动器并生成 embed 目录；生成物不提交 Git；
- `mygo.json` 排除重复的 resources 副本，实际分发走 go:embed。

离线或受限网络：

```sh
node build/scripts/sync-cua.mjs --platform darwin-arm64 --asset <已下载资产>
```

## 验证

```sh
GOWORK=off make mygo-resources-darwin-arm64
GOWORK=off go test -tags=aic_desktop ./core/cuares ./exec/host ./gui
```

另需实机确认：`cua check_permissions` 的授权归因是宿主、`list_apps/get_guide` 可用、
macOS 只出现 AIC 桌面版权限项，以及 Windows/Linux 的私有 socket 和进程回收。
