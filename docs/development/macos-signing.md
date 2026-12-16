# macOS 分发签名与公证（MyGo）

状态：2026-12-16 现行 MyGo 流程。Electron/electron-builder 流程已删除。

## 构建契约

`mygo.json` 声明：

- `identifier`: `com.ivec.ai`；
- `macos.entitlements`: `build/entitlements.mac.plist`（实时语音麦克风）；
- `macos.notarize.keychainProfile`: `aic-notary`。

Makefile 默认传 `-sign - -skip-notarize`，所以本地开发出 ad-hoc `.app` + DMG，不要求证书。
正式构建由 CI 传 `MYGO_SIGN=<Developer ID Application>` 与 `MYGO_NOTARIZE=1`，MyGo 会：

1. 从内向外签名 app、Go 可执行文件及资源中的 Mach-O；
2. 对 app 启用强化运行时并提交 Apple 公证、staple；
3. 生成 DMG，对 DMG 再签名、公证并 staple。

不再保留 Electron 的 afterPack/afterSign、补签脚本或 `notarize-finalize` 工作流。
Apple 处理超过 CI job 的 360 分钟上限时，重跑失败的 macOS job；未完成的产物不进入 Release。

## CI Secrets

| Secret | 用途 |
| --- | --- |
| `CSC_LINK` | Developer ID Application 的 p12（base64） |
| `CSC_KEY_PASSWORD` | p12 密码（ASCII） |
| `APPLE_API_KEY` | App Store Connect API 私钥（PEM 或 base64） |
| `APPLE_API_KEY_ID` | Key ID |
| `APPLE_API_ISSUER` | Issuer ID |

工作流把 p12 导入临时钥匙串并加入搜索列表，设置 key partition list，先做最小 Mach-O
签名冒烟。公证准备步骤用 `xcrun notarytool store-credentials aic-notary` 把 API Key 存进
登录钥匙串，供 MyGo 使用。

正式 `v*` tag 缺少任一必要凭据时直接失败；手动 workflow 不勾选 notarize 时可做 ad-hoc
或只签名构建。未公证手动包不作为正式分发产物。

## G2 证书链

公开 CA 文件在 `build/certs/`：

- `AppleRootCA.cer`：经典 Apple Root CA，由 CI 导入系统钥匙串并设为信任锚；
- `DeveloperIDG2CA.cer`：Developer ID G2 中间证书，导入实际签名钥匙串，**不设为信任根**。

不要把 G2 根证书当成这条链的锚，也不要只把中间证书放进系统钥匙串。

## 验证

```sh
# 本地开发包
make mygo-darwin-arm64
codesign --verify --deep --strict 'dist/darwin-arm64/ivec ai.app'

# CI 正式包额外检查
xcrun stapler validate 'dist/darwin-arm64/ivec ai.app'
spctl -a -vvv -t install 'dist/darwin-arm64/ivec ai.app'
xcrun stapler validate dist/darwin-arm64/*.dmg
```

签名/公证身份为 `Beijing Qiongju Technology Co., Ltd.`，Team ID `CC6VQMAF97`。
私钥只进 GitHub Secrets；p12 泄露应立即吊销并轮换。
