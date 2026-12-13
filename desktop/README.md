# ivec（Electron 桌面端）

替代旧 wails3 壳：**Chromium 渲染 + Go 后端子进程**。渲染的是平台 HTTP 页面 +
本地设置页（自定义 `app://aic` 协议；**本地不监听任何端口**），渲染器零前端构建——
Electron 只提供窗口/托盘/桌宠/窗口控制。

## 架构

```
Electron Main (Node, main.js)
 ├─ 原生登录与设置（app://aic/login.html / settings.html）
 │    主进程统一持有 Web token；登录档案以明文 JSON 保存（目录 0700、文件 0600，
 │    不访问系统 Keychain）；Cookie 仅作 WebView 镜像，
 │    singleflight 刷新，按“服务器 + 账户”保存并复用完整 Host 连接档案
 │    密码只在 desktop/opaque 随包 WASM 中参与 OPAQUE；主进程只发 begin/finish 协议消息
 ├─ spawn `aic start -foreground`（唯一 Go 二进制 = resources/cli/aic，dev 为 desktop/bin/aic）
 │    设备凭证由 `aic ensure` 派生并写入 ~/.aic/config.yaml，子进程自读，
 │    壳不再下发凭证、也没有私有 stdio RPC 通道；无本地监听端口，
 │    token/secret 不进 argv/env/config.yaml
 ├─ browser/cua/blender：普通技能包（browser/cua 预装并随包附带预编译程序，其余 `commands install <id>`；pod 按包内 manifest 拉起）
 │    包自带服务或启动器；MCP 工具与 schema 原样暴露
 ├─ resources/browser：Chrome for Testing（AIC_BROWSER_PATH = 可执行文件）
 ├─ resources/cua：官方 CuaDriver（AIC_CUA_BUNDLE_DIR）
 ├─ BaseWindow 主窗口：平台页 WebContentsView
 │    只有登录、ensure 与设备真实连接全部成功后才加载；Browser UI 经 RTC
 │    command 调用上游工具，同一 RTC 连接转发上游画面和人工输入
 ├─ worker 保活窗口（隐藏常驻，skipTaskbar）：加载 {平台根}/worker-keep.html——与平台页
 │    同源共享同一 nc SharedWorker 实例并持端口；登出/切换账户时与桌宠一并销毁
 ├─ 设置：独立 BrowserWindow（app://aic/settings.html + settings-preload）
 │    管理服务器、工作区、授权与 Pod；不再展示或手工绑定设备 key
 ├─ 本机可用性巡检：平台不可达（探 {host}/root.html，8s 起步、退避到 30s）或本机设备断连
 │    （读 Go pod 写的 state.json，持续断连 >10s 才算断，避免网络抖动误切）→ 隐藏主窗口、
 │    切原生连接页；恢复后自动重载平台页并回主窗口。主框架加载失败另按 10s→20s→30s 复查
 └─ 托盘 / 单实例 / 关闭=隐藏 / 桌宠（独立透明小窗）
```

连接页（原生登录窗 `app://aic/login.html`）同时是「本机不可用」的统一落点：不带系统标题栏
（页面内自绘圆形 icon 按钮，标题栏本身是拖动区），状态按三个维度分开显示——登录态、
平台可达（`state.reachable`）、本机设备连接（`state.device`）——任一不通都不写「已连接」
（平台不可达 / 设备未连接正在重连，各有独立文案与重试入口）。

窗口控制与 Desktop 自有 Pod 管理走 `window.aicDesktop` 的固定方法；统一 App 能力走
`window.aicHost.call/on/fs`，当前启用 auth、external 与 pageStorage，未实现能力显式为 false。普通网页
不再获得任意 `local:api` 转发，也看不到 Web token、refresh token 或 Host protocol secret。
外链经系统浏览器打开；普通浏览器无这些原生能力。

`/fs/page` 在 Desktop 中直接映射到 `~/.aic/page_storage/`，不按服务器或账号分目录；
切服、登出和切换账号不会迁移或删除这些本地文件。`page-storage.cjs` 只开放 PageFS 原语，
256KiB 分块读写、临时文件提交，路径与符号链接均限制在专用根内。纯浏览器仍使用 OPFS。

Windows 热键：Alt+Space 由主进程在窗口聚焦期间 RegisterHotKey 抢占（否则走系统
DefWindowProc 弹窗口菜单、页面收不到 keydown），命中后 `sendInputEvent` 回注 Space
键到平台页，动作由页面 keymap 决定（默认 launcher）；失焦即注销。

浏览器工具、tabId、元素引用 和参数均以 browser 技能包为准（包内自带 CDP 服务）。查看实际 schema
使用 `browser <tool> --help`。实时 UI 走包声明的 `browser:view` 流通道，由 Pod 转发；没有另一条
CDP 连接或自研 Browser MCP。

## 开发

```bash
# 1. 编译 Go 二进制（desktop/bin/aic，与终端 CLI 同一份）
make backend-bin
# 2. 安装开发依赖与固定版本的上游运行依赖
cd desktop && npm install && npm run runtime-sync
npm start
```

平台页改动即时生效（远端 HTTP）；原生登录/设置页（desktop/settings-ui 静态页，
无框架/无构建、数据全走受限 IPC 桥）与 main.js/preload 改动需重启 electron。
browser/CUA 使用上游独立程序，没有自研 server 或工具适配层。
owner 可用 `commands add <alias> --protocol mcp ... --persist` 添加第三方服务。协议见 [设备 MCP](../docs/reference/hosts-tools.md)。
开发依赖分别由 `npm run browser-sync`、`npm run cua-sync` 同步。
版本在 `browser.json`、`cua.json` 固定。agent-browser 不再随包分发（browser 技能包用预装的 `bin/browser`）。

## 打包（electron-builder，须在目标平台执行）

```bash
make desktop-darwin-arm64    # macOS arm64 → dist/aic-desktop-mac-arm64.dmg
make desktop-darwin-amd64    # macOS x64
make desktop-windows-amd64   # Windows → dist/aic-desktop-win-x64.exe（NSIS）
make desktop-linux-amd64     # Linux → dist/aic-desktop-linux-x64.AppImage
```

打包前自动同步 cua-driver（`desktop/cua.json` 固定版本 + sha256 校验 →
`vendor/cua → resources/cua`，三平台：mac `CuaDriver.app`、win/linux 裸二进制），
安装包直接包含上游的驱动与 MCP 模式。macOS 先把 `resources/cua/darwin/CuaDriver.app`
安装到 `/Applications/CuaDriver.app`，遵循上游按应用名启动 daemon 的布局；升级后执行
官方 `cua-driver stop` 停止旧 daemon。首次使用仍需用户在系统弹窗给 “Cua Driver”
授予辅助功能/屏幕录制（TCC 授权归上游 app 身份 com.trycua.driver，跨我们发版保持）。
升级 cua：改 `desktop/cua.json` 的 tag/sha256 后 `npm run cua-sync -- --force`。
受限网络（GitHub 直连不稳）：手动下载对应资产后 `npm run cua-sync -- --asset <文件>`
（仍走 sha256 校验）。

独立 Chrome 由 electron-builder 的 `beforePack` 自动同步（包括直接调用 electron-builder）。
`browser.json` 固定 [Chrome for Testing](https://github.com/GoogleChromeLabs/chrome-for-testing)
版本及 macOS arm64/x64、Windows x64、Linux x64 官方归档 SHA-256；校验成功后才替换缓存。
完整资源和随附声明位于 `resources/browser/<platform>-<arch>`，只复制当前架构，不进入 asar。
`afterPack` 与 `check-asar.mjs` 校验版本标记、可执行文件和必要资源；缺失即构建失败。
升级时一起更新版本和四个哈希，再 `npm run browser-sync -- --force`。
离线归档可用 `npm run browser-sync -- --asset <chrome-平台.zip>`，仍严格校验哈希。

CI：`.github/workflows/build.yml` desktop job（tag v* 触发，四目标产物）。

## 发版

版本号：`package.json` version 与 `core/cfg/config.go` 的 `Version` 保持一致；electron-builder
产物版本取自 package.json（Makefile desktop-version 目标自动同步 git 版本）。

## 已知差异（相对旧 wails3 壳）

- 渲染内核 WebKit → Chromium（首页/SPA 渲染性能对齐 Chrome）
- 桌宠为独立透明窗口（主窗口保持不透明，避免透明合成性能损耗）
- 拖动：CSS `-webkit-app-region: drag`（Chromium 原生），双击标题栏 mac 系统缩放
- 后端身份：AIC_DEVICE_TYPE=desktop 上报设备类型
