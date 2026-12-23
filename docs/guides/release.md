# 构建与发行边界

状态：2026-12-16。桌面壳为 **MyGo 单进程应用**（`gui/` + `cmd/aic`），Electron 已移除。

技能内容在 **aic-skills** 维护：aic 负责云端发布与内建定版；设备侧 browser/cua 由 pod
内嵌并在启动时定版预装（`exec/host/command_preinstall.go`），其余设备包用
`commands install <id>` 安装。预装只是内容分发，pod 只解释包根 manifest 的 `host` 段。

## 产物与入口

| 产物 | 构建入口 | 内容 |
| --- | --- | --- |
| Pod CLI | `make build`、`make cli-<os>-<arch>` | 原生执行、FS、MCP、技能命令、设备传输 |
| 预装包设备程序 | `make skill-bin-<os>-<arch>` | browser/cua/cua_cast（供 Desktop 内嵌，不单独发布） |
| macOS Desktop | `make mygo-darwin-arm64` | `ivec ai.app` + DMG |
| Windows Desktop | `make mygo-windows-amd64` | 纯 GUI 单 exe；CLI 是单独的 console 产物 |
| Linux Desktop | `make mygo-linux-amd64` | MyGo tar.gz / deb / rpm |
| Docker | `make docker-build[-arm64]` | CLI 执行节点 |

版本来自 `git describe`：CLI 用 `-X core/cfg.Version`，桌面用 `mygo build -version`。
`core/cfg/config.go` 与 `mygo.json` 只是开发回退值，不在日常修改中 bump。

## Desktop 内嵌资源

桌面构建使用 `core/cuares` 的 `go:embed`：

```text
core/cuares/embed/<os>-<arch>/
  bin/browser[.exe]
  bin/cua[.exe]
  bin/cua_cast[.exe]
  aic_cua/                 # 仅 cua 包使用
```

`make mygo-resources-<os>-<arch>` 自动：

1. 从 go.mod 锁定的 aic-skills 模块构建 browser/cua/cua_cast；
2. 按 `build/cua.json` 的固定版本与 SHA-256 下载 cua-driver 纯二进制、许可证和第三方声明；
3. 生成上述 embed 目录。生成物被 gitignore，干净 checkout 由构建目标重建。

启动定版按包过滤：browser 只接收自己的启动器；cua 接收两个启动器与驱动。embed 文件的
只读权限不直接沿用，可执行文件落盘为 `0755`，重复定版也会修正旧权限。CLI 不带
`aic_desktop` 标签，不内嵌这些资源（纯 CLI 发行不带预编译设备程序）；`AIC_SKILL_BIN_DIR` 与
exe 旁的 `skill-bin/` 只用于开发或手工部署覆盖。

browser 的 Chrome 发现仍由 browser 包负责，可用 `AIC_BROWSER_PATH` 等包内契约指定；
CUA 的 embedded/standalone 选择见 [cua-embedded.md](../development/cua-embedded.md)。

## 配置与独立依赖

- 配置是 `~/.aic/global_config.yaml` + `servers/<key>/config.yaml`，不再写单一 config.yaml。
- 分层读取依赖 `vigo/flags.ApplyCfg`；设备凭证和所有其他配置写入口共用 `cfg.LockUpdate`。
- 本地 go.work 会掩盖未发布依赖。发行验证必须实际使用 `GOWORK=off`，包括资源构建，
  不能只编译 Go 包。

## macOS 签名与公证

本地 `make mygo-darwin-arm64` 默认 ad-hoc + `-skip-notarize`。CI 注入 Developer ID，
并通过 `mygo.json` 的 `aic-notary` keychain profile 公证 app 与 DMG；正式 tag 缺签名或公证
凭据直接失败。公开 G2 链证书在 `build/certs/`，详见
[macos-signing.md](../development/macos-signing.md)。

## CI 与 Release

推送 `v*` tag 或手动触发 `.github/workflows/build.yml`：

- desktop 矩阵构建 macOS arm64 / Windows amd64 / Linux amd64；
- CLI 矩阵构建 Linux amd64/arm64、Darwin amd64/arm64、Windows amd64；
- 所有矩阵成功后，release job 汇总产物、生成 `sha256sums.txt` 并创建 GitHub Release。

## 验证命令

```sh
GOWORK=off go test -p 2 ./...
GOWORK=off go build ./...
go vet ./...

# 以已发布模块生成桌面资源并验证嵌入路径
GOWORK=off make mygo-resources-darwin-arm64
GOWORK=off go test -tags=aic_desktop ./core/cuares ./exec/host ./gui

# 本机完整 macOS 桌面包（ad-hoc，不公证）
GOWORK=off make mygo-darwin-arm64
```

实机仍需验证登录、服务器切换、浏览器、CUA 权限、实时画面和进程回收；跨平台编译不等于
Windows/Linux 的图形与驱动验收。
