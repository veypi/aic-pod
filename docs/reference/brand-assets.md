# 品牌与图标资产（ivec ai）

本文规定三端商店图标、桌面应用图标与托盘图标的视觉规格、唯一矢量源和生成方式。

## 1. 视觉体系（单色系）

| 角色 | 规格 | 说明 |
| --- | --- | --- |
| 外框形状 | squircle（超椭圆 n=5），占画布 **84%**，四周留边距 | 桌面图标使用：圆角与边距必须烘进 PNG，避免显示时比系统图标“大一圈” |
| 标记（icon） | 纯黑 `#000000` | 描边式 logo（开口圆环 + A 字），只用黑白风格，废止旧彩色/渐变版 |
| 底色（field） | `#f1f8ff` | 所有带底 logo / 图标的统一底色，不透明 |
| 暗色模式（网页） | CSS `filter: invert(1)` | 深底白标；商店 PNG 不走 CSS 反色 |

**不做透明底 favicon**：透明 SVG favicon 会被浏览器垫白底或在深色背景不可控；网页 favicon / 分享卡 / header logo 共用带底色的 `logo.svg`。

## 2. 唯一矢量源与命名

- **矢量唯一源**：`../aic` 仓的 `ui/assets/logo.svg`（本工作区即 `../aic/ui/assets/logo.svg`），squircle 底 `#f1f8ff`（84%）+ 黑色描边标记（约占画布 54%，stroke-width 12）。
- 商店 PNG 不自带圆角（由商店/系统裁切）；桌面 PNG 自带 84% squircle 与透明外圈；商店图标与桌面图标是两种不同构图，不混用。

### 命名冻结

- 应用名（商店名 = APP 备案名 = 软著锚点）：**`ivec ai`**（小写 `ai`）。
- 品牌与官网展示：**`ivec.ai`**（App 内品牌展示标记如 `AppConfig.displayName` 为 `ivec.ai`）。
- 包名 / Bundle ID：`com.ivec.ai`。
- 代码层：`aic`；MyGo 桌面 `name` 为 `ivec ai`、`slug` 为 `ivec-ai`、`identifier` 为 `com.ivec.ai`，产物名由 MyGo 生成。
- 签名材料里的 keystore 别名（如 `ivec AI`）是密钥别名，不是应用展示名，两者不要混为一谈（见 [../guides/release.md](../guides/release.md)）。

## 3. 图标资产与生成器

生成器脚本：`mobile/brand/render_ivec_mono.py`（PIL 按 `logo.svg` 几何参数直接重绘，确定性输出，不依赖浏览器截图或系统 SVG 转换器）。

在本仓根目录运行（需 Python 3 + Pillow）：

```bash
python3 mobile/brand/render_ivec_mono.py <输出目录>
```

常用产物（位于 `mobile/brand/`）：

| 文件 | 用途 | 规格要点 |
| --- | --- | --- |
| `ivec-app-icon-1024.png` 等多尺寸 `ivec-app-icon-*.png` | 商店主图标 | 满幅 `#f1f8ff` 方块（标记约占 58%），**不透明、无 alpha、无自带圆角** |
| `ivec-desktop-icon-{1024,512}.png` 等 | 桌面应用图标 | 84% squircle（四周透明）+ `#f1f8ff` 底 + 黑标记；1024 路径已写入 `mygo.json` |
| `ivec-adaptive-fg-{432,1024}.png` | Android 自适应图标前景 | 透明底 + 黑标记，图形收在中心 66% 安全区（背景层用 `#f1f8ff`） |
| `ivec-tray-128.png`、`ivec-mark-*.png` | 桌面托盘 / 深色底标记 | 透明底黑标记；托盘由 `mobile/brand/brand.go` 嵌入并按平台模板着色 |

托盘 Go 嵌入逻辑在 `mobile/brand/brand.go`；修改图标后需重跑生成器、重打对应 Desktop / App 包并核对实际显示（商店 AppIcon 直接引用 `ivec-app-icon-1024.png`）。
