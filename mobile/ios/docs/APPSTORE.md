# APP STORE 上架清单（ivec ai · iOS）

> 状态同步：2026-12-05。勾选项按「谁能做」分组。

## 一、壳侧代码（已完成部分）

- [x] Xcode 工程（`scripts/gen-project.py` 生成，可重复执行）
- [x] 工作区（WKWebView 加载 `https://ivec-ai.com/u`）
- [x] 设置页（原生分组列表：服务 / 外观 / 账户 / 隐私 / 关于）
- [x] 登录页协议勾选（清单取自 `auth.legal_documents`）
- [x] 平台账户页提供注销入口（调 `DELETE /vb/api/auth/account`）；本地设置不重复提供
- [x] Keychain 存凭据、UserDefaults 存本地偏好
- [x] `Info.plist`（权限最小化、`ITSAppUsesNonExemptEncryption=false`）
- [x] `PrivacyInfo.xcprivacy`（required reason `CA92.1`）
- [x] AppIcon（`mobile/brand/ivec-app-icon-1024.png`）

## 二、Apple 后台（需账号持有人操作）

- [ ] **Bundle ID** `com.ivec.ai` 在 Apple Developer 门户创建
- [ ] **正式 Provisioning Profile**（App Store distribution）
- [ ] **App Store Connect 建 App 记录**，占名 `ivec ai`
- [ ] **主体信息更正**：地址 `No.1 Yunshan Road / 101100`、统一社会信用代码 `91110114MAK7U7DK9L`
      （当前 D&B 仍是旧值 91113350，会卡卖家信息核对）
- [ ] **App 隐私问卷**（对应 `PrivacyInfo.xcprivacy` 与实际行为）
- [ ] **出口合规**：仅标准加密 → 走豁免
- [ ] **中国区备案号**：填入 App Information（三端备案已下号）
- [ ] **演示账号**（供审核员登录体验）

## 三、素材

- [ ] 截图：6.9" 与 6.5"（真机或模拟器截图，展示工作区与设置）
- [ ] 描述、关键词、分类（工具 / 效率）、年龄分级
- [ ] 隐私政策 URL：`https://ivec-ai.com/legal/privacy`
- [ ] 用户协议 URL：`https://ivec-ai.com/legal/terms`

## 四、审核风险与对策

| 风险 | 对策 | 状态 |
|---|---|---|
| 4.2 最低功能（纯 webview 壳） | 原生设置页 / 原生登录与协议勾选 / 平台账户管理 / 文件导入分享 | 原生设置、登录与协议勾选、平台账户管理已具备；文件导入分享待补 |
| 4.7 迷你应用 / 只是网站包装 | 壳提供独立原生能力，网页只是工作区 | 需在提审说明里写清楚 |
| 5.1.1(v) 账号删除 | APP 内平台账户页；不经过本地设置 | 已实现（依赖后端接口） |
| 中国区备案 | 备案号回填 App Store Connect | 待回填 |
| 隐私同意 | 登录页勾选协议，未勾选不能提交登录或注册 | 已实现 |

## 五、依赖的后端改动

- [x] **vbase 提供 `DELETE /vb/api/auth/account`**（自助注销账号）。
      吊销全部会话与凭据，并通过事务钩子清理 aic 会话、消息、文件、生成产物等业务数据。
      邮件或短信服务任一启用时，必须使用当前账号绑定联系方式的 `delete_account` 验证码；与登录方式配置无关。
- [x] **协议清单可达性**：`GET /vb/api/config` 对匿名返回 `auth.legal_documents`。

## 六、发布前检查

- [x] `python3 scripts/gen-project.py` 后工程可被 Xcode 打开（2026-12-05 完整 Debug 构建通过）
- [ ] `bash scripts/build.sh run` 在模拟器跑通：同意 → 工作区 → 设置 → 注销
- [ ] 深色模式、动态字体、横竖屏、无网络时的降级
- [ ] 仓库不含任何私钥 / 证书 / Profile
