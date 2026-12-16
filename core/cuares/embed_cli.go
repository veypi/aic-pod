//go:build !aic_desktop

package cuares

import "embed"

// Resources 在 CLI（无 aic_desktop tag）下为空：CLI 不内嵌资源，
// 走可执行文件旁的 skill-bin/ 与系统安装（AIC_SKILL_BIN_DIR / AIC_CUA_DRIVER_PATH）。
var Resources embed.FS
