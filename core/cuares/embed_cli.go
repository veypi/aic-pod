//go:build !aic_desktop

package cuares

import "embed"

// Resources 在 CLI（无 aic_desktop tag）下为空：预编译设备程序只内嵌在 Desktop 构建，
// 纯 CLI 不带；AIC_SKILL_BIN_DIR / AIC_CUA_DRIVER_PATH 仅作开发或手工部署覆盖。
var Resources embed.FS
